package core

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/processes"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
	"github.com/bivlabs/biv/core/internal/tools/gate"
	"github.com/bivlabs/biv/core/internal/tools/registry"
)

func traceGate(g *gate.Gate, add func(string)) {
	p := g.Ports
	g.Pre = func(args json.RawMessage) json.RawMessage { add("pre"); return args }
	g.Ports.Validate = func(call provider.ToolCall) error { add("validate"); return p.Validate(call) }
	g.Ports.CheckGoal = func() error { add("goal"); return p.CheckGoal() }
	g.Ports.Assess = func(ctx context.Context, call provider.ToolCall) tools.Assessment {
		add("assess")
		return p.Assess(ctx, call)
	}
	g.Ports.RecordActions = func(a []tools.Action, id, handling string) error {
		add("record:" + handling)
		return p.RecordActions(a, id, handling)
	}
	g.Ports.AwaitApproval = func(ctx context.Context, call provider.ToolCall, danger *tools.Danger) error {
		add("wait")
		return p.AwaitApproval(ctx, call, danger)
	}
	g.Ports.Claim = func() (func(), error) {
		add("claim")
		release, err := p.Claim()
		return func() { release(); add("release") }, err
	}
	g.Ports.Run = func(ctx context.Context, call provider.ToolCall) (string, error) {
		add("run")
		return p.Run(ctx, call)
	}
	g.Post = func(provider.ToolCall, string, error) { add("post") }
}

func TestEngineGateStages(t *testing.T) {
	for _, tc := range []struct{ name, trace string }{
		{"approve", "pre validate goal assess record:ask wait assess claim run release post"},
		{"loop_approve", "pre validate goal assess record:ask wait assess rules claim run release post"},
		{"loop_refuse", "pre validate goal assess record:ask wait assess rules"},
		{"deny", "pre validate goal assess record:ask wait"},
		{"deny_observed_command", "pre validate goal assess record:ask wait"},
		{"needs_owner", "pre validate goal assess record:refuse"},
		{"approval_target_changed", "pre validate goal assess record:ask wait assess"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			target := filepath.Join(home, ".bashrc")
			if err := os.WriteFile(target, []byte("original"), 0600); err != nil {
				t.Fatal(err)
			}
			e := quarantineToolEngine(t)
			e.effects, e.effectChanged, e.Processes = map[RunID]bool{}, make(chan struct{}), new(processes.Manager)
			run := Run{ID: "fixture", State: Running, Request: Request{Workspace: home, Mode: "work",
				AllowWrite: true, ApprovalPolicy: "guarded", Unattended: tc.name == "needs_owner"}}
			if tc.name != "approve" {
				run.Request.Loop = LoopRequest{Version: 1}
			}
			call := provider.ToolCall{ID: "edit", Name: "write_file", Arguments: []byte(`{"path":".bashrc","content":"approved"}`)}
			if tc.name == "deny_observed_command" {
				run.Request.ApprovalPolicy, run.Request.AllowExec = "ask", true
				call = obsCall(`{"paths":["check.sh"],"graph_plan":{"required_inputs":["check.sh"]}}`)
			}
			j, err := openJournal(filepath.Join(e.config.Directory, "fixture.jsonl"))
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := j.close(); err != nil {
					t.Error(err)
				}
			}()
			if err := j.append(Event{Kind: "state", Run: &run}); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			e.runs[run.ID] = &activeRun{ctx: ctx, journal: j}
			if tc.name == "loop_approve" {
				r := runTools{engine: e, run: run}
				if _, err := r.loopTool(ctx, provider.ToolCall{Name: "set_brief", Arguments: []byte(
					`{"kind":"change","scale":"small_change","goal":"edit","for_whom":"owner","done_when":["edited"],"files_estimate":1}`)}); err != nil {
					t.Fatal(err)
				}
			}
			var stages []string
			e.config.CheckRules = func(_ context.Context, id RunID, effective provider.ToolCall, grant registry.Grant) error {
				stages = append(stages, "rules")
				if id != run.ID || effective.ID != call.ID || effective.Name != call.Name ||
					string(effective.Arguments) != string(call.Arguments) || grant != registry.WriteGrant {
					t.Errorf("wrong rule inputs: %s %+v %v", id, effective, grant)
				}
				if tc.name == "loop_refuse" {
					return tools.ErrPermission
				}
				return nil
			}
			b := testRunBinding(t, e, run)
			traceGate(&b.gate, func(stage string) { stages = append(stages, stage) })
			var out string
			var invokeErr error
			done := make(chan struct{})
			go func() {
				defer close(done)
				v, err := b.invoke(ctx, call, nil)
				out, invokeErr = v.Output, err
			}()
			defer func() { cancel(); <-done }()

			if !run.Request.Unattended {
				ev := awaitGateRequest(t, ctx, j, done)
				decision := "approve"
				if string(ev.Approval.ToolCall.Arguments) != string(call.Arguments) {
					t.Fatalf("approval arguments %s, want %s", ev.Approval.ToolCall.Arguments, call.Arguments)
				}
				if tc.name == "deny" || tc.name == "deny_observed_command" {
					decision = "deny"
				}
				if tc.name == "approval_target_changed" {
					other := filepath.Join(home, "replacement")
					if err := os.WriteFile(other, []byte("original"), 0600); err != nil {
						t.Fatal(err)
					}
					if err := os.Rename(other, target); err != nil {
						t.Fatal(err)
					}
				}
				if _, err := e.DecideApproval(ctx, run.ID, ApprovalDecision{RequestID: "decision", ApprovalID: ev.Approval.ID,
					RequestedSequence: ev.Sequence, SHA256: ev.Approval.SHA256, Decision: decision}); err != nil {
					t.Fatal(err)
				}
			}
			<-done
			if !slices.Equal(stages, strings.Fields(tc.trace)) {
				t.Fatalf("stages %v, want %s", stages, tc.trace)
			}
			want := "original"
			if tc.name == "approve" || tc.name == "loop_approve" {
				want = "approved"
				if invokeErr != nil {
					t.Fatal(invokeErr)
				}
			} else if !errors.Is(invokeErr, tools.ErrPermission) {
				t.Fatalf("unexpected result %q: %v", out, invokeErr)
			} else if tc.name == "needs_owner" || tc.name == "approval_target_changed" {
				var refusal struct{ Refused string }
				if err := json.Unmarshal([]byte(out), &refusal); err != nil || refusal.Refused != tc.name {
					t.Fatalf("unexpected refusal %q: %v", out, err)
				}
			}
			if data, err := os.ReadFile(target); err != nil || string(data) != want {
				t.Fatalf("target %q, want %q: %v", data, want, err)
			}
		})
	}
}

