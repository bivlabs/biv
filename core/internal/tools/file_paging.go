package tools

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"syscall"

	"github.com/bivlabs/biv/core/internal/documents"
)

type pageOptions struct {
	Limit  *int    `json:"limit"`
	Cursor *string `json:"cursor"`
}

func (o pageOptions) structured() bool { return o.Cursor != nil || o.Limit != nil }
func (o pageOptions) limit(maximum int) (int, error) {
	if o.Limit == nil {
		return maximum, nil
	}
	if *o.Limit < 1 || *o.Limit > maximum {
		return 0, fmt.Errorf("%w: limit must be 1..%d", ErrArguments, maximum)
	}
	return *o.Limit, nil
}

type position struct {
	Index  int    `json:"i"`
	Offset int    `json:"o,omitempty"`
	Line   int    `json:"l,omitempty"`
	Source string `json:"s,omitempty"`
}
type pageToken struct {
	Position position `json:"position"`
	Binding  string   `json:"binding"`
}

var errStaleCursor = errors.New("stale_cursor: restart the query")

func pageScope(root *os.Root, tool, path, pattern string, entries []pageEntry) (string, error) {
	info, err := root.Stat(".")
	if err != nil {
		return "", err
	}
	id := info.Sys().(*syscall.Stat_t)
	h := sha256.New()
	e := json.NewEncoder(h)
	if err = e.Encode([]any{1, root.Name(), id.Dev, id.Ino, tool, path, pattern}); err != nil {
		return "", err
	}
	for _, d := range entries {
		if err = e.Encode(d); err != nil {
			return "", err
		}
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}
func pageCursor(pos position, scope string) string {
	encoded, _ := json.Marshal(pos)
	raw, _ := json.Marshal(pageToken{pos, digest(append(encoded, scope...))})
	return base64.RawURLEncoding.EncodeToString(raw)
}
func (o pageOptions) start(scope string, count int) (position, error) {
	if o.Cursor == nil {
		return position{}, nil
	}
	if len(*o.Cursor) > 1024 {
		return position{}, errStaleCursor
	}
	raw, err := base64.RawURLEncoding.DecodeString(*o.Cursor)
	var t pageToken
	if err != nil || json.Unmarshal(raw, &t) != nil || pageCursor(t.Position, scope) != *o.Cursor || t.Position.Index < 0 || t.Position.Index >= count || t.Position.Offset < 0 || t.Position.Line < 0 {
		return position{}, errStaleCursor
	}
	return t.Position, nil
}

type listArguments = struct {
	Path string `json:"path"`
	pageOptions
}

func listFiles(ctx context.Context, root *os.Root, data []byte) (string, error) {
	var a listArguments
	if err := decode(data, &a); err != nil {
		return "", err
	}
	limit, err := a.limit(1000)
	if err != nil {
		return "", err
	}
	entries, err := directoryEntries(ctx, root, a.Path, &inventoryBudget{})
	if err != nil {
		return "", err
	}
	if a.structured() || len(entries) > limit {
		sortEntries(entries)
	}
	scope, err := pageScope(root, "list_files", a.Path, "", entries)
	if err != nil {
		return "", err
	}
	pos, err := a.start(scope, len(entries))
	if err != nil {
		return "", err
	}
	end := min(pos.Index+limit, len(entries))
	for {
		result := struct {
			Entries []pageEntry `json:"entries"`
			Next    *string     `json:"next_cursor"`
		}{Entries: entries[pos.Index:end]}
		if end < len(entries) {
			v := pageCursor(position{Index: end}, scope)
			result.Next = &v
		}
		raw, err := json.Marshal(result)
		if err != nil {
			return "", err
		}
		if len(raw) > documents.MaxTextBytes {
			end = pos.Index + (end-pos.Index)/2
			continue
		}
		if a.structured() {
			return string(raw), nil
		}
		var out strings.Builder
		for _, d := range result.Entries {
			out.WriteString(d.Name)
			if d.Kind == "directory" {
				out.WriteByte('/')
			}
			out.WriteByte('\n')
		}
		if result.Next != nil {
			fmt.Fprintf(&out, "[listing truncated at %d entries; continue list_files with cursor %q]\n", len(result.Entries), *result.Next)
		}
		return out.String(), nil
	}
}

type fileMatch struct {
	Path      string   `json:"path"`
	Line      int      `json:"line"`
	Offset    int      `json:"match_offset_bytes"`
	Source    string   `json:"source_sha256"`
	Preview   string   `json:"preview"`
	Truncated bool     `json:"preview_truncated"`
	Before    []string `json:"context_before,omitempty"`
	After     []string `json:"context_after,omitempty"`
}
type searchSkips struct {
	Counts   map[string]int    `json:"counts"`
	Examples []pageEntryReason `json:"examples"`
}
type pageEntryReason struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}
type searchPage struct {
	Matches  []fileMatch `json:"matches"`
	Skipped  searchSkips `json:"skipped"`
	Next     *string     `json:"next_cursor"`
	Total    *int        `json:"total_matches,omitempty"`
	LeftOut  *int        `json:"left_out,omitempty"`
	Complete *bool       `json:"count_complete,omitempty"`
	context  int
}

