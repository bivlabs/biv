package rpc

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/browser"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/protocolschema"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/service"
	"github.com/bivlabs/biv/core/internal/testdata/activefixture"
	p "github.com/bivlabs/biv/core/protocol"
)

func TestRecordedResultCardOpensThePage(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	ws, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "README.md"), []byte("Card fixture.\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var picture bytes.Buffer
	if err := png.Encode(&picture, image.NewGray(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "shot.png"), picture.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	step := 0
	model := viewModel{complete: func(context.Context, func(string) error) (provider.Turn, error) {
		step++
		call := func(id, name string, args any) provider.ToolCall {
			raw, _ := json.Marshal(args)
			return provider.ToolCall{ID: id, Name: name, Arguments: raw}
		}
		switch step {
		case 1:
			return provider.Turn{ToolCalls: []provider.ToolCall{
				call("brief", "set_brief", map[string]any{"kind": "change", "scale": "small_change", "goal": "Add a todo page", "for_whom": "owner", "done_when": []string{"The page opens"}, "files_estimate": 1}),
			}}, nil
		case 2:
			return provider.Turn{ToolCalls: []provider.ToolCall{
				call("page", "write_file", map[string]string{"path": "index.html", "content": "<!doctype html><title>Todo</title><p>Todo</p>\n"}),
			}}, nil
		case 3:
			return provider.Turn{ToolCalls: []provider.ToolCall{call("look", "read_file", map[string]string{"path": "shot.png"})}}, nil
		}
		return provider.Turn{Text: "Done."}, nil
	}}
	feed := new(core.CommitFeed)
	engine, err := activefixture.New(t, ctx, core.Config{Directory: t.TempDir(), Credentials: viewCredentials{}, Commits: []*core.CommitFeed{feed}, Backends: map[provider.Name]provider.Backend{provider.OpenAI: model}})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		cancel()
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	}()
	if err := engine.Browser.Configure(browser.Config{Executable: exe}); err != nil {
		t.Fatal(err)
	}
	threads := service.NewThreads(engine, present.English)
	opened := make(chan browser.Preview, 2)
	threads.PreviewWindow = func(ctx context.Context, workspace, run string, target browser.Preview) error {
		if workspace != ws || run == "" {
			return fmt.Errorf("wrong window")
		}
		select {
		case opened <- target:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	req, err := core.ParseRequest(core.Request{RequestID: "card", Workspace: ws, ExecutionPath: new("/usr/bin:/bin"), Prompt: "Add a todo page.", Provider: provider.OpenAI, Auth: provider.OAuth, Model: "fixture", Mode: "work", AllowWrite: true, MaxTurns: 8, Timeout: 18, Loop: core.LoopRequest{Version: 1}})
	if err != nil {
		t.Fatal(err)
	}
	run, err := engine.Submit(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	for {
		state, changed, err := engine.Status(run.ID)
		if err != nil {
			t.Fatal(err)
		}
		if state.State == core.Completed {
			break
		}
		if state.State == core.Failed || state.State == core.Cancelled {
			t.Fatalf("turn ended %s: %s", state.State, state.Error)
		}
		select {
		case <-changed:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	f := newScreens(t)
	op, err := f.server.store.Authenticate(f.token)
	if err != nil {
		t.Fatal(err)
	}
	client, err := f.server.store.SetupClient(op, "screen")
	if err != nil {
		t.Fatal(err)
	}
	if err := RegisterPreview(f.server, threads); err != nil {
		t.Fatal(err)
	}
	view, err := RegisterView(ctx, f.server, engine, feed, present.English, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { cancel(); <-view.Done() }()
	if err := RegisterThreads(f.server, view, threads); err != nil {
		t.Fatal(err)
	}
	left, right := net.Pipe()
	done := make(chan struct{})
	go func() { defer close(done); f.server.connection(ctx, right) }()
	defer func() { left.Close(); <-done }()
	deadline, _ := ctx.Deadline()
	if err := left.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	wire := viewPeer{left, bufio.NewReader(left), done}
	var trace bytes.Buffer
	trace.WriteString("{\"conn\":\"a\",\"event\":\"connect\"}\n")
	record := func(dir string, m p.Message) {
		m.JSONRPC = "2.0"
		if err := json.NewEncoder(&trace).Encode(map[string]any{"conn": "a", "dir": dir, "msg": m}); err != nil {
			t.Fatal(err)
		}
	}
	request := func(id, method string, q any) p.Message {
		t.Helper()
		wire.send(t, id, method, q)
		if init, ok := q.(p.InitializeParams); ok {
			init.Credential = "test-credential"
			q = init
		}
		raw, _ := json.Marshal(q)
		record("to_engine", p.Message{ID: id, Method: method, Params: raw})
		m := wire.recv(t)
		if m.ID != id {
			t.Fatalf("unexpected reply %+v", m)
		}
		kind, body := "result", m.Result
		if m.Error != nil {
			kind = "error"
			body, _ = json.Marshal(m.Error)
		}
		if err := protocolschema.Validate(method, kind, body); err != nil {
			t.Fatal(method, err)
		}
		record("to_screen", m)
		return m
	}
	var hello p.InitializeResult
	m := request("init", "session/initialize", p.InitializeParams{Protocol: p.Version, Credential: client.Task.Token, Client: p.ClientInfo{Name: "Biv", Version: "1"}, Features: p.Features})
	if json.Unmarshal(m.Result, &hello) != nil {
		t.Fatal("initialize failed", m.Error)
	}
	request("attach", "session/attach", p.AttachParams{})
	var history p.ThreadReadResult
	m = request("history", "thread/read", p.ThreadReadParams{Thread: p.ThreadID(run.SessionID)})
	if err := json.Unmarshal(m.Result, &history); err != nil || len(history.Turns) != 1 {
		t.Fatal(err, m.Error)
	}
	var write, look, card p.Item
	for _, i := range history.Turns[0].Items {
		switch {
		case i.Detail != nil && i.Detail.Tool == "write_file":
			write = i
		case i.Detail != nil && i.Detail.Tool == "read_file":
			look = i
		case i.Kind == p.ItemEvidence:
			card = i
		}
	}
	if look.Open == nil || look.Open.Kind != "image" {
		t.Fatalf("the picture Biv read does not open on its own: %+v", look)
	}
	for _, tc := range []struct {
		id   string
		item p.Item
	}{{"open-step", write}, {"open-card", card}} {
		if tc.item.ID == "" || tc.item.Open == nil || tc.item.Open.Kind != "page" {
			t.Fatalf("%s: not a page to open: %+v", tc.id, tc.item)
		}
		if m := request(tc.id, "preview/open", p.PreviewOpenParams{Item: tc.item.ID}); m.Error != nil {
			t.Fatal(tc.id, m.Error)
		}
		select {
		case target := <-opened:
			if target.Page != filepath.Join(ws, "index.html") || target.URL != "" || target.MediaType != "" || target.Data != nil {
				t.Fatalf("%s opened %+v", tc.id, target)
			}
		case <-ctx.Done():
			t.Fatal(tc.id, "succeeded without navigating the window")
		}
	}
	trace.WriteString("{\"conn\":\"a\",\"event\":\"disconnect\"}\n")
	aliases := strings.NewReplacer(string(run.ID), "card-turn", string(run.SessionID), "card-thread", ws, "/work/card")
	data := aliases.Replace(trace.String())
	data = regexp.MustCompile(`\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(?:\.\d+)?Z`).ReplaceAllString(data, "2026-11-28T12:00:00Z")
	const path = "../../../protocol/testdata/flows/preview-card.jsonl"
	if os.Getenv("BIV_PREVIEW_RECORDING_UPDATE") == "1" {
		if err := os.WriteFile(path, []byte(data), 0644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil || string(want) != data {
		t.Fatalf("result card trace differs: %v\n%s", err, data)
	}
}
