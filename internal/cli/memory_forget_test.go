package cli_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/bivlabs/biv/internal/cli"
	"github.com/bivlabs/biv/internal/protocol"
)

const forgetEntryJSON = `{"scope":"workspace","workspace":"/work","id":"fact-staging-host","revision":%d,"content":"","retracted":%t,` +
	`"origin":{"kind":"owner"},"updated_at":"2026-11-18T10:00:00Z","metadata":{"v":1,"type":"fact","uid":"m-1","kind":"explicit",` +
	`"state":"active","reason":"kept","forgotten":%t,"sources":[{"workspace":"/work","run_id":"R1","sequence":1,` +
	`"sha256":"9c1e9c1e9c1e9c1e9c1e9c1e9c1e9c1e9c1e9c1e9c1e9c1e9c1e9c1e9c1e9c1e","quote":"drafts","start":0,"end":6,"speaker":"owner"}]}}`

func entryJSON(revision int, retracted, forgotten bool) string {
	return fmt.Sprintf(forgetEntryJSON, revision, retracted, forgotten)
}

type forgetCLICore struct {
	mu     sync.Mutex
	bodies []string
}

func (f *forgetCLICore) handler(t *testing.T) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		body, _ := io.ReadAll(r.Body)
		switch {
		case r.URL.Path == "/v1/memory/fact-staging-host":
			if r.URL.Query().Get("workspace") != "/work" {
				t.Errorf("read another workspace: %s", r.URL)
			}
			sendJSON(t, w, entryJSON(41, false, false))
		case r.URL.Path == "/v1/memory/forget":
			f.bodies = append(f.bodies, string(body))
			sendJSON(t, w, `{"entry":`+entryJSON(42, true, true)+`}`)
		case r.URL.Path == "/v1/memory/erasures":
			f.bodies = append(f.bodies, string(body))
			sendJSON(t, w, `{"records":[{"scope":"workspace","workspace":"/work","id":"fact-staging-host","type":"fact","revisions":[41,42]}],`+
				`"events":[],"sha256":"5d0f5d0f5d0f5d0f5d0f5d0f5d0f5d0f5d0f5d0f5d0f5d0f5d0f5d0f5d0f5d0f","token":"tok-1"}`)
		default:
			http.NotFound(w, r)
		}
	}
}

func TestMemoryForgetRestoreAndEraseCommands(t *testing.T) {
	core := &forgetCLICore{}
	h := newFeatureHarness(t, core.handler(t))
	output, err := h.run(bounded(t), "memory", "forget", "--workspace", "/work", "workspace", "fact-staging-host")
	var result protocol.MemoryForgetResult
	if err != nil || json.Unmarshal(output, &result) != nil || !result.Entry.Retracted || !result.Entry.Metadata.Forgotten ||
		len(core.bodies) != 1 || !strings.Contains(core.bodies[0], `"expected_revision":41`) || strings.Contains(core.bodies[0], `"restore"`) {
		t.Fatalf("forget: %s %v %q", output, err, core.bodies)
	}
	if _, err := h.run(bounded(t), "memory", "restore", "--workspace", "/work", "workspace", "fact-staging-host"); err != nil ||
		!strings.Contains(core.bodies[1], `"restore":true`) {
		t.Fatalf("restore: %v %q", err, core.bodies)
	}

	output, err = h.run(bounded(t), "memory", "erase", "--workspace", "/work", "workspace", "fact-staging-host")
	var scope protocol.MemoryErasureScope
	if err != nil || json.Unmarshal(output, &scope) != nil || scope.Token != "tok-1" || len(core.bodies) != 3 ||
		strings.Contains(core.bodies[2], "token") || strings.Contains(core.bodies[2], "owner_input") {
		t.Fatalf("erase must only show the scope: %s %v %q", output, err, core.bodies)
	}

	for _, tc := range []struct {
		name string
		args []string
		code int
	}{
		{"missing name", []string{"forget", "workspace"}, cli.ExitUsage},
		{"bad scope", []string{"restore", "project", "fact-staging-host"}, cli.ExitUsage},
	} {
		t.Run(tc.name, func(t *testing.T) {
			core := &forgetCLICore{}
			h := newFeatureHarness(t, core.handler(t))
			args := append([]string{"memory", tc.args[0], "--workspace", "/work"}, tc.args[1:]...)
			if _, err := h.run(bounded(t), args...); cli.ExitCode(err) != tc.code || len(core.bodies) != 0 {
				t.Fatalf("exit %d, want %d: %v (%q)", cli.ExitCode(err), tc.code, err, core.bodies)
			}
		})
	}
}
