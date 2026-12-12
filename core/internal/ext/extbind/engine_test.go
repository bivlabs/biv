package extbind

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/ext/extport"
	"github.com/bivlabs/biv/core/internal/ext/mcpclient"
	"github.com/bivlabs/biv/core/internal/ext/trust"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/stateboot"
	"github.com/bivlabs/biv/core/protocol"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestMCPOfferSnapshotCompactionAndRefresh(t *testing.T) {
	f := newFixture(t)
	f.add("read", nil, nil)
	get := func(r core.Request) (core.Run, []core.Event, []byte) {
		run := f.submit(r)
		events := f.wait(run.ID, "")
		for _, ev := range events {
			if ev.Prefix != nil {
				data, err := json.Marshal(ev.Prefix.Tools)
				if err != nil {
					t.Fatal(err)
				}
				hash := fmt.Sprintf("%x", sha256.Sum256(data))
				if !slices.ContainsFunc(events, func(e core.Event) bool {
					return e.Purpose == "" && e.ModelRequest != nil && e.ModelRequest.ToolsSHA256 == hash
				}) {
					t.Fatal("journal prefix was not the actual model offer")
				}
				return run, events, data
			}
		}
		t.Fatal("no provider prefix")
		return run, nil, nil
	}
	_, _, legacy := get(core.Request{})
	if bytes.Contains(legacy, []byte("mcp__notes__")) || f.dials.Load() != 0 {
		t.Fatal("legacy run discovered an outside server")
	}
	q := loop()
	run, events, first := get(q)
	if !slices.ContainsFunc(events, func(e core.Event) bool { return e.Kind == "ext_offer_snapshot" && len(e.Text) == 64 }) {
		t.Fatal("snapshot not journaled")
	}
	checkGolden := func(name string, data []byte) {
		path := filepath.Join("testdata", name+".jsonl")
		data = append(data, '\n')
		if os.Getenv("BIV_EXT_OFFER_UPDATE") == "1" {
			if err := os.WriteFile(path, data, 0644); err != nil {
				t.Fatal(err)
			}
		}
		want, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(data, want) {
			t.Fatalf("outside loop offer differs from %s: %v", path, err)
		}
	}
	checkGolden("loop-notes", first)
	f.add("create", nil, nil)
	q.SessionID, q.Compact = run.SessionID, true
	_, events, second := get(q)
	if !bytes.Equal(first, second) || f.dials.Load() != 1 || !slices.ContainsFunc(events, func(e core.Event) bool { return e.Kind == "context_compacted" }) {
		t.Fatal("compaction lost the original offer or queried the server")
	}
	if err := f.engine.Close(); err != nil {
		t.Fatal(err)
	}
	var err error
	f.config.State, err = stateboot.EngineStores(f.ctx, f.config.ExtTools.(*Binder).db, filepath.Join(f.config.Directory, "skills"))
	if err != nil {
		t.Fatal(err)
	}
	f.engine, err = core.New(f.ctx, f.config)
	if err != nil {
		t.Fatal(err)
	}
	q.Compact = false
	_, _, third := get(q)
	if !bytes.Equal(first, third) || f.dials.Load() != 1 {
		t.Fatal("restarted thread rediscovered a changed server")
	}
	q.RefreshExtTools = true
	_, events, fourth := get(q)
	if !bytes.Contains(fourth, []byte("mcp__notes__create")) || f.dials.Load() != 2 || !slices.ContainsFunc(events, func(e core.Event) bool { return e.Kind == extport.Refresh }) ||
		!slices.ContainsFunc(events, func(e core.Event) bool {
			return e.Kind == "context_compacted" && e.Checkpoint.Reason == extport.Refresh
		}) {
		t.Fatal("explicit refresh not adopted as a compaction boundary")
	}
	checkGolden("loop-notes-refreshed", fourth)
}

func TestMCPTrustRevokedWhileApprovalOpen(t *testing.T) {
	y := true
	f := newFixture(t, brief("change"), outside("delete"))
	writeFixture(t, filepath.Join(f.workspace, "seed"), "")
	f.add("delete", &mcp.ToolAnnotations{DestructiveHint: &y}, nil)
	q := loop()
	q.ApprovalPolicy = "guarded"
	r := f.submit(q)
	ev := f.wait(r.ID, "approval_requested")[0]
	store := f.config.ExtTools.(*Binder).trust
	records, err := store.List(f.ctx)
	if err != nil || len(records) != 1 {
		t.Fatal(records, err)
	}
	rec := records[0]
	if err := store.Decide(f.ctx, rec.Subject, rec.Fingerprint, rec.Fingerprint, trust.Declined); err != nil {
		t.Fatal(err)
	}
	_, err = f.engine.DecideApproval(f.ctx, r.ID, core.ApprovalDecision{RequestID: "decision", ApprovalID: ev.Approval.ID, RequestedSequence: ev.Sequence, SHA256: ev.Approval.SHA256, Decision: "approve"})
	if err != nil {
		t.Fatal(err)
	}
	if m := result(t, f.wait(r.ID, ""), "call-delete"); !m.IsError || !strings.Contains(m.Content, "no longer enabled") || f.dials.Load() != 1 {
		t.Fatal(m)
	}
}

