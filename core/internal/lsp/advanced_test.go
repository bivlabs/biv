package lsp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func (h *helper) advanced(msg envelope) {
	var params struct {
		TextDocument textDocumentID `json:"textDocument"`
		Position     position       `json:"position"`
		NewName      string         `json:"newName"`
		Range        textRange      `json:"range"`
		Context      struct {
			Diagnostics []json.RawMessage `json:"diagnostics"`
			Only        []string          `json:"only"`
		} `json:"context"`
		Options struct {
			TabSize      int  `json:"tabSize"`
			InsertSpaces bool `json:"insertSpaces"`
		} `json:"options"`
	}
	h.must(json.Unmarshal(msg.Params, &params))
	doc, ok := h.docs[params.TextDocument.URI]
	h.require(ok, "advanced source document was not synchronized")
	if h.mode == "advanced-drift" {
		h.require(len(h.docs) == 2, "explicit extra document was not synchronized before querying")
		h.barrier("query")
	}
	switch msg.Method {
	case "textDocument/rename":
		h.require(params.Position == (position{0, 3}) && params.NewName == "Renamed", "rename name/UTF-16 position")
		uri, err := json.Marshal(doc.URI)
		h.must(err)
		h.respond(msg.ID, fmt.Sprintf(`{"documentChanges":[{"textDocument":{"uri":%s,"version":%d},"edits":[{"range":{"start":{"line":0,"character":3},"end":{"line":0,"character":9}},"newText":"Renamed"}]}],"native":9007199254740993123}`, uri, doc.Version))
	case "textDocument/codeAction":
		h.require(params.Range == (textRange{position{0, 3}, position{1, 4}}) &&
			params.Context.Diagnostics != nil && len(params.Context.Diagnostics) == 0 &&
			reflect.DeepEqual(params.Context.Only, []string{"quickfix"}), "code action range/context")
		uri, err := json.Marshal(doc.URI)
		h.must(err)
		h.respond(msg.ID, fmt.Sprintf(`[{"title":"Choose a fix","edit":{"changes":{%s:[{"range":{"start":{"line":0,"character":3},"end":{"line":0,"character":9}},"newText":"fixed"}]}},"native":9007199254740993123}]`, uri))
	case "textDocument/formatting":
		h.require(params.Options.TabSize == 4 && params.Options.InsertSpaces, "formatting defaults")
		h.respond(msg.ID, `[{"range":{"start":{"line":0,"character":0},"end":{"line":0,"character":1}},"newText":"A","native":9007199254740993123}]`)
	case "textDocument/completion":
		h.require(params.Position == (position{0, 3}), "completion UTF-16 position")
		if h.mode == "advanced-overlay" {
			updated := false
			for uri, doc := range h.docs {
				if strings.HasSuffix(uri, "/main.go") {
					updated = doc.Version > 1 && strings.Contains(doc.Text, "Renamed")
				}
			}
			h.require(updated, "prior edited document overlay was not synchronized before a cross-file query")
		}
		h.respond(msg.ID, `{"isIncomplete":false,"items":[{"label":"Target","insertText":"Target","native":9007199254740993123}]}`)
	}
}

func TestAdvancedQueriesRetainWireAndCapturedDocumentVersions(t *testing.T) {
	for _, method := range []string{"rename", "code_action", "formatting", "completion"} {
		t.Run(method, func(t *testing.T) {
			f := startFixture(t, "advanced")
			input := QueryRequest{Method: method, Path: "main.go", Character: 3}
			switch method {
			case "rename":
				input.NewName = "Renamed"
			case "code_action":
				endLine, endChar := 1, 4
				input.EndLine, input.EndCharacter, input.Only = &endLine, &endChar, []string{"quickfix"}
			case "formatting":
				input.Character = 0
			}
			result, err := f.m.Query(boundedTestContext(t), f.server.ID, input)
			if err != nil || !result.Current || result.Query == nil || !reflect.DeepEqual(*result.Query, input) ||
				len(result.Documents) != 1 || result.Documents[0].Text != originalText ||
				result.Documents[0].Version != result.DocumentVersion || !result.Documents[0].Current ||
				result.Documents[0].SHA256 != result.Documents[0].AfterSHA256 {
				t.Fatalf("advanced query lost binding: %+v, %v", result, err)
			}
			if !bytes.Contains(result.Message, []byte("9007199254740993123")) ||
				!bytes.Contains(result.Payload, []byte("9007199254740993123")) {
				t.Fatal("native response fields changed")
			}
			if len(result.Candidates) != 1 || !result.Candidates[0].Available || len(result.Candidates[0].Files) != 1 ||
				len(result.Candidates[0].SHA256) != 64 || len(result.Candidates[0].Diff.Changes) != 1 ||
				result.Candidates[0].Diff.Changes[0].Diff == "" {
				t.Fatalf("advanced query did not produce a bounded selected diff: %+v", result.Candidates)
			}
			data, err := os.ReadFile(filepath.Join(f.dir, "main.go"))
			if err != nil || string(data) != originalText {
				t.Fatal("a read-only proposal changed the source file")
			}
		})
	}
}

