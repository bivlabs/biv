package core_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/browser"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/evidence"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/skills"
)

func characterizationGolden(t *testing.T, name string, got []byte) {
	t.Helper()
	path := filepath.Join("testdata", "tool-offers", name)
	if os.Getenv("BIV_TOOL_CHARACTERIZATION_UPDATE") == "1" {
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, got, 0644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(want, got) {
		at := 0
		for at < min(len(want), len(got)) && want[at] == got[at] {
			at++
		}
		t.Fatalf("%s differs at byte %d: want %q, got %q", path, at,
			want[at:min(at+72, len(want))], got[at:min(at+72, len(got))])
	}
}

type toolOfferCall struct {
	SHA256 string              `json:"sha256"`
	Search *provider.WebSearch `json:"web_search"`
	Image  bool                `json:"image_generation"`
}

type offerCapture struct {
	mu    sync.Mutex
	calls map[string][]offerInput
}

type offerInput struct {
	tools  []byte
	err    error
	search *provider.WebSearch
	image  bool
}

func (c *offerCapture) record(in provider.Input) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.calls == nil {
		c.calls = make(map[string][]offerInput)
	}
	body, err := json.Marshal(in.Tools)
	var search *provider.WebSearch
	if in.WebSearch != nil {
		value := *in.WebSearch
		search = &value
	}
	c.calls[in.RunID] = append(c.calls[in.RunID], offerInput{body, err, search, in.ImageGeneration})
}

func (c *offerCapture) freeze(t *testing.T, engine *core.Engine, run core.Run, name string, turns int) {
	t.Helper()
	c.mu.Lock()
	observed := slices.Clone(c.calls[string(run.ID)])
	c.mu.Unlock()
	if len(observed) != turns || run.State != core.Completed {
		t.Fatalf("%s: %d provider calls, want %d; %s: %s", name, len(observed), turns, run.State, run.Error)
	}
	var payload bytes.Buffer
	seen := map[string]bool{}
	store := func(body []byte, err error) string {
		if err != nil {
			t.Fatal(err)
		}
		hash := fmt.Sprintf("%x", sha256.Sum256(body))
		if !seen[hash] {
			payload.Write(body)
			payload.WriteByte('\n')
			seen[hash] = true
		}
		return hash
	}
	header := struct {
		Definitions string          `json:"definitions"`
		NoManager   string          `json:"without_manager,omitempty"`
		Prefixes    []string        `json:"prefixes"`
		Calls       []toolOfferCall `json:"calls"`
	}{Definitions: store(json.Marshal(core.CharacterizationDefinitions(t, engine, run, false)))}
	if name == "exec" {
		header.NoManager = store(json.Marshal(core.CharacterizationDefinitions(t, engine, run, true)))
	}
	for _, event := range runEvents(t, engine, run.ID) {
		if event.Kind == "context_prefix" {
			header.Prefixes = append(header.Prefixes, store(json.Marshal(event.Prefix.Tools)))
		}
		if event.Kind != "model_request" {
			continue
		}
		i := len(header.Calls)
		if i >= len(observed) {
			t.Fatal("journal has an extra model request")
		}
		in := observed[i]
		hash := store(in.tools, in.err)
		if m := event.ModelRequest; m.ToolsSHA256 != hash || m.ToolsJSONBytes != len(in.tools) ||
			m.WebSearch != (in.search != nil) || m.ImageGeneration != in.image {
			t.Fatalf("turn %d: journal does not describe the actual provider input: %+v", i+1, m)
		}
		header.Calls = append(header.Calls, toolOfferCall{hash, in.search, in.image})
	}
	if len(header.Calls) != turns || len(header.Prefixes) == 0 {
		t.Fatalf("missing journal observations: %+v", header)
	}
	var golden bytes.Buffer
	if err := json.NewEncoder(&golden).Encode(header); err != nil {
		t.Fatal(err)
	}
	golden.Write(payload.Bytes())
	characterizationGolden(t, name+".jsonl", golden.Bytes())
}

func offerRun(t *testing.T, e *core.Engine, r core.Request) core.Run {
	t.Helper()
	run, err := e.Submit(t.Context(), r)
	if err != nil {
		t.Fatal(err)
	}
	return completed(t, e, run.ID)
}

