package lsp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

const (
	maxAnswerLines = 100
	maxAnswerBytes = 32 << 10
	maxAnswerLine  = 4096
	maxDiagnosed   = 32
	maxNamed       = 8
)

type Answer struct {
	Method   string   `json:"method"`
	Total    int      `json:"total"`
	Lines    []string `json:"lines"`
	Files    []string `json:"files,omitempty"`
	Loading  bool     `json:"loading,omitempty"`
	Problems []string `json:"problems,omitempty"`
}

func Answered(method string) bool {
	switch method {
	case "symbols", "definition", "references", "diagnostics":
		return true
	}
	return false
}

func (c *CodeMap) Answer(ctx context.Context, workspace string, request QueryRequest) (answer Answer, err error) {
	if !Answered(request.Method) {
		return Answer{}, fmt.Errorf("%w: the code map answers %s with the server's own result", ErrUnsupported, request.Method)
	}
	if request.Method == "diagnostics" {
		return c.Diagnose(ctx, workspace, []string{request.Path})
	}
	byName := request.Name != "" && (request.Method == "definition" || request.Method == "references")
	if (byName || request.Method == "symbols") && request.Path == "" {
		return Answer{}, fmt.Errorf("%w: %s by name needs path, any file of the language to search", ErrInvalid, request.Method)
	}
	query := request
	if byName {
		if request.Line != 0 || request.Character != 0 {
			return Answer{}, fmt.Errorf("%w: %s takes a name or a position, not both", ErrInvalid, request.Method)
		}
		query = QueryRequest{Method: "symbols", Path: request.Path, Name: request.Name}
	}
	answer = Answer{Method: request.Method, Lines: []string{}}
	files, err := openAnswerFiles(workspace)
	if err != nil {
		return answer, err
	}
	defer func() { err = errors.Join(err, files.root.Close()) }()
	result, err := c.Query(ctx, workspace, query)
	answer.Loading = result.Loading
	if err != nil {
		return answer, err
	}
	var items []answerItem
	switch {
	case request.Method == "symbols":
		items, err = symbolItems(result.Payload, "")
	case byName:
		items, err = symbolItems(result.Payload, request.Name)
	default:
		items, err = locationItems(result.Payload)
	}
	if err != nil {
		return answer, err
	}
	if byName && request.Method == "references" {
		if items, err = c.referencesOf(ctx, workspace, request, items, files, &answer); err != nil {
			return answer, err
		}
	}
	if request.Method == "references" {
		slices.SortStableFunc(items, func(a, b answerItem) int {
			if order := strings.Compare(a.uri, b.uri); order != 0 {
				return order
			}
			if a.start.Line != b.start.Line {
				return a.start.Line - b.start.Line
			}
			return a.start.Character - b.start.Character
		})
	}
	answer.Total, answer.Lines = files.shorten(request.Method, items)
	return answer, nil
}

func (c *CodeMap) referencesOf(ctx context.Context, workspace string, request QueryRequest, declarations []answerItem,
	files *answerFiles, answer *Answer) ([]answerItem, error) {
	var inside []answerItem
	for _, declaration := range declarations {
		if declaration.start != nil && filepath.IsLocal(files.path(declaration.uri)) {
			inside = append(inside, declaration)
		}
	}
	if len(inside) == 0 {
		answer.Problems = append(answer.Problems, "no declaration in the workspace is named "+request.Name)
		return nil, nil
	}
	if len(inside) > maxNamed {
		answer.Problems = append(answer.Problems, fmt.Sprintf("[declarations truncated at %d of %d]", maxNamed, len(inside)))
		inside = inside[:maxNamed]
	}
	bare := request.Name[strings.LastIndex(request.Name, ".")+1:]
	type place struct {
		uri string
		at  position
	}
	seen := map[place]bool{}
	var items []answerItem
	var failures []error
	for _, declaration := range inside {
		path := files.path(declaration.uri)
		at := files.namePosition(path, *declaration.start, bare)
		result, err := c.Query(ctx, workspace, QueryRequest{Method: "references", Path: path, Line: at.Line,
			Character: at.Character, IncludeDeclaration: request.IncludeDeclaration})
		answer.Loading = answer.Loading || result.Loading
		var found []answerItem
		if err == nil {
			found, err = locationItems(result.Payload)
		}
		if err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", path, err))
			answer.Problems = append(answer.Problems, path+": "+err.Error())
			continue
		}
		for _, item := range found {
			if key := (place{item.uri, *item.start}); !seen[key] {
				seen[key] = true
				items = append(items, item)
			}
		}
	}
	if len(failures) == len(inside) {
		return nil, errors.Join(failures...)
	}
	return items, nil
}

