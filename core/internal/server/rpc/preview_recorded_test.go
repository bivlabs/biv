package rpc

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/browser"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/processes"
	"github.com/bivlabs/biv/core/internal/protocolschema"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/service"
	"github.com/bivlabs/biv/core/internal/testdata/activefixture"
	p "github.com/bivlabs/biv/core/protocol"
)

func TestPreviewPageWorker(t *testing.T) {
	if os.Args[len(os.Args)-1] != "preview-page-worker" {
		return
	}
	file, err := os.Create("result.png")
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(file, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	fmt.Printf("http://%s/page\n", l.Addr())
	t.Fatal(http.Serve(l, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "Fixture page") })))
}

func TestRecordedPreview(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	ws, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "README.md"), []byte("Preview fixtures.\n"), 0600); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	var engine *core.Engine
	var process processes.Record
	var address string
	ready, finish := make(chan struct{}), make(chan struct{})
	defer close(finish)
	step := 0
	model := viewModel{complete: func(ctx context.Context, _ func(string) error) (provider.Turn, error) {
		step++
		call := func(id, name string, args any) provider.ToolCall {
			raw, _ := json.Marshal(args)
			return provider.ToolCall{ID: id, Name: name, Arguments: raw}
		}
		switch step {
		case 1:
			return provider.Turn{ToolCalls: []provider.ToolCall{
				call("brief", "set_brief", map[string]any{"kind": "change", "scale": "small_change", "goal": "Prepare previews", "for_whom": "owner", "done_when": []string{"Show the page and picture"}, "files_estimate": 2}),
				call("serve", "process_start", processes.Start{RequestID: "serve", Argv: []string{exe, "-test.run=^TestPreviewPageWorker$", "--", "preview-page-worker"}, Timeout: 30}),
			}}, nil
		case 2:
			records := engine.Processes.List()
			if len(records) != 1 {
				return provider.Turn{}, fmt.Errorf("expected one dev server, got %d", len(records))
			}
			process = records[0]
			for {
				v, changed, err := engine.Processes.Snapshot(process.ID, 0)
				if err != nil {
					return provider.Turn{}, err
				}
				for _, e := range v.Events {
					if e.Stream == "stdout" && strings.HasPrefix(string(e.Data), "http://") {
						address = strings.TrimSpace(string(e.Data))
						break
					}
				}
				if address != "" {
					break
				}
				if v.Process.State != processes.Running {
					return provider.Turn{}, fmt.Errorf("server ended: %+v", v)
				}
				select {
				case <-ctx.Done():
					return provider.Turn{}, ctx.Err()
				case <-changed:
				}
			}
			return provider.Turn{ToolCalls: []provider.ToolCall{
				call("picture", "read_file", map[string]string{"path": "result.png"}),
				call("page", "process_read", map[string]any{"id": process.ID, "after": 1}),
				call("script", "write_file", map[string]string{"path": "result.command", "content": "echo refused"}),
			}}, nil
		case 3:
			close(ready)
			select {
			case <-finish:
			case <-ctx.Done():
				return provider.Turn{}, ctx.Err()
			}
		}
		return provider.Turn{Text: "Done."}, nil
	}}
	feed := new(core.CommitFeed)
	engine, err = activefixture.New(t, ctx, core.Config{Directory: t.TempDir(), Credentials: viewCredentials{}, Commits: []*core.CommitFeed{feed}, Backends: map[provider.Name]provider.Backend{provider.OpenAI: model}})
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
	req, err := core.ParseRequest(core.Request{RequestID: "preview", Workspace: ws, ExecutionPath: new("/usr/bin:/bin"), Prompt: "Prepare previews.", Provider: provider.OpenAI, Auth: provider.OAuth, Model: "fixture", Mode: "work", AllowExec: true, AllowWrite: true, MaxTurns: 8, Timeout: 18, Loop: core.LoopRequest{Version: 1}})
	if err != nil {
		t.Fatal(err)
	}
	run, err := engine.Submit(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	for {
		state, changed, err := engine.Status(run.ID)
		if err != nil || state.State != core.Running {
			_, events, _, _ := engine.Snapshot(run.ID, 0)
			for _, e := range events {
				if e.Message != nil && e.Message.Role == provider.ToolRole {
					t.Log(e.Message.ToolCallID, e.Message.Content)
				}
			}
			t.Fatalf("turn stopped before previews: %v %s %s", err, state.State, state.Error)
		}
		select {
		case <-ready:
			goto read
		case <-changed:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
read:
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
	var cut p.AttachResult
	m = request("attach", "session/attach", p.AttachParams{})
	if err := json.Unmarshal(m.Result, &cut); err != nil || cut.Snapshot == nil || len(cut.Snapshot.Running) != 1 || cut.Snapshot.Running[0].ID != p.TurnID(run.ID) {
		t.Fatalf("expected running preview turn in attach snapshot: %v, %s", err, m.Result)
	}
	var history p.ThreadReadResult
	m = request("history", "thread/read", p.ThreadReadParams{Thread: p.ThreadID(run.SessionID)})
	if err := json.Unmarshal(m.Result, &history); err != nil || len(history.Turns) != 1 {
		t.Fatal(err, m.Error)
	}
	items := map[string]p.Item{}
	for _, i := range history.Turns[0].Items {
		if i.Detail != nil {
			items[i.Detail.Tool] = i
		}
	}
	for _, tc := range []struct{ tool, kind string }{{"read_file", "image"}, {"process_read", "page"}, {"write_file", ""}} {
		i := items[tc.tool]
		if i.ID == "" || i.State != p.ItemCompleted || tc.kind != "" && (i.Open == nil || i.Open.Kind != tc.kind) || tc.kind == "" && i.Open != nil {
			t.Fatalf("unexpected %s: %+v detail %+v", tc.tool, i, i.Detail)
		}
		m = request(tc.tool, "preview/open", p.PreviewOpenParams{Item: i.ID})
		if tc.kind == "" {
			if m.Error == nil || m.Error.Code != p.CodeInvalidParams || m.Error.Data == nil || m.Error.Data.Display == nil || present.CheckDisplay(*m.Error.Data.Display) != nil {
				t.Fatal("missing plain refusal", m.Error)
			}
			continue
		}
		if m.Error != nil {
			t.Fatal(m.Error)
		}
		var target browser.Preview
		select {
		case target = <-opened:
		case <-ctx.Done():
			t.Fatal("preview succeeded without navigating the window")
		}
		if tc.kind == "image" {
			data, err := os.ReadFile(filepath.Join(ws, "result.png"))
			if err != nil || target.MediaType != "image/png" || !bytes.Equal(target.Data, data) {
				t.Fatal("wrong image", err)
			}
		} else if target.URL != address {
			t.Fatal("wrong page", target.URL, address)
		}
	}
	for _, extra := range []string{"url", "path"} {
		wire.send(t, extra, "preview/open", map[string]any{"item": items["read_file"].ID, extra: address})
		if m := wire.recv(t); m.Error == nil || m.Error.Code != p.CodeInvalidParams {
			t.Fatal("accepted target parameter", extra)
		}
	}
	if len(opened) != 0 {
		t.Fatal("refused item reached window")
	}
	trace.WriteString("{\"conn\":\"a\",\"event\":\"disconnect\"}\n")
	aliases := strings.NewReplacer(string(run.ID), "preview-turn", string(run.SessionID), "preview-thread", ws, "/work/preview", process.ID, "preview-process", exe, "/fixture/dev-server", `\"pid\":`+strconv.Itoa(process.PID), `\"pid\":1234`, base64.StdEncoding.EncodeToString([]byte(address+"\n")), base64.StdEncoding.EncodeToString([]byte("http://127.0.0.1:8000/page\n")), address, "http://127.0.0.1:8000/page")
	data := aliases.Replace(trace.String())
	data = regexp.MustCompile(`\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(?:\.\d+)?Z`).ReplaceAllString(data, "2026-11-28T12:00:00Z")
	const path = "../../../protocol/testdata/flows/preview.jsonl"
	if os.Getenv("BIV_PREVIEW_RECORDING_UPDATE") == "1" {
		if err := os.WriteFile(path, []byte(data), 0644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil || string(want) != data {
		t.Fatalf("preview trace differs: %v\n%s", err, data)
	}
}
