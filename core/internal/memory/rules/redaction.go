package rules

import (
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

func Kept(path string) bool {
	if path == "/redaction" || strings.HasPrefix(path, "/redaction/") {
		return true
	}
	segments := strings.Split(path, "/")
	field := segments[len(segments)-1]
	if _, err := strconv.Atoi(field); err == nil && len(segments) > 2 {
		field = segments[len(segments)-2]
	}
	return slices.Contains(keptFields, field) || slices.ContainsFunc(keptSuffixes, func(s string) bool { return strings.HasSuffix(field, s) })
}

var (
	keptFields = []string{"id", "uid", "time", "sha256", "digest", "key", "ref", "workspace", "path", "paths", "file", "files",
		"dir", "directories", "cwd", "root", "commit", "commits", "branch", "tree", "check_tree", "kind", "role", "state",
		"status", "type", "scope", "speaker", "purpose", "outcome", "name", "provider", "auth", "model", "model_slot", "mode",
		"memory_scope", "memory_mode", "memory_types", "approval_policy", "attendance", "language", "lsp_servers"}
	keptSuffixes = []string{"_id", "_ids", "_at", "_sha256", "_digest", "_key", "_ref", "_path", "_files", "_commit"}
)

func SpanText(text string, start, end int) (string, bool) {
	runes := []rune(text)
	if start < 0 || start >= end || end > len(runes) {
		return "", false
	}
	return string(runes[start:end]), true
}

func ProjectedText(path string, projected map[int]bool) bool {
	rest, found := strings.CutPrefix(path, "/memory/entries/")
	if !found {
		return false
	}
	index, member, _ := strings.Cut(rest, "/")
	i, err := strconv.Atoi(index)
	if err != nil || !projected[i] {
		return false
	}
	if member == "content" || member == "metadata/detail" || member == "metadata/reason" {
		return true
	}
	quote, found := strings.CutPrefix(member, "metadata/sources/")
	_, field, _ := strings.Cut(quote, "/")
	return found && field == "quote"
}

func WalkStrings(value any, path string, visit func(string, string)) {
	if path == "" {
		if ids, ok := selectionVector(value); ok {
			visit(SelectionPath, SelectionText(ids))
			next := visit
			visit = func(p, s string) {
				if !strings.HasPrefix(p, SelectionPath+"/") {
					next(p, s)
				}
			}
		}
	}
	switch v := value.(type) {
	case string:
		visit(path, v)
	case map[string]any:
		for name, child := range v {
			WalkStrings(child, path+"/"+strings.NewReplacer("~", "~0", "/", "~1").Replace(name), visit)
		}
	case []any:
		for i, child := range v {
			WalkStrings(child, path+"/"+strconv.Itoa(i), visit)
		}
	}
}

const SelectionPath = "/answer/choices"

func SelectionText(ids []string) string {
	text := strings.Join(ids, ", ")
	if strings.Trim(text, "*, ") == "" {
		return strings.Repeat("*", utf8.RuneCountInString(text))
	}
	return text
}

func selectionVector(doc any) ([]string, bool) {
	root, _ := doc.(map[string]any)
	answer, _ := root["answer"].(map[string]any)
	choices, _ := answer["choices"].([]any)
	text, _ := answer["text"].(string)
	if root["kind"] != "question_answered" || root["owner"] == nil || text != "" || len(choices) < 2 {
		return nil, false
	}
	ids := make([]string, len(choices))
	for i, c := range choices {
		v, ok := c.(string)
		if !ok {
			return nil, false
		}
		ids[i] = v
	}
	return ids, true
}

func Occurrences(text, needle string) [][2]int {
	var found [][2]int
	if needle == "" {
		return nil
	}
	length := utf8.RuneCountInString(needle)
	for offset := 0; ; {
		i := strings.Index(text[offset:], needle)
		if i < 0 {
			return found
		}
		start := utf8.RuneCountInString(text[:offset+i])
		found = append(found, [2]int{start, start + length})
		offset += i + len(needle)
	}
}

func MergeRanges(ranges [][2]int) [][2]int {
	slices.SortFunc(ranges, func(a, b [2]int) int { return a[0] - b[0] })
	var merged [][2]int
	for _, r := range ranges {
		if r[0] >= r[1] {
			continue
		}
		if last := len(merged) - 1; last >= 0 && r[0] <= merged[last][1] {
			merged[last][1] = max(merged[last][1], r[1])
			continue
		}
		merged = append(merged, r)
	}
	return merged
}

func Unmasked(text string, ranges [][2]int, mask rune) [][2]int {
	runes := []rune(text)
	var kept [][2]int
	for _, r := range ranges {
		if r[1] <= len(runes) && slices.ContainsFunc(runes[r[0]:r[1]], func(c rune) bool { return c != mask }) {
			kept = append(kept, r)
		}
	}
	return kept
}

func UpdatePointer(doc any, path string, update func(string) string) bool {
	if path == SelectionPath {
		ids, ok := selectionVector(doc)
		if !ok {
			return false
		}
		masked := []rune(update(SelectionText(ids)))
		if len(masked) != utf8.RuneCountInString(SelectionText(ids)) {
			return false
		}
		array := doc.(map[string]any)["answer"].(map[string]any)["choices"].([]any)
		offset := 0
		for i, id := range ids {
			end := offset + utf8.RuneCountInString(id)
			array[i] = string(masked[offset:end])
			offset = end + 2
		}
		return true
	}
	tokens := strings.Split(strings.TrimPrefix(path, "/"), "/")
	for i, token := range tokens {
		tokens[i] = strings.NewReplacer("~1", "/", "~0", "~").Replace(token)
	}
	parent := doc
	for _, token := range tokens[:len(tokens)-1] {
		switch v := parent.(type) {
		case map[string]any:
			parent = v[token]
		case []any:
			index, err := strconv.Atoi(token)
			if err != nil || index < 0 || index >= len(v) {
				return false
			}
			parent = v[index]
		default:
			return false
		}
	}
	last := tokens[len(tokens)-1]
	switch v := parent.(type) {
	case map[string]any:
		if value, ok := v[last].(string); ok {
			v[last] = update(value)
			return true
		}
	case []any:
		if index, err := strconv.Atoi(last); err == nil && index >= 0 && index < len(v) {
			if value, ok := v[index].(string); ok {
				v[index] = update(value)
				return true
			}
		}
	}
	return false
}
