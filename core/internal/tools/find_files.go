package tools

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"slices"
	"strings"

	"golang.org/x/text/unicode/norm"
)

const findLimit = 50

type findArguments = struct {
	Query string `json:"query"`
	Path  string `json:"path"`
}

type foundFiles struct {
	Paths   []string `json:"paths"`
	Total   int      `json:"total"`
	LeftOut int      `json:"left_out"`
}

func findFiles(ctx context.Context, skip func(string) bool, root *os.Root, data []byte) (string, error) {
	var a findArguments
	if err := decode(data, &a); err != nil {
		return "", err
	}
	words := strings.Fields(norm.NFC.String(strings.ToLower(a.Query)))
	if len(words) == 0 || len(a.Query) > 256 {
		return "", fmt.Errorf("%w: query must hold a name or words, at most 256 bytes", ErrArguments)
	}
	for _, w := range words {
		if _, err := path.Match(w, ""); err != nil {
			return "", fmt.Errorf("%w: invalid pattern %q", ErrArguments, w)
		}
	}
	start := cmp.Or(a.Path, ".")
	info, err := root.Stat(start)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("%w: path must be a workspace folder", ErrArguments)
	}
	v := searchInventory{ctx: ctx, root: root, skip: skip}
	if err := v.collect(start); err != nil {
		return "", err
	}
	type hit struct {
		name  string
		score int
	}
	var hits []hit
	for _, entry := range v.entries {
		if score, ok := findScore(entry.Name, words); ok {
			hits = append(hits, hit{entry.Name, score})
		}
	}
	slices.SortFunc(hits, func(a, b hit) int {
		return cmp.Or(cmp.Compare(b.score, a.score), cmp.Compare(strings.Count(a.name, "/"), strings.Count(b.name, "/")),
			cmp.Compare(len(a.name), len(b.name)), cmp.Compare(a.name, b.name))
	})
	result := foundFiles{Paths: []string{}, Total: len(hits)}
	for _, h := range hits[:min(len(hits), findLimit)] {
		result.Paths = append(result.Paths, h.name)
	}
	result.LeftOut = result.Total - len(result.Paths)
	raw, err := json.Marshal(result)
	return string(raw), err
}

func findScore(name string, words []string) (int, bool) {
	full := norm.NFC.String(strings.ToLower(name))
	base := path.Base(full)
	score := 0
	for _, w := range words {
		switch {
		case strings.ContainsAny(w, "*?["):
			if ok, _ := path.Match(w, base); ok {
				score += 4
			} else if ok, _ := path.Match(w, full); ok {
				score += 2
			} else {
				return 0, false
			}
		case strings.HasPrefix(base, w):
			score += 4
		case strings.Contains(base, w):
			score += 3
		case strings.Contains(full, w):
			score++
		default:
			return 0, false
		}
	}
	joined := compactName(strings.Join(words, ""))
	if compactName(strings.TrimSuffix(base, path.Ext(base))) == joined || compactName(base) == joined {
		score += 10
	}
	return score, true
}

func compactName(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '_' || r == '-' || r == '.' || r == ' ' {
			return -1
		}
		return r
	}, s)
}
