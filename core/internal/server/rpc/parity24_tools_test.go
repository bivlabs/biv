package rpc

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/browser"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/lsp"
	"github.com/bivlabs/biv/core/internal/provider"
	p "github.com/bivlabs/biv/core/protocol"
)

func parityOffered(in provider.Input, name string) bool {
	return slices.ContainsFunc(in.Tools, func(d provider.Tool) bool { return d.Name == name })
}

func parityChild(t *testing.T) {
	model := &parityModel{reply: func(_ context.Context, in provider.Input, n int) (provider.Turn, error) {
		if n == 1 && in.Messages[0].Content == "delegate" {
			return parityCall("task_spawn", `{"request_id":"worker","prompt":"inspect","max_turns":1}`), nil
		}
		return provider.Turn{Text: "42"}, nil
	}}
	s := parityServer(t, core.Config{}, model)
	s.both(t, func(t *testing.T, v paritySide) {
		c := v.cut(t, v.start(t, "parent", "delegate"))
		if !parityOffered(c.inputs[0], "task_spawn") || c.tool(t, "task_spawn").IsError {
			t.Fatal("missing delegation", c.tool(t, "task_spawn").Content)
		}
		var adopted []core.RunID
		for _, e := range c.events {
			if x := e.TaskResult; x != nil && e.Kind == "task_result" {
				child, _, err := s.engine.Status(x.Run.ID)
				if err != nil || child.ParentRunID != c.ID || child.State != core.Completed || x.Run.State != child.State || child.Request.OwnerInput != nil || child.Attendance != v.mode {
					t.Fatalf("child=%s parent=%s want parent=%s state=%s adopted=%s attendance=%q owner=%t err=%v", child.ID, child.ParentRunID, c.ID, child.State, x.Run.State, child.Attendance, child.Request.OwnerInput != nil, err)
				}
				adopted = append(adopted, child.ID)
			}
		}
		if len(adopted) != 1 {
			t.Fatal("terminal adoptions", adopted)
		}
	})
}

func parityCode(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "code-peer")
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, filepath.Join(runtime.GOROOT(), "bin", "go"), "test", "-mod=readonly", "-c", "-o", bin, "../../service")
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOPROXY=off", "GOSUMDB=off", "GOTOOLCHAIN=local")
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatal(err, string(b))
	}
	var server string
	model := &parityModel{reply: func(_ context.Context, _ provider.Input, n int) (provider.Turn, error) {
		args := fmt.Sprintf(`"server_id":%q,"path":"pkg/decl.go","line":2,"character":5`, server)
		if n == 1 {
			return parityCall("lsp_query", `{`+args+`,"method":"references","include_declaration":true}`), nil
		}
		if n == 2 {
			v := parityCall("lsp_query", `{`+args+`,"method":"rename","new_name":"Next","documents":["pkg/use.go"]}`)
			v.ToolCalls[0].ID = "rename"
			return v, nil
		}
		return provider.Turn{Text: "42"}, nil
	}}
	s := parityServer(t, core.Config{}, model)
	s.both(t, func(t *testing.T, v paritySide) {
		files := map[string]string{"pkg/decl.go": "package pkg\nvar Old = 1\n", "pkg/use.go": "package pkg\nvar _ = Old\n", "other/decl.go": "package other\nvar Old = 2\n"}
		for name, body := range files {
			path := filepath.Join(v.ws, name)
			if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(body), 0600); err != nil {
				t.Fatal(err)
			}
		}
		l, err := s.engine.LSP.Start(ctx, lsp.StartRequest{RequestID: string(v.mode), Workspace: v.ws, LanguageID: "go",
			Argv: []string{bin, "-test.run=^TestOrdinaryTurnCodeMapAndScopedRename$", "--", "--fixture-code-server"}})
		if err != nil {
			t.Fatal(err)
		}
		server = l.ID
		c := v.cut(t, v.start(t, "code", "inspect"))
		for _, method := range []string{"lsp_query", "rename"} {
			msg := c.tool(t, method)
			var r core.LSPQueryReply
			if msg.IsError || json.Unmarshal([]byte(msg.Content), &r) != nil || r.Result.ServerID != server {
				t.Fatal("invalid query result", method, msg.Content)
			}
			if method == "lsp_query" {
				var refs []struct{ URI string }
				if json.Unmarshal(r.Result.Payload, &refs) != nil || len(refs) != 2 || refs[0].URI == refs[1].URI {
					t.Fatal("reference set", refs)
				}
				for _, ref := range refs {
					u, err := url.Parse(ref.URI)
					if err != nil || u.Scheme != "file" || !slices.Contains([]string{filepath.Join(v.ws, "pkg/decl.go"), filepath.Join(v.ws, "pkg/use.go")}, u.Path) {
						t.Fatal("foreign reference", ref.URI)
					}
				}
			} else if len(r.Result.Candidates) != 1 || len(r.Result.Candidates[0].Files) != 2 {
				t.Fatal("missing rename proposal")
			}
		}
		for name, body := range files {
			verifyOriginal(t, filepath.Join(v.ws, name), body)
		}
		if err := s.engine.LSP.Stop(ctx, server); err != nil {
			t.Fatal(err)
		}
	})
}

