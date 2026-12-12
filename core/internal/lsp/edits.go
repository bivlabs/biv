package lsp

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/bivlabs/biv/core/internal/evidence"
)

type EditFile struct {
	Path         string `json:"path"`
	URI          string `json:"uri"`
	Version      int    `json:"version"`
	BeforeSHA256 string `json:"before_sha256"`
	AfterSHA256  string `json:"after_sha256"`
	Text         string `json:"text"`
}

type EditCandidate struct {
	Index     int                 `json:"index"`
	Title     string              `json:"title"`
	Kind      string              `json:"kind"`
	Available bool                `json:"available"`
	Reason    string              `json:"reason,omitempty"`
	SHA256    string              `json:"sha256,omitempty"`
	Files     []EditFile          `json:"files"`
	Diff      evidence.Comparison `json:"diff"`
}

type editPoint struct {
	Line      *int `json:"line"`
	Character *int `json:"character"`
}

type editRange struct {
	Start *editPoint `json:"start"`
	End   *editPoint `json:"end"`
}

type proposedTextEdit struct {
	Range        *editRange      `json:"range"`
	NewText      *string         `json:"newText"`
	AnnotationID string          `json:"annotationId"`
	Insert       json.RawMessage `json:"insert"`
	Replace      json.RawMessage `json:"replace"`
}

func (r *editRange) offsets(text string) (int, int, error) {
	if r == nil || r.Start == nil || r.End == nil || r.Start.Line == nil || r.Start.Character == nil ||
		r.End.Line == nil || r.End.Character == nil {
		return 0, 0, fmt.Errorf("%w: edit lacks an explicit range", ErrProtocol)
	}
	start, err := positionOffset(text, position{*r.Start.Line, *r.Start.Character})
	if err != nil {
		return 0, 0, err
	}
	end, err := positionOffset(text, position{*r.End.Line, *r.End.Character})
	if err != nil || end < start {
		return 0, 0, fmt.Errorf("%w: edit range ends before its start or outside the document", ErrProtocol)
	}
	return start, end, nil
}

func proposedText(text string, edits []proposedTextEdit) (string, error) {
	type span struct {
		start, end int
		text       string
	}
	spans := make([]span, 0, len(edits))
	for _, edit := range edits {
		if edit.NewText == nil || !utf8.ValidString(*edit.NewText) || edit.AnnotationID != "" ||
			len(edit.Insert) != 0 || len(edit.Replace) != 0 {
			return "", fmt.Errorf("%w: expected plain unannotated text edits", ErrUnsupported)
		}
		start, end, err := edit.Range.offsets(text)
		if err != nil {
			return "", err
		}
		spans = append(spans, span{start, end, *edit.NewText})
	}
	slices.SortStableFunc(spans, func(a, b span) int {
		if a.start < b.start {
			return -1
		}
		if a.start > b.start {
			return 1
		}
		return 0
	})
	last, lastStart := 0, -1
	var out strings.Builder
	for _, span := range spans {
		if span.start < last || span.start == lastStart {
			return "", fmt.Errorf("%w: overlapping edits or duplicate insertion positions", ErrConflict)
		}
		if out.Len()+span.start-last+len(span.text) > maxDocument {
			return "", fmt.Errorf("%w: edited file exceeds 1 MiB", ErrLimit)
		}
		out.WriteString(text[last:span.start])
		out.WriteString(span.text)
		last, lastStart = span.end, span.start
	}
	if out.Len()+len(text)-last > maxDocument {
		return "", fmt.Errorf("%w: edited file exceeds 1 MiB", ErrLimit)
	}
	out.WriteString(text[last:])
	return out.String(), nil
}