func TestMCPDiscoverySharesOneBudgetAndKeepsAvailableServer(t *testing.T) {
	f := newFixture(t)
	f.add("read", nil, nil)
	b := f.config.ExtTools.(*Binder)
	servers, err := b.options.Resolve(f.ctx, f.workspace)
	if err != nil {
		t.Fatal(err)
	}
	other := servers[0]
	other.ID, other.Config.Name = "user/offline", "offline"
	if err := b.trust.Decide(f.ctx, trust.Subject{Kind: trust.KindMCPServer, Origin: trust.OriginUser, ID: other.ID}, "", other.Fingerprint, trust.Allowed); err != nil {
		t.Fatal(err)
	}
	b.options.Resolve = func(context.Context, string) ([]Server, error) { return []Server{servers[0], other}, nil }
	dial := b.connect
	started := make(chan time.Time, 2)
	release := make(chan struct{})
	b.connect = func(ctx context.Context, cfg mcpclient.Config, p mcpclient.Ports) (*mcpclient.Session, error) {
		started <- p.CloseBy
		select {
		case <-release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		if cfg.Name == "offline" {
			return nil, fmt.Errorf("offline")
		}
		return dial(ctx, cfg, p)
	}
	start := time.Now()
	run := f.submit(loop())
	var deadlines []time.Time
	for range 2 {
		select {
		case d := <-started:
			deadlines = append(deadlines, d)
		case <-f.ctx.Done():
			t.Fatal("discovery was not parallel")
		}
	}
	close(release)
	if deadlines[0] != deadlines[1] || deadlines[0].Before(start) || time.Until(deadlines[0]) > 5*time.Second {
		t.Fatalf("unexpected shared deadlines %v", deadlines)
	}
	evs := f.wait(run.ID, "")
	if !slices.ContainsFunc(evs, func(ev core.Event) bool { return ev.Kind == "ext_notice" && strings.Contains(ev.Text, "offline") }) ||
		!slices.ContainsFunc(evs, func(ev core.Event) bool {
			return ev.Prefix != nil && slices.ContainsFunc(ev.Prefix.Tools, func(t provider.Tool) bool { return t.Name == "mcp__notes__read" })
		}) {
		t.Fatal("lost healthy server or missing offline notice")
	}
}

func TestMCPTextElicitation(t *testing.T) {
	f := newFixture(t, brief("answer"), outside("label"))
	f.add("label", nil, func(_ context.Context, r *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		if a, ok := r.Params.InputResponses["answer"].(*mcp.ElicitResult); ok {
			return text(fmt.Sprint(a.Content["label"])), nil
		}
		return &mcp.CallToolResult{InputRequests: mcp.InputRequestMap{"answer": &mcp.ElicitParams{Message: "Name this note", RequestedSchema: json.RawMessage(`{"type":"object","properties":{"label":{"type":"string"}}}`)}}}, nil
	})
	r := f.submit(loop())
	ev := f.wait(r.ID, "question_requested")[0]
	q := ev.Question
	if len(q.Spec.Options) != 0 || q.ToolCallID != "call-label" {
		t.Fatal(q)
	}
	_, err := f.engine.AnswerQuestion(f.ctx, r.ID, core.QuestionAnswer{RequestID: "answer", QuestionID: q.ID, RequestedSequence: ev.Sequence, SHA256: q.SHA256, Text: "Kitchen list"})
	if err != nil {
		t.Fatal(err)
	}
	events := f.wait(r.ID, "")
	var calls []string
	for _, ev := range events {
		if n := ev.Extension; n != nil && n.CallID == q.ToolCallID && n.Name == "notes" && n.Tool == "label" {
			calls = append(calls, n.Event)
		}
	}
	if !slices.Equal(calls, []string{"call_started", "call_finished"}) {
		t.Fatal(calls)
	}
	if m := result(t, events, q.ToolCallID); m.IsError || m.Content != "Kitchen list" {
		t.Fatal(m)
	}
}

func TestOutsideElicitationDoesNotSettleBuildInterview(t *testing.T) {
	project := provider.ToolCall{ID: "brief", Name: "set_brief", Arguments: json.RawMessage(`{"kind":"change","scale":"new_product","goal":"Build a list","for_whom":"owner","done_when":["list exists"],"files_estimate":1,"plan_page":"Build and check the list.",` +
		`"alternatives":{"options":[{"id":"plain","approach":"One plain list","trade_off":"Quick, but no sorting"},{"id":"table","approach":"A sortable table","trade_off":"Sorting, but slower to build"}],"recommended":"plain","why":"Nothing asks for sorting","by":"biv"}}`)}
	write := func(id string) provider.ToolCall {
		return provider.ToolCall{ID: id, Name: "write_file", Arguments: json.RawMessage(fmt.Sprintf(`{"path":%q,"content":"list"}`, id))}
	}
	ask := provider.ToolCall{ID: "audience", Name: "ask_user", Arguments: json.RawMessage(`{"title":"Audience","prompt":"Who will use the list?","options":[],"multi_select":false,"required":true}`)}
	f := newFixture(t, project, outside("label"), write("early"), ask, write("final"))
	f.add("label", nil, func(_ context.Context, r *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		if a, ok := r.Params.InputResponses["label"].(*mcp.ElicitResult); ok {
			return text(fmt.Sprint(a.Content["name"])), nil
		}
		return &mcp.CallToolResult{InputRequests: mcp.InputRequestMap{"label": &mcp.ElicitParams{Message: "Name this note", RequestedSchema: json.RawMessage(`{"type":"object","properties":{"name":{"type":"string"}}}`)}}}, nil
	})
	q := loop()
	q.AllowWrite, q.MaxTurns = true, 2
	run := f.submit(q)
	var cursor uint64
	for _, want := range []struct{ call, answer string }{{"call-label", "Groceries"}, {"early", ""}, {"audience", "My family"}} {
		ev := f.waitAfter(run.ID, "question_requested", cursor)[0]
		if ev.Question.ToolCallID != want.call || ev.Computer != nil || ev.Extension != nil {
			t.Fatalf("unexpected question origin: %+v", ev)
		}
		if want.call == ask.ID {
			if _, err := os.Stat(filepath.Join(f.workspace, "early")); !os.IsNotExist(err) {
				t.Fatalf("outside answer opened the gate before the model interview: %v", err)
			}
		}
		cursor = ev.Sequence
		a := core.QuestionAnswer{RequestID: "answer-" + want.call, QuestionID: ev.Question.ID,
			RequestedSequence: cursor, SHA256: ev.Question.SHA256, Text: want.answer}
		if want.answer == "" {
			a.Choices = []string{protocol.BriefConfirmChoice}
		}
		if _, err := f.engine.AnswerQuestion(f.ctx, run.ID, a); err != nil {
			t.Fatal(err)
		}
	}
	events := f.wait(run.ID, "")
	if m := result(t, events, "early"); !m.IsError || !strings.Contains(m.Content, "ask_user") {
		t.Fatalf("write after outside elicitation: %+v", m)
	}
	if data, err := os.ReadFile(filepath.Join(f.workspace, "final")); err != nil || string(data) != "list" {
		t.Fatalf("write after model interview: %q, %v", data, err)
	}
}

func TestMCPApprovalAndBrief(t *testing.T) {
	y := true
	for _, tc := range []struct {
		name, policy, kind, tool string
		hints                    *mcp.ToolAnnotations
		unattended, ask          bool
		refusal                  string
	}{
		{"absent", "ask", "answer", "read", nil, false, false, ""},
		{"read-only wins", "guarded", "plan_only", "read", &mcp.ToolAnnotations{ReadOnlyHint: true, DestructiveHint: &y}, false, false, ""},
		{"missing brief", "guarded", "", "read", nil, false, false, "set_brief"},
		{"guarded destructive", "guarded", "change", "delete", &mcp.ToolAnnotations{DestructiveHint: &y}, false, true, ""},
		{"ask destructive", "ask", "change", "delete", &mcp.ToolAnnotations{DestructiveHint: &y}, false, true, ""},
		{"wrong brief", "guarded", "answer", "delete", &mcp.ToolAnnotations{DestructiveHint: &y}, false, true, "change brief"},
		{"unattended", "guarded", "change", "delete", &mcp.ToolAnnotations{DestructiveHint: &y}, true, false, "needs_owner"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			call := outside(tc.tool)
			calls := []provider.ToolCall{call}
			if tc.kind != "" {
				calls = append([]provider.ToolCall{brief(tc.kind)}, calls...)
			}
			f := newFixture(t, calls...)
			writeFixture(t, filepath.Join(f.workspace, "seed"), "")
			f.add(tc.tool, tc.hints, nil)
			q := loop()
			q.ApprovalPolicy, q.Unattended = tc.policy, tc.unattended
			r := f.submit(q)
			if tc.ask {
				ev := f.wait(r.ID, "approval_requested")[0]
				a := ev.Approval
				if a.Danger == nil || a.Danger.Class != "mcp_destructive" || a.ToolCall.ID != call.ID {
					t.Fatal(a)
				}
				if _, err := f.engine.DecideApproval(f.ctx, r.ID, core.ApprovalDecision{RequestID: "decision", ApprovalID: a.ID, RequestedSequence: ev.Sequence, SHA256: a.SHA256, Decision: "approve"}); err != nil {
					t.Fatal(err)
				}
			}
			events := f.wait(r.ID, "")
			m := result(t, events, call.ID)
			want := "called:" + tc.tool
			if tc.refusal != "" {
				want = tc.refusal
			}
			if m.IsError != (tc.refusal != "") || !strings.Contains(m.Content, want) {
				t.Fatalf("tool result: %+v", m)
			}
			var classes []string
			for _, ev := range events {
				if ev.Action != nil && ev.Action.ToolCallID == call.ID {
					classes = append(classes, ev.Action.Class)
				}
			}
			expected := []string{"mcp_call"}
			if tc.tool == "delete" {
				expected = append(expected, "mcp_destructive")
			}
			if !slices.Equal(classes, expected) {
				t.Fatal(classes)
			}
		})
	}
}

