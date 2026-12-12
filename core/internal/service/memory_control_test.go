package service_test

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/bivlabs/biv/core/internal/access"
	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/credentials"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/service"
	"github.com/bivlabs/biv/core/internal/testdata/activefixture"
	p "github.com/bivlabs/biv/core/protocol"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

type memoryModel struct {
	turnFixture
	calls          chan provider.Input
	forgetRevision chan uint64
}

func (m memoryModel) Complete(ctx context.Context, in provider.Input, emit func(string) error) (provider.Turn, error) {
	select {
	case m.calls <- in:
	case <-ctx.Done():
		return provider.Turn{}, ctx.Err()
	}
	last := in.Messages[len(in.Messages)-1]
	if last.Role == provider.User && last.Content == "lookup paper" {
		return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "pick-paper", Name: "ask_user", Arguments: []byte(`{"topic":"paper","title":"Paper","prompt":"Paper?","options":[{"id":"linen","label":"Linen","description":"Fiber"}],"required":true,"multi_select":false}`)}}}, nil
	}
	if last.Role == provider.ToolRole && last.ToolCallID == "pick-paper" {
		var choice struct {
			EarlierChoice string `json:"earlier_choice"`
			Revision      uint64 `json:"revision"`
		}
		if err := json.Unmarshal([]byte(last.Content), &choice); err == nil && choice.Revision != 0 {
			return provider.Turn{Text: fmt.Sprintf("%d:%s", choice.Revision, choice.EarlierChoice)}, nil
		}
	}
	if last.Role == provider.User && (last.Content == "Remember violet paper" || last.Content == "I prefer violet paper") {
		return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "write-note", Name: "memory_update", Arguments: []byte(`{"scope":"user","id":"preference-paper","content":"violet paper","request_id":"proposal","expected_revision":0}`)}}}, nil
	}
	if last.Role == provider.User && last.Content == "Forget violet paper" {
		var rev uint64
		select {
		case rev = <-m.forgetRevision:
		case <-ctx.Done():
			return provider.Turn{}, ctx.Err()
		}
		return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "forget-note", Name: "memory_update", Arguments: []byte(fmt.Sprintf(`{"scope":"user","id":"preference-paper","request_id":"forget","expected_revision":%d,"content":"","retract":true}`, rev))}}}, nil
	}
	if last.Role == provider.User && last.Content == "list saved notes" {
		return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "notes", Name: "memory_search", Arguments: []byte(`{"scope":"user","query":""}`)}}}, nil
	}
	return provider.Turn{Text: "Done."}, nil
}

type memoryLife struct {
	m              service.MemoryControl
	s              *service.Threads
	tctx, mctx     context.Context
	task, manager  control.Principal
	ws             string
	thread         p.ThreadID
	forgetRevision chan uint64
	calls          chan provider.Input
	n              int
	removalDir     string
	leavePair      func(context.Context) error
}

func newMemoryLife(t *testing.T, paired bool) *memoryLife {
	t.Helper()
	model := memoryModel{calls: make(chan provider.Input, 128), forgetRevision: make(chan uint64, 1)}
	f := memoryLifeWithBackend(t, paired, model)
	f.calls, f.forgetRevision = model.calls, model.forgetRevision
	return f
}

func memoryLifeWithBackend(t *testing.T, paired bool, model provider.Backend) *memoryLife {
	t.Helper()
	return leaveMemoryLife(t, paired, model, nil)
}

