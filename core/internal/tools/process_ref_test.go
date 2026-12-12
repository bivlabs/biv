package tools_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/processes"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
	"github.com/bivlabs/biv/core/internal/tools/registry"
)

type processRefFixture struct {
	t       *testing.T
	manager *processes.Manager
	seq     int
}

func newProcessRefFixture(t *testing.T) *processRefFixture {
	manager, err := processes.New(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := manager.Close(); err != nil {
			t.Error(err)
		}
	})
	return &processRefFixture{t: t, manager: manager}
}

func (f *processRefFixture) bound(session string, loop bool) *registry.Bound[tools.Assessment] {
	workspace := f.t.TempDir()
	return tools.BoundWorkspaceForTest(f.t, tools.Executor{Workspace: workspace, Policy: tools.Policy{Exec: true},
		Processes: f.manager, LoopTools: loop, ProcessOwner: processes.Owner{RunID: "run-" + session, SessionID: session, Workspace: workspace}})
}

func (f *processRefFixture) call(b *registry.Bound[tools.Assessment], name string, args any) (string, error) {
	f.t.Helper()
	data, err := json.Marshal(args)
	if err != nil {
		f.t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(f.t.Context(), 10*time.Second)
	defer cancel()
	return b.Execute(ctx, provider.ToolCall{ID: name, Name: name, Arguments: data})
}

func (f *processRefFixture) start(b *registry.Bound[tools.Assessment], label string, argv ...string) processes.Record {
	f.t.Helper()
	f.seq++
	out, err := f.call(b, "process_start", map[string]any{"request_id": "start-" + string(rune('a'+f.seq)), "argv": argv, "label": label})
	var record processes.Record
	if err != nil || json.Unmarshal([]byte(out), &record) != nil || record.ID == "" {
		f.t.Fatalf("start %q: %s %v", label, out, err)
	}
	return record
}

type processRefResult struct {
	Reference  string `json:"reference"`
	Candidates []struct {
		ID string `json:"id"`
	} `json:"candidates"`
	Process         *processes.Record `json:"process"`
	Events          []processes.Event `json:"events"`
	CancelRequested *bool             `json:"cancel_requested"`
}

func (f *processRefFixture) read(b *registry.Bound[tools.Assessment], name, ref string) processRefResult {
	f.t.Helper()
	out, err := f.call(b, name, map[string]any{"ref": ref, "after": 0})
	var result processRefResult
	if err != nil || json.Unmarshal([]byte(out), &result) != nil {
		f.t.Fatalf("%s %q: %s %v", name, ref, out, err)
	}
	return result
}

func (f *processRefFixture) cancel(b *registry.Bound[tools.Assessment], args map[string]any) (processRefResult, string) {
	f.t.Helper()
	out, err := f.call(b, "process_cancel", args)
	var result processRefResult
	if err != nil || json.Unmarshal([]byte(out), &result) != nil {
		f.t.Fatalf("cancel %v: %s %v", args, out, err)
	}
	return result, out
}

func (f *processRefFixture) state(b *registry.Bound[tools.Assessment], id string) processes.State {
	f.t.Helper()
	out, err := f.call(b, "process_read", map[string]any{"id": id, "after": 0})
	var result processRefResult
	if err != nil || json.Unmarshal([]byte(out), &result) != nil || result.Process == nil {
		f.t.Fatalf("read %s: %s %v", id, out, err)
	}
	return result.Process.State
}

func (r processRefResult) ids() []string {
	var ids []string
	for _, c := range r.Candidates {
		ids = append(ids, c.ID)
	}
	return ids
}

func TestProcessReferenceReadsTheOneThatFits(t *testing.T) {
	f := newProcessRefFixture(t)
	b := f.bound("session", true)
	dev := f.start(b, "dev server", "/bin/cat")
	build := f.start(b, "site build", "/bin/sh", "-c", "exit 3")
	if got := f.read(b, "process_read", "Dev"); got.Process == nil || got.Process.ID != dev.ID || got.Reference != "" {
		t.Fatalf("dev read: %+v", got)
	}
	done := f.read(b, "process_wait", "build")
	if done.Process == nil || done.Process.ID != build.ID || done.Process.State == processes.Running ||
		done.Process.ExitCode == nil || *done.Process.ExitCode != 3 {
		t.Fatalf("finished build: %+v", done.Process)
	}
	f.start(b, "lint", "/bin/cat")
	lint := f.start(b, "lint", "/bin/cat")
	if got := f.read(b, "process_read", "lint"); got.Process == nil || got.Process.ID != lint.ID {
		t.Fatalf("repeated lint read %+v, want %s", got.Process, lint.ID)
	}
	exact := f.start(b, "docs", "/bin/cat")
	f.start(b, "docs preview", "/bin/cat")
	if got := f.read(b, "process_read", "docs"); got.Process == nil || got.Process.ID != exact.ID {
		t.Fatalf("exact label read %+v, want %s", got.Process, exact.ID)
	}
}

func TestProcessReferenceNamesEveryFitAndReadsNone(t *testing.T) {
	f := newProcessRefFixture(t)
	b := f.bound("session", true)
	api := f.start(b, "test api", "/bin/cat")
	web := f.start(b, "test web", "/bin/cat")
	other := f.start(f.bound("other", true), "worker", "/bin/cat")
	got := f.read(b, "process_read", "test")
	if got.Reference != "ambiguous" || got.Process != nil || got.Events != nil ||
		!slices.Equal(got.ids(), []string{web.ID, api.ID}) {
		t.Fatalf("two fits: %+v", got)
	}
	none := f.read(b, "process_wait", "worker")
	if none.Reference != "none" || none.Process != nil || slices.Contains(none.ids(), other.ID) ||
		!slices.Equal(none.ids(), []string{web.ID, api.ID}) {
		t.Fatalf("another session's process or wrong list: %+v", none)
	}
}

func TestProcessReferenceOnlyInLoopRuns(t *testing.T) {
	f := newProcessRefFixture(t)
	loop := f.bound("session", true)
	f.start(loop, "dev server", "/bin/cat")
	plain := f.bound("session", false)
	if _, err := f.call(plain, "process_start", map[string]any{"request_id": "plain", "argv": []string{"/bin/cat"}, "label": "x"}); !errors.Is(err, tools.ErrArguments) {
		t.Fatalf("plain start with label: %v", err)
	}
	if _, err := f.call(plain, "process_read", map[string]any{"ref": "dev", "after": 0}); !errors.Is(err, tools.ErrArguments) {
		t.Fatalf("plain read by ref: %v", err)
	}
	if _, err := f.call(plain, "process_cancel", map[string]any{"ref": "dev"}); !errors.Is(err, tools.ErrArguments) {
		t.Fatalf("plain cancel by ref: %v", err)
	}
	if _, err := f.call(loop, "process_input", map[string]any{"ref": "dev", "request_id": "in", "text": "x", "eof": false}); !errors.Is(err, tools.ErrArguments) {
		t.Fatalf("input by ref: %v", err)
	}
	var props struct {
		Properties map[string]json.RawMessage `json:"properties"`
		Required   []string                   `json:"required"`
	}
	for _, def := range plain.Definitions() {
		if def.Name == "process_start" || def.Name == "process_read" || def.Name == "process_cancel" {
			if json.Unmarshal(def.Parameters, &props) != nil || props.Properties["label"] != nil || props.Properties["ref"] != nil {
				t.Fatalf("plain %s offers a reference: %s", def.Name, def.Parameters)
			}
		}
	}
	for _, def := range loop.Definitions() {
		props.Properties, props.Required = nil, nil
		switch def.Name {
		case "process_cancel":
			if json.Unmarshal(def.Parameters, &props) != nil || props.Properties["ref"] == nil || slices.Contains(props.Required, "id") {
				t.Fatalf("loop cancel offers no reference: %s", def.Parameters)
			}
		case "process_input":
			if json.Unmarshal(def.Parameters, &props) != nil || props.Properties["ref"] != nil {
				t.Fatalf("loop input offers a reference: %s", def.Parameters)
			}
		}
	}
}

func TestProcessReferenceCancelsOnlyTheOneMeant(t *testing.T) {
	f := newProcessRefFixture(t)
	b := f.bound("session", true)
	dev := f.start(b, "dev server", "/bin/cat")
	site := f.start(b, "site build", "/bin/cat")
	if got, _ := f.cancel(b, map[string]any{"ref": "dev server"}); got.CancelRequested == nil || !*got.CancelRequested || got.Reference != "" {
		t.Fatalf("cancel dev server: %+v", got)
	}
	if got := f.read(b, "process_wait", "dev"); got.Process == nil || got.Process.ID != dev.ID || got.Process.State != processes.Cancelled {
		t.Fatalf("dev server after cancel: %+v", got.Process)
	}
	if state := f.state(b, site.ID); state != processes.Running {
		t.Fatalf("site build state %s, want running", state)
	}
}

func TestProcessReferenceCancelStopsNothingWhenUnsure(t *testing.T) {
	f := newProcessRefFixture(t)
	b := f.bound("session", true)
	api := f.start(b, "test api", "/bin/cat")
	web := f.start(b, "test web", "/bin/cat")
	foreign := f.bound("other", true)
	other := f.start(foreign, "worker", "/bin/cat")
	got, _ := f.cancel(b, map[string]any{"ref": "test"})
	if got.Reference != "ambiguous" || got.CancelRequested != nil || !slices.Equal(got.ids(), []string{web.ID, api.ID}) {
		t.Fatalf("two fits: %+v", got)
	}
	none, _ := f.cancel(b, map[string]any{"ref": "worker"})
	if none.Reference != "none" || none.CancelRequested != nil || slices.Contains(none.ids(), other.ID) {
		t.Fatalf("another session's process: %+v", none)
	}
	for _, id := range []string{api.ID, web.ID} {
		if state := f.state(b, id); state != processes.Running {
			t.Fatalf("%s state %s after an unsure cancel", id, state)
		}
	}
	if state := f.state(foreign, other.ID); state != processes.Running {
		t.Fatalf("other session's process state %s", state)
	}
}

func TestProcessReferenceCancelSaysAFinishedOneEnded(t *testing.T) {
	f := newProcessRefFixture(t)
	b := f.bound("session", true)
	build := f.start(b, "build", "/bin/sh", "-c", "exit 3")
	if got := f.read(b, "process_wait", "build"); got.Process == nil || got.Process.State == processes.Running {
		t.Fatalf("build did not finish: %+v", got.Process)
	}
	for _, args := range []map[string]any{{"ref": "build"}, {"id": build.ID}} {
		got, _ := f.cancel(b, args)
		if got.CancelRequested == nil || *got.CancelRequested || got.Process == nil || got.Process.ID != build.ID ||
			got.Process.State == processes.Running || got.Process.ExitCode == nil || *got.Process.ExitCode != 3 {
			t.Fatalf("cancel finished %v: %+v %+v", args, got, got.Process)
		}
	}
	if _, out := f.cancel(f.bound("session", false), map[string]any{"id": build.ID}); out != `{"cancel_requested":true}` {
		t.Fatalf("plain cancel of a finished process: %s", out)
	}
}