func TestToolOfferCharacterization(t *testing.T) {
	for _, name := range []string{"none", "write", "exec", "both", "loop", "loop-both", "evidence", "graph-evidence", "source", "parent",
		"skill-explicit", "skill-auto", "code-map", "selected-lsp", "memory-on", "memory-off", "memory-read", "reflection",
		"search", "fresh", "profile", "local", "dev", "dev-no-exec", "hosted-success", "hosted-failed", "hosted-fixed"} {
		t.Run(name, func(t *testing.T) {
			r := request(t)
			var capture offerCapture
			hosted := name == "hosted-success" || name == "hosted-failed" || name == "hosted-fixed"
			next := provider.ToolCall{ID: "more", Name: "list_files", Arguments: json.RawMessage(`{"path":"."}`)}
			switchMode := name == "memory-off" || name == "memory-read"
			requested, resume := make(chan struct{}), make(chan struct{})
			plain := backend{func(ctx context.Context, in provider.Input) (provider.Turn, error) {
				capture.record(in)
				for _, tool := range []string{"set_brief", "set_todo"} {
					has := slices.ContainsFunc(in.Tools, func(d provider.Tool) bool { return d.Name == tool })
					if has != (name == "loop" || name == "loop-both") {
						return provider.Turn{}, fmt.Errorf("%s: unexpected offer of %s (present=%t)", name, tool, has)
					}
				}
				if (hosted || switchMode) && in.Messages[len(in.Messages)-1].Role == provider.User {
					turn := provider.Turn{ToolCalls: []provider.ToolCall{next}}
					if hosted {
						turn.Hosted = []provider.HostedCall{hostedCall("hosted", name != "hosted-success")}
					} else {
						close(requested)
						select {
						case <-resume:
						case <-ctx.Done():
							return provider.Turn{}, ctx.Err()
						}
					}
					return turn, nil
				}
				return provider.Turn{Text: "done"}, nil
			}}
			var adapter provider.Backend = plain
			if hosted {
				r = searchRequest(t, provider.OAuth, "search", "fresh")
				adapter = searchBackend{plain}
				if name == "hosted-fixed" {
					adapter = fixedSearch{searchBackend{plain}}
				}
			}
			var e *core.Engine
			if name == "loop" || name == "loop-both" {
				e, _ = remindEngine(t, adapter, time.Now().UTC())
			} else {
				e = budgetEngine(t, adapter)
			}
			switch name {
			case "loop", "loop-both":
				r.Loop = core.LoopRequest{Version: 1}
				r.AllowWrite, r.AllowExec = name == "loop-both", name == "loop-both"
			case "write", "exec", "both":
				r.AllowWrite, r.AllowExec = name != "exec", name != "write"
			case "parent":
				r.MaxTasks, r.TaskTurns = 2, 4
			case "evidence", "graph-evidence":
				r.AllowExec, r.Evidence = true, &evidence.Scope{Paths: []string{"notes.txt"}}
				if name == "graph-evidence" {
					r.Evidence.GraphPlan = &evidence.GraphPlan{RequiredInputs: []string{"notes.txt"}}
				}
			case "source", "reflection":
				seed := r
				seed.RequestID, seed.MemoryScope, seed.OwnerInput = "seed", "workspace", &core.OwnerInput{}
				source := offerRun(t, e, seed)
				if name == "source" {
					r.SourceRunID, r.SourceSequence, r.Research = source.ID, source.Sequence, true
				} else {
					ev := runEvent(t, e, source.ID, func(ev core.Event) bool { return ev.Message != nil && ev.Message.Role == provider.User })
					r.Mode, r.MaxTurns = "plan", 1
					r.MemoryExtraction = &core.MemoryExtraction{SessionID: source.SessionID,
						Sources: []core.MemoryEventReference{{RunID: source.ID, Sequence: ev.Sequence}}}
				}
			case "skill-explicit", "skill-auto":
				allowFolderSkills(t, e, r.Workspace)
				doc := autoSkillFixture(t, r.Workspace, "guide", autoSkillBody("guide"))
				refs := []skills.Ref{autoSkillRef(doc)}
				if name == "skill-auto" {
					r.AutoSkills = &core.AutoSkillPolicy{Candidates: refs, MaxCalls: 1, MaxBytes: 2048}
				} else {
					r.Skills = refs
				}
			case "memory-on", "memory-off", "memory-read":
				r.MemoryScope, r.AllowMemoryWrite = "workspace", true
			case "code-map":
				r.CodeMap = true
			case "selected-lsp":
				r.LSPServers = []string{editServer(t, e, r.Workspace).ID}
			case "search", "fresh", "profile", "local", "dev", "dev-no-exec":
				mode := name
				if mode == "dev-no-exec" {
					mode = "dev"
				}
				r.Browser = &browser.Policy{Caller: "fixture", Modes: []string{mode}, MaxReads: 2, Priority: "interactive"}
				if mode == "profile" {
					r.Browser.Profile = "fixture"
				}
				r.AllowExec = name == "dev"
			}
			run, err := e.Submit(t.Context(), r)
			if err != nil {
				t.Fatal(err)
			}
			if switchMode {
				ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
				defer cancel()
				select {
				case <-requested:
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
				mode := memory.MemoryOff
				if name == "memory-read" {
					mode = memory.RecallOnly
				}
				setMemoryMode(t, e, run, mode)
				close(resume)
			}
			turns := 1
			if hosted || switchMode {
				turns++
			}
			capture.freeze(t, e, completed(t, e, run.ID), name, turns)
		})
	}
}

func TestGoalToolOfferCharacterization(t *testing.T) {
	var capture offerCapture
	entered, release := make(chan core.RunID, 1), make(chan struct{})
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	engine := goalGraphEngine(t, func(in provider.Input) provider.Turn {
		capture.record(in)
		if len(in.Messages) == 1 {
			entered <- core.RunID(in.RunID)
			select {
			case <-release:
			case <-ctx.Done():
			}
		}
		return provider.Turn{Text: "done"}
	}, func(_ context.Context, _ string, in provider.Input) (provider.Turn, error) {
		capture.record(in)
		return provider.Turn{Text: "done"}, nil
	})
	goal := startGoalLead(t, engine, nil)
	var parent core.RunID
	select {
	case parent = <-entered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	child, err := engine.Delegate(ctx, parent, goalNode("worker", "work", true).Task)
	if err != nil {
		t.Fatal(err)
	}
	capture.freeze(t, engine, completed(t, engine, child.ID), "goal-worker", 1)
	close(release)
	waitGoal(t, engine, goal.ID, func(g core.Goal) bool { return g.State == core.GoalHeld && g.Operation == nil })
	capture.freeze(t, engine, leadRun(t, engine), "goal-lead", 2)
}

func TestChildToolOfferCharacterization(t *testing.T) {
	var capture offerCapture
	engine := budgetEngine(t, backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		capture.record(in)
		if len(in.Messages) == 1 && in.Messages[0].Content == "delegate" {
			return leadCall("spawn", "task_spawn", `{"request_id":"child","prompt":"read only","mode":"plan","max_turns":1,"timeout_seconds":5}`), nil
		}
		return provider.Turn{Text: "done"}, nil
	}})
	r := request(t)
	r.Prompt, r.MaxTurns, r.MaxTasks, r.TaskTurns = "delegate", 4, 1, 2
	parent := offerRun(t, engine, r)
	children := slotChildren(engine, parent.ID)
	if parent.State != core.Completed || len(children) != 1 {
		t.Fatalf("delegation: %s, %d children", parent.State, len(children))
	}
	capture.freeze(t, engine, children[0], "child", 1)
}

