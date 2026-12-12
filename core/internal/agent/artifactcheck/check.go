package artifactcheck

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"math"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/bivlabs/biv/core/internal/documents"
)

type Criterion struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"`
	Target   string `json:"target"`
	Expected string `json:"expected"`
	Selector string `json:"selector,omitempty"`
	Route    string `json:"route,omitempty"`
}

type Receipt struct {
	ID            string       `json:"id"`
	Target        string       `json:"target"`
	Digest        string       `json:"sha256,omitempty"`
	Outcome       string       `json:"outcome"`
	LastWrite     uint64       `json:"last_write,omitempty"`
	Sequence      uint64       `json:"sequence,omitempty"`
	UnknownSource bool         `json:"unknown_source,omitempty"`
	Persistence   *Persistence `json:"persistence,omitempty"`
}

type Persistence struct {
	Storage  string `json:"storage,omitempty"`
	Loss     string `json:"loss,omitempty"`
	SourceID string `json:"source_id"`
}

var address = regexp.MustCompile(`^[A-Z]{1,3}[1-9][0-9]{0,6}$`)

func (c Criterion) Valid() bool {
	switch strings.ToLower(path.Ext(c.Target)) {
	case ".html", ".htm":
		if c.Kind != "page" {
			return false
		}
	case ".xlsx", ".xlsm":
		if c.Kind != "workbook" {
			return false
		}
	case ".pdf":
		if c.Kind != "pdf" {
			return false
		}
	case ".json":
		if c.Kind != "json" {
			return false
		}
	}
	if c.Route != "" && (c.Kind != "page" || !strings.HasPrefix(c.Route, "/") || strings.ContainsAny(c.Route, "#?\\") || len(c.Route) > 1024) {
		return false
	}
	if !fs.ValidPath(c.Target) || c.Target == "." || len(c.Target) > 1024 || strings.ContainsAny(c.Target, "\\\x00") || len(c.Expected) > 4096 || len(c.Selector) > 512 {
		return false
	}
	switch c.Kind {
	case "text":
		return c.Selector == ""
	case "json":
		return json.Valid([]byte(c.Expected)) && (c.Selector == "" || strings.HasPrefix(c.Selector, "/"))
	case "page":
		return strings.TrimSpace(c.Expected) != "" && len(c.Expected) <= 512 && c.Selector != ""
	case "pdf":
		p, err := strconv.Atoi(c.Selector)
		return err == nil && p > 0 && strings.TrimSpace(c.Expected) != ""
	case "workbook":
		sheet, cell, ok := strings.Cut(c.Selector, "!")
		n, err := strconv.ParseFloat(c.Expected, 64)
		return ok && sheet != "" && address.MatchString(cell) && err == nil && !math.IsNaN(n) && !math.IsInf(n, 0)
	}
	return false
}

func (c Criterion) MatchesPage(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Fragment != "" {
		return false
	}
	route := c.Route
	if route != "" {
		return u.Path == route
	}
	name := "/" + c.Target
	return u.Path == name || path.Base(name) == "index.html" && strings.TrimSuffix(name, "index.html") == u.Path
}

func (c Criterion) Value(ctx context.Context, data []byte) string {
	var ok bool
	var err error
	switch c.Kind {
	case "text":
		if !utf8.Valid(data) {
			return "unchecked"
		}
		ok = string(data) == c.Expected
	case "json":
		ok, err = jsonValue(data, c.Selector, c.Expected)
	case "pdf":
		p, _ := strconv.Atoi(c.Selector)
		ok, err = documents.PDFPageContains(ctx, data, p, c.Expected)
	case "workbook":
		sheet, cell, _ := strings.Cut(c.Selector, "!")
		n, _ := strconv.ParseFloat(c.Expected, 64)
		ok, err = documents.WorkbookMatches(data, sheet, cell, n)
	default:
		return "unchecked"
	}
	if err != nil {
		return "unchecked"
	}
	if ok {
		return "pass"
	}
	return "fail"
}

func jsonValue(data []byte, pointer, expected string) (bool, error) {
	if !json.Valid(data) {
		return false, errors.New("not JSON")
	}
	var v any
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	if err := d.Decode(&v); err != nil {
		return false, err
	}
	if pointer != "" {
		for _, part := range strings.Split(pointer[1:], "/") {
			part = strings.NewReplacer("~1", "/", "~0", "~").Replace(part)
			switch x := v.(type) {
			case map[string]any:
				var found bool
				v, found = x[part]
				if !found {
					return false, nil
				}
			case []any:
				i, err := strconv.Atoi(part)
				if err != nil || strconv.Itoa(i) != part || i < 0 || i >= len(x) {
					return false, nil
				}
				v = x[i]
			default:
				return false, nil
			}
		}
	}
	actual, err := json.Marshal(v)
	if err != nil {
		return false, err
	}
	var want any
	d = json.NewDecoder(strings.NewReader(expected))
	d.UseNumber()
	if err = d.Decode(&want); err != nil {
		return false, err
	}
	b, err := json.Marshal(want)
	return bytes.Equal(actual, b), err
}

func Digest(data []byte) string { s := sha256.Sum256(data); return hex.EncodeToString(s[:]) }