func TestMCPDownServerKeepsOffer(t *testing.T) {
	f := newFixture(t, brief("answer"), outside("read"))
	f.add("read", nil, nil)
	q := loop()
	first := f.submit(q)
	if m := result(t, f.wait(first.ID, ""), "call-read"); m.IsError {
		t.Fatal(m)
	}
	f.down.Store(true)
	q.SessionID = first.SessionID
	next := f.submit(q)
	events := f.wait(next.ID, "")
	if m := result(t, events, "call-read"); !m.IsError || !strings.Contains(m.Content, "Outside server notes is unavailable") {
		t.Fatal(m)
	}
	if f.dials.Load() != 3 {
		t.Fatalf("expected one list and two call attempts; got %d connections", f.dials.Load())
	}
}

func TestMCPElicitationRoutesToInitiatingRun(t *testing.T) {
	f := newFixture(t, brief("answer"), outside("choose"))
	f.add("choose", nil, func(_ context.Context, r *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		if a, ok := r.Params.InputResponses["answer"].(*mcp.ElicitResult); ok {
			return text(fmt.Sprint(a.Action, ":", a.Content["note"])), nil
		}
		return &mcp.CallToolResult{InputRequests: mcp.InputRequestMap{"answer": &mcp.ElicitParams{Message: "Which note?", RequestedSchema: json.RawMessage(`{"type":"object","properties":{"note":{"type":"string","enum":["first value","second value"]}}}`)}}}, nil
	})
	first := f.submit(loop())
	ev := f.wait(first.ID, "question_requested")[0]
	second := f.submit(loop())
	f.wait(second.ID, "action_classified")
	answer := func(run core.Run, ev core.Event, choice string) {
		q := ev.Question
		if q.ToolCallID != "call-choose" || len(q.Spec.Options) != 2 {
			t.Fatal(q)
		}
		_, err := f.engine.AnswerQuestion(f.ctx, run.ID, core.QuestionAnswer{RequestID: "answer", QuestionID: q.ID, RequestedSequence: ev.Sequence, SHA256: q.SHA256, Choices: []string{choice}})
		if err != nil {
			t.Fatal(err)
		}
	}
	answer(first, ev, "choice-2")
	answer(second, f.wait(second.ID, "question_requested")[0], "choice-1")
	for id, want := range map[core.RunID]string{first.ID: "accept:second value", second.ID: "accept:first value"} {
		if m := result(t, f.wait(id, ""), "call-choose"); m.IsError || m.Content != want {
			t.Fatalf("%s: %+v", id, m)
		}
	}
	q := loop()
	q.Unattended = true
	third := f.submit(q)
	events := f.wait(third.ID, "")
	if m := result(t, events, "call-choose"); m.IsError || !strings.HasPrefix(m.Content, "decline:") {
		t.Fatal(m)
	}
	if slices.ContainsFunc(events, func(e core.Event) bool { return e.Question != nil }) || !slices.ContainsFunc(events, func(e core.Event) bool {
		return e.Kind == "ext_notice" && strings.Contains(e.Text, "no one is attending")
	}) {
		t.Fatal("unattended question blocked or lacked notice")
	}
}
