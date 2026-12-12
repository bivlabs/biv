package rpc

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/protocolschema"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/quota"
	"github.com/bivlabs/biv/core/internal/service"
	"github.com/bivlabs/biv/core/internal/testdata/statefixture"
	p "github.com/bivlabs/biv/core/protocol"
)

type limitsBackend struct {
	viewModel
	reading provider.Quota
}

func (b limitsBackend) ReadQuota(context.Context, provider.Credential) (*provider.Quota, error) {
	return &b.reading, nil
}

func TestRecordedLimits(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	t.Setenv("HOME", t.TempDir())
	at := time.Date(2026, 11, 27, 14, 0, 0, 0, time.FixedZone("fixture", 9*3600))
	reset := at.Add(time.Hour).UTC()
	now := func() time.Time { return at }
	model := viewModel{complete: func(context.Context, func(string) error) (provider.Turn, error) {
		return provider.Turn{Text: "Done."}, nil
	}}
	store := statefixture.Stores(t, t.TempDir())
	feed := new(core.CommitFeed)
	engine, err := core.New(ctx, core.Config{Directory: t.TempDir(), State: store, Clock: now, Credentials: viewCredentials{}, Commits: []*core.CommitFeed{feed}, Backends: map[provider.Name]provider.Backend{
		provider.OpenAI:    limitsBackend{model, provider.Quota{Windows: []provider.QuotaWindow{{Name: "primary", Minutes: 300, UsedPercent: 10}, {Name: "secondary", Minutes: 10080, UsedPercent: 25}}}},
		provider.Anthropic: limitsBackend{model, provider.Quota{Windows: []provider.QuotaWindow{{Name: "five_hour", UsedPercent: 50, ResetAt: reset}}}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	primary := modelroster.Choice{Provider: "anthropic", Auth: "oauth", Model: "claude-fixture"}
	alternate := modelroster.Choice{Provider: "openai", Auth: "oauth", Model: "gpt-fixture"}
	if _, err := engine.Roster.SetSlots(ctx, []modelroster.Slot{{Name: "default", Primary: primary, Fallback: &alternate, SwitchAt: 20, StopAt: 3}}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []provider.Name{provider.OpenAI, provider.Anthropic} {
		if _, err := engine.QueryQuota(ctx, core.QuotaQuery{Provider: id, Auth: provider.OAuth}); err != nil {
			t.Fatal(err)
		}
	}
	ws, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	q, err := core.ParseRequest(core.Request{RequestID: "before", Workspace: ws, Prompt: "Hello.", Mode: "work", ModelSlot: "default", MaxTurns: 2})
	if err != nil {
		t.Fatal(err)
	}
	before, err := engine.Submit(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	for {
		run, signal, err := engine.Status(before.ID)
		if err != nil {
			t.Fatal(err)
		}
		if run.State != core.Running {
			if run.State != core.Completed || run.Request.Provider != provider.Anthropic {
				t.Fatalf("seed turn %s: %s", run.State, run.Error)
			}
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-signal:
		}
	}
	f := newScreens(t)
	view, err := RegisterView(ctx, f.server, engine, feed, present.English, now)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { cancel(); <-view.Done() }()
	threads := service.NewThreads(engine, present.English)
	threads.Policy = nil
	if err := RegisterThreads(f.server, view, threads); err != nil {
		t.Fatal(err)
	}
	stop, err := RegisterModels(ctx, f.server, view, service.Models{Roster: store.Roster, Quota: &service.SubscriptionLimits{Engine: engine, Store: store.Quota, Now: now, Subscriptions: func() (map[string]string, <-chan struct{}) {
		return map[string]string{"openai": "", "anthropic": ""}, nil
	}}})
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	if f.server.methods["quota/usage"] == nil {
		t.Fatal("registered models do not serve plan usage")
	}
	usage, err := core.UsageSpans(ctx, engine, core.UsageSpanQuery{Now: now()})
	if err != nil {
		t.Fatal(err)
	}
	if raw, err := json.Marshal(usage); err != nil || protocolschema.Validate("quota/usage", "result", raw) != nil ||
		protocolschema.Validate("quota/usage", "params", json.RawMessage(`{"days":3}`)) != nil {
		t.Fatalf("quota/usage does not match its schema: %s %v", raw, err)
	}
	left, right := net.Pipe()
	done := make(chan struct{})
	go func() { defer close(done); f.server.connection(ctx, right) }()
	defer func() { left.Close(); <-done }()
	deadline, _ := ctx.Deadline()
	if err := left.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	screen := viewPeer{left, bufio.NewReader(left), done}
	var trace bytes.Buffer
	trace.WriteString("{\"conn\":\"a\",\"event\":\"connect\"}\n")
	record := func(dir, method, kind string, m p.Message) {
		t.Helper()
		data := m.Params
		if kind == "result" {
			data = m.Result
		}
		if err := protocolschema.Validate(method, kind, data); err != nil {
			t.Fatal(method, err)
		}
		m.JSONRPC = "2.0"
		if err := json.NewEncoder(&trace).Encode(map[string]any{"conn": "a", "dir": dir, "msg": m}); err != nil {
			t.Fatal(err)
		}
	}
	var queued []p.Message
	call := func(id, method string, params any) json.RawMessage {
		t.Helper()
		screen.send(t, id, method, params)
		if v, ok := params.(p.InitializeParams); ok {
			v.Credential = "test-credential"
			params = v
		}
		raw, err := json.Marshal(params)
		if err != nil {
			t.Fatal(err)
		}
		record("to_engine", method, "params", p.Message{ID: id, Method: method, Params: raw})
		for {
			m := screen.recv(t)
			if m.Method != "" {
				queued = append(queued, m)
				continue
			}
			if m.ID != id || m.Error != nil {
				t.Fatalf("%s: %v", method, m.Error)
			}
			record("to_screen", method, "result", m)
			return m.Result
		}
	}
	next := func() p.Message {
		var m p.Message
		if len(queued) > 0 {
			m, queued = queued[0], queued[1:]
		} else {
			m = screen.recv(t)
		}
		record("to_screen", m.Method, "params", m)
		return m
	}
	var hello p.InitializeResult
	if err := json.Unmarshal(call("init", "session/initialize", p.InitializeParams{Protocol: p.Version, Client: p.ClientInfo{Name: "Biv", Version: "1"}, Credential: f.token, Features: p.Features}), &hello); err != nil {
		t.Fatal(err)
	}
	var cut p.AttachResult
	if err := json.Unmarshal(call("cut", "session/attach", p.AttachParams{}), &cut); err != nil || cut.Snapshot == nil || len(cut.Snapshot.Quota) != 3 {
		t.Fatal("missing snapshot windows", err)
	}
	var read p.QuotaResult
	if err := json.Unmarshal(call("quota", "quota/read", p.Empty{}), &read); err != nil || len(read.Windows) != 3 || read.Windows[0].RemainingPercent == nil || *read.Windows[0].RemainingPercent != 50 {
		t.Fatal("missing subscription readings", err)
	}
	if _, err := engine.Roster.Choose(ctx, modelroster.ChoiceInput{Ask: modelroster.Ask{Switch: modelroster.SwitchAllow, Scope: "conversation"},
		Key: "allow", Thread: string(before.SessionID)}); err != nil {
		t.Fatal(err)
	}
	if err := engine.Quota.Record(quota.Status{Provider: "anthropic", Auth: "oauth", ObservedAt: at.UTC(), Source: "response", Windows: []quota.Window{{Name: "five_hour", UsedPercent: 97, ResetAt: &reset}}}); err != nil {
		t.Fatal(err)
	}
	if m := next(); m.Method != "quota/updated" {
		t.Fatal(m.Method)
	}
	var result p.TurnResult
	if err := json.Unmarshal(call("turn", "turn/start", p.TurnStartParams{RequestKey: "continue", Thread: p.ThreadID(before.SessionID), Text: "Continue.", Loop: p.LoopRequest{Version: 1, Reads: 2}}), &result); err != nil || result.Turn.Provider != "openai" {
		t.Fatalf("not served by openai: %+v %v", result, err)
	}
	noticed := false
	for {
		m := next()
		if m.Method == "item/completed" {
			var ch p.ItemChanged
			if err := json.Unmarshal(m.Params, &ch); err != nil {
				t.Fatal(err)
			}
			d := ch.Item.Detail
			if d != nil && d.Notice != nil && d.Notice.Kind == "route_switch" {
				if ch.Item.Display.Done != "Claude rests until 15:00; continuing with ChatGPT" {
					t.Fatal(ch.Item.Display)
				}
				noticed = true
			}
		}
		if m.Method == "turn/completed" {
			break
		}
	}
	if !noticed {
		t.Fatal("no completed switch notice")
	}
	trace.WriteString("{\"conn\":\"a\",\"event\":\"disconnect\"}\n")
	data := bytes.ReplaceAll(trace.Bytes(), []byte(before.SessionID), []byte("limits-thread"))
	data = bytes.ReplaceAll(data, []byte(result.Turn.ID), []byte("limits-turn"))
	data = bytes.ReplaceAll(data, []byte(ws), []byte("/work/limits"))
	stamps := regexp.MustCompile(`("(?:created_at|updated_at|started_at|ended_at)":")[^"]+"`)
	data = stamps.ReplaceAll(data, []byte(`${1}2026-11-27T05:00:00Z"`))
	const path = "../../../protocol/testdata/flows/limits.jsonl"
	if os.Getenv("BIV_LIMITS_RECORDING_UPDATE") == "1" {
		if err := os.WriteFile(path, data, 0644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(want, data) {
		t.Fatalf("limits recording differs: %v", err)
	}
}
