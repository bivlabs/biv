//go:build browser_live

package core_test

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/browser"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestFixtureServerProcess(t *testing.T) {
	args := flag.Args()
	if len(args) != 2 || args[0] != "biv-core-dev-fixture" {
		return
	}
	listener, err := net.Listen("tcp", "127.0.0.1:"+args[1])
	if err != nil {
		t.Fatal(err)
	}
	fmt.Println("ready")
	_ = http.Serve(listener, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		io.WriteString(w, `<!doctype html><html><head><title>Run's app</title></head><body><p id="s">Clicked 0</p>
<button style="color:#bbb;background:#fff;border:1px solid #bbb" onclick="document.getElementById('s').textContent='Clicked 1'; console.error('clicked')">Add one</button>
<div style="position:relative;width:200px;height:40px"><button>Hidden</button><div role="dialog" aria-label="Promo" style="position:absolute;inset:0"></div></div></body></html>`)
	}))
}

func waitForOutput(ctx context.Context, engine *core.Engine, id, text string) error {
	var after uint64
	for {
		view, changed, err := engine.Processes.EventBatch(id, after)
		if err != nil {
			return err
		}
		for _, event := range view.Events {
			after = event.Sequence
			if event.Stream == "stdout" && strings.Contains(string(event.Data), text) {
				return nil
			}
		}
		if view.Process.State != "running" {
			return fmt.Errorf("the dev server ended: %+v", view.Process)
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func freeLoopbackPort(t *testing.T) int {
	t.Helper()
	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := free.Addr().(*net.TCPAddr).Port
	if err := free.Close(); err != nil {
		t.Fatal(err)
	}
	return port
}

func startFixtureServer(id string, port int) (provider.ToolCall, error) {
	argv, err := json.Marshal([]string{os.Args[0], "-test.run=^TestFixtureServerProcess$", "--", "biv-core-dev-fixture", fmt.Sprint(port)})
	if err != nil {
		return provider.ToolCall{}, err
	}
	return provider.ToolCall{ID: id, Name: "process_start",
		Arguments: json.RawMessage(`{"request_id":"dev","argv":` + string(argv) + `,"timeout_seconds":120}`)}, nil
}

func fixtureServerReady(ctx context.Context, engine *core.Engine, result provider.Message) (string, error) {
	var record struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(result.Content), &record); err != nil || record.ID == "" {
		return "", fmt.Errorf("process_start result %q: %v", result.Content, err)
	}
	return record.ID, waitForOutput(ctx, engine, record.ID, "ready")
}

func TestDevServerPageOpensForTheRunsOwnProcessOnly(t *testing.T) {
	executable := os.Getenv("BIV_CORE_TEST_CHROMIUM")
	if executable == "" {
		t.Fatal("BIV_CORE_TEST_CHROMIUM must select the actual test browser")
	}
	port := freeLoopbackPort(t)
	foreign := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(foreign.Close)
	input := request(t)
	input.AllowExec, input.MaxTurns, input.Timeout = true, 6, 120
	input.Browser = &browser.Policy{Caller: "fixture", Modes: []string{"dev"}, MaxReads: 4, Priority: "background"}
	var engine *core.Engine
	var processID string
	results := func(in provider.Input) map[string]provider.Message {
		out := map[string]provider.Message{}
		for _, message := range in.Messages {
			if message.Role == provider.ToolRole {
				out[message.ToolCallID] = message
			}
		}
		return out
	}
	turn := 0
	engine = budgetEngine(t, backend{func(ctx context.Context, in provider.Input) (provider.Turn, error) {
		turn++
		seen := results(in)
		call := func(id, name, arguments string) provider.ToolCall {
			return provider.ToolCall{ID: id, Name: name, Arguments: json.RawMessage(arguments)}
		}
		switch turn {
		case 1:
			start, err := startFixtureServer("start", port)
			return provider.Turn{ToolCalls: []provider.ToolCall{start}}, err
		case 2:
			id, err := fixtureServerReady(ctx, engine, seen["start"])
			if err != nil {
				return provider.Turn{}, err
			}
			processID = id
			return provider.Turn{ToolCalls: []provider.ToolCall{
				call("foreign", "browser_open", `{"url":"`+foreign.URL+`/"}`),
				call("open", "browser_open", fmt.Sprintf(`{"url":"http://127.0.0.1:%d/"}`, port)),
				call("tree", "browser_snapshot", `{}`),
			}}, nil
		case 3:
			if !seen["foreign"].IsError || !strings.Contains(seen["foreign"].Content, "not held by a process this work started") {
				return provider.Turn{}, fmt.Errorf("a port held by another process opened: %+v", seen["foreign"])
			}
			if seen["open"].IsError || seen["tree"].IsError {
				return provider.Turn{}, fmt.Errorf("the run's own server did not open: %s %s", seen["open"].Content, seen["tree"].Content)
			}
			var tree browser.Snapshot
			if err := json.Unmarshal([]byte(seen["tree"].Content), &tree); err != nil {
				return provider.Turn{}, err
			}
			refOf := func(element string) string {
				for line := range strings.SplitSeq(tree.Tree, "\n") {
					if _, after, ok := strings.Cut(line, element+` [ref=`); ok {
						return strings.TrimSuffix(after, "]")
					}
				}
				return ""
			}
			ref := refOf(`button "Add one"`)
			return provider.Turn{ToolCalls: []provider.ToolCall{
				call("shot", "browser_screenshot", `{"kind":"element","ref":"`+ref+`"}`),
				call("contrast", "browser_contrast", `{"refs":["`+ref+`"]}`),
				call("layout", "browser_layout", `{"refs":["`+refOf(`button "Hidden"`)+`","`+refOf(`dialog "Promo"`)+`"]}`),
				call("covered", "browser_act", `{"action":"click","ref":"`+refOf(`button "Hidden"`)+`"}`),
				call("click", "browser_act", `{"action":"click","ref":"`+ref+`"}`),
				call("console", "browser_console", `{}`),
			}}, nil
		default:
			if !seen["covered"].IsError || !strings.Contains(seen["covered"].Content, "is covered at") ||
				seen["shot"].IsError || seen["contrast"].IsError || seen["layout"].IsError {
				return provider.Turn{}, fmt.Errorf("covered %s shot %s contrast %s", seen["covered"].Content, seen["shot"].Content, seen["contrast"].Content)
			}
			if seen["click"].IsError || !strings.Contains(seen["click"].Content, `\"Clicked 1\"`) ||
				seen["console"].IsError || !strings.Contains(seen["console"].Content, `"text":"clicked"`) {
				return provider.Turn{}, fmt.Errorf("act %s console %s", seen["click"].Content, seen["console"].Content)
			}
			return provider.Turn{Text: "Clicked through the app."}, nil
		}
	}})
	if err := engine.Browser.Configure(browser.Config{Executable: executable}); err != nil {
		t.Fatal(err)
	}
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, run.ID); final.State != core.Completed {
		t.Fatalf("run %+v", final)
	}
	open := runEvent(t, engine, run.ID, func(e core.Event) bool {
		return e.BrowserAction != nil && e.BrowserAction.Action == "open" && e.BrowserAction.Error == ""
	})
	server := open.BrowserAction.Server
	if server == nil || server.Port != port || server.ProcessID != processID || server.PID == 0 || server.RunID != string(run.ID) ||
		open.BrowserAction.Page == nil || open.BrowserAction.Page.Mode != "dev" {
		t.Fatalf("open record %+v server %+v", open.BrowserAction, server)
	}
	act := runEvent(t, engine, run.ID, func(e core.Event) bool { return e.BrowserAction != nil && e.BrowserAction.Act != nil })
	if act.BrowserAction.Act.Generation != 2 || len(act.BrowserAction.Act.SHA256) != 64 {
		t.Fatalf("act record %+v", act.BrowserAction.Act)
	}
	addOne := browser.Target{Role: "button", Name: "Add one"}
	if target := act.BrowserAction.Target; target == nil || *target != addOne || act.BrowserAction.CoveredBy != nil {
		t.Fatalf("the click record names %+v covered by %+v", target, act.BrowserAction.CoveredBy)
	}
	covered := runEvent(t, engine, run.ID, func(e core.Event) bool {
		return e.BrowserAction != nil && e.BrowserAction.Action == "act" && e.BrowserAction.Error != ""
	})
	if target, cover := covered.BrowserAction.Target, covered.BrowserAction.CoveredBy; target == nil || cover == nil ||
		*target != (browser.Target{Role: "button", Name: "Hidden"}) || *cover != (browser.Target{Role: "dialog", Name: "Promo"}) {
		t.Fatalf("the refused click names %+v covered by %+v", target, cover)
	}
	shot := runEvent(t, engine, run.ID, func(e core.Event) bool { return e.BrowserAction != nil && e.BrowserAction.Screenshot != nil })
	if target := shot.BrowserAction.Target; target == nil || *target != addOne {
		t.Fatalf("the element screenshot names %+v", target)
	}
	contrast := runEvent(t, engine, run.ID, func(e core.Event) bool { return e.BrowserAction != nil && e.BrowserAction.Contrast != nil })
	if items := contrast.BrowserAction.Contrast.Items; len(items) != 1 || items[0].Kind != "failing" ||
		items[0].Target == nil || *items[0].Target != addOne {
		t.Fatalf("the contrast record items %+v", items)
	}
	layout := runEvent(t, engine, run.ID, func(e core.Event) bool { return e.BrowserAction != nil && e.BrowserAction.Layout != nil })
	named := map[browser.Target]bool{}
	for _, item := range layout.BrowserAction.Layout.Items {
		if item.Kind == "overlap" && item.Target != nil && item.Other != nil {
			named[*item.Target], named[*item.Other] = true, true
		}
	}
	if !named[browser.Target{Role: "button", Name: "Hidden"}] || !named[browser.Target{Role: "dialog", Name: "Promo"}] {
		t.Fatalf("the layout record items %+v", layout.BrowserAction.Layout.Items)
	}
	data, err := json.Marshal(act.BrowserAction)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("ACT_RECORD %s", data)
	t.Logf("DEV_SERVER_OK port=%d process=%s pid=%d", port, server.ProcessID, server.PID)
}

func TestDevPageOpenSettlesOnTheRunsServer(t *testing.T) {
	executable := os.Getenv("BIV_CORE_TEST_CHROMIUM")
	if executable == "" {
		t.Fatal("BIV_CORE_TEST_CHROMIUM must select the actual test browser")
	}
	port := freeLoopbackPort(t)
	page := fmt.Sprintf("http://127.0.0.1:%d/index.html", port)
	input := request(t)
	input.AllowExec, input.MaxTurns, input.Timeout = true, 4, 120
	input.Browser = &browser.Policy{Caller: "fixture", Modes: []string{"dev"}, MaxReads: 4, Priority: "background"}
	var engine *core.Engine
	opened := make(chan provider.Message, 1)
	turn := 0
	engine = budgetEngine(t, backend{func(ctx context.Context, in provider.Input) (provider.Turn, error) {
		turn++
		results := map[string]provider.Message{}
		for _, message := range in.Messages {
			if message.Role == provider.ToolRole {
				results[message.ToolCallID] = message
			}
		}
		switch turn {
		case 1:
			start, err := startFixtureServer("start", port)
			return provider.Turn{ToolCalls: []provider.ToolCall{start}}, err
		case 2:
			if _, err := fixtureServerReady(ctx, engine, results["start"]); err != nil {
				return provider.Turn{}, err
			}
			return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "open", Name: "browser_open",
				Arguments: json.RawMessage(`{"url":"` + page + `"}`)}}}, nil
		default:
			opened <- results["open"]
			return provider.Turn{Text: "Opened the page."}, nil
		}
	}})
	if err := engine.Browser.Configure(browser.Config{Executable: executable}); err != nil {
		t.Fatal(err)
	}
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	wait, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	select {
	case result := <-opened:
		if result.IsError {
			t.Fatalf("browser_open failed: %s", result.Content)
		}
	case <-wait.Done():
		t.Fatal("browser_open never returned")
	}
	if final := completed(t, engine, run.ID); final.State != core.Completed {
		t.Fatalf("run %+v", final)
	}
	open := runEvent(t, engine, run.ID, func(e core.Event) bool {
		return e.BrowserAction != nil && e.BrowserAction.Action == "open"
	}).BrowserAction
	if open.Error != "" || open.Server == nil || open.Page == nil || !open.Page.Settled ||
		open.Page.URL != page || open.Page.Title != "Run's app" {
		t.Fatalf("open record error %q server %+v page %+v", open.Error, open.Server, open.Page)
	}
	t.Logf("DEV_OPEN_SETTLED url=%s elapsed_ms=%d", open.Page.URL, open.ElapsedMS)
}