func TestGoalReflectionToolOfferCharacterization(t *testing.T) {
	var capture offerCapture
	engine, _ := servedGoalEngine(t, backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		capture.record(in)
		return provider.Turn{Text: `{"version":2,"changes":[]}`}, nil
	}})
	slot := modelroster.Slot{Name: "review", Primary: modelroster.Choice{Provider: "openai", Auth: "oauth", Model: "fixture"}, SwitchAt: 20, StopAt: 3}
	if _, err := engine.Roster.SetSlots(t.Context(), []modelroster.Slot{slot}); err != nil {
		t.Fatal(err)
	}
	r := request(t)
	r.Prompt, r.MemoryScope = "aar-active", "workspace"
	spec := goalSpec(t, engine, r)
	spec.Grants.MemoryWrite, spec.ModelSlots = true, []string{"review"}
	admitted, err := engine.CreateGoal(t.Context(), spec)
	if err != nil {
		t.Fatal(err)
	}
	changeGoal(t, engine, *admitted.Goal, "resume")
	goal := waitGoal(t, engine, admitted.GoalID, func(g core.Goal) bool { return g.State == core.GoalHeld })
	if goal.Memory == nil || goal.Memory.ReflectionRunID == "" {
		t.Fatalf("no reflection: %+v", goal.LastResult)
	}
	reflection := completed(t, engine, goal.Memory.ReflectionRunID)
	capture.freeze(t, engine, reflection, "goal-reflection", 1)
	capture.freeze(t, engine, completed(t, engine, reflection.Request.SourceRunID), "goal-work", 1)
}

func TestRuntimeSpecBindings(t *testing.T) {
	e := budgetEngine(t, backend{func(context.Context, provider.Input) (provider.Turn, error) { return provider.Turn{Text: "done"}, nil }})
	r := request(t)
	r.MemoryScope, r.AllowMemoryWrite = "workspace", true
	core.SmokeRuntimeBindings(t, e, offerRun(t, e, r))
}