func workspaceEdits(raw json.RawMessage, documents map[string]DocumentSnapshot) (map[string][]proposedTextEdit, error) {
	var workspace struct {
		Changes           map[string][]proposedTextEdit `json:"changes"`
		DocumentChanges   []json.RawMessage             `json:"documentChanges"`
		ChangeAnnotations json.RawMessage               `json:"changeAnnotations"`
	}
	if len(raw) == 0 || raw[0] != '{' || json.Unmarshal(raw, &workspace) != nil {
		return nil, fmt.Errorf("%w: missing WorkspaceEdit", ErrProtocol)
	}
	if len(workspace.ChangeAnnotations) != 0 && string(workspace.ChangeAnnotations) != "null" &&
		string(workspace.ChangeAnnotations) != "{}" {
		return nil, fmt.Errorf("%w: annotated edits require a separate annotation decision", ErrUnsupported)
	}
	if workspace.DocumentChanges == nil {
		return workspace.Changes, nil
	}
	changes := map[string][]proposedTextEdit{}
	for _, raw := range workspace.DocumentChanges {
		var edit struct {
			Kind         string `json:"kind"`
			TextDocument *struct {
				URI     string `json:"uri"`
				Version *int   `json:"version"`
			} `json:"textDocument"`
			Edits []proposedTextEdit `json:"edits"`
		}
		if json.Unmarshal(raw, &edit) != nil || edit.Kind != "" || edit.TextDocument == nil {
			return nil, fmt.Errorf("%w: file create, rename and delete operations are not text edits", ErrUnsupported)
		}
		uri := edit.TextDocument.URI
		if _, repeated := changes[uri]; repeated {
			return nil, fmt.Errorf("%w: repeated document edit needs ordered operations", ErrUnsupported)
		}
		doc, captured := documents[uri]
		if !captured {
			return nil, fmt.Errorf("%w: target %s was not captured; include its relative path in documents and query again", ErrConflict, uri)
		}
		if edit.TextDocument.Version != nil && *edit.TextDocument.Version != doc.Version {
			return nil, fmt.Errorf("%w: edit targets a different document version", ErrConflict)
		}
		changes[uri] = edit.Edits
	}
	return changes, nil
}

func editCandidates(result Result, workspace string) ([]EditCandidate, error) {
	query := result.Query
	documents := map[string]DocumentSnapshot{}
	for _, doc := range result.Documents {
		documents[doc.URI] = doc
	}
	var items []json.RawMessage
	defaults := false
	raw := result.Payload
	switch query.Method {
	case "rename", "formatting":
		if string(raw) != "null" {
			items = []json.RawMessage{raw}
		}
	case "code_action":
		if err := json.Unmarshal(raw, &items); err != nil {
			return nil, fmt.Errorf("%w: code actions must be an array or null", ErrProtocol)
		}
	case "completion":
		if len(raw) > 0 && raw[0] == '{' {
			var list struct {
				Items    []json.RawMessage `json:"items"`
				Defaults json.RawMessage   `json:"itemDefaults"`
			}
			if err := json.Unmarshal(raw, &list); err != nil {
				return nil, ErrProtocol
			}
			items = list.Items
			defaults = len(list.Defaults) != 0 && string(list.Defaults) != "null" && string(list.Defaults) != "{}"
		} else if err := json.Unmarshal(raw, &items); err != nil {
			return nil, ErrProtocol
		}
	}
	if len(items) > 128 {
		return nil, fmt.Errorf("%w: more than 128 edit candidates; narrow the query", ErrLimit)
	}
	candidates := make([]EditCandidate, 0, len(items))
	total := 0
	for index, raw := range items {
		candidate := EditCandidate{Index: index, Kind: query.Method, Files: []EditFile{}}
		changes, err := candidateEdits(raw, result, documents, defaults, &candidate)
		if err == nil && !result.Current {
			err = fmt.Errorf("%w: queried documents are not current", ErrConflict)
		}
		if err == nil {
			err = buildCandidate(&candidate, changes, documents, workspace)
		}
		if err == nil {
			body, encodeErr := json.Marshal(struct {
				ServerID  string        `json:"server_id"`
				Query     *QueryRequest `json:"query"`
				Candidate EditCandidate `json:"candidate"`
			}{result.ServerID, query, candidate})
			err = encodeErr
			total += len(body)
			if total > maxBody {
				err = fmt.Errorf("%w: candidate previews exceed 4 MiB; narrow the query", ErrLimit)
				candidate.Diff = evidence.Comparison{}
			} else {
				candidate.SHA256 = digest(body)
			}
		}
		if err != nil {
			candidate.Reason, candidate.Files, candidate.SHA256 = err.Error(), []EditFile{}, ""
			candidate.Diff = evidence.Comparison{}
		} else {
			candidate.Available = true
		}
		candidates = append(candidates, candidate)
	}
	return candidates, nil
}