func (c *CodeMap) Diagnose(ctx context.Context, workspace string, paths []string) (answer Answer, err error) {
	answer = Answer{Method: "diagnostics", Lines: []string{}, Files: []string{}}
	known := paths
	if len(paths) > 1 {
		known = slices.DeleteFunc(slices.Clone(paths), func(path string) bool {
			_, err := c.language(path)
			return err != nil
		})
		if len(known) == 0 {
			answer.Problems = append(answer.Problems, fmt.Sprintf("none of the %d files has a known language", len(paths)))
			return answer, nil
		}
	}
	if len(known) > maxDiagnosed {
		answer.Problems = append(answer.Problems, fmt.Sprintf("[files truncated at %d of %d]", maxDiagnosed, len(known)))
		known = known[:maxDiagnosed]
	}
	files, err := openAnswerFiles(workspace)
	if err != nil {
		return answer, err
	}
	defer func() { err = errors.Join(err, files.root.Close()) }()
	ctx, cancel := context.WithTimeout(ctx, queryMax)
	defer cancel()
	var items []answerItem
	var failures []error
	for _, path := range known {
		answer.Files = append(answer.Files, path)
		result, err := c.Query(ctx, workspace, QueryRequest{Method: "diagnostics", Path: path})
		answer.Loading = answer.Loading || result.Loading
		if err == nil {
			var found []answerItem
			found, err = diagnosticItems(result)
			items = append(items, found...)
		}
		if err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", path, err))
			answer.Problems = append(answer.Problems, path+": "+err.Error())
		} else if result.VersionStatus != "matched" {
			answer.Problems = append(answer.Problems, path+": the server's report is "+result.VersionStatus+
				", so it may not be for the current text")
		}
	}
	answer.Total, answer.Lines = files.shorten("diagnostics", items)
	if len(failures) == len(known) {
		return answer, errors.Join(failures...)
	}
	return answer, nil
}

type answerItem struct {
	uri   string
	start *position
	label string
}

type answerFiles struct {
	workspace string
	root      *os.Root
	sources   map[string][]string
}

func openAnswerFiles(workspace string) (*answerFiles, error) {
	canonical, err := filepathCanonical(workspace)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(canonical)
	if err != nil {
		return nil, err
	}
	return &answerFiles{workspace: canonical, root: root, sources: make(map[string][]string)}, nil
}

func (f *answerFiles) shorten(method string, items []answerItem) (int, []string) {
	lines, size := []string{}, 0
	for _, item := range items {
		line := f.line(item)
		if len(lines) == maxAnswerLines || size+len(line) > maxAnswerBytes {
			break
		}
		lines = append(lines, line)
		size += len(line) + 1
	}
	if shown := len(lines); shown < len(items) {
		lines = append(lines, fmt.Sprintf("[%s truncated at %d of %d]", method, shown, len(items)))
	}
	return len(items), lines
}

func (f *answerFiles) line(item answerItem) string {
	path := f.path(item.uri)
	if item.start == nil {
		return strings.TrimSuffix(path+": "+item.label, ": ")
	}
	place := fmt.Sprintf("%s:%d:%d", path, item.start.Line+1, item.start.Character+1)
	if item.label != "" {
		return place + ": " + item.label
	}
	if text, ok := f.source(path, item.start.Line); ok {
		return place + ": " + text
	}
	return place
}

func (f *answerFiles) path(uri string) string {
	parsed, err := url.Parse(uri)
	if err != nil || parsed.Scheme != "file" {
		return uri
	}
	name := filepath.FromSlash(parsed.Path)
	if relative, err := filepath.Rel(f.workspace, name); err == nil && filepath.IsLocal(relative) {
		return relative
	}
	return name
}

func (f *answerFiles) source(path string, line int) (string, bool) {
	lines := f.lines(path)
	if line >= len(lines) {
		return "", false
	}
	return cutLine(strings.TrimSpace(lines[line])), true
}

func (f *answerFiles) lines(path string) []string {
	lines, ok := f.sources[path]
	if !ok {
		if data, err := readRegular(f.root, path); err == nil {
			lines = strings.Split(string(data), "\n")
		}
		f.sources[path] = lines
	}
	return lines
}

func (f *answerFiles) namePosition(path string, start position, bare string) position {
	lines := f.lines(path)
	if start.Line >= len(lines) {
		return start
	}
	text, name := utf16.Encode([]rune(lines[start.Line])), utf16.Encode([]rune(bare))
	for i := start.Character; i+len(name) <= len(text); i++ {
		if slices.Equal(text[i:i+len(name)], name) && (i == 0 || !nameUnit(text[i-1])) &&
			(i+len(name) == len(text) || !nameUnit(text[i+len(name)])) {
			return position{start.Line, i}
		}
	}
	return start
}

