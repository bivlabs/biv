package desktoptools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/bivlabs/biv/core/internal/desktop"
	"github.com/bivlabs/biv/core/internal/desktop/consent"
	"github.com/bivlabs/biv/core/internal/images"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/store/sqlite"
	"github.com/bivlabs/biv/core/internal/testfixture/computerflow"
	"github.com/bivlabs/biv/core/internal/tools"
	"github.com/bivlabs/biv/core/internal/tools/gate"
	"github.com/bivlabs/biv/core/internal/tools/registry"
)

func TestComputerRecordingInputs(t *testing.T) {
	t.Setenv("TMPDIR", "/private/tmp")
	dir := t.TempDir()
	ctx := limited(t)
	p := peerAt(t, desktop.Permissions{Accessibility: true, ScreenRecording: true}, dir)
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	p.label = "Send"
	p.event = desktop.Stopped
	var trace computerflow.Trace
	db, err := sqlite.Open(ctx, filepath.Join(dir, "state.sqlite"), sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	store, err := consent.OpenSQL(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	pictures, err := images.Open(filepath.Join(dir, "images"))
	if err != nil {
		t.Fatal(err)
	}
	var ctl desktop.Controller
	ask := Question(trace.Ask)
	turn := ctl.Turn(p, dir, "guide")
	turn.Notice = trace.Notice
	defer func() {
		if err := turn.End(ctx); err != nil {
			t.Error(err)
		}
	}()
	h := &Handlers{Turn: turn, Consent: store, Question: ask, Put: pictures.Put, Attach: func(string, images.Ref) {}}
	snapshot, err := Bind(registry.New[int, tools.Assessment]().Snapshot(), h)
	if err != nil {
		t.Fatal(err)
	}
	bound, err := snapshot.Bind(0)
	if err != nil {
		t.Fatal(err)
	}
	g := gate.Gate{Ports: gate.Ports{Validate: bound.Validate, WorkspaceGrant: bound.WorkspaceGrant, Assess: func(context.Context, provider.ToolCall) tools.Assessment { return tools.Assessment{} }, ResolveTarget: h.Assess, RecordActions: func([]tools.Action, string, string) error { return nil }, Run: bound.Execute, AwaitApproval: trace.Approve}}
	for _, call := range []provider.ToolCall{{ID: "observe", Name: observe, Arguments: json.RawMessage(`{"app":"example.notes"}`)}, {ID: "send", Name: Act, Arguments: json.RawMessage(`{"app":"example.notes","ref":"b1","action":"press"}`)}} {
		trace.Start(call)
		r, err := g.Invoke(ctx, gate.Policy{ApprovalPolicy: "guarded"}, call)
		if err != nil {
			t.Fatal(err)
		}
		trace.Finish(call, r.Output)
	}
	if turn.CheckAct() == nil {
		t.Fatal("helper stop did not latch")
	}
	trace.Check(t, "../../server/rpc/testdata/computer-helper.jsonl")
}
