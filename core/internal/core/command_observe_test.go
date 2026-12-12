package core

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/evidence"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
)

type obsFixture struct {
	t *testing.T
	r runTools
	x tools.Executor
	j *journal
}

func newObsFixture(t *testing.T) *obsFixture {
	t.Helper()
	dir, ws := t.TempDir(), t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "runs"), 0700); err != nil {
		t.Fatal(err)
	}
	j, err := openJournal(filepath.Join(dir, "runs", "run.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := j.close(); err != nil {
			t.Error(err)
		}
	})
	run := Run{ID: "fixture", Request: Request{Workspace: ws, AllowExec: true, AllowWrite: true, Mode: "work"}}
	if err := j.append(Event{Kind: "run_created", Run: &run}); err != nil {
		t.Fatal(err)
	}
	e := &Engine{config: Config{Directory: dir}, runs: map[RunID]*activeRun{run.ID: {journal: j}}}
	r, x := e.runExecutor(t.Context(), j, run, run.Request)
	f := &obsFixture{t, r, x, j}
	f.file("check.sh", "printf x >> launches\nprintf generated >> cache/a\n")
	if err := os.Mkdir(filepath.Join(ws, "cache"), 0700); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *obsFixture) file(name, data string) {
	f.t.Helper()
	if err := os.WriteFile(filepath.Join(f.x.Workspace, name), []byte(data), 0600); err != nil {
		f.t.Fatal(err)
	}
}
func (f *obsFixture) basis(path string, ranged bool) uint64 {
	f.t.Helper()
	a := map[string]any{"path": path}
	if ranged {
		a["offset_bytes"], a["limit_bytes"] = 0, 8
	}
	b, err := json.Marshal(a)
	if err != nil {
		f.t.Fatal(err)
	}
	c := provider.ToolCall{Name: "read_file", ID: "read", Arguments: b}
	if err := f.j.append(Event{Kind: "tool_started", ToolCall: &c}); err != nil {
		f.t.Fatal(err)
	}
	s, err := workspaceBinding(f.t, f.x).Execute(f.t.Context(), c)
	if err != nil {
		f.t.Fatal(err)
	}
	m, err := toolResultMessage(c.ID, s, nil)
	if err != nil {
		f.t.Fatal(err)
	}
	if err := f.j.append(Event{Kind: "message", Message: &m}); err != nil {
		f.t.Fatal(err)
	}
	return f.j.run.Sequence
}
func obsCall(decl string) provider.ToolCall {
	return provider.ToolCall{ID: "check", Name: "run_command", Arguments: []byte(`{"argv":["/bin/sh","check.sh"],"timeout_seconds":10,"observe":` + decl + `}`)}
}

func (f *obsFixture) execute(c provider.ToolCall) error {
	f.t.Helper()
	if err := f.j.append(Event{Kind: "tool_started", ToolCall: &c}); err != nil {
		f.t.Fatal(err)
	}
	x := f.x
	local, err := f.r.prepareCommandObservation(f.t.Context(), &x, c)
	var output string
	if err == nil {
		output, err = workspaceBinding(f.t, x).Execute(f.t.Context(), local)
	}
	var failure *commandObservationError
	if errors.As(err, &failure) {
		b, e := json.Marshal(failure)
		if e != nil {
			f.t.Fatal(e)
		}
		output = string(b)
	}
	m, e := toolResultMessage(c.ID, output, err)
	if e != nil {
		f.t.Fatal(e)
	}
	if e := f.j.append(Event{Kind: "message", Message: &m}); e != nil {
		f.t.Fatal(e)
	}
	return err
}
func (f *obsFixture) launches(want int) {
	f.t.Helper()
	b, err := os.ReadFile(filepath.Join(f.x.Workspace, "launches"))
	if err != nil && !(want == 0 && errors.Is(err, os.ErrNotExist)) {
		f.t.Fatal(err)
	}
	if string(b) != strings.Repeat("x", want) {
		f.t.Fatalf("process count: got %q, want %d", b, want)
	}
}

