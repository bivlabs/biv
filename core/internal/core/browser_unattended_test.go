package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/browser"
	"github.com/bivlabs/biv/core/internal/desktop"
	"github.com/bivlabs/biv/core/internal/processes"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/protocol"
)

type unusedPageHelper struct{ desktop.Helper }

func UnattendedBrowserQA(t *testing.T) []map[string]any {
	t.Helper()
	var flows []map[string]any
	for _, tc := range []struct {
		name       string
		attendance protocol.Attendance
		version    int
		unattended bool
	}{
		{"legacy-unattended-loop", "", 1, true},
		{"declared-unpaired", protocol.Attended, 1, false},
		{"child-of-unattended", protocol.Unattended, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			e := quarantineToolEngine(t)
			root := t.TempDir()
			ws := filepath.Join(root, "workspace")
			if err := os.Mkdir(ws, 0700); err != nil {
				t.Fatal(err)
			}
			outside := filepath.Join(root, "outside.html")
			if err := os.WriteFile(outside, []byte("outside"), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outside, filepath.Join(ws, "alias.html")); err != nil {
				t.Fatal(err)
			}
			q := Request{Workspace: ws, Mode: "work", AllowExec: true, Unattended: tc.unattended,
				Browser: &browser.Policy{Caller: "fixture", Modes: []string{"fresh", "local", "dev"}, MaxReads: 16},
				Loop:    LoopRequest{Version: tc.version, Reads: 8}, Goal: &GoalReference{ID: "shared"}}
			run := Run{ID: "root", SessionID: "session", State: Running, Attendance: tc.attendance, Request: q}
			if tc.version == 0 {
				run.ID, run.ParentRunID, run.RootRunID = "child", "root", "root"
			}
			j := aarJournal(t, run)
			e.runs[run.ID] = &activeRun{ctx: ctx, journal: j}
			e.config.Helper = unusedPageHelper{}
			openers := 0
			e.config.OpenBrowserURL = func(context.Context, string) error { openers++; return nil }
			var records []processes.Record
			for i, owner := range []Run{
				run,
				{ID: "worker", RootRunID: "root", Request: q},
				{ID: "other-root", Request: q},
				{ID: "foreign", Request: Request{Workspace: ws}},
			} {
				if owner.ID != run.ID {
					e.runs[owner.ID] = &activeRun{journal: aarJournal(t, owner)}
				}
				records = append(records, processes.Record{ID: fmt.Sprint("p", i), PID: 100 + i, State: processes.Running,
					Owner: processes.Owner{RunID: string(owner.ID), Workspace: ws}})
			}
			var page browser.OpenRequest
			acts, opens := 0, 0
			e.browserPorts = &browserPorts{
				list: func() []processes.Record { return records },
				holder: func(_ context.Context, port int, candidates []processes.Record) (processes.Record, error) {
					for _, c := range candidates {
						if c.PID == port {
							return c, nil
						}
					}
					return processes.Record{}, processes.ErrNotOwned
				},
				open: func(_ context.Context, req browser.OpenRequest) (browser.PageInfo, error) {
					if req.Visible || req.Masked {
						t.Fatal("person-facing page", req)
					}
					page = req
					opens++
					return browser.PageInfo{URL: req.URL, Settled: true}, nil
				},
				kind: func(workspace, id string) browser.PageKind {
					if workspace != page.Workspace || id != page.RunID {
						return browser.UnknownPage
					}
					if page.Dev && page.CheckDevOwner != nil && page.CheckDevOwner(ctx) == nil {
						return browser.DevelopmentPage
					}
					return browser.PublicPage
				},
				act: func(_ context.Context, _, _ string, a browser.ActRequest) (browser.ActResult, error) {
					acts++
					return browser.ActResult{Action: a.Action, Ref: a.Ref, Settled: true}, nil
				},
			}
			r, x := e.runExecutor(ctx, j, run, q)
			b, err := r.bindOffer(ctx, x, j, &contextState{})
			if err != nil {
				t.Fatal(err)
			}
			names := map[string]bool{}
			var offer []string
			for _, d := range b.Definitions() {
				names[d.Name] = true
				if strings.HasPrefix(d.Name, "browser_") || strings.HasPrefix(d.Name, "computer_") || d.Name == "show_in_browser" || d.Name == "read_page" {
					offer = append(offer, d.Name)
				}
			}
			for _, n := range []string{"computer_apps", "computer_act", "computer_observe", "show_in_browser", "browser_handoff"} {
				if names[n] {
					t.Fatal("offered", n)
				}
			}
			for _, n := range []string{"browser_open", "browser_text", "read_page", "browser_act"} {
				if !names[n] {
					t.Fatal("missing", n)
				}
			}
			invoke := func(name, args string) (string, error) {
				res, err := b.invoke(ctx, provider.ToolCall{ID: name, Name: name, Arguments: json.RawMessage(args)}, nil)
				return res.Output, err
			}
			open := func(port int) error {
				_, err := invoke("browser_open", fmt.Sprintf(`{"url":"http://127.0.0.1:%d/"}`, port))
				return err
			}
			if _, err := invoke("browser_open", `{"url":"https://public.example/page"}`); err != nil || page.URL != "https://public.example/page" || page.Dev {
				t.Fatalf("public navigation: %v %+v", err, page)
			}
			refusals := map[string]string{}
			for _, n := range []string{"browser_act", "show_in_browser", "browser_handoff", "computer_act"} {
				out, err := invoke(n, `{"action":"click","ref":"s1e1"}`)
				var refusal struct{ Refused string }
				if err == nil || json.Unmarshal([]byte(out), &refusal) != nil || refusal.Refused != "not_available" {
					t.Fatal(n, out, err)
				}
				refusals[n] = refusal.Refused
			}
			for _, port := range []int{102, 103} {
				if err := open(port); !errors.Is(err, processes.ErrNotOwned) {
					t.Fatal(port, err)
				}
			}
			if opens != 1 || acts != 0 {
				t.Fatal("refused dispatch", opens, acts)
			}
			for _, port := range []int{100, 101} {
				if err := open(port); err != nil {
					t.Fatal(port, err)
				}
				for _, action := range []string{"click", "type"} {
					if _, err := invoke("browser_act", fmt.Sprintf(`{"action":%q,"ref":"s1e1","text":"x"}`, action)); err != nil {
						t.Fatal(port, action, err)
					}
				}
			}
			records = slices.Delete(records, 1, 2)
			if _, err := invoke("browser_act", `{"action":"click","ref":"s1e1"}`); err == nil || acts != 4 {
				t.Fatal("retired listener", acts, err)
			}
			if err := os.WriteFile(filepath.Join(ws, "result.html"), []byte("<p>result</p>"), 0600); err != nil {
				t.Fatal(err)
			}
			out, err := invoke("browser_open", `{"path":"result.html"}`)
			var receipt browser.PageInfo
			if err != nil || json.Unmarshal([]byte(out), &receipt) != nil || receipt.Path != "result.html" || !receipt.Settled || page.HTML != "<p>result</p>" {
				t.Fatal(out, err)
			}
			for _, path := range []string{"../outside.html", "alias.html"} {
				if _, err = invoke("browser_open", fmt.Sprintf(`{"path":%q}`, path)); err == nil || opens != 4 || openers != 0 {
					t.Fatal("escape or person-facing open", opens, openers, err)
				}
			}
			flows = append(flows, map[string]any{"scope": tc.name, "offer": offer, "refused": refusals,
				"page_opens": opens, "local_actions": acts, "user_opens": openers, "result_path": receipt.Path})
		})
	}
	return flows
}