func skipReason(err error) string {
	switch {
	case errors.Is(err, errNotRegular):
		return "not_regular"
	case errors.Is(err, errSourceLarge):
		return "source_too_large"
	case errors.Is(err, documents.ErrEncoding):
		return "unsupported_encoding"
	case errors.Is(err, documents.ErrUnsupported):
		return "unsupported_type"
	default:
		return ""
	}
}
func matchPreview(line string, at int) (string, bool) {
	if len(line) <= 4096 {
		return line, false
	}
	start := runeFloor(line, min(max(at-256, 0), len(line)-4096))
	end := runeFloor(line, start+4096)
	return line[start:end], true
}
func (s searchPage) render(structured bool) (string, error) {
	if structured {
		b, err := json.Marshal(s)
		return string(b), err
	}
	lines := s.matchLines()
	if s.Total != nil {
		lines = append(lines, s.countLine())
	}
	if len(s.Skipped.Counts) > 0 {
		raw, err := json.Marshal(s.Skipped)
		if err != nil {
			return "", err
		}
		lines = append(lines, "[search skipped: "+string(raw)+"]")
	}
	if s.Next != nil {
		lines = append(lines, fmt.Sprintf("[search incomplete; continue search with cursor %q]", *s.Next))
	}
	return strings.Join(lines, "\n"), nil
}

type searchArguments = struct {
	Path    string  `json:"path"`
	Pattern *string `json:"pattern"`
	pageOptions
}

type loopSearchArguments = struct {
	Path         string  `json:"path"`
	Pattern      *string `json:"pattern"`
	ContextLines *int    `json:"context_lines"`
	pageOptions
}

