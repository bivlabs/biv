package lsp

import (
	"encoding/json"
	"strings"
	"testing"
)

func editResult(method, payload string) Result {
	text := originalText
	hash := digest([]byte(text))
	return Result{ServerID: "server", Method: method, Path: "main.go", URI: "file:///workspace/main.go", Current: true,
		DocumentVersion: 1, DocumentSHA256: hash, AfterSHA256: hash, Query: &QueryRequest{
			Method: method, Path: "main.go", Character: 3, NewName: "Renamed"},
		Documents: []DocumentSnapshot{{Path: "main.go", URI: "file:///workspace/main.go", Version: 1,
			SHA256: hash, AfterSHA256: hash, Text: text, Current: true}}, Payload: json.RawMessage(payload)}
}

func TestSelectedEditsRejectAmbiguousOrUnsupportedEffects(t *testing.T) {
	edit := `{"range":{"start":{"line":0,"character":3},"end":{"line":0,"character":9}},"newText":"Renamed"}`
	for _, tc := range []struct {
		name, method, payload string
	}{
		{"unknown target", "rename", `{"changes":{"file:///outside/secret":[` + edit + `]}}`},
		{"wrong version", "rename", `{"documentChanges":[{"textDocument":{"uri":"file:///workspace/main.go","version":2},"edits":[` + edit + `]}]}`},
		{"resource operation", "rename", `{"documentChanges":[{"kind":"delete","uri":"file:///workspace/main.go"}]}`},
		{"overlap", "formatting", `[` + edit + `,` + edit + `]`},
		{"split surrogate", "formatting", `[{"range":{"start":{"line":0,"character":2},"end":{"line":0,"character":3}},"newText":"x"}]`},
		{"missing coordinate", "formatting", `[{"range":{"start":{"line":0},"end":{"line":0,"character":3}},"newText":"x"}]`},
		{"annotation", "formatting", `[{"range":{"start":{"line":0,"character":0},"end":{"line":0,"character":1}},"newText":"x","annotationId":"not-approved"}]`},
		{"command action", "code_action", `[{"title":"Do more","command":{"command":"external-side-effect"}}]`},
		{"resolve action", "code_action", `[{"title":"Resolve first","data":{"opaque":true}}]`},
		{"disabled action", "code_action", `[{"title":"No","disabled":{"reason":"not applicable"}}]`},
		{"snippet", "completion", `[{"label":"function","insertText":"f(${1:arg})","insertTextFormat":2}]`},
		{"completion command", "completion", `[{"label":"run","command":{"command":"run"}}]`},
		{"completion defaults", "completion", `{"items":[{"label":"x"}],"itemDefaults":{"insertTextFormat":2}}`},
		{"insert-replace", "completion", `[{"label":"x","textEdit":{"insert":{},"replace":{},"newText":"x"}}]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result := editResult(tc.method, tc.payload)
			candidates, err := editCandidates(result, "/workspace")
			if err != nil || len(candidates) != 1 || candidates[0].Available || candidates[0].Reason == "" ||
				len(candidates[0].Files) != 0 || candidates[0].SHA256 != "" {
				t.Fatalf("unsupported effect offered as applicable: %+v %v", candidates, err)
			}
			if string(result.Payload) != tc.payload {
				t.Fatal("unsupported native payload was changed")
			}
		})
	}
}

func TestCompletionCombinesOnlySelectedPlainTextAndAdditionalEdits(t *testing.T) {
	raw := `[{"label":"chosen","textEdit":{"range":{"start":{"line":0,"character":3},"end":{"line":0,"character":9}},"newText":"chosen"},"additionalTextEdits":[{"range":{"start":{"line":1,"character":0},"end":{"line":1,"character":4}},"newText":"imported"}]},{"label":"other","insertText":"other"}]`
	result := editResult("completion", raw)
	candidates, err := editCandidates(result, "/workspace")
	if err != nil || len(candidates) != 2 || !candidates[0].Available || !candidates[1].Available ||
		candidates[0].Files[0].Text != "a😀chosen\r\nimported\n" ||
		candidates[1].Files[0].Text != "a😀othertarget\r\nlast\n" ||
		candidates[0].SHA256 == candidates[1].SHA256 {
		t.Fatalf("completion did not retain separate exact choices: %+v, %v", candidates, err)
	}
	again, err := editCandidates(result, "/workspace")
	if err != nil || again[0].SHA256 != candidates[0].SHA256 {
		t.Fatal("unchanged proposal has an unstable identity")
	}
	result.Current = false
	stale, err := editCandidates(result, "/workspace")
	if err != nil || stale[0].Available || !strings.Contains(stale[0].Reason, "not current") {
		t.Fatal("stale document enabled an edit")
	}
}

func TestWorkspaceDocumentChangesTakePrecedenceAndKeepVersion(t *testing.T) {
	raw := `{"changes":{"file:///outside/ignored":[]},"documentChanges":[{"textDocument":{"uri":"file:///workspace/main.go","version":1},"edits":[{"range":{"start":{"line":0,"character":3},"end":{"line":0,"character":9}},"newText":"Renamed"}]}]}`
	candidates, err := editCandidates(editResult("rename", raw), "/workspace")
	if err != nil || len(candidates) != 1 || !candidates[0].Available ||
		candidates[0].Files[0].Version != 1 || candidates[0].Files[0].Text != "a😀Renamed\r\nlast\n" {
		t.Fatalf("versioned edit precedence = %+v, %v", candidates, err)
	}
}