func candidateEdits(raw json.RawMessage, result Result, documents map[string]DocumentSnapshot, defaults bool, candidate *EditCandidate) (map[string][]proposedTextEdit, error) {
	query := result.Query
	switch query.Method {
	case "rename":
		candidate.Title = "Rename to " + query.NewName
		return workspaceEdits(raw, documents)
	case "formatting":
		candidate.Title = "Format " + query.Path
		var edits []proposedTextEdit
		if err := json.Unmarshal(raw, &edits); err != nil {
			return nil, ErrProtocol
		}
		return map[string][]proposedTextEdit{result.URI: edits}, nil
	case "code_action":
		var action struct {
			Title    string          `json:"title"`
			Kind     string          `json:"kind"`
			Edit     json.RawMessage `json:"edit"`
			Command  json.RawMessage `json:"command"`
			Disabled *struct {
				Reason string `json:"reason"`
			} `json:"disabled"`
		}
		if json.Unmarshal(raw, &action) != nil || action.Title == "" {
			return nil, ErrProtocol
		}
		candidate.Title = action.Title
		if action.Kind != "" {
			candidate.Kind = action.Kind
		}
		if action.Disabled != nil {
			return nil, fmt.Errorf("%w: disabled action: %s", ErrUnsupported, action.Disabled.Reason)
		}
		if len(action.Command) != 0 && string(action.Command) != "null" {
			return nil, fmt.Errorf("%w: command execution is not a selected text edit", ErrUnsupported)
		}
		if len(action.Edit) == 0 || string(action.Edit) == "null" {
			return nil, fmt.Errorf("%w: action needs resolution and has no complete edit", ErrUnsupported)
		}
		return workspaceEdits(action.Edit, documents)
	default:
		var item struct {
			Label      string             `json:"label"`
			InsertText *string            `json:"insertText"`
			Format     int                `json:"insertTextFormat"`
			Mode       int                `json:"insertTextMode"`
			TextEdit   *proposedTextEdit  `json:"textEdit"`
			Additional []proposedTextEdit `json:"additionalTextEdits"`
			Command    json.RawMessage    `json:"command"`
		}
		if json.Unmarshal(raw, &item) != nil || item.Label == "" {
			return nil, ErrProtocol
		}
		candidate.Title = item.Label
		if defaults || item.Format != 0 && item.Format != 1 || item.Mode != 0 && item.Mode != 1 ||
			len(item.Command) != 0 && string(item.Command) != "null" {
			return nil, fmt.Errorf("%w: completion requires unsupported defaults, snippets, whitespace adjustment or a command", ErrUnsupported)
		}
		edit := item.TextEdit
		if edit == nil {
			text := item.InsertText
			if text == nil {
				text = &item.Label
			}
			point := &editPoint{Line: &query.Line, Character: &query.Character}
			edit = &proposedTextEdit{Range: &editRange{Start: point, End: point}, NewText: text}
		}
		return map[string][]proposedTextEdit{result.URI: append([]proposedTextEdit{*edit}, item.Additional...)}, nil
	}
}

func buildCandidate(candidate *EditCandidate, changes map[string][]proposedTextEdit, documents map[string]DocumentSnapshot, workspace string) error {
	if len(changes) > evidence.MaxScopePaths {
		return fmt.Errorf("%w: edit changes more than 32 files", ErrLimit)
	}
	before, after := evidence.Observation{Workspace: workspace, Complete: true}, evidence.Observation{Workspace: workspace, Complete: true}
	uris := make([]string, 0, len(changes))
	for uri := range changes {
		uris = append(uris, uri)
	}
	slices.Sort(uris)
	for _, uri := range uris {
		doc, ok := documents[uri]
		if !ok || !doc.Current {
			return fmt.Errorf("%w: target %s was not captured/current; include its relative path in documents and query again", ErrConflict, uri)
		}
		text, err := proposedText(doc.Text, changes[uri])
		if err != nil {
			return err
		}
		if text == doc.Text {
			continue
		}
		hash := digest([]byte(text))
		candidate.Files = append(candidate.Files, EditFile{Path: doc.Path, URI: uri, Version: doc.Version,
			BeforeSHA256: doc.SHA256, AfterSHA256: hash, Text: text})
		before.Scope.Paths = append(before.Scope.Paths, doc.Path)
		after.Scope.Paths = append(after.Scope.Paths, doc.Path)
		before.Entries = append(before.Entries, evidence.Entry{Path: doc.Path, Kind: "file", Size: int64(len(doc.Text)),
			SHA256: doc.SHA256, Content: []byte(doc.Text)})
		after.Entries = append(after.Entries, evidence.Entry{Path: doc.Path, Kind: "file", Size: int64(len(text)),
			SHA256: hash, Content: []byte(text)})
	}
	if len(candidate.Files) == 0 {
		return fmt.Errorf("%w: candidate has no text changes", ErrUnsupported)
	}
	candidate.Diff = evidence.Diff(before, after)
	if candidate.Diff.Incomplete || candidate.Diff.Truncated {
		return fmt.Errorf("%w: the complete selected diff exceeds the review limits", ErrLimit)
	}
	for _, change := range candidate.Diff.Changes {
		if change.Binary {
			return fmt.Errorf("%w: binary changes are not text edits", ErrUnsupported)
		}
	}
	return nil
}