func TestAdvancedQueryBindsExplicitExtraDocumentsBeforeTheRPC(t *testing.T) {
	f := startFixture(t, "advanced-drift")
	if err := os.WriteFile(filepath.Join(f.dir, "extra.go"), []byte("before\n"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx := boundedTestContext(t)
	done := make(chan struct {
		result Result
		err    error
	}, 1)
	go func() {
		result, err := f.m.Query(ctx, f.server.ID, QueryRequest{Method: "rename", Path: "main.go", Character: 3,
			NewName: "Renamed", Documents: []string{"extra.go", "main.go", "extra.go"}})
		done <- struct {
			result Result
			err    error
		}{result, err}
	}()
	if event := controlEvent(t, f.control); event != "query" {
		t.Fatal(event)
	}
	if err := os.WriteFile(filepath.Join(f.dir, "extra.go"), []byte("after\n"), 0600); err != nil {
		t.Fatal(err)
	}
	continueHelper(t, f.control)
	select {
	case got := <-done:
		if got.err != nil || got.result.Current || got.result.VersionStatus != "stale" ||
			len(got.result.Documents) != 2 || got.result.Documents[1].Current ||
			got.result.Documents[1].Text != "before\n" || got.result.Documents[1].AfterSHA256 == got.result.Documents[1].SHA256 {
			t.Fatalf("extra document drift was missed: %+v, %v", got.result, got.err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}

func TestAdvancedQueriesRejectUnsupportedCapabilitiesAndInvalidOptions(t *testing.T) {
	f := startFixture(t, "full")
	for _, method := range []string{"rename", "code_action", "formatting", "completion"} {
		input := QueryRequest{Method: method, Path: "main.go"}
		if method == "rename" {
			input.NewName = "Renamed"
		}
		if _, err := f.m.Query(boundedTestContext(t), f.server.ID, input); !errors.Is(err, ErrUnsupported) {
			t.Fatalf("unadvertised %s accepted: %v", method, err)
		}
	}
	endLine, endChar := 0, 2
	for _, input := range []QueryRequest{
		{Method: "rename", Path: "main.go"},
		{Method: "rename", Path: "main.go", NewName: "\xff"},
		{Method: "completion", Path: "main.go", NewName: "wrong method"},
		{Method: "code_action", Path: "main.go", EndLine: &endLine},
		{Method: "code_action", Path: "main.go", Character: 3, EndLine: &endLine, EndCharacter: &endChar},
		{Method: "formatting", Path: "main.go", Line: 1},
		{Method: "references", Path: "main.go", Only: []string{"quickfix"}},
		{Method: "definition", Path: "main.go", Documents: []string{"extra.go"}},
	} {
		if _, err := f.m.Query(context.Background(), f.server.ID, input); !errors.Is(err, ErrInvalid) {
			t.Fatalf("invalid options accepted: %+v: %v", input, err)
		}
	}
}

func TestAdvancedQueryCaptureRejectsEscapesAndTotalTextOverflow(t *testing.T) {
	f := startFixture(t, "advanced")
	input := QueryRequest{Method: "completion", Path: "main.go", Character: 3, Documents: []string{"../outside.go"}}
	if _, err := f.m.Query(boundedTestContext(t), f.server.ID, input); !errors.Is(err, ErrInvalid) {
		t.Fatalf("extra capture escaped workspace: %v", err)
	}
	input.Documents = nil
	for i := range 4 {
		name := fmt.Sprintf("extra%d.go", i)
		if err := os.WriteFile(filepath.Join(f.dir, name), []byte(strings.Repeat("x", maxDocument)), 0600); err != nil {
			t.Fatal(err)
		}
		input.Documents = append(input.Documents, name)
	}
	if _, err := f.m.Query(boundedTestContext(t), f.server.ID, input); !errors.Is(err, ErrLimit) {
		t.Fatalf("unbounded document evidence accepted: %v", err)
	}
}