func TestEngineGateStopsOnInvalidEffectiveArguments(t *testing.T) {
	e := quarantineToolEngine(t)
	x := tools.Executor{Workspace: t.TempDir(), Policy: tools.Policy{Write: true, Exec: true}, Processes: new(processes.Manager)}
	for _, policy := range []string{"ask", "guarded", "granted"} {
		r := runTools{engine: e, run: Run{Request: Request{AllowWrite: true, AllowExec: true, ApprovalPolicy: policy}}}
		b, err := r.bind(x)
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"write_file", "edit_file", "append_file", "run_command", "process_start", "process_input", "process_cancel", "read_file"} {
			t.Run(policy+"/"+name, func(t *testing.T) {
				b := b
				var stages []string
				traceGate(&b.gate, func(stage string) { stages = append(stages, stage) })
				b.gate.Pre = func(json.RawMessage) json.RawMessage {
					stages = append(stages, "pre")
					return json.RawMessage(`{"extra":true}`)
				}
				out, err := b.invoke(t.Context(), provider.ToolCall{Name: name, Arguments: []byte(`{}`)}, nil)
				if out.Output != "" || !errors.Is(err, tools.ErrArguments) || err.Error() != `invalid tool arguments: json: unknown field "extra"` {
					t.Fatalf("unexpected tool result %q: %v", out.Output, err)
				}
				if !slices.Equal(stages, []string{"pre", "validate"}) {
					t.Fatalf("stages %v, want pre validate", stages)
				}
			})
		}
	}
}

func TestUnlistedBoundModelCallStopsBeforeGate(t *testing.T) {
	e := quarantineToolEngine(t)
	for _, policy := range []string{"ask", "guarded", "granted"} {
		t.Run(policy, func(t *testing.T) {
			x := tools.Executor{Workspace: t.TempDir(), Policy: tools.Policy{Write: true}}
			r := runTools{engine: e, run: Run{Request: Request{AllowWrite: true, ApprovalPolicy: policy}}}
			b, err := r.bind(x)
			if err != nil {
				t.Fatal(err)
			}
			b.gate.Pre = func(json.RawMessage) json.RawMessage {
				t.Fatal("unlisted write entered the gate before classification, approval and execution")
				return nil
			}
			call := provider.ToolCall{Name: "write_file", Arguments: []byte(`{"path":"example","content":"changed"}`)}
			out, err := b.invoke(t.Context(), call, &modelTurn{offered: map[string]bool{"read_file": true}})
			if out.Output != "" || !errors.Is(err, tools.ErrArguments) || err.Error() != `invalid tool arguments: tool "write_file" is not available in this turn` {
				t.Fatalf("unexpected unlisted result %q: %v", out.Output, err)
			}
			call.Arguments = []byte(`{`)
			_, err = b.invoke(t.Context(), call.WithSafeArguments(), &modelTurn{})
			if !errors.Is(err, tools.ErrArguments) || err.Error() != "invalid tool arguments: not valid JSON" {
				t.Fatalf("unlisted name took precedence over malformed JSON: %v", err)
			}
		})
	}
}

func awaitGateRequest(t *testing.T, ctx context.Context, j *journal, done <-chan struct{}) Event {
	t.Helper()
	for {
		_, events, changed, err := j.snapshot(0)
		if err != nil {
			t.Fatal(err)
		}
		for _, ev := range events {
			if ev.Kind == "approval_requested" {
				return ev
			}
		}
		select {
		case <-changed:
		case <-done:
			t.Fatal("invocation returned before approval")
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
}
