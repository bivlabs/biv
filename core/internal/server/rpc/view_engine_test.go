package rpc

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/testdata/activefixture"
	p "github.com/bivlabs/biv/core/protocol"
)

type viewModel struct {
	provider.Backend
	complete func(context.Context, func(string) error) (provider.Turn, error)
}

func (b viewModel) Complete(ctx context.Context, _ provider.Input, emit func(string) error) (provider.Turn, error) {
	return b.complete(ctx, emit)
}

type viewCredentials struct{}

func (viewCredentials) Get(_ context.Context, _ provider.Name, mode provider.AuthMode) (provider.Credential, error) {
	return provider.Credential{Mode: mode, AccessToken: "fixture"}, nil
}

type viewEngine struct {
	screenFixture
	engine    *core.Engine
	view      *View
	workspace string
}

func engineView(t *testing.T, model provider.Backend) viewEngine {
	t.Helper()
	return engineViewConfig(t, model, core.Config{Directory: t.TempDir()})
}

func engineViewConfig(t *testing.T, model provider.Backend, cfg core.Config) viewEngine {
	t.Helper()
	f := newScreens(t)
	feed := new(core.CommitFeed)
	cfg.Commits, cfg.Credentials = []*core.CommitFeed{feed}, viewCredentials{}
	cfg.Backends = map[provider.Name]provider.Backend{provider.OpenAI: model}
	e, err := activefixture.New(t, t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := e.Close(); err != nil {
			t.Error(err)
		}
	})
	ctx, stop := context.WithCancel(t.Context())
	v, err := RegisterView(ctx, f.server, e, feed, present.English, nil)
	if err != nil {
		stop()
		t.Fatal(err)
	}
	t.Cleanup(func() { stop(); <-v.Done() })
	ws, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return viewEngine{f, e, v, ws}
}
func (f viewEngine) submit(t *testing.T, id, prompt string) core.Run {
	t.Helper()
	req, err := core.ParseRequest(core.Request{RequestID: id, Provider: provider.OpenAI, Auth: provider.APIKey, Model: "fixture", Prompt: prompt, Mode: "work", Workspace: f.workspace, MaxTokens: 100, MaxTurns: 2, Timeout: 15})
	if err != nil {
		t.Fatal(err)
	}
	r, err := f.engine.Submit(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	return r
}
func changeSeq(t *testing.T, m p.Message) uint64 {
	t.Helper()
	var c p.Change
	if json.Unmarshal(m.Params, &c) != nil || c.Seq == 0 {
		t.Fatalf("not a change: %+v", m)
	}
	return c.Seq
}
func TestOrderedScreensAttachDuringCommits(t *testing.T) {
	enter, release := make(chan struct{}, 2), make(chan struct{})
	f := engineView(t, viewModel{complete: func(ctx context.Context, emit func(string) error) (provider.Turn, error) {
		if err := emit("alpha"); err != nil {
			return provider.Turn{}, err
		}
		enter <- struct{}{}
		select {
		case <-release:
		case <-ctx.Done():
			return provider.Turn{}, ctx.Err()
		}
		if err := emit("beta"); err != nil {
			return provider.Turn{}, err
		}
		return provider.Turn{Text: "alphabeta"}, nil
	}})
	left := f.dial(t, nil)
	cut := left.attach(t, p.AttachParams{})
	f.submit(t, "first", "one")
	f.submit(t, "second", "two")
	for range 2 {
		select {
		case <-enter:
		case <-time.After(5 * time.Second):
			t.Fatal("missing provider call")
		}
	}
	right := f.dial(t, nil)
	right.send(t, "cut", "session/attach", p.AttachParams{After: &cut.Seq, Incarnation: cut.Incarnation})
	close(release)
	reply := right.recv(t)
	var resumed p.AttachResult
	if reply.ID != "cut" || json.Unmarshal(reply.Result, &resumed) != nil || resumed.Mode != p.AttachReplay {
		t.Fatalf("attach not first: %+v", reply)
	}
	ended := 0
	for seq := cut.Seq + 1; ended < 2; seq++ {
		a, b := left.recv(t), right.recv(t)
		if changeSeq(t, a) != seq || string(a.Params) != string(b.Params) || a.Method != b.Method {
			t.Fatalf("seq %d differs: %+v / %+v", seq, a, b)
		}
		if a.Method == "turn/completed" {
			ended++
		}
	}
}

func TestErasureForcesRedactedSnapshotAndRevokesBlob(t *testing.T) {
	const secret = "sensitive-address"
	big := strings.Repeat("x", p.MaxMessageBytes) + secret
	release := make(chan struct{})
	f := engineView(t, viewModel{complete: func(ctx context.Context, emit func(string) error) (provider.Turn, error) {
		if err := emit(big); err != nil {
			return provider.Turn{}, err
		}
		select {
		case <-release:
		case <-ctx.Done():
			return provider.Turn{}, ctx.Err()
		}
		return provider.Turn{Text: big}, nil
	}})
	watch := f.dial(t, nil)
	watch.attach(t, p.AttachParams{})
	r := f.submit(t, "source", secret)
	var started p.ItemChanged
	for started.Item.TextRef == "" {
		m := watch.recv(t)
		if m.Method == "item/started" {
			if err := json.Unmarshal(m.Params, &started); err != nil {
				t.Fatal(err)
			}
		}
	}
	screen := f.dial(t, holdNotifications(make(chan struct{})))
	cut := screen.attach(t, p.AttachParams{})
	var ref p.BlobRef
	for _, turn := range cut.Snapshot.Running {
		for _, i := range turn.Items {
			if i.TextRef != "" {
				ref = i.TextRef
			}
		}
	}
	if ref == "" || ref != started.Item.TextRef {
		t.Fatal("active text was not represented by its immutable reference")
	}
	reader := f.dial(t, nil)
	var content strings.Builder
	for {
		reader.send(t, "read", "blob/read", p.BlobReadParams{Blob: ref, Offset: int64(content.Len()), Length: 256 << 10})
		var b p.BlobReadResult
		m := reader.recv(t)
		if m.Error != nil || json.Unmarshal(m.Result, &b) != nil || len(b.Data) == 0 || b.Size != int64(len(big)) {
			t.Fatalf("invalid blob response: %v", m.Error)
		}
		content.Write(b.Data)
		if b.EOF {
			break
		}
	}
	if content.String() != big {
		t.Fatal("chunked bytes differed")
	}
	close(release)
	var latest uint64
	var completed bool
	for {
		m := watch.recv(t)
		latest = changeSeq(t, m)
		if m.Method == "item/completed" {
			var i p.ItemChanged
			if json.Unmarshal(m.Params, &i) != nil {
				t.Fatal("bad completion")
			}
			if i.Item.ID == started.Item.ID {
				completed = i.Item.TextRef == ref
			}
		}
		if m.Method == "turn/completed" {
			break
		}
	}
	if !completed {
		t.Fatal("completion did not carry the entire reply")
	}
	label := core.SessionLabelChange{Workspace: f.workspace, SessionID: r.SessionID, RequestID: "label", Label: secret}
	if _, err := f.engine.ChangeSessionLabel(t.Context(), label); err != nil {
		t.Fatal(err)
	}
	m := watch.recv(t)
	latest = changeSeq(t, m)
	if m.Method != "thread/updated" || !strings.Contains(string(m.Params), secret) {
		t.Fatalf("label not published: %s", m.Params)
	}
	_, events, _, err := f.engine.Snapshot(r.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	var seq uint64
	for _, e := range events {
		if e.Message != nil && e.Message.Role == provider.User {
			seq = e.Sequence
			break
		}
	}
	mark, err := f.engine.Forget(t.Context(), core.ForgetRequest{RequestID: "forget", Key: memory.Key{Scope: "workspace", Workspace: f.workspace}, Source: &core.ForgetSource{RunID: r.ID, Sequence: seq, Start: 0, End: len(secret)}})
	if err != nil {
		t.Fatal(err)
	}
	erase := core.EraseRequest{Records: []memory.Key{mark.Entry.Key}}
	scope, err := f.engine.EraseScope(t.Context(), erase)
	if err != nil {
		t.Fatal(err)
	}
	erase.Token, erase.RequestID, erase.OwnerInput = scope.Token, "erase", &core.OwnerInput{}
	if _, err := f.engine.Erase(t.Context(), erase); err != nil {
		t.Fatal(err)
	}
	watch.eof(t)
	screen.eof(t)
	again := f.dial(t, nil)
	a := again.attach(t, p.AttachParams{After: &latest, Incarnation: cut.Incarnation})
	labels, err := f.engine.SessionLabels(f.workspace)
	if err != nil {
		t.Fatal(err)
	}
	if a.Mode != p.AttachSnapshot || len(a.Snapshot.Threads) != 1 || a.Snapshot.Threads[0].Title != labels[0].Label || strings.Contains(labels[0].Label, secret) {
		t.Fatalf("redaction not installed: %+v", a)
	}
	reader.send(t, "stale", "blob/read", p.BlobReadParams{Blob: ref})
	fault := reader.recv(t).Error
	if fault == nil || fault.Data.Kind != p.ErrNotFound {
		t.Fatalf("erased blob still available: %v", fault)
	}
}

func TestLiveOverflowDuringReplayRecoversOnSocket(t *testing.T) {
	f := engineView(t, viewModel{complete: func(context.Context, func(string) error) (provider.Turn, error) {
		return provider.Turn{Text: "done"}, nil
	}})
	fast := f.dial(t, nil)
	initial := fast.attach(t, p.AttachParams{})
	r := f.submit(t, "run", "work")
	var history []p.Message
	for {
		m := fast.recv(t)
		history = append(history, m)
		if m.Method == "turn/completed" {
			break
		}
	}
	params := p.AttachParams{After: &initial.Seq, Incarnation: initial.Incarnation}
	stalled := f.dial(t, holdNotifications(make(chan struct{})))
	if a := stalled.attach(t, params); a.Mode != p.AttachReplay {
		t.Fatal(a.Mode)
	}
	var rev uint64
	for i := range 33 {
		label := fmt.Sprintf("revision-%d", i)
		e, err := f.engine.ChangeSessionLabel(t.Context(), core.SessionLabelChange{Workspace: f.workspace, SessionID: r.SessionID, RequestID: label, ExpectedRevision: rev, Label: label})
		if err != nil {
			t.Fatal(err)
		}
		rev = e.Sequence
		m := fast.recv(t)
		if m.Method != "thread/updated" {
			t.Fatal(m.Method)
		}
		history = append(history, m)
	}
	stalled.eof(t)
	recovered := f.dial(t, nil)
	a := recovered.attach(t, params)
	if a.Mode != p.AttachReplay || int(a.Seq) != len(history) {
		t.Fatalf("bad recovery cut %+v", a)
	}
	for i, want := range history {
		got := recovered.recv(t)
		if changeSeq(t, got) != uint64(i+1) || got.Method != want.Method || string(got.Params) != string(want.Params) {
			t.Fatalf("recovery differs at %d", i)
		}
	}
}
