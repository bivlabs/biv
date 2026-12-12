package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/diagnostics"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/testdata/activefixture"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
	p "github.com/bivlabs/biv/core/protocol"
)

type diagnosticsFixture struct {
	dir   string
	e     *core.Engine
	s     *Threads
	calls *atomic.Int64
}

func diagnosticsEngine(t *testing.T, ctx context.Context) diagnosticsFixture {
	t.Helper()
	calls := new(atomic.Int64)
	b := &settlementBackend{reply: func(ctx context.Context, in provider.Input) (provider.Turn, error) {
		calls.Add(1)
		if strings.Contains(in.Messages[len(in.Messages)-1].Content, "fine") {
			return provider.Turn{Text: "Done."}, nil
		}
		if strings.Contains(in.Messages[len(in.Messages)-1].Content, "hold") {
			<-ctx.Done()
			return provider.Turn{}, ctx.Err()
		}
		failure := provider.HTTPFailure(&http.Response{StatusCode: 429, Header: http.Header{}}, "")
		failure.Body = []byte(`{"error":"refused"}`)
		return provider.Turn{}, failure
	}}
	dir := t.TempDir()
	e, err := activefixture.New(t, ctx, core.Config{Directory: dir, Credentials: b,
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: b}, RetryBaseDelay: time.Millisecond})
	storagecheck.OK(t, err)
	t.Cleanup(func() { storagecheck.OK(t, e.Close()) })
	return diagnosticsFixture{dir: dir, e: e, s: NewThreads(e, present.English), calls: calls}
}

func (f diagnosticsFixture) submit(t *testing.T, ctx context.Context, prompt string) core.Run {
	t.Helper()
	ws, err := filepath.EvalSymlinks(t.TempDir())
	storagecheck.OK(t, err)
	r, err := core.ParseRequest(core.Request{RequestID: strings.ReplaceAll(prompt, " ", "-"), Provider: provider.OpenAI, Auth: provider.APIKey, Model: "fixture",
		Prompt: prompt, Mode: "work", Workspace: ws, MaxTokens: 100, MaxTurns: 2, Timeout: 10})
	storagecheck.OK(t, err)
	run, err := f.e.Submit(ctx, r)
	storagecheck.OK(t, err)
	return run
}

func (f diagnosticsFixture) settled(t *testing.T, ctx context.Context, id core.RunID) core.Run {
	t.Helper()
	for {
		run, changed, err := f.e.Status(id)
		storagecheck.OK(t, err)
		if run.State != core.Running {
			return run
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-changed:
		}
	}
}

func (f diagnosticsFixture) ref(t *testing.T, id core.RunID) string {
	t.Helper()
	run, _, err := f.e.Status(id)
	storagecheck.OK(t, err)
	for pos := uint64(0); pos < run.Sequence; {
		_, batch, _, err := f.e.EventBatch(id, pos)
		storagecheck.OK(t, err)
		for _, ev := range batch {
			pos = ev.Sequence
			if ev.Recovery != nil && ev.Recovery.DiagnosticRef != "" {
				return ev.Recovery.DiagnosticRef
			}
		}
	}
	t.Fatalf("run %s kept no diagnostic body", id)
	return ""
}

func (f diagnosticsFixture) rewrite(t *testing.T, ref string, change func(*diagnostics.Record)) {
	t.Helper()
	record, err := f.e.Diagnostics.Get(ref)
	storagecheck.OK(t, err)
	change(&record)
	data, err := json.Marshal(record)
	storagecheck.OK(t, err)
	path := filepath.Join(f.dir, "diagnostics", ref+".json")
	_, err = os.Stat(path)
	storagecheck.OK(t, err)
	storagecheck.OK(t, os.WriteFile(path, data, 0600))
}

