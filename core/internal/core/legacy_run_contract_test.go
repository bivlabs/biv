package core

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/evidence"
	"github.com/bivlabs/biv/core/internal/provider"
)

type legacyPromptBackend struct {
	graphJournalBackend
	systems []string
}

func (b *legacyPromptBackend) Complete(_ context.Context, in provider.Input, _ func(string) error) (provider.Turn, error) {
	b.systems = append(b.systems, in.System)
	return provider.Turn{Text: "Done."}, nil
}

type legacyRole struct {
	mode                             string
	write, exec, memory, investigate bool
}

func (want legacyRole) check(t *testing.T, r Request) {
	t.Helper()
	got := legacyRole{r.Mode, r.AllowWrite, r.AllowExec, r.AllowMemoryWrite, r.Investigation}
	if got != want {
		t.Fatalf("role = %+v, want %+v", got, want)
	}
}

func TestLegacyRunContract(t *testing.T) {
	for _, tc := range []struct {
		name string
		want legacyRole
	}{
		{"plan", legacyRole{mode: "plan"}},
		{"work", legacyRole{mode: "work", write: true, exec: true}},
		{"investigation", legacyRole{mode: "plan", exec: true, investigate: true}},
		{"goal-lead", legacyRole{mode: "plan"}},
		{"goal-work", legacyRole{mode: "work", write: true, exec: true}},
		{"goal-check", legacyRole{mode: "work", exec: true}},
		{"goal-reflection", legacyRole{mode: "plan"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			backend := new(legacyPromptBackend)
			day := time.Date(2025, 1, 14, 12, 0, 0, 0, time.Local)
			e, err := newTestEngine(t, ctx, Config{Directory: t.TempDir(), Clock: func() time.Time { return day },
				Credentials: backend, Backends: map[provider.Name]provider.Backend{provider.OpenAI: backend}})
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := e.Close(); err != nil {
					t.Error(err)
				}
			}()
			r := Request{RequestID: "turn", Provider: provider.OpenAI, Auth: provider.APIKey, Model: "fixture",
				Workspace: t.TempDir(), Mode: "plan", Prompt: "Read the notes.", ApprovalPolicy: "guarded"}
			switch tc.name {
			case "work":
				r.Mode, r.AllowWrite, r.AllowExec = "work", true, true
				if err := os.WriteFile(filepath.Join(r.Workspace, "AGENTS.md"), []byte("Keep notes in plain text.\n"), 0600); err != nil {
					t.Fatal(err)
				}
			case "investigation":
				r.AllowExec, r.Investigation, r.ApprovalPolicy = true, true, "ask"
			case "goal-lead", "goal-work", "goal-check", "goal-reflection":
				r = legacyGoalRequest(t, e, tc.name)
			}
			r, err = ParseRequest(r)
			if err != nil {
				t.Fatal(err)
			}
			run, err := e.submit(ctx, r)
			if err != nil {
				t.Fatal(err)
			}
			for {
				state, _, changed, err := e.Snapshot(run.ID, 0)
				if err != nil {
					t.Fatal(err)
				}
				if state.State != Running {
					if state.State != Completed {
						t.Fatalf("run %s: %s", state.State, state.Error)
					}
					tc.want.check(t, state.Request)
					break
				}
				select {
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				case <-changed:
				}
			}
			if tc.name == "goal-check" {
				_, events, _, err := e.Snapshot(run.ID, 0)
				if err != nil {
					t.Fatal(err)
				}
				var prompts []string
				for _, ev := range events {
					if ev.Kind == "context_prefix" || ev.Kind == "model_request" {
						t.Fatalf("check prepared model context: %s", ev.Kind)
					}
					if m := ev.Message; m != nil && m.Role == provider.User {
						prompts = append(prompts, m.Content)
					}
				}
				if len(backend.systems) != 0 || len(prompts) != 1 || prompts[0] != "Run the agreed checks." || r.Instructions != "" {
					t.Fatalf("check: %d model calls, prompts %q, instructions %q", len(backend.systems), prompts, r.Instructions)
				}
				return
			}
			if len(backend.systems) != 1 {
				t.Fatalf("got %d model calls, want one", len(backend.systems))
			}
			system := strings.NewReplacer(r.Workspace, "<workspace>", day.Format("2006-01-02 (MST, -07:00)"), "<local-date>").Replace(backend.systems[0])
			checkLegacyPrompt(t, tc.name, system)
		})
	}
}