func TestCommandObservationPreflightCorrection(t *testing.T) {
	f := newObsFixture(t)
	for _, name := range []string{"cache/a", "cache/b"} {
		f.file(name, "")
		if err := os.Truncate(filepath.Join(f.x.Workspace, name), 33<<20); err != nil {
			t.Fatal(err)
		}
	}
	basis := f.basis("check.sh", true)
	const initial = `{"paths":["."],"graph_plan":{"required_inputs":["check.sh"]}}`
	c := obsCall(initial)
	var reject *commandObservationError
	if err := f.execute(c); !errors.As(err, &reject) || !strings.Contains(reject.Reason, "67108864") {
		t.Fatalf("missing cumulative source-limit rejection: %v", err)
	}
	f.launches(0)
	_, events, _, err := f.j.snapshot(0)
	if err != nil {
		t.Fatal(err)
	}
	ev := events[reject.Sequence-1]
	if ev.Kind != "command_observation_rejected" || ev.ToolCall == nil || !bytes.Equal(ev.ToolCall.Arguments, c.Arguments) || ev.Text != reject.Reason {
		t.Fatalf("rejection lost original call: %+v", ev)
	}
	var result struct {
		Kind      string
		Sequence  uint64
		Reason    string
		ToolError string `json:"tool_error"`
	}
	if msg := events[len(events)-1].Message; msg == nil || !msg.IsError || json.Unmarshal([]byte(msg.Content), &result) != nil || result.Kind != ev.Kind || result.Sequence != ev.Sequence || result.ToolError == "" {
		t.Fatalf("unusable correction result: %+v", msg)
	}
	for _, e := range events {
		if e.Command != nil || e.Workspace != nil {
			t.Fatalf("failed preflight became an observation: %s", e.Kind)
		}
	}
	fix := obsCall(fmt.Sprintf(`{"paths":["."],"graph_plan":{"required_inputs":["check.sh"],"artifact_paths":["cache"]},"basis_sequences":[%d],"revises_sequence":%d}`, basis, reject.Sequence))
	changed := fix
	changed.Arguments = bytes.Replace(fix.Arguments, []byte(`"check.sh"]`), []byte(`"another-check.sh"]`), 1)
	if err := f.execute(changed); !errors.Is(err, ErrConflict) {
		t.Fatalf("different command inherited the rejection: %v", err)
	}
	changed.Arguments = bytes.Replace(fix.Arguments, []byte(`"timeout_seconds":10`), []byte(`"timeout_seconds":20`), 1)
	if err := f.execute(changed); !errors.Is(err, ErrConflict) {
		t.Fatalf("changed timeout inherited the rejection: %v", err)
	}
	if err := f.execute(fix); err != nil {
		t.Fatal(err)
	}
	f.launches(1)
	_, events, _, err = f.j.snapshot(ev.Sequence)
	if err != nil {
		t.Fatal(err)
	}
	var start, end Event
	for _, e := range events {
		switch e.Kind {
		case "workspace_baseline":
			t.Fatal("command manufactured a global baseline")
		case "command_started":
			if start.Sequence != 0 {
				t.Fatal("duplicate start")
			}
			start = e
		case "command_finished":
			if end.Sequence != 0 {
				t.Fatal("duplicate finish")
			}
			end = e
		}
	}
	if start.Command == nil || end.Command == nil || end.Command.StartedSequence != start.Sequence || end.Command.Receipt.ExitCode == nil || *end.Command.Receipt.ExitCode != 0 {
		t.Fatal("command missing actual process receipts")
	}
	a, b := start.Command.Before, end.Command.After
	if b == nil || !a.Complete || !b.Complete || a.PlanSHA256 == "" || a.PlanSHA256 != b.PlanSHA256 || !reflect.DeepEqual(a.Scope, b.Scope) || !reflect.DeepEqual(a, end.Command.Before) {
		t.Fatal("before and after did not use one fixed plan")
	}
	for _, o := range []evidence.Observation{a, *b} {
		for _, pair := range []struct {
			ref      *evidence.ManifestRef
			artifact bool
		}{{o.Artifacts, true}, {o.Manifest, false}} {
			if pair.ref == nil {
				t.Fatal("missing inventory")
			}
			page, err := f.r.engine.Manifest(t.Context(), f.r.run.ID, end.Sequence, pair.ref.SHA256, 0, 32)
			if err != nil {
				t.Fatal(err)
			}
			names := []string{}
			for _, row := range page.Entries {
				names = append(names, row.Path)
				if strings.HasPrefix(row.Path, "cache") != pair.artifact {
					t.Fatal("source and artifact inventory mixed", row.Path)
				}
			}
			if pair.artifact && !reflect.DeepEqual(names, []string{"cache", "cache/a", "cache/b"}) {
				t.Fatalf("incomplete artifacts: %v", names)
			}
		}
	}
	if a.Artifacts.SHA256 == b.Artifacts.SHA256 {
		t.Fatal("artifact change unaccounted for")
	}
	if err := f.execute(fix); !errors.Is(err, ErrConflict) {
		t.Fatalf("executed command revised: %v", err)
	}
	f.launches(1)
}