func TestTurnDiagnosticsHoldOnlyThatRunMasked(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	f := diagnosticsEngine(t, ctx)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	manager := offerCaller(t, ctx, f.s, control.ManageGrant)
	first, second := f.submit(t, ctx, "fail first"), f.submit(t, ctx, "fail second")
	for _, id := range []core.RunID{first.ID, second.ID} {
		if run := f.settled(t, ctx, id); run.State != core.Failed {
			t.Fatalf("%s ended %s", id, run.State)
		}
	}
	firstRef, secondRef := f.ref(t, first.ID), f.ref(t, second.ID)
	secret := "ghp" + "_" + strings.Repeat("a1B2", 9)
	f.rewrite(t, firstRef, func(r *diagnostics.Record) { r.Body = "marker-first at " + home + "/shop/app.log with " + secret })
	f.rewrite(t, secondRef, func(r *diagnostics.Record) { r.Body = "marker-second" })

	got, err := TurnDiagnostics{f.s}.Read(ctx, manager, p.TurnDiagnosticsParams{Turn: p.TurnID(first.ID)})
	storagecheck.OK(t, err)
	data, err := json.Marshal(got)
	storagecheck.OK(t, err)
	for _, absent := range []string{"marker-second", string(second.ID), secret, home} {
		if bytes.Contains(data, []byte(absent)) {
			t.Fatalf("bundle holds %q: %s", absent, data)
		}
	}
	if got.Turn != p.TurnID(first.ID) || got.State != string(core.Failed) || got.Failure == nil || got.Failure.FailureReason == "" ||
		len(got.Bodies) != 1 || got.Bodies[0].ID != firstRef || got.Bodies[0].Body != "marker-first at ~/shop/app.log with [secret]" ||
		got.Masked != (p.ExportMasked{Secrets: 1, HomePaths: 1}) || len(got.Log) == 0 || got.LogDropped != 0 ||
		got.Input.PromptBytes != len("fail first") {
		t.Fatalf("bundle: %s", data)
	}
	for i, line := range got.Log {
		if line.Kind == "" || i > 0 && line.Sequence <= got.Log[i-1].Sequence {
			t.Fatalf("log line %d: %+v", i, line)
		}
	}

	f.rewrite(t, firstRef, func(r *diagnostics.Record) { r.RunID, r.Body = string(second.ID), "marker-moved" })
	got, err = TurnDiagnostics{f.s}.Read(ctx, manager, p.TurnDiagnosticsParams{Turn: p.TurnID(first.ID)})
	storagecheck.OK(t, err)
	if len(got.Bodies) != 0 || got.Masked != (p.ExportMasked{}) {
		t.Fatalf("another run's record was read: %+v", got.Bodies)
	}
}

func TestTurnDiagnosticsRefusals(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	f := diagnosticsEngine(t, ctx)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	manager, reader := offerCaller(t, ctx, f.s, control.ManageGrant), offerCaller(t, ctx, f.s)
	failed := f.submit(t, ctx, "fail")
	f.settled(t, ctx, failed.ID)
	held := f.submit(t, ctx, "hold")
	for _, tc := range []struct {
		who  control.Principal
		turn core.RunID
		want error
	}{
		{reader, failed.ID, control.ErrForbidden},
		{reader, "unknown", control.ErrForbidden},
		{manager, "unknown", core.ErrNotFound},
		{manager, held.ID, core.ErrConflict},
	} {
		got, err := TurnDiagnostics{f.s}.Read(ctx, tc.who, p.TurnDiagnosticsParams{Turn: p.TurnID(tc.turn)})
		if !errors.Is(err, tc.want) || !reflect.DeepEqual(got, p.TurnDiagnostics{}) {
			t.Fatalf("%s: %v %+v", tc.turn, err, got)
		}
	}
}

func TestTurnDiagnosticsFitKeepsTheNewestLines(t *testing.T) {
	const total = 2000
	lines, masks := make([]p.DiagnosticsLine, total), make([]p.ExportMasked, total)
	for i := range lines {
		lines[i] = p.DiagnosticsLine{Sequence: uint64(i + 1), Kind: "state", Detail: strings.Repeat("x", diagnosticsMaxDetail)}
		masks[i] = p.ExportMasked{Secrets: 1}
	}
	out, err := diagnosticsFit(p.TurnDiagnostics{Turn: "fit", Log: []p.DiagnosticsLine{}, Bodies: []p.DiagnosticsBody{}},
		p.ExportMasked{HomePaths: 2}, lines, masks)
	storagecheck.OK(t, err)
	data, err := json.Marshal(out)
	storagecheck.OK(t, err)
	one, err := json.Marshal(lines[0])
	storagecheck.OK(t, err)
	kept := len(out.Log)
	if len(data) > diagnosticsMaxBytes || len(data)+len(one)+1 <= diagnosticsMaxBytes || out.LogDropped == 0 ||
		out.LogDropped+kept != total || out.Log[0].Sequence != uint64(out.LogDropped+1) || out.Log[kept-1].Sequence != total ||
		out.Masked != (p.ExportMasked{Secrets: kept, HomePaths: 2}) {
		t.Fatalf("size %d, dropped %d, kept %d, masked %+v", len(data), out.LogDropped, kept, out.Masked)
	}
}