func checkLegacyPrompt(t *testing.T, name, system string) {
	t.Helper()
	type fingerprint struct {
		SHA256 string   `json:"sha256"`
		Bytes  int      `json:"bytes"`
		Lines  []string `json:"line_sha256"`
	}
	digest := func(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }
	got := fingerprint{SHA256: digest(system), Bytes: len(system)}
	lines := strings.Split(system, "\n")
	for _, line := range lines {
		got.Lines = append(got.Lines, digest(line))
	}
	path := filepath.Join("testdata", "legacy-prompts", name+".json")
	if os.Getenv("BIV_TOOL_CHARACTERIZATION_UPDATE") == "1" {
		raw, err := json.MarshalIndent(got, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, append(raw, '\n'), 0644); err != nil {
			t.Fatal(err)
		}
		return
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var want fingerprint
	if err := json.Unmarshal(raw, &want); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	for i, hash := range got.Lines {
		if i >= len(want.Lines) || hash != want.Lines[i] {
			t.Fatalf("%s: first differing line %d (live): %q", path, i+1, lines[i])
		}
	}
	if len(lines) < len(want.Lines) {
		t.Fatalf("%s: first differing line %d (live): <EOF>", path, len(lines)+1)
	}
	if got.SHA256 != want.SHA256 || got.Bytes != want.Bytes {
		t.Fatalf("%s: all lines match but total differs: got %d bytes, sha256 %s; want %d bytes, sha256 %s", path, got.Bytes, got.SHA256, want.Bytes, want.SHA256)
	}
}

func legacyGoalRequest(t *testing.T, e *Engine, role string) Request {
	t.Helper()
	j := goalJournalFixture(t)
	g := j.goal
	intent, err := e.Intents.Apply(t.Context(), g.Intent.Change)
	if err != nil {
		t.Fatal(err)
	}
	g.Intent = intent
	ref := intent.Reference()
	base := g.Spec.Template
	base.Intent, base.Mode, base.Instructions = &ref, "work", "Follow the agreed work."
	base.MaxTasks, base.TaskTurns = 2, 4
	base.Evidence, base.AllowWrite, base.AllowExec = &evidence.Scope{Paths: []string{"notes.txt"}}, true, true
	g.Grants = GoalGrants{Write: true, Exec: true}
	kind := "submit"
	var proposal any
	switch role {
	case "goal-lead":
		lead := base
		lead.Mode, lead.Evidence, lead.AllowWrite, lead.AllowExec = "plan", nil, false, false
		lead.Instructions = "Coordinate the agreed work."
		proposal = lead
	case "goal-work":
		proposal = base
	case "goal-check":
		kind = "check"
		proposal = GoalCheckOperation{RunID: "worker", Checks: []GoalCheckCommand{{Argv: []string{"/usr/bin/true"}}}}
	case "goal-reflection":
		kind = "reflect"
		base.MemoryScope, base.AllowMemoryWrite = "workspace", true
		g.Grants.MemoryWrite = true
		proposal = GoalReflectOperation{AAR: true, Request: Request{Provider: base.Provider, Auth: base.Auth,
			Model: base.Model, Workspace: base.Workspace, Mode: "plan", Prompt: "Review the outcome.", Instructions: "Reflect on the result."}}
	}
	g.Spec.Template, g.Spec.Grants = base, g.Grants
	j, err = openGoalJournal(filepath.Join(e.config.Directory, "goals", g.ID+".jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.goals[g.ID] = j
	if _, err := j.append(GoalEvent{Kind: "admitted", Goal: &g}); err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(proposal)
	if err != nil {
		t.Fatal(err)
	}
	op, err := normalizeGoalDecision(g, GoalDecision{Kind: kind, Payload: payload, Sequence: g.Sequence, PolicySHA: g.Policy.SHA256})
	if err != nil {
		t.Fatal(err)
	}
	if kind == "reflect" {
		op, err = e.prepareGoalReflectionLocked(g, op)
		if err != nil {
			t.Fatal(err)
		}
		g.Memory = &GoalMemoryReport{State: "planned", ReflectionOperationID: op.ID}
	}
	g.Operation = &op
	if _, err := j.append(GoalEvent{Kind: "decision", Goal: &g}); err != nil {
		t.Fatal(err)
	}
	if kind == "reflect" {
		var reflect GoalReflectOperation
		if err := json.Unmarshal(op.Payload, &reflect); err != nil {
			t.Fatal(err)
		}
		return reflect.Request
	}
	var req Request
	if err := json.Unmarshal(op.Payload, &req); err != nil {
		t.Fatal(err)
	}
	return req
}

func TestLegacyDelegatedRequestRoles(t *testing.T) {
	j := goalJournalFixture(t)
	j.goal.Grants = GoalGrants{Write: true, Exec: true, MemoryWrite: true}
	base := j.goal.Spec.Template
	base.MemoryScope, base.MaxTasks = "workspace", 3
	base.Mode, base.AllowWrite, base.AllowExec, base.AllowMemoryWrite = "work", true, true, true
	j.goal.Spec.Template = base
	e := &Engine{goals: map[string]*goalJournal{j.goal.ID: j}, runs: map[RunID]*activeRun{"parent": {ctx: t.Context()}}}
	for _, tc := range []struct {
		name string
		task TaskRequest
		want legacyRole
	}{
		{"default-child", TaskRequest{}, legacyRole{mode: "plan"}},
		{"investigating-child", TaskRequest{AllowExec: true, Investigation: true}, legacyRole{mode: "plan", exec: true, investigate: true}},
		{"work-child", TaskRequest{Mode: "work", AllowExec: true}, legacyRole{mode: "work", exec: true}},
		{"goal-worker", TaskRequest{Mode: "work", AllowWrite: true, AllowExec: true, AllowMemoryWrite: true}, legacyRole{mode: "work", write: true, exec: true, memory: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parent := Run{ID: "parent", Request: base, State: Running}
			if tc.name == "goal-worker" {
				parent.Request.Goal = &GoalReference{ID: j.goal.ID, OperationID: "lead"}
				parent.Request.Mode, parent.Request.AllowWrite, parent.Request.AllowExec, parent.Request.AllowMemoryWrite = "plan", false, false, false
			}
			task := tc.task
			task.RequestID, task.Prompt, task.MaxTurns = "child", "Read the notes.", 1
			req, err := e.taskRequestLocked(&taskOrigin{parent: parent, request: task})
			if err != nil {
				t.Fatal(err)
			}
			tc.want.check(t, req)
		})
	}
}