func TestCommandObservationRequiredCachesRemainSource(t *testing.T) {
	f := newObsFixture(t)
	for _, n := range []string{"cache/a", "cache/b"} {
		f.file(n, "")
		if err := os.Truncate(filepath.Join(f.x.Workspace, n), 40<<20); err != nil {
			t.Fatal(err)
		}
	}
	initial := obsCall(`{"paths":["."],"graph_plan":{"required_inputs":["cache/a","cache/b","check.sh"]}}`)
	var reject *commandObservationError
	if err := f.execute(initial); !errors.As(err, &reject) || !strings.Contains(reject.Reason,
		"cache/b: evidence limit exceeded: cumulative source streaming budget: used 41943040 bytes, next 41943040 bytes, limit 67108864 bytes") {
		t.Fatalf("required caches did not exceed cumulative limit: %v", err)
	}
	for _, rev := range []string{"", fmt.Sprintf(`,"revises_sequence":%d`, reject.Sequence)} {
		if err := f.execute(obsCall(`{"paths":["check.sh"],"graph_plan":{"required_inputs":["check.sh"]}` + rev + `}`)); !errors.Is(err, ErrConflict) {
			t.Fatalf("dropped required cache passed: %v", err)
		}
	}
	f.launches(0)
}

func TestCommandObservationRejectsMalformedDeclaration(t *testing.T) {
	f := newObsFixture(t)
	for _, raw := range []string{
		`null`, `{}`, `{"paths":[],"graph_plan":{"required_inputs":[]}}`, `{"paths":["../x"],"graph_plan":{"required_inputs":[]}}`,
		`{"paths":["."],"graph_plan":{"required_inputs":null}}`, `{"paths":["."],"exclude":[],"graph_plan":{"required_inputs":[]}}`,
		`{"paths":["."],"graph_plan":{"required_inputs":[],"anchor_ceiling":false}}`, `{"paths":["."],"template_sha256":"","graph_plan":{"required_inputs":[]}}`,
		`{"paths":["check.sh"],"graph_plan":{"required_inputs":["other"]}}`, `{"paths":["."],"graph_plan":{"required_inputs":[]},"basis_sequences":[0]}`,
		`{"paths":["."],"graph_plan":{"required_inputs":[]},"basis_sequences":[1,1]}`, `{"paths":["."],"graph_plan":{"required_inputs":[]},"revises_sequence":0}`,
		`{"paths":["."],"graph_plan":{"required_inputs":[],"artifact_paths":["cache"]}}`, `{"paths":["."],"paths":["cache"],"graph_plan":{"required_inputs":[]}}`,
		`{"paths":["."],"Graph_plan":{"required_inputs":[]}}`, `{"paths":["."],"graph_plan":{"required_inputs":[]},"basis_sequences":[` + strings.Repeat("1,", 32) + `2]}`,
	} {
		if err := f.execute(obsCall(raw)); err == nil {
			t.Fatalf("malformed declaration accepted: %s", raw)
		}
	}
	f.launches(0)
}