func search(ctx context.Context, skip func(string) bool, root *os.Root, data []byte, loop bool) (string, error) {
	var a loopSearchArguments
	if loop {
		if err := decode(data, &a); err != nil {
			return "", err
		}
	} else {
		var b searchArguments
		if err := decode(data, &b); err != nil {
			return "", err
		}
		a.Path, a.Pattern, a.pageOptions = b.Path, b.Pattern, b.pageOptions
	}
	limit, err := a.limit(100)
	if err != nil {
		return "", err
	}
	if a.Pattern == nil {
		return "", fmt.Errorf("%w: missing pattern", ErrArguments)
	}
	count := a.ContextLines != nil
	if count && (*a.ContextLines < 0 || *a.ContextLines > maxContextLines) {
		return "", fmt.Errorf("%w: context_lines must be 0..%d", ErrArguments, maxContextLines)
	}
	re, err := regexp.Compile(*a.Pattern)
	if err != nil {
		return "", fmt.Errorf("%w: invalid search expression", ErrArguments)
	}
	info, err := root.Stat(a.Path)
	if err != nil {
		return "", err
	}
	v := searchInventory{ctx: ctx, root: root, skip: skip}
	if info.IsDir() {
		if err := v.collect(a.Path); err != nil {
			return "", err
		}
	} else {
		v.entries = []pageEntry{{a.Path, entryKind(info.Mode())}}
	}
	scope, err := pageScope(root, "search", a.Path, *a.Pattern, v.entries)
	if err != nil {
		return "", err
	}
	pos, err := a.start(scope, len(v.entries))
	if err != nil {
		return "", err
	}
	result := searchPage{Matches: []fileMatch{}, Skipped: searchSkips{map[string]int{}, []pageEntryReason{}}}
	if count {
		result.context = *a.ContextLines
	}
	remaining := documents.MaxTextBytes - 64<<10
	total, stop := 0, (*position)(nil)
	finish := func(complete bool) (string, error) {
		if stop != nil {
			next := pageCursor(*stop, scope)
			result.Next = &next
		}
		if count {
			left := total - len(result.Matches)
			result.Total, result.LeftOut, result.Complete = &total, &left, &complete
		}
		return result.render(a.structured())
	}
	resume := func(pos position) (string, error) {
		if stop == nil {
			stop = &pos
		}
		return finish(false)
	}
	bytesRead, filesRead := 0, 0
	for i := pos.Index; i < len(v.entries); i++ {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if filesRead >= 256 || bytesRead >= documents.MaxBytes {
			return resume(position{Index: i})
		}
		filesRead++
		name := v.entries[i].Name
		raw, err := workspaceBytes(root, name, documents.MaxBytes-bytesRead)
		if errors.Is(err, errScanBudget) {
			return resume(position{Index: i})
		}
		bytesRead += len(raw)
		var text, hash string
		if err == nil {
			hash = digest(raw)
			if i == pos.Index && pos.Source != "" && hash != pos.Source {
				return "", errStaleCursor
			}
			text, _, err = documents.PlainText(name, raw)
		}
		if err != nil {
			reason := skipReason(err)
			if i == pos.Index && pos.Source != "" && reason != "" {
				return "", errStaleCursor
			}
			if stop != nil {
				if reason == "" {
					return finish(false)
				}
				continue
			}
			if !info.IsDir() || reason == "" {
				return "", err
			}
			result.Skipped.Counts[reason]++
			if len(result.Skipped.Examples) < 8 {
				result.Skipped.Examples = append(result.Skipped.Examples, pageEntryReason{name, reason})
			}
			continue
		}
		start, line := 0, 1
		if i == pos.Index && pos.Source != "" {
			start, line = pos.Offset, pos.Line
			if start > len(text) || line < 1 || start > 0 && text[start-1] != '\n' {
				return "", errStaleCursor
			}
		}
		for {
			if err := ctx.Err(); err != nil {
				return "", err
			}
			part, _, more := strings.Cut(text[start:], "\n")
			if match := re.FindStringIndex(part); match != nil && stop != nil {
				total++
			} else if match != nil {
				total++
				preview, cut := matchPreview(part, match[0])
				m := fileMatch{Path: name, Line: line, Offset: start + match[0], Source: hash, Preview: preview, Truncated: cut}
				m.Before, m.After = surroundingLines(text, start, start+len(part), result.context)
				b, err := json.Marshal(m)
				if err != nil {
					return "", err
				}
				if len(result.Matches) == limit || len(b)+1 > remaining {
					if !count {
						return resume(position{i, start, line, hash})
					}
					stop = &position{i, start, line, hash}
				} else {
					remaining -= len(b) + 1
					result.Matches = append(result.Matches, m)
				}
			}
			if !more {
				break
			}
			start += len(part) + 1
			line++
		}
	}
	return finish(true)
}
