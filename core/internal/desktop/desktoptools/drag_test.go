package desktoptools

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/desktop"
	"github.com/bivlabs/biv/core/internal/desktop/consent"
	"github.com/bivlabs/biv/core/internal/images"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/store/sqlite"
	"github.com/bivlabs/biv/core/internal/tools"
	"github.com/bivlabs/biv/core/internal/tools/gate"
	"github.com/bivlabs/biv/core/internal/tools/registry"
	"github.com/bivlabs/biv/core/protocol"
)

const dragArgs = `{"app":"example.notes","action":"drag","x":3,"y":4,"to_x":40,"to_y":50}`

var dragWant = desktop.Drag{App: "example.notes", X: 3, Y: 4, ToX: 40, ToY: 50}

type dragRig struct {
	ctx      context.Context
	p        *peer
	h        *Handlers
	g        gate.Gate
	store    *consent.Store
	asked    int
	approved int
	notices  []string
}

func dragSetup(t *testing.T) *dragRig {
	t.Helper()
	r := &dragRig{ctx: limited(t), p: newPeer(t, desktop.Permissions{Accessibility: true, ScreenRecording: true})}
	db, err := sqlite.Open(r.ctx, filepath.Join(r.p.dir, "state.sqlite"), sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if r.store, err = consent.OpenSQL(r.ctx, db); err != nil {
		t.Fatal(err)
	}
	pictures, err := images.Open(filepath.Join(r.p.dir, "images"))
	if err != nil {
		t.Fatal(err)
	}
	question := Question(func(context.Context, provider.ToolCall) (string, error) {
		r.asked++
		return `{"choices":["allow"]}`, nil
	})
	ctl := new(desktop.Controller)
	r.h = &Handlers{Turn: ctl.Turn(r.p, r.p.dir, "thread"), Consent: r.store, Question: question, Put: pictures.Put, Attach: func(string, images.Ref) {}}
	r.h.Turn.Notice = func(n protocol.ComputerNotice) error {
		r.notices = append(r.notices, n.Event+":"+n.Subject)
		return nil
	}
	t.Cleanup(func() {
		if err := r.h.Turn.End(r.ctx); err != nil {
			t.Error(err)
		}
	})
	s, err := Bind(registry.New[int, tools.Assessment]().Snapshot(), r.h)
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.Bind(0)
	if err != nil {
		t.Fatal(err)
	}
	r.g = gate.Gate{Ports: gate.Ports{Validate: b.Validate, WorkspaceGrant: b.WorkspaceGrant, Assess: func(context.Context, provider.ToolCall) tools.Assessment { return tools.Assessment{} }, ResolveTarget: r.h.Assess, RecordActions: func([]tools.Action, string, string) error { return nil }, Run: b.Execute, AwaitApproval: func(_ context.Context, _ provider.ToolCall, d *tools.Danger) error {
		if d == nil || d.Class != "computer_irreversible" {
			t.Fatalf("danger: %+v", d)
		}
		r.approved++
		return nil
	}}}
	return r
}

func (r *dragRig) invoke(args string) (gate.Result, error) {
	return r.g.Invoke(r.ctx, gate.Policy{ApprovalPolicy: "guarded"}, provider.ToolCall{ID: "drag", Name: Act, Arguments: json.RawMessage(args)})
}

func (r *dragRig) sent(method string) int {
	return strings.Count(r.p.history(), method)
}

func dragReply(t *testing.T, from, to desktop.Target) json.RawMessage {
	t.Helper()
	from.BundleID, to.BundleID = "example.notes", "example.notes"
	b, err := json.Marshal(desktop.DragTarget{From: from, To: to})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestComputerDragSendsBothPoints(t *testing.T) {
	r := dragSetup(t)
	result, err := r.invoke(dragArgs)
	if err != nil || result.Output != `{"applied":true}` {
		t.Fatal(result.Output, err)
	}
	r.p.mu.Lock()
	dragged := slices.Clone(r.p.dragged)
	r.p.mu.Unlock()
	if len(dragged) != 3 || slices.ContainsFunc(dragged, func(d desktop.Drag) bool { return d != dragWant }) {
		t.Fatalf("drag parameters: %+v", dragged)
	}
	if r.sent(desktop.DragMethod) != 1 || r.asked != 1 || r.approved != 0 {
		t.Fatalf("history %s, questions %d, approvals %d", r.p.history(), r.asked, r.approved)
	}
}

func TestComputerDragRefusedLikeClick(t *testing.T) {
	r := dragSetup(t)
	for _, id := range []string{"com.apple.Terminal", "example.host"} {
		if _, err := r.invoke(strings.Replace(dragArgs, "example.notes", id, 1)); err == nil || !strings.Contains(err.Error(), "may not control") {
			t.Fatalf("%s: %v", id, err)
		}
	}
	if r.asked != 0 || r.p.history() != "[task/begin]" || !slices.Equal(r.notices, []string{"app_refused:com.apple.Terminal", "using:", "app_refused:example.host"}) {
		t.Fatalf("history %s, questions %d, notices %v", r.p.history(), r.asked, r.notices)
	}
	rec, err := r.store.Get(r.ctx, consent.Subject{Kind: consent.App, ID: "example.notes"})
	if err != nil {
		t.Fatal(err)
	}
	if err = r.store.Set(r.ctx, rec, consent.Deny); err != nil {
		t.Fatal(err)
	}
	before := r.p.history()
	if _, err = r.invoke(dragArgs); err == nil || !strings.Contains(err.Error(), "may not control") || r.p.history() != before || r.asked != 0 {
		t.Fatal("stored refusal bypassed", err, r.p.history())
	}
}

func TestComputerDragAsksLikeClick(t *testing.T) {
	r := dragSetup(t)
	draft, archive := desktop.Target{Role: "row", Title: "Draft"}, desktop.Target{Role: "row", Title: "Archive"}
	for _, tc := range []struct {
		name     string
		from, to desktop.Target
		asks     bool
	}{
		{"harmless", draft, archive, false},
		{"trash", draft, desktop.Target{Role: "row", Title: "Trash"}, true},
		{"korean trash", draft, desktop.Target{Role: "row", Description: "휴지통"}, true},
		{"send", draft, desktop.Target{Role: "button", Title: "Send"}, true},
		{"web page", draft, desktop.Target{Role: "AXWebArea", Title: "Upload", Origin: "https://example.test"}, true},
		{"unreadable press", desktop.Target{Role: "AXImage"}, archive, true},
		{"unreadable drop", draft, desktop.Target{Role: "AXGroup"}, true},
		{"secure", draft, desktop.Target{Role: "AXSecureTextField", Title: "Code", SecureField: true}, true},
	} {
		reply := dragReply(t, tc.from, tc.to)
		r.p.mu.Lock()
		r.p.dragReplies = []json.RawMessage{reply, reply, reply}
		r.p.mu.Unlock()
		before, sent := r.approved, r.sent(desktop.DragMethod)
		result, err := r.invoke(dragArgs)
		if err != nil || result.Output != `{"applied":true}` || r.sent(desktop.DragMethod) != sent+1 {
			t.Fatalf("%s: %s %v", tc.name, result.Output, err)
		}
		if asked := r.approved > before; asked != tc.asks {
			t.Fatalf("%s: asked %v, want %v", tc.name, asked, tc.asks)
		}
		r.p.mu.Lock()
		r.p.dragReplies = nil
		r.p.mu.Unlock()
	}
	if r.asked != 1 {
		t.Fatalf("the app was asked about %d times", r.asked)
	}
	r.p.mu.Lock()
	r.p.dragReplies = []json.RawMessage{dragReply(t, draft, archive), dragReply(t, draft, desktop.Target{Role: "row", Title: "Trash"})}
	r.p.mu.Unlock()
	sent := r.sent(desktop.DragMethod)
	if _, err := r.invoke(dragArgs); err == nil || !strings.Contains(err.Error(), "target_changed") || r.sent(desktop.DragMethod) != sent {
		t.Fatal("a drop that changed after a harmless assessment ran", err)
	}
}

func TestComputerDragStopBeforeSendsNothing(t *testing.T) {
	r := dragSetup(t)
	if err := os.WriteFile(filepath.Join(r.p.dir, "helper", "stopped"), []byte("thread"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := r.invoke(dragArgs); err == nil || err.Error() != r.h.Turn.CheckAct().Error() {
		t.Fatal("a drag after a stop", err)
	}
	if r.p.history() != "[]" {
		t.Fatal("a stopped drag reached the program", r.p.history())
	}
}

func TestComputerDragStopDuringLeavesNoLaterAction(t *testing.T) {
	r := dragSetup(t)
	r.p.mu.Lock()
	r.p.event = desktop.Stopped
	r.p.fail = map[string]*protocol.Error{desktop.DragMethod: {Code: protocol.CodeBiv, Message: "Stopped by you. Start a new task to resume."}}
	r.p.mu.Unlock()
	_, err := r.invoke(dragArgs)
	latched := r.h.Turn.CheckAct()
	if err == nil || latched == nil || err.Error() != latched.Error() {
		t.Fatalf("drag stopped mid-way: %v, latch %v", err, latched)
	}
	resolved := r.sent(desktop.DragResolveMethod)
	for _, args := range []string{dragArgs, `{"app":"example.notes","ref":"b1","action":"press"}`} {
		if _, err = r.invoke(args); err == nil {
			t.Fatal("an action ran after the stop:", args)
		}
	}
	if r.sent(desktop.DragMethod) != 1 || r.sent(desktop.ActMethod) != 0 || r.sent(desktop.DragResolveMethod) != resolved {
		t.Fatal("a later action reached the program", r.p.history())
	}
}

func TestComputerDragUnknownToProgram(t *testing.T) {
	r := dragSetup(t)
	r.p.mu.Lock()
	r.p.fail = map[string]*protocol.Error{desktop.DragResolveMethod: {Code: protocol.CodeMethodNotFound, Message: "Unknown helper method"}}
	r.p.mu.Unlock()
	if _, err := r.invoke(dragArgs); !errors.Is(err, desktop.ErrDragUnsupported) {
		t.Fatal(err)
	}
	if r.approved != 0 || r.sent(desktop.DragMethod) != 0 {
		t.Fatal("an unknown drag asked or ran", r.approved, r.p.history())
	}
}

func TestComputerDragArguments(t *testing.T) {
	r := dragSetup(t)
	for _, args := range []string{
		`{"app":"example.notes","action":"drag","x":3,"y":4,"to_x":40}`,
		`{"app":"example.notes","action":"drag","ref":"b1","to_x":40,"to_y":50}`,
		`{"app":"example.notes","action":"drag","x":3,"y":4,"to_x":40,"to_y":50,"text":"up"}`,
		`{"app":"example.notes","action":"drag","x":3,"y":4,"to_x":3,"to_y":4}`,
		`{"app":"example.notes","action":"click","x":3,"y":4,"to_x":40,"to_y":50}`,
	} {
		call := provider.ToolCall{Name: Act, Arguments: json.RawMessage(args)}
		if err := r.g.Ports.Validate(call); !errors.Is(err, tools.ErrArguments) {
			t.Fatalf("%s: %v", args, err)
		}
		if _, err := r.invoke(args); !errors.Is(err, tools.ErrArguments) {
			t.Fatalf("%s ran: %v", args, err)
		}
	}
	if err := r.g.Ports.Validate(provider.ToolCall{Name: Act, Arguments: json.RawMessage(dragArgs)}); err != nil {
		t.Fatal(err)
	}
	if r.p.history() != "[]" {
		t.Fatal("refused arguments reached the program", r.p.history())
	}
}

func TestComputerDragLabels(t *testing.T) {
	row := func(title string) desktop.Target { return desktop.Target{Role: "row", Title: title} }
	for _, tc := range []struct {
		from, to desktop.Target
		danger   bool
	}{
		{row("Draft"), row("Archive"), false}, {row("Draft"), row("Binder"), false},
		{row("Delete draft"), row("Archive"), true}, {row("Draft"), row("Bin"), true},
		{row("Draft"), row("쓰레기통"), true}, {row("Draft"), desktop.Target{Role: "row", Title: "Inbox", Origin: "https://example.test"}, true},
		{desktop.Target{Role: "row"}, row("Archive"), true}, {row("Draft"), desktop.Target{Role: "row", Description: "  "}, true},
		{row("Draft"), desktop.Target{Role: "row", Title: "PIN", Subrole: "AXSecureTextField"}, true},
	} {
		if (dragAssessment(desktop.DragTarget{From: tc.from, To: tc.to}).Danger() != nil) != tc.danger {
			t.Fatal(tc)
		}
	}
}