func TestCommandObservationRequiresFreshLocalSource(t *testing.T) {
	for _, scenario := range []string{"plain", "range", "stale", "hosted", "foreign", "failed", "uncited-read-mask", "future", "start-not-result", "not-required", "written-mask", "literal-mask", "missing-source", "redacted"} {
		t.Run(scenario, func(t *testing.T) {
			f := newObsFixture(t)
			f.file("source.txt", "artifact directory: cache\n")
			seq := f.basis("source.txt", scenario != "plain")
			required, artifact := `"source.txt"`, `"cache"`
			switch scenario {
			case "stale":
				f.file("source.txt", "artifact directory: changed\n")
			case "missing-source":
				if err := os.Remove(filepath.Join(f.x.Workspace, "source.txt")); err != nil {
					t.Fatal(err)
				}
			case "foreign":
				f.r.run.ID = "different"
			case "hosted":
				if err := recordHostedForObs(f); err != nil {
					t.Fatal(err)
				}
				seq = f.j.run.Sequence
			case "failed":
				c := provider.ToolCall{Name: "read_file", ID: "missing", Arguments: []byte(`{"path":"absent"}`)}
				if err := f.j.append(Event{Kind: "tool_started", ToolCall: &c}); err != nil {
					t.Fatal(err)
				}
				s, err := workspaceBinding(t, f.x).Execute(t.Context(), c)
				if err == nil {
					t.Fatal("expected failed read")
				}
				m, err := toolResultMessage(c.ID, s, err)
				if err != nil {
					t.Fatal(err)
				}
				if err := f.j.append(Event{Kind: "message", Message: &m}); err != nil {
					t.Fatal(err)
				}
				seq = f.j.run.Sequence
			case "uncited-read-mask":
				f.file("cache/read.txt", "input")
				f.basis("cache/read.txt", false)
			case "future":
				seq += 1000
			case "start-not-result":
				seq--
			case "not-required":
				required = `"check.sh"`
			case "written-mask":
				_, err := workspaceBinding(t, f.x).Execute(t.Context(), provider.ToolCall{Name: "write_file", ID: "write", Arguments: []byte(`{"path":"cache/written","content":"source"}`)})
				if err != nil {
					t.Fatal(err)
				}
			case "literal-mask":
				artifact = `"check.sh"`
			case "redacted":
				if err := f.j.append(Event{Kind: "message", Redaction: &EventRedaction{}}); err != nil {
					t.Fatal(err)
				}
			}
			err := f.execute(obsCall(fmt.Sprintf(`{"paths":["."],"graph_plan":{"required_inputs":[%s],"artifact_paths":[%s]},"basis_sequences":[%d]}`, required, artifact, seq)))
			if scenario == "plain" || scenario == "range" {
				if err != nil {
					t.Fatal(err)
				}
				f.launches(1)
			} else {
				if err == nil {
					t.Fatal("invalid basis or masked source accepted")
				}
				f.launches(0)
			}
		})
	}
}

func recordHostedForObs(f *obsFixture) error {
	_, _, err := f.r.recordHosted(f.t.Context(), f.x, []provider.HostedCall{{Call: provider.ToolCall{Name: "read_file", ID: "read", Arguments: []byte(`{"path":"source.txt"}`)}, Result: "artifact directory: cache\n"}})
	return err
}

func TestCommandObservationCorrectionRetainsWrittenTarget(t *testing.T) {
	f := newObsFixture(t)
	_, err := workspaceBinding(t, f.x).Execute(t.Context(), provider.ToolCall{Name: "write_file", ID: "written", Arguments: []byte(`{"path":"notes.txt","content":"keep"}`)})
	if err != nil {
		t.Fatal(err)
	}
	f.j.evidenceBytes = (32 << 20) - (8 << 20)
	var rejection *commandObservationError
	if err := f.execute(obsCall(`{"paths":["."],"graph_plan":{"required_inputs":["check.sh"]}}`)); !errors.As(err, &rejection) {
		t.Fatal(err)
	}
	f.j.evidenceBytes = 0
	fix := obsCall(fmt.Sprintf(`{"paths":["check.sh"],"graph_plan":{"required_inputs":["check.sh"]},"revises_sequence":%d}`, rejection.Sequence))
	if err := f.execute(fix); !errors.Is(err, ErrConflict) {
		t.Fatalf("correction omitted observed write target: %v", err)
	}
	f.launches(0)
}

