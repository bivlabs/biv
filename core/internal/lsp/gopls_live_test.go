//go:build lsp_live

package lsp

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestLiveGopls(t *testing.T) {
	executable, err := exec.LookPath("gopls")
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	for key, value := range map[string]string{
		"HOME": home, "XDG_CONFIG_HOME": filepath.Join(home, "config"),
		"XDG_CACHE_HOME": filepath.Join(home, "cache"),
		"GOPATH":         filepath.Join(home, "gopath"), "GOCACHE": filepath.Join(home, "gocache"),
		"GOPROXY": "off", "GOSUMDB": "off", "GOTOOLCHAIN": "local", "GOWORK": "off",
	} {
		t.Setenv(key, value)
	}
	workspace := t.TempDir()
	if err := os.WriteFile(filepath.Join(workspace, "go.mod"),
		[]byte("module example.test/lspsmoke\n\ngo 1.26.0\n"), 0600); err != nil {
		t.Fatal(err)
	}
	const source = "package smoke\n\nconst Answer = 42\n\nfunc Value() int { return Answer }\n\nfunc Caller() int { return Value() }\n\n" +
		"type Sayer interface{ Say() string }\n\ntype Dog struct{}\n\nfunc (Dog) Say() string { return \"woof\" }\n"
	writeTestDocument(t, workspace, source)
	m := New(t.Context())
	defer func() {
		if err := m.Close(); err != nil {
			t.Error(err)
		}
	}()
	s, err := m.Start(t.Context(), StartRequest{RequestID: "live-gopls", Workspace: workspace,
		Argv: []string{executable, "serve"}, LanguageID: "go"})
	if err != nil {
		t.Fatalf("gopls start: %+v %v", s, err)
	}
	definition, err := m.Query(t.Context(), s.ID,
		QueryRequest{Method: "definition", Path: "main.go", Line: 4, Character: 26})
	if err != nil || !definition.Current {
		t.Fatalf("gopls definition: %+v %v", definition, err)
	}
	var locations []struct {
		URI   string    `json:"uri"`
		Range textRange `json:"range"`
	}
	if err := json.Unmarshal(definition.Payload, &locations); err != nil || len(locations) != 1 ||
		locations[0].URI != definition.URI || locations[0].Range.Start != (position{2, 6}) {
		t.Fatalf("gopls definition location: %s %v", definition.Payload, err)
	}
	references, err := m.Query(t.Context(), s.ID,
		QueryRequest{Method: "references", Path: "main.go", Line: 2, Character: 6, IncludeDeclaration: true})
	if err != nil || !references.Current {
		t.Fatalf("gopls references: %+v %v", references, err)
	}
	if err := json.Unmarshal(references.Payload, &locations); err != nil || len(locations) != 2 {
		t.Fatalf("gopls reference locations: %s %v", references.Payload, err)
	}
	callers, err := m.Query(t.Context(), s.ID, QueryRequest{Method: "callers", Path: "main.go", Line: 4, Character: 5})
	var incoming []struct {
		From struct {
			Name string `json:"name"`
		} `json:"from"`
	}
	if err != nil || json.Unmarshal(callers.Payload, &incoming) != nil || len(incoming) != 1 || incoming[0].From.Name != "Caller" {
		t.Fatalf("gopls callers of Value: %s %v", callers.Payload, err)
	}
	implementation, err := m.Query(t.Context(), s.ID, QueryRequest{Method: "implementation", Path: "main.go", Line: 8, Character: 5})
	if err != nil || json.Unmarshal(implementation.Payload, &locations) != nil || len(locations) != 1 || locations[0].Range.Start.Line != 10 {
		t.Fatalf("gopls implementations of Sayer: %s %v", implementation.Payload, err)
	}
	callerNames := func() map[string]bool {
		t.Helper()
		r, err := m.Query(t.Context(), s.ID, QueryRequest{Method: "callers", Path: "main.go", Line: 4, Character: 5})
		var calls []struct {
			From struct {
				Name string `json:"name"`
			} `json:"from"`
		}
		if err != nil || json.Unmarshal(r.Payload, &calls) != nil {
			t.Fatalf("gopls callers of Value: %s %v", r.Payload, err)
		}
		names := map[string]bool{}
		for _, call := range calls {
			names[call.From.Name] = true
		}
		return names
	}
	extra := filepath.Join(workspace, "extra.go")
	if err := os.WriteFile(extra, []byte("package smoke\n\nfunc Extra() int { return Value() }\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if names := callerNames(); len(names) != 2 || !names["Caller"] || !names["Extra"] {
		t.Fatalf("gopls missed a caller written on disk: %v", names)
	}
	if err := os.WriteFile(extra, []byte("package smoke\n\nfunc Extra() int { return 0 }\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if names := callerNames(); len(names) != 1 || !names["Caller"] {
		t.Fatalf("gopls kept a call removed on disk: %v", names)
	}
	writeTestDocument(t, workspace, source+"\nvar Broken int = \"wrong\"\n")
	diagnostics, err := m.Query(t.Context(), s.ID, QueryRequest{Method: "diagnostics", Path: "main.go"})
	if err != nil || !diagnostics.Current || diagnostics.DocumentVersion != 2 {
		t.Fatalf("gopls diagnostics: %+v %v", diagnostics, err)
	}
	var report struct {
		Items       []json.RawMessage `json:"items"`
		Diagnostics []json.RawMessage `json:"diagnostics"`
	}
	if err := json.Unmarshal(diagnostics.Payload, &report); err != nil ||
		len(report.Items)+len(report.Diagnostics) == 0 {
		t.Fatalf("gopls lost real type error: %s %v", diagnostics.Payload, err)
	}
	t.Logf("live gopls: definition=%s references=%s diagnostics source=%s version=%d status=%s",
		definition.Payload, references.Payload, diagnostics.Source, diagnostics.DocumentVersion, diagnostics.VersionStatus)
}
