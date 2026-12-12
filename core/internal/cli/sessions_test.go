package cli_test

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
)

func TestSessionsImportPrintsTheNewSessionID(t *testing.T) {
	h := newHarness(t, func(w http.ResponseWriter, _ *http.Request) {
		t.Error("an import reached a provider")
		w.WriteHeader(http.StatusInternalServerError)
	})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	workspace, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "backup.jsonl")
	export := `{"sequence":1,"run_id":"SRC","kind":"state","time":"2026-11-20T00:00:00Z","run":{"id":"SRC","session_id":"SRC"}}
{"sequence":2,"run_id":"SRC","kind":"message","time":"2026-11-20T00:00:01Z","message":{"role":"user","content":"restored question"}}
`
	if err := os.WriteFile(file, []byte(export), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := h.run(ctx, "sessions", "import", file); err == nil {
		t.Fatal("an import without --workspace was accepted")
	}
	out, err := h.run(ctx, "sessions", "import", file, "--workspace", workspace)
	if err != nil {
		t.Fatal(err)
	}
	id := strings.TrimSpace(string(out))
	root, _, err := h.engine.Status(core.RunID(id))
	if err != nil || string(root.SessionID) != id || root.Request.Import == nil ||
		root.Request.Import.File != "backup.jsonl" || root.Request.Import.SourceSessionID != "SRC" ||
		root.Request.Workspace != workspace {
		t.Fatalf("printed %q; root = %+v, %v", out, root, err)
	}
}