func TestCommandObservationBasisComparedAtStart(t *testing.T) {
	f := newObsFixture(t)
	seq := f.basis("check.sh", true)
	call := obsCall(fmt.Sprintf(`{"paths":["."],"graph_plan":{"required_inputs":["check.sh"],"artifact_paths":["cache"]},"basis_sequences":[%d]}`, seq))
	x := f.x
	c, err := f.r.prepareCommandObservation(t.Context(), &x, call)
	if err != nil {
		t.Fatal(err)
	}
	f.file("check.sh", "printf x >> launches\n")
	var failure *commandObservationError
	if _, err := workspaceBinding(t, x).Execute(t.Context(), c); !errors.As(err, &failure) {
		t.Fatalf("changed after preparation passed preflight: %v", err)
	}
	f.launches(0)
}

func TestCommandObservationGrantAndLegacy(t *testing.T) {
	for _, s := range []string{"explicit", "unobserved", "deny-request", "deny-executor", "reservation", "plain-after-rejection"} {
		t.Run(s, func(t *testing.T) {
			f := newObsFixture(t)
			c := obsCall(`{"paths":["check.sh"],"graph_plan":{"required_inputs":["check.sh"]}}`)
			switch s {
			case "deny-request", "deny-executor":
				if s == "deny-request" {
					f.r.run.Request.AllowExec = false
				} else {
					f.x.Policy.Exec = false
				}
				if err := f.execute(c); !errors.Is(err, tools.ErrPermission) {
					t.Fatalf("grant bypassed: %v", err)
				}
				f.launches(0)
				return
			case "reservation", "plain-after-rejection":
				f.j.evidenceBytes = (32 << 20) - (8 << 20)
				var reject *commandObservationError
				if err := f.execute(c); !errors.As(err, &reject) || reject.Sequence == 0 {
					t.Fatalf("no pre-effect reservation rejection: %v", err)
				}
				f.launches(0)
				if s == "reservation" {
					return
				}
				f.j.evidenceBytes = 0
				plain := provider.ToolCall{ID: "plain", Name: "run_command", Arguments: []byte(`{"argv":["/bin/sh","check.sh"]}`)}
				if err := f.execute(plain); err != nil {
					t.Fatal(err)
				}
				rev := obsCall(fmt.Sprintf(`{"paths":["check.sh"],"graph_plan":{"required_inputs":["check.sh"]},"revises_sequence":%d}`, reject.Sequence))
				if err := f.execute(rev); !errors.Is(err, ErrConflict) {
					t.Fatalf("plain execution retroactively revised: %v", err)
				}
				f.launches(1)
				return
			case "explicit":
				f.r.run.Request.Evidence = &evidence.Scope{Paths: []string{"check.sh"}}
				installObservationCallbacks(t.Context(), f.j, f.r.run, &f.x, nil)
				if err := f.execute(c); err == nil {
					t.Fatal("explicit scope overridden")
				}
			}
			plain := provider.ToolCall{ID: "plain", Name: "run_command", Arguments: []byte(`{ "argv" : ["/bin/sh","check.sh"] }`)}
			x := f.x
			local, err := f.r.prepareCommandObservation(t.Context(), &x, plain)
			if err != nil || !reflect.DeepEqual(local, plain) {
				t.Fatal("legacy call mutated", err)
			}
			if _, err = workspaceBinding(t, x).Execute(t.Context(), local); err != nil {
				t.Fatal(err)
			}
			f.launches(1)
			_, events, _, err := f.j.snapshot(0)
			if err != nil {
				t.Fatal(err)
			}
			n := 0
			for _, e := range events {
				if e.Command != nil {
					n++
					if e.Command.Before.Scope.GraphPlan != nil || !reflect.DeepEqual(e.Command.Before.Scope.Paths, []string{"check.sh"}) {
						t.Fatal("legacy observation mutated")
					}
				}
			}
			if s == "explicit" && n != 2 || s == "unobserved" && n != 0 {
				t.Fatalf("legacy command observations: %d", n)
			}
		})
	}
}