func nameUnit(u uint16) bool {
	r := rune(u)
	return r == '_' || r == '$' || utf16.IsSurrogate(r) || unicode.IsLetter(r) || unicode.IsDigit(r)
}

func cutLine(text string) string {
	if len(text) <= maxAnswerLine {
		return text
	}
	text = text[:maxAnswerLine]
	for !utf8.ValidString(text) {
		text = text[:len(text)-1]
	}
	return text + " [line truncated]"
}

func locationItems(payload json.RawMessage) ([]answerItem, error) {
	var raw []json.RawMessage
	switch {
	case len(payload) == 0 || string(payload) == "null":
		return nil, nil
	case payload[0] == '{':
		raw = []json.RawMessage{payload}
	default:
		if err := json.Unmarshal(payload, &raw); err != nil {
			return nil, fmt.Errorf("%w: locations: %v", ErrProtocol, err)
		}
	}
	items := make([]answerItem, 0, len(raw))
	for _, one := range raw {
		var location struct {
			URI                  string     `json:"uri"`
			Range                *textRange `json:"range"`
			TargetURI            string     `json:"targetUri"`
			TargetSelectionRange *textRange `json:"targetSelectionRange"`
		}
		if err := json.Unmarshal(one, &location); err != nil {
			return nil, fmt.Errorf("%w: location: %v", ErrProtocol, err)
		}
		if location.TargetURI != "" {
			location.URI, location.Range = location.TargetURI, location.TargetSelectionRange
		}
		if location.URI == "" || location.Range == nil {
			return nil, fmt.Errorf("%w: location without uri or range", ErrProtocol)
		}
		start := location.Range.Start
		items = append(items, answerItem{uri: location.URI, start: &start})
	}
	return items, nil
}

var symbolKinds = []string{"", "file", "module", "namespace", "package", "class", "method", "property",
	"field", "constructor", "enum", "interface", "function", "variable", "constant", "string", "number",
	"boolean", "array", "object", "key", "null", "enum member", "struct", "event", "operator", "type parameter"}

func symbolItems(payload json.RawMessage, exact string) ([]answerItem, error) {
	if len(payload) == 0 || string(payload) == "null" {
		return nil, nil
	}
	var symbols []struct {
		Name          string `json:"name"`
		Kind          int    `json:"kind"`
		ContainerName string `json:"containerName"`
		Location      struct {
			URI   string     `json:"uri"`
			Range *textRange `json:"range"`
		} `json:"location"`
	}
	if err := json.Unmarshal(payload, &symbols); err != nil {
		return nil, fmt.Errorf("%w: workspace symbols: %v", ErrProtocol, err)
	}
	items := make([]answerItem, 0, len(symbols))
	for _, symbol := range symbols {
		if exact != "" && symbol.Name != exact && !strings.HasSuffix(symbol.Name, "."+exact) &&
			symbol.ContainerName+"."+symbol.Name != exact {
			continue
		}
		item := answerItem{uri: symbol.Location.URI}
		if symbol.Location.Range != nil {
			start := symbol.Location.Range.Start
			item.start = &start
		}
		if exact == "" {
			kind := "symbol"
			if symbol.Kind > 0 && symbol.Kind < len(symbolKinds) {
				kind = symbolKinds[symbol.Kind]
			}
			item.label = kind + " " + symbol.Name
			if symbol.ContainerName != "" {
				item.label += " in " + symbol.ContainerName
			}
		}
		items = append(items, item)
	}
	return items, nil
}

func diagnosticItems(result Result) ([]answerItem, error) {
	type diagnostic struct {
		Range    textRange `json:"range"`
		Severity int       `json:"severity"`
		Message  string    `json:"message"`
		Source   string    `json:"source"`
	}
	var report struct {
		Diagnostics []diagnostic `json:"diagnostics"`
		Items       []diagnostic `json:"items"`
	}
	if err := json.Unmarshal(result.Payload, &report); err != nil {
		return nil, fmt.Errorf("%w: diagnostics: %v", ErrProtocol, err)
	}
	var items []answerItem
	for _, d := range append(report.Diagnostics, report.Items...) {
		severity := "error"
		switch d.Severity {
		case 0, 1:
		case 2:
			severity = "warning"
		default:
			continue
		}
		message := strings.Join(strings.Fields(d.Message), " ")
		if d.Source != "" {
			message += " (" + d.Source + ")"
		}
		start := d.Range.Start
		items = append(items, answerItem{uri: result.URI, start: &start, label: cutLine(severity + ": " + message)})
	}
	return items, nil
}
