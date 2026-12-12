package server_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/skills"
	"github.com/bivlabs/biv/core/internal/testdata/activefixture"
)

func TestSkillHTTPBoundaryReturnsExactScopedDocument(t *testing.T) {
	engine, err := activefixture.New(t, t.Context(), core.Config{Directory: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	engine.Skills.UserRoot = t.TempDir()
	workspace := t.TempDir()
	directory := filepath.Join(workspace, ".agents", "skills", "sample")
	if err := os.MkdirAll(directory, 0700); err != nil {
		t.Fatal(err)
	}
	content := "---\nname: sample\n---\nexact 한글"
	if err := os.WriteFile(filepath.Join(directory, "SKILL.md"), []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Skills.DecideFolderSkills(t.Context(), workspace, skills.FolderAllowed); err != nil {
		t.Fatal(err)
	}
	handler := operatorHandler(t, engine)
	query := url.Values{"workspace": {workspace}}.Encode()
	for _, path := range []string{"/v1/skills?" + query, "/v1/skills/workspace/sample?" + query} {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, path, nil))
		if recorder.Code != http.StatusOK {
			t.Fatalf("route: %d %s", recorder.Code, recorder.Body.String())
		}
		if path == "/v1/skills?"+query {
			var entries []skills.Descriptor
			if err := json.Unmarshal(recorder.Body.Bytes(), &entries); err != nil || len(entries) != 1 ||
				entries[0].ID != "sample" || entries[0].Scope != "workspace" {
				t.Fatalf("catalog: %+v %v", entries, err)
			}
		} else {
			var document skills.Document
			if err := json.Unmarshal(recorder.Body.Bytes(), &document); err != nil || document.Content != content {
				t.Fatalf("document: %+v %v", document, err)
			}
		}
	}
	for path, want := range map[string]int{
		"/v1/skills?workspace=relative":           http.StatusBadRequest,
		"/v1/skills/user/missing?" + query:        http.StatusNotFound,
		"/v1/skills?scope=unrecognized&" + query:  http.StatusBadRequest,
		"/v1/skills/unrecognized/sample?" + query: http.StatusBadRequest,
	} {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, path, nil))
		if recorder.Code != want {
			t.Fatalf("%s: got %d want %d", path, recorder.Code, want)
		}
	}
}
