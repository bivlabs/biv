package cli_test

import (
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"testing"

	"github.com/bivlabs/biv/internal/client"
	"github.com/bivlabs/biv/internal/protocol"
)

func TestWorkspaceInspectionCommandPreservesTheBoundedOriginalObservation(t *testing.T) {
	workspace := t.TempDir()
	body := fmt.Sprintf(`{"workspace":%q,"kind":"existing","entries":1024,"files":1000,"directories":20,"other":4,"complete":false,"limit":1024,"captured_at":"2026-11-08T00:00:00Z","native":9007199254740993}`, workspace)
	h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/workspaces/inspect" ||
			r.URL.Query().Get("workspace") != workspace {
			t.Errorf("unexpected workspace observation: %s %s", r.Method, r.URL)
		}
		sendJSON(t, w, body)
	})
	output, err := h.run(bounded(t), "intent", "inspect", "--workspace", workspace)
	if err != nil {
		t.Fatal(err)
	}
	equalJSON(t, output, body)
}

func TestWorkspaceInspectionRejectsUnknownOrContradictoryState(t *testing.T) {
	for _, body := range []string{
		`{"workspace":"/work","kind":"empty","entries":1,"files":1,"complete":true,"limit":1024,"captured_at":"2026-11-08T00:00:00Z"}`,
		`{"workspace":"/work","kind":"existing","entries":1,"directories":1,"complete":false,"limit":1024,"captured_at":"2026-11-08T00:00:00Z"}`,
		`{"workspace":"/work","kind":"existing","entries":2,"files":1,"complete":true,"limit":1024,"captured_at":"2026-11-08T00:00:00Z"}`,
		`{"workspace":"/other","kind":"empty","entries":0,"complete":true,"limit":1024,"captured_at":"2026-11-08T00:00:00Z"}`,
		`{"workspace":"/work","kind":"empty","entries":0,"complete":true,"limit":1024}`,
		`{"workspace":"/work","kind":"existing","entries":1,"files":1,"complete":true,"limit":1024,"captured_at":"2026-11-08T00:00:00Z","instruction_files":[{"path":"AGENTS.md","status":"maybe"}]}`,
		`{"workspace":"/work","kind":"existing","entries":1,"files":1,"complete":true,"limit":1024,"captured_at":"2026-11-08T00:00:00Z","instruction_files":[{"path":"","status":"loaded"}]}`,
	} {
		t.Run(body, func(t *testing.T) {
			h := newHarness(t, func(w http.ResponseWriter, r *http.Request) { sendJSON(t, w, body) })
			if _, err := client.New(h.socket).InspectWorkspace(bounded(t), "/work"); !errors.Is(err, protocol.ErrProtocol) {
				t.Fatalf("unverified observation accepted: %v", err)
			}
		})
	}
}

func TestWorkspaceInspectionReadsHowRunsReadEachInstructionFile(t *testing.T) {
	body := `{"workspace":"/work","kind":"existing","entries":1,"files":1,"complete":true,"limit":1024,"captured_at":"2026-11-08T00:00:00Z","instructions":"../AGENTS.md","instruction_files":[` +
		`{"path":"../AGENTS.md","status":"loaded","size":900},{"path":"../CLAUDE.md","status":"skipped","size":300,"reason":"shadowed","used_by":"../AGENTS.md"},` +
		`{"path":"AGENTS.md","status":"partial","size":71680,"limit":65536,"reason":"too_large"}]}`
	h := newHarness(t, func(w http.ResponseWriter, r *http.Request) { sendJSON(t, w, body) })
	obs, err := client.New(h.socket).InspectWorkspace(bounded(t), "/work")
	if err != nil {
		t.Fatal(err)
	}
	want := []protocol.InstructionFile{{Path: "../AGENTS.md", Status: "loaded", Size: 900},
		{Path: "../CLAUDE.md", Status: "skipped", Size: 300, Reason: "shadowed", UsedBy: "../AGENTS.md"},
		{Path: "AGENTS.md", Status: "partial", Size: 71680, Limit: 65536, Reason: "too_large"}}
	if !reflect.DeepEqual(obs.InstructionFiles, want) || obs.Instructions != "../AGENTS.md" {
		t.Fatalf("instruction files %+v, instructions %q", obs.InstructionFiles, obs.Instructions)
	}
}
