package desktoptools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/desktop"
	"github.com/bivlabs/biv/core/internal/desktop/consent"
	"github.com/bivlabs/biv/core/internal/ext/hooks"
	"github.com/bivlabs/biv/core/internal/images"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/store/sqlite"
	"github.com/bivlabs/biv/core/internal/tools"
	"github.com/bivlabs/biv/core/internal/tools/gate"
	"github.com/bivlabs/biv/core/internal/tools/registry"
	"github.com/bivlabs/biv/core/protocol"
)

func TestComputerConsentImageAndIrreversibleGate(t *testing.T) {
	ctx := limited(t)
	p := newPeer(t, desktop.Permissions{Accessibility: true, ScreenRecording: true})
	p.label = "Send"
	var ctl desktop.Controller
	db, err := sqlite.Open(ctx, filepath.Join(p.dir, "state.sqlite"), sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	store, err := consent.OpenSQL(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	pictures, err := images.Open(filepath.Join(p.dir, "images"))
	if err != nil {
		t.Fatal(err)
	}
	var attached images.Ref
	asked, approved := 0, 0
	question := Question(func(_ context.Context, call provider.ToolCall) (string, error) {
		asked++
		if !strings.Contains(string(call.Arguments), "Biv wants to use Notes for you. Allow?") {
			t.Fatal(string(call.Arguments))
		}
		return `{"choices":["allow"]}`, nil
	})
	h := &Handlers{Turn: ctl.Turn(p, p.dir, "thread"), Consent: store, Question: question, Put: pictures.Put, Attach: func(id string, r images.Ref) {
		if id != "shot" {
			t.Fatal(id)
		}
		attached = r
	}}
	defer func() {
		if err := h.Turn.End(ctx); err != nil {
			t.Error(err)
		}
	}()
	s, err := Bind(registry.New[int, tools.Assessment]().Snapshot(), h)
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.Bind(0)
	if err != nil {
		t.Fatal(err)
	}
	g := gate.Gate{Ports: gate.Ports{Validate: b.Validate, WorkspaceGrant: b.WorkspaceGrant, Assess: func(context.Context, provider.ToolCall) tools.Assessment { return tools.Assessment{} }, ResolveTarget: h.Assess, RecordActions: func([]tools.Action, string, string) error { return nil }, Run: b.Execute, AwaitApproval: func(_ context.Context, _ provider.ToolCall, d *tools.Danger) error {
		if d == nil || d.Class != "computer_irreversible" || gate.Effect(d) != protocol.EffectIrreversible {
			t.Fatalf("danger: %+v", d)
		}
		approved++
		return nil
	}}}
	guarded := gate.Policy{ApprovalPolicy: "guarded"}
	call := provider.ToolCall{ID: "act", Name: Act, Arguments: json.RawMessage(`{"app":"example.notes","ref":"b1","action":"press"}`)}
	g.Ports.PreToolUse = func(context.Context, provider.ToolCall) (hooks.Outcome, error) {
		return hooks.Outcome{Decision: hooks.Allow}, nil
	}
	for _, id := range []string{"com.apple.Terminal", "example.host"} {
		c := call
		c.Arguments = json.RawMessage(strings.Replace(string(c.Arguments), "example.notes", id, 1))
		if _, err = g.Invoke(ctx, guarded, c); err == nil || !strings.Contains(err.Error(), "may not control") {
			t.Fatalf("hook allowed %s: %v", id, err)
		}
	}
	if asked != 0 || p.history() != "[task/begin]" {
		t.Fatal("hard refusals prompted or went past the connection", p.history())
	}
	o := provider.ToolCall{ID: "shot", Name: observe, Arguments: json.RawMessage(`{"app":"example.notes"}`)}
	result, err := g.Invoke(ctx, guarded, o)
	if err != nil || !strings.Contains(result.Output, `"ref":"b1"`) {
		t.Fatal(result.Output, err)
	}
	_, data, err := pictures.Get(ctx, attached.ID)
	if err != nil || len(data) != len(p.png) {
		t.Fatal("missing attached screenshot", err)
	}
	if entries, err := os.ReadDir(filepath.Join(p.dir, "helper", "shots")); err != nil || len(entries) != 0 {
		t.Fatal(entries, err)
	}
	g.Ports.PermissionRequest = func(context.Context, provider.ToolCall) (hooks.Outcome, error) {
		return hooks.Outcome{Decision: hooks.Allow}, nil
	}
	for range 2 {
		result, err = g.Invoke(ctx, guarded, call)
		if err != nil || result.Output != `{"applied":true}` {
			t.Fatal(result.Output, err)
		}
	}
	unattended := guarded
	unattended.Unattended = true
	result, err = g.Invoke(ctx, unattended, call)
	if err == nil || !strings.Contains(result.Output, "not_available") {
		t.Fatal(result, err)
	}
	p.mu.Lock()
	p.label = "Format"
	p.nextLabel = "Delete"
	p.mu.Unlock()
	if _, err = g.Invoke(ctx, guarded, call); err == nil || !strings.Contains(err.Error(), "target_changed") {
		t.Fatal("target changed after harmless assessment", err)
	}
	if asked != 1 || approved != 2 || strings.Count(p.history(), desktop.ActMethod) != 2 {
		t.Fatalf("questions %d approvals %d: %s", asked, approved, p.history())
	}
	r, err := store.Get(ctx, consent.Subject{Kind: consent.App, ID: "example.notes"})
	if err != nil || r.Decision != consent.Allow {
		t.Fatal(r, err)
	}
	if err = store.Set(ctx, r, consent.Deny); err != nil {
		t.Fatal(err)
	}
	g.Ports.PreToolUse = func(context.Context, provider.ToolCall) (hooks.Outcome, error) {
		return hooks.Outcome{Decision: hooks.Allow}, nil
	}
	before := p.history()
	if _, err = g.Invoke(ctx, guarded, call); err == nil || !strings.Contains(err.Error(), "may not control") || p.history() != before || asked != 1 {
		t.Fatal("stored refusal bypassed", err)
	}
	result, err = g.Invoke(ctx, guarded, provider.ToolCall{Name: apps, Arguments: json.RawMessage(`{}`)})
	if err != nil || !strings.Contains(result.Output, `"never_control":true`) {
		t.Fatal(result.Output, err)
	}
}

func TestComputerPermissionGuidanceAndTaskFrames(t *testing.T) {
	opened := func(pane desktop.Pane) protocol.ComputerNotice {
		return protocol.ComputerNotice{Event: string(pane) + "_opened", Subject: "Host"}
	}
	granted := func(pane desktop.Pane) protocol.ComputerNotice {
		return protocol.ComputerNotice{Event: "permission_granted", Subject: string(pane)}
	}
	restart := protocol.ComputerNotice{Event: "terminal_restart", Subject: "Host"}
	for _, tc := range []struct {
		grants  desktop.Permissions
		want    string
		notices []protocol.ComputerNotice
	}{
		{desktop.Permissions{}, "[permissions/open:accessibility permissions/open:screen_recording]",
			[]protocol.ComputerNotice{opened(desktop.Accessibility), granted(desktop.Accessibility), opened(desktop.ScreenRecording), granted(desktop.ScreenRecording), restart}},
		{desktop.Permissions{Accessibility: true}, "[permissions/open:screen_recording]",
			[]protocol.ComputerNotice{opened(desktop.ScreenRecording), granted(desktop.ScreenRecording), restart}},
		{desktop.Permissions{ScreenRecording: true}, "[permissions/open:accessibility task/begin task/end]",
			[]protocol.ComputerNotice{opened(desktop.Accessibility), granted(desktop.Accessibility), {Event: "using"}}},
	} {
		p := newPeer(t, tc.grants)
		ctx := limited(t)
		var ctl desktop.Controller
		var notices []protocol.ComputerNotice
		turn := ctl.Turn(p, p.dir, "one")
		turn.Notice = func(n protocol.ComputerNotice) error { notices = append(notices, n); return nil }
		for range 2 {
			if _, err := turn.Client(ctx, true); (err != nil) != (tc.notices[len(tc.notices)-1] == restart) {
				t.Fatal(err)
			}
		}
		if !slices.Equal(notices, tc.notices) || tc.notices[len(tc.notices)-1] == restart && p.l.Current() != nil {
			t.Fatal(notices, p.l.Current())
		}
		if err := turn.End(ctx); err != nil {
			t.Fatal(err)
		}
		if p.history() != tc.want {
			t.Fatal(p.history())
		}
	}
}

func TestComputerRestartWithoutTerminalName(t *testing.T) {
	p := newPeer(t, desktop.Permissions{Accessibility: true})
	p.hosts = nil
	ctx := limited(t)
	var ctl desktop.Controller
	turn := ctl.Turn(p, p.dir, "one")
	var restarts []protocol.ComputerNotice
	turn.Notice = func(n protocol.ComputerNotice) error {
		if n.Event == "terminal_restart" || n.Event == "screen_recording_opened" {
			restarts = append(restarts, n)
		}
		return nil
	}
	if _, err := turn.Client(ctx, true); err == nil {
		t.Fatal("Screen Recording was granted without a terminal restart")
	}
	if err := turn.End(ctx); err != nil {
		t.Fatal(err)
	}
	if len(restarts) != 2 || restarts[0].Event != "screen_recording_opened" || restarts[0].Subject != "" || restarts[1].Subject != "" {
		t.Fatal(restarts)
	}
}

func hostsConsent(t *testing.T, ctx context.Context, dir string) *consent.Store {
	t.Helper()
	db, err := sqlite.Open(ctx, filepath.Join(dir, "state.sqlite"), sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	store, err := consent.OpenSQL(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	return store
}

func TestComputerHostsFromHello(t *testing.T) {
	ctx := limited(t)
	p := newPeer(t, desktop.Permissions{Accessibility: true, ScreenRecording: true})
	p.replies[desktop.ListMethod] = json.RawMessage(`{"apps":[{"bundle_id":"example.host","name":"Host"},{"bundle_id":"example.notes","name":"Notes"}]}`)
	store := hostsConsent(t, ctx, p.dir)
	var ctl desktop.Controller
	turn := ctl.Turn(p, p.dir, "one")
	var refused []string
	turn.Notice = func(n protocol.ComputerNotice) error {
		if n.Event == "app_refused" {
			refused = append(refused, n.Subject)
		}
		return nil
	}
	asked := 0
	h := &Handlers{Turn: turn, Consent: store, Question: func(context.Context, provider.ToolCall) (string, error) { asked++; return `{"choices":["allow"]}`, nil }}
	defer func() {
		if err := turn.End(ctx); err != nil {
			t.Error(err)
		}
	}()
	if _, err := h.authorize(ctx, "example.host", true); err == nil || !strings.Contains(err.Error(), "may not control") {
		t.Fatal(err)
	}
	r, err := store.Get(ctx, consent.Subject{Kind: consent.App, ID: "example.host"})
	if err != nil || r.Decision != "" || asked != 0 || p.history() != "[task/begin]" || len(refused) != 1 || refused[0] != "example.host" {
		t.Fatal(r, err, asked, p.history(), refused)
	}
	out, err := h.run(ctx, provider.ToolCall{Name: apps, Arguments: json.RawMessage(`{}`)})
	if err != nil {
		t.Fatal(err)
	}
	var listed struct {
		Apps []struct {
			BundleID string `json:"bundle_id"`
			Never    bool   `json:"never_control"`
		} `json:"apps"`
	}
	if err := json.Unmarshal([]byte(out), &listed); err != nil || len(listed.Apps) != 2 || !listed.Apps[0].Never || listed.Apps[1].Never {
		t.Fatal(out, err)
	}
}

func TestComputerWithoutHostsControlsNothing(t *testing.T) {
	ctx := limited(t)
	p := newPeer(t, desktop.Permissions{Accessibility: true, ScreenRecording: true})
	p.hosts = nil
	var ctl desktop.Controller
	turn := ctl.Turn(p, p.dir, "one")
	h := &Handlers{Turn: turn, Consent: hostsConsent(t, ctx, p.dir), Question: func(context.Context, provider.ToolCall) (string, error) {
		t.Fatal("asked about an app while the hosts are unknown")
		return "", nil
	}}
	defer func() {
		if err := turn.End(ctx); err != nil {
			t.Error(err)
		}
	}()
	if _, err := h.authorize(ctx, "example.notes", false); err == nil {
		t.Fatal("an app was controlled with no hosts named")
	}
	if _, err := h.run(ctx, provider.ToolCall{Name: apps, Arguments: json.RawMessage(`{}`)}); err == nil {
		t.Fatal("apps were listed as controllable with no hosts named")
	}
	if p.history() != "[task/begin apps/list]" {
		t.Fatal(p.history())
	}
}

func TestComputerLatchAcrossTurnsAndBusy(t *testing.T) {
	for _, event := range []string{desktop.Stopped, desktop.Intervened} {
		t.Run(event, func(t *testing.T) {
			ctx := limited(t)
			p := newPeer(t, desktop.Permissions{Accessibility: true, ScreenRecording: true})
			var ctl desktop.Controller
			first := ctl.Turn(p, p.dir, "one")
			other := ctl.Turn(p, p.dir, "two")
			client, err := first.Client(ctx, true)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = other.Client(ctx, true); err == nil || !strings.Contains(err.Error(), "busy") {
				t.Fatal(err)
			}
			notify := func() {
				p.mu.Lock()
				p.event = event
				p.mu.Unlock()
				if _, err := client.Act(ctx, desktop.Action{App: "example.notes", Action: desktop.Press, Ref: "b1"}); err != nil {
					t.Fatal(err)
				}
			}
			stopped := func(turn *desktop.Turn) {
				if _, err := turn.Client(ctx, true); err == nil || err.Error() != "You stopped Biv. It will continue after your next message." {
					t.Fatal(err)
				}
			}
			notify()
			stopped(first)
			if err = desktop.Resume(filepath.Join(p.dir, "helper")); err != nil {
				t.Fatal(err)
			}
			if _, err = first.Client(ctx, true); err != nil {
				t.Fatal(err)
			}
			notify()
			if err = first.End(ctx); err != nil {
				t.Fatal(err)
			}
			if err = ctl.UserMessage(p.dir, "two"); err != nil {
				t.Fatal(err)
			}
			stopped(other)
			if err = other.End(ctx); err != nil {
				t.Fatal(err)
			}
			if err = ctl.UserMessage(p.dir, "one"); err != nil {
				t.Fatal(err)
			}
			next := ctl.Turn(p, p.dir, "one")
			if _, err = next.Client(ctx, true); err != nil {
				t.Fatal(err)
			}
			if err = next.End(ctx); err != nil {
				t.Fatal(err)
			}
			if got := p.history(); got != "[task/begin window/act task/begin window/act task/end task/begin task/end]" {
				t.Fatal(got)
			}
		})
	}
}

func TestComputerPermissionWaitEndsWithCaller(t *testing.T) {
	p := newPeer(t, desktop.Permissions{})
	p.opened = make(chan struct{})
	parent := limited(t)
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	var ctl desktop.Controller
	turn := ctl.Turn(p, p.dir, "one")
	timedOut := false
	turn.Notice = func(n protocol.ComputerNotice) error {
		if n.Event == "permission_waiting" {
			cancel()
		}
		timedOut = timedOut || n.Event == "permission_timed_out"
		return nil
	}
	result := make(chan error, 1)
	go func() { _, err := turn.Client(ctx, true); result <- err }()
	select {
	case err := <-result:
		if err == nil || timedOut {
			t.Fatal("missing permissions were accepted, or a caller's end read as a timeout", err)
		}
	case <-parent.Done():
		t.Fatal(parent.Err())
	}
	if err := turn.End(parent); err != nil {
		t.Fatal(err)
	}
	if p.history() != "[permissions/open:accessibility]" {
		t.Fatal(p.history())
	}
}

func TestComputerIrreversibleLabels(t *testing.T) {
	for _, tc := range []struct {
		target desktop.Target
		danger bool
	}{
		{desktop.Target{Title: "Order now"}, true}, {desktop.Target{Description: "메일 보내기"}, true},
		{desktop.Target{Title: "영구 삭제"}, true}, {desktop.Target{Subrole: "AXSecureTextField"}, true},
		{desktop.Target{SecureField: true}, true}, {desktop.Target{Title: "Border"}, false}, {desktop.Target{}, false},
	} {
		if (assessment(tc.target).Danger() != nil) != tc.danger {
			t.Fatal(tc)
		}
	}
}