func parityOpen(t *testing.T) {
	var opens atomic.Int32
	s := parityServer(t, core.Config{OpenBrowserURL: func(context.Context, string) error { opens.Add(1); return nil }}, parityCalls(
		parityBrief(), parityCall("write_file", `{"path":"result.html","content":"<title>fixture</title>"}`),
		parityCall("show_in_browser", `{"url":"result.html"}`),
		parityCall("browser_open", `{"url":"`+parityPageURL+`"}`),
		parityCall("browser_act", `{"action":"click","ref":"s1e1"}`)))
	if err := s.engine.Browser.Configure(browser.Config{Executable: parityPageExe(t)}); err != nil {
		t.Fatal(err)
	}
	s.both(t, func(t *testing.T, v paritySide) {
		before := opens.Load()
		id := v.start(t, "preview", "record")
		c := v.cut(t, id)
		personal := v.mode == p.Attended
		for _, name := range []string{"browser_handoff", "browser_signins", "show_in_browser"} {
			if parityOffered(c.inputs[0], name) != personal {
				t.Fatal("offer", name)
			}
		}
		msg := c.tool(t, "show_in_browser")
		if personal {
			if msg.IsError || opens.Load() != before+1 {
				t.Fatal("opener positive control", msg.Content)
			}
			return
		}
		var out struct{ Refused string }
		if !msg.IsError || json.Unmarshal([]byte(msg.Content), &out) != nil || out.Refused != "not_available" {
			t.Fatal("unexpected show dispatch", msg.Content)
		}
		act := c.tool(t, "browser_act")
		out.Refused = ""
		if c.tool(t, "browser_open").IsError || !act.IsError || json.Unmarshal([]byte(act.Content), &out) != nil || out.Refused != "not_available" {
			t.Fatal("unattended public action was not refused", act.Content)
		}
		for range 2 {
			if !slices.Contains(v.receipt(t, id).Changes, "result.html") {
				t.Fatal("missing result path")
			}
			invoke[p.ThreadReadResult](t, v.peer, "thread/read", p.ThreadReadParams{Thread: v.thread})
		}
		if opens.Load() != before {
			t.Fatal("unattended live or replay opened window")
		}
	})
}

func parityHelper(t *testing.T) {
	h := new(matrixNoHelper)
	s := parityServer(t, core.Config{Helper: h}, parityCalls(parityCall("computer_apps", `{}`)))
	s.both(t, func(t *testing.T, v paritySide) {
		prev := h.contacts.Load()
		c := v.cut(t, v.start(t, "mac", "list"))
		personal := v.mode == p.Attended
		for _, name := range []string{"computer_apps", "computer_observe", "computer_act"} {
			if parityOffered(c.inputs[0], name) != personal {
				t.Fatal("offer", name)
			}
		}
		if (h.contacts.Load() > prev) != personal {
			t.Fatal("unexpected helper dispatch", prev, h.contacts.Load())
		}
	})
}