func leaveMemoryLife(t *testing.T, paired bool, model provider.Backend, configure func(*core.Config)) *memoryLife {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	t.Cleanup(cancel)
	store, op := legacyPrincipal(t)
	keys, err := store.SetupClient(op, "screen")
	if err != nil {
		t.Fatal(err)
	}
	task, err := store.Authenticate(keys.Task.Token)
	if err != nil {
		t.Fatal(err)
	}
	ws, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a := access.New(&subscriptionVault{result: credentials.ProbeResult{State: credentials.ProbeUsable}}, nil)
	t.Cleanup(func() { a.Close() })
	if _, err = a.Status(ctx, provider.OpenAI, provider.OAuth); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	config := core.Config{Directory: dir, Credentials: a, Backends: map[provider.Name]provider.Backend{provider.OpenAI: model}}
	if configure != nil {
		configure(&config)
	}
	e, err := activefixture.New(t, ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := e.Close(); err != nil {
			t.Error(err)
		}
	})
	_, err = e.Roster.SetDefault(ctx, &modelroster.Default{Provider: "openai", Auth: "oauth", Model: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	s := service.NewThreads(e, present.English)
	tc := service.WithAttendanceConnection(ctx, task)
	service.EnablePairing(tc, nil)
	f := &memoryLife{s: s, m: service.MemoryControl{Threads: s}, ws: ws, tctx: tc, task: task, removalDir: dir}
	if paired {
		q, err := s.PairApprovals(tc, task, p.ApprovalPairParams{Workspace: ws})
		if err != nil {
			t.Fatal(err)
		}
		mgr, pair, err := store.AuthenticateDecision(ctx, p.PairingResponse(q.Challenge, ws, keys.Management.Token))
		if err != nil {
			t.Fatal(err)
		}
		f.manager = mgr
		f.mctx = service.WithAttendanceConnection(ctx, mgr)
		service.EnablePairing(f.mctx, pair)
	}
	f.leavePair = func(c context.Context) error {
		q, err := s.PairApprovals(c, task, p.ApprovalPairParams{Workspace: ws})
		if err != nil {
			return err
		}
		mgr, pair, err := store.AuthenticateDecision(ctx, p.PairingResponse(q.Challenge, ws, keys.Management.Token))
		if err != nil {
			return err
		}
		service.EnablePairing(service.WithAttendanceConnection(ctx, mgr), pair)
		return nil
	}
	th, err := s.Start(tc, task, p.ThreadStartParams{Workspace: ws, Attendance: p.Attended, RequestKey: "thread"})
	if err != nil {
		t.Fatal(err)
	}
	f.thread = th.Thread.ID
	return f
}
func (f *memoryLife) turn(t *testing.T, text string, source p.InputSource) (core.Run, uint64) {
	t.Helper()
	f.n++
	result, err := f.s.StartTurn(f.tctx, f.task, p.TurnStartParams{RequestKey: fmt.Sprint(f.n), Thread: f.thread, Text: text, InputSource: source})
	if err != nil {
		t.Fatal(err)
	}
	id := core.RunID(result.Turn.ID)
	return f.awaitTurn(t, id, text)
}

func (f *memoryLife) awaitTurn(t *testing.T, id core.RunID, text string) (core.Run, uint64) {
	t.Helper()
	for {
		r, changed, err := f.s.Engine.Status(id)
		if err != nil {
			t.Fatal(err)
		}
		if r.State != core.Running {
			if r.State != core.Completed {
				t.Fatalf("state %s: %s", r.State, r.Error)
			}
			_, events, _, err := f.s.Engine.Snapshot(id, 0)
			if err != nil {
				t.Fatal(err)
			}
			for _, ev := range events {
				if ev.Message != nil && ev.Message.Role == provider.User && ev.Message.Content == text {
					return r, ev.Sequence
				}
			}
			t.Fatal("no prompt event")
		}
		select {
		case <-changed:
		case <-f.tctx.Done():
			t.Fatal(f.tctx.Err())
		}
	}
}
func ref(r core.Run) p.MemoryControlRef {
	return p.MemoryControlRef{Turn: p.TurnID(r.ID), Scope: "user"}
}
func change(r core.Run, seq uint64, id, value string, rev uint64) p.MemoryControlChange {
	offset := strings.Index(r.Request.Prompt, value)
	start := len([]rune(r.Request.Prompt[:offset]))
	return p.MemoryControlChange{MemoryControlRef: ref(r), Sequence: seq, ID: id, Start: start, End: start + len([]rune(value)), ExpectedRevision: rev}
}
func TestPairedTypedMemoryInput(t *testing.T) {
	for _, tc := range []struct {
		source         p.InputSource
		paired, marked bool
	}{{p.InputTyped, true, true}, {p.InputPasted, true, false}, {"", true, false}, {p.InputTyped, false, false}} {
		t.Run(fmt.Sprintf("%s-%t", tc.source, tc.paired), func(t *testing.T) {
			f := newMemoryLife(t, tc.paired)
			r, seq := f.turn(t, "Remember my short answers", tc.source)
			_, ev, err := f.s.Engine.Event(r.ID, seq)
			if err != nil || (r.Request.OwnerInput != nil) != tc.marked || (ev.Owner != nil) != tc.marked || r.Request.AllowMemoryWrite != tc.marked {
				t.Fatalf("marked=%t event=%t write=%t error=%v", r.Request.OwnerInput != nil, ev.Owner != nil, r.Request.AllowMemoryWrite, err)
			}
		})
	}
}
func TestScreenMemoryLifecycleAndSingleEraseConsent(t *testing.T) {
	f := newMemoryLife(t, true)
	id := "preference-wording"
	r, seq := f.turn(t, "Remember short paragraphs", p.InputTyped)
	q := change(r, seq, id, "short paragraphs", 0)
	a, err := f.m.Save(f.tctx, f.task, q)
	if err != nil || a.ID != id || a.Revision == 0 || a.Content != "short paragraphs" {
		t.Fatalf("save %+v %v", a, err)
	}
	list := func(r core.Run, want ...p.MemoryControlNote) {
		t.Helper()
		got, err := f.m.List(f.tctx, f.task, ref(r))
		if err != nil || !slices.EqualFunc(got.Notes, want, func(a, b p.MemoryControlNote) bool { return reflect.DeepEqual(a, b) }) {
			t.Fatalf("list %+v %v", got, err)
		}
	}
	list(r, a)
	f.turn(t, "list saved notes", p.InputTyped)
	seen := false
	for len(f.calls) > 0 {
		in := <-f.calls
		for _, msg := range in.Messages {
			if msg.Role == provider.ToolRole && strings.Contains(msg.Content, id) {
				seen = true
			}
		}
	}
	if !seen {
		t.Fatal("no provider tool result for saved ID")
	}
	r, seq = f.turn(t, "Correct short paragraphs to numbered paragraphs", p.InputTyped)
	q = change(r, seq, id, "numbered paragraphs", a.Revision)
	b, err := f.m.Correct(f.tctx, f.task, q)
	if err != nil || b.ID != a.ID || b.Revision <= a.Revision || b.Content != "numbered paragraphs" {
		t.Fatalf("correct %+v %v", b, err)
	}
	list(r, b)
	if _, err = f.m.Correct(f.tctx, f.task, q); err == nil {
		t.Fatal("stale revision accepted")
	}
	r, _ = f.turn(t, "Forget numbered paragraphs", p.InputTyped)
	forgot, err := f.m.Forget(f.tctx, f.task, p.MemoryControlForget{MemoryControlRef: ref(r), ID: id, ExpectedRevision: b.Revision})
	if err != nil || !forgot.Forgotten || forgot.Revision <= b.Revision {
		t.Fatalf("forget %+v %v", forgot, err)
	}
	list(r)
	for len(f.calls) > 0 {
		<-f.calls
	}
	f.turn(t, "list saved notes", p.InputTyped)
	for len(f.calls) > 0 {
		in := <-f.calls
		for _, msg := range in.Messages {
			if strings.Contains(in.System, id) || strings.Contains(in.System, a.Content) || strings.Contains(in.System, b.Content) || strings.Contains(msg.Content, id) || strings.Contains(msg.Content, a.Content) || strings.Contains(msg.Content, b.Content) {
				t.Fatal("forgotten ID or prior value in next call")
			}
		}
	}
	r, _ = f.turn(t, "Erase saved notes", p.InputTyped)
	preview, err := f.m.Preview(f.tctx, f.task, ref(r))
	if err != nil || len(preview.Keys) != 1 {
		t.Fatalf("preview %+v %v", preview, err)
	}
	confirm := p.MemoryEraseConfirmation{SHA256: preview.SHA256}
	if _, err = f.m.Confirm(f.tctx, f.task, confirm); err == nil {
		t.Fatal("task confirmed")
	}
	service.ExpireMemoryPreviewForTest(f.s)
	if _, err = f.m.Confirm(f.mctx, f.manager, confirm); err == nil {
		t.Fatal("expired preview accepted")
	}
	preview, err = f.m.Preview(f.tctx, f.task, ref(r))
	if err != nil {
		t.Fatal(err)
	}
	confirm.SHA256 = preview.SHA256
	out, err := f.m.Confirm(f.mctx, f.manager, confirm)
	if err != nil || !slices.Equal(out.Erased, preview.Keys) || len(out.Remaining) != 0 {
		t.Fatalf("confirm %+v %v", out, err)
	}
	if _, err = f.m.Confirm(f.mctx, f.manager, confirm); err == nil {
		t.Fatal("confirmation reused")
	}
}
func TestEraseFortyKeys(t *testing.T) {
	for _, changed := range []bool{false, true} {
		t.Run(fmt.Sprint(changed), func(t *testing.T) {
			f := newMemoryLife(t, true)
			var values []string
			for i := range 40 {
				values = append(values, fmt.Sprintf("sample%03d", i))
			}
			r, seq := f.turn(t, "Remember "+strings.Join(values, " "), p.InputTyped)
			var last p.MemoryControlNote
			for i, v := range values {
				var err error
				last, err = f.m.Save(f.tctx, f.task, change(r, seq, fmt.Sprintf("preference-sample-%03d", i), v, 0))
				if err != nil {
					t.Fatal(i, err)
				}
			}
			er, _ := f.turn(t, "Erase saved notes", p.InputTyped)
			cut, err := f.m.Preview(f.tctx, f.task, ref(er))
			if err != nil || len(cut.Keys) != 40 {
				t.Fatal(len(cut.Keys), err)
			}
			n := 0
			service.AfterEraseChunkForTest(f.s, func(chunk int) {
				n++
				if changed && chunk == 1 {
					_, err := f.s.Engine.Forget(f.tctx, core.ForgetRequest{Key: memory.Key{Scope: "user", ID: last.ID}, RequestID: "other-owner", ExpectedRevision: last.Revision})
					if err != nil {
						t.Fatal(err)
					}
				}
			})
			out, err := f.m.Confirm(f.mctx, f.manager, p.MemoryEraseConfirmation{SHA256: cut.SHA256})
			want, chunks := 40, 3
			if changed {
				want, chunks = 16, 1
			}
			if err != nil || n != chunks || !slices.Equal(out.Erased, cut.Keys[:want]) || !slices.Equal(out.Remaining, cut.Keys[want:]) {
				t.Fatalf("chunks=%d erased=%d remain=%d stopped=%s: %v", n, len(out.Erased), len(out.Remaining), out.Stopped, err)
			}
			for i, k := range cut.Keys {
				actual, err := f.s.Engine.Memory.Get(memory.Key{Scope: k.Scope, ID: k.ID})
				if err != nil || actual.Erased != (i < want) {
					t.Fatalf("key %d erased=%t err=%v", i, actual.Erased, err)
				}
			}
		})
	}
}

func TestEraseAllScrubsAPresumptionInALaterChunk(t *testing.T) {
	f := newMemoryLife(t, true)
	var values []string
	for i := range 17 {
		values = append(values, fmt.Sprintf("sample%03d", i))
	}
	r, seq := f.turn(t, "Remember "+strings.Join(values, " ")+" tables", p.InputTyped)
	for i, v := range values {
		if _, err := f.m.Save(f.tctx, f.task, change(r, seq, fmt.Sprintf("preference-sample-%03d", i), v, 0)); err != nil {
			t.Fatal(i, err)
		}
	}
	span := func(value string) memory.Source {
		c := change(r, seq, "", value, 0)
		return memory.Source{Workspace: f.ws, RunID: string(r.ID), Sequence: seq, SHA256: strings.Repeat("a", 64), Quote: value,
			Start: c.Start, End: c.End, Speaker: "owner"}
	}
	key := memory.Key{Scope: "user", ID: "preference-tables"}
	presumed, err := f.s.Engine.Memory.Apply(f.tctx, memory.Change{Key: key, RequestID: "presume", Content: "The owner prefers tables.",
		Metadata: &memory.Metadata{V: memory.TypedVersion, Type: "preference", UID: "m-bbbbbbbbbbbbbbbbbbbb", Kind: "inferred",
			State: "held", Reason: "Seen once", Presumption: &memory.Presumption{Sessions: []string{string(r.SessionID)}},
			Sources: []memory.Source{span("sample000"), span("tables")}}}, memory.Origin{Kind: "memory_policy", RunID: string(r.ID)})
	if err != nil {
		t.Fatal(err)
	}
	er, _ := f.turn(t, "Erase saved notes", p.InputTyped)
	cut, err := f.m.Preview(f.tctx, f.task, ref(er))
	if err != nil || len(cut.Keys) != 18 || cut.Keys[17].ID != key.ID {
		t.Fatal(cut.Keys, err)
	}
	chunks := 0
	service.AfterEraseChunkForTest(f.s, func(chunk int) {
		chunks++
		if entry, err := f.s.Engine.Memory.Get(key); chunk == 1 && (err != nil || entry.Revision != presumed.Revision ||
			len(entry.Metadata.Sources) != 1 || entry.Metadata.Sources[0].Quote != "tables") {
			t.Errorf("after the first chunk the presumption is %+v %v", entry, err)
		}
	})
	out, err := f.m.Confirm(f.mctx, f.manager, p.MemoryEraseConfirmation{SHA256: cut.SHA256})
	if err != nil || chunks != 2 || out.Stopped != "" || !slices.Equal(out.Erased, cut.Keys) || len(out.Remaining) != 0 {
		t.Fatalf("chunks=%d erased=%d remain=%d stopped=%q: %v", chunks, len(out.Erased), len(out.Remaining), out.Stopped, err)
	}
	if entry, err := f.s.Engine.Memory.Get(key); err != nil || !entry.Erased {
		t.Fatalf("the presumption was not erased: %+v %v", entry, err)
	}
}

func TestTypedLoopPreferenceWriter(t *testing.T) {
	f := newMemoryLife(t, true)
	r, _ := f.turn(t, "Remember violet paper", p.InputTyped)
	notes, err := f.m.List(f.tctx, f.task, ref(r))
	if err != nil || len(notes.Notes) != 1 || notes.Notes[0].ID != "preference-paper" || notes.Notes[0].Content != "violet paper" {
		t.Fatal(notes, err)
	}
	entry, err := f.s.Engine.ReadMemory(f.tctx, memory.Key{Scope: "user", ID: "preference-paper"})
	if err != nil || entry.Origin.Kind != "memory_policy" || !entry.Metadata.Typed() || len(entry.Metadata.Sources) != 1 || entry.Metadata.Sources[0].RunID != string(r.ID) || entry.Metadata.Sources[0].Speaker != "owner" {
		t.Fatal(entry, err)
	}
	for len(f.calls) > 0 {
		<-f.calls
	}
	f.forgetRevision <- entry.Revision
	r, _ = f.turn(t, "Forget violet paper", p.InputTyped)
	notes, err = f.m.List(f.tctx, f.task, ref(r))
	if err != nil || len(notes.Notes) != 0 {
		t.Fatal(notes, err)
	}
	calls := 0
	for len(f.calls) > 0 {
		in := <-f.calls
		calls++
		if calls == 1 {
			continue
		}
		if strings.Contains(in.System, entry.Content) {
			t.Fatal("old pinned value")
		}
		for _, m := range in.Messages {
			if strings.Contains(m.Content, entry.Content) || strings.Contains(m.Content, entry.ID) {
				t.Fatal("old replayed value")
			}
		}
	}
	if calls < 2 {
		t.Fatal(calls)
	}
}
