package cli_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/bivlabs/biv/internal/protocol"
)

func TestBuilderDefaultsAndExplicitRestrictionsReachTheRuntime(t *testing.T) {
	for _, tc := range []struct {
		name, command string
		flags         []string
		write, exec   bool
		memory        bool
		scope         string
	}{
		{name: "default build", command: "run", write: true, exec: true, scope: "all"},
		{name: "restricted build", command: "run", flags: []string{"--allow-write=false", "--allow-exec=false"}, scope: "all"},
		{name: "plan", command: "plan", exec: true, scope: "all"},
		{name: "selected memory", command: "run", flags: []string{"--memory", "workspace"}, write: true, exec: true, scope: "workspace"},
		{name: "user memory", command: "plan", flags: []string{"--memory", "user"}, exec: true, scope: "user"},
		{name: "memory off", command: "run", flags: []string{"--memory", "off"}, write: true, exec: true},
		{name: "granted memory write", command: "run", flags: []string{"--allow-memory-write"}, write: true, exec: true, memory: true, scope: "all"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requests := make(chan protocol.Request, 1)
			h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
				var req protocol.Request
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					t.Error(err)
				}
				requests <- req
				w.WriteHeader(http.StatusAccepted)
				sendJSON(t, w, `{"id":"run_1","session_id":"run_1","state":"running","sequence":1}`)
			})
			args := []string{tc.command, "--provider", "openai", "--auth", "oauth", "--model", "fixture-model",
				"--prompt", "task", "--workspace", t.TempDir(), "--detach"}
			_, err := h.run(bounded(t), append(args, tc.flags...)...)
			if err != nil {
				t.Fatal(err)
			}
			req := <-requests
			if req.AllowWrite != tc.write || req.AllowExec != tc.exec || req.AllowMemoryWrite != tc.memory || req.ApprovalPolicy != "guarded" ||
				req.MemoryScope != tc.scope || (req.MemoryQuery == "task") != (tc.scope != "") ||
				(req.MemoryMode == protocol.MemoryModeOff) != (tc.name == "memory off") {
				t.Fatalf("unexpected builder permissions: write %v exec %v memory write %v scope %q query %q mode %q",
					req.AllowWrite, req.AllowExec, req.AllowMemoryWrite, req.MemoryScope, req.MemoryQuery, req.MemoryMode)
			}
		})
	}
}
