package core_test

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestMemoryControlOffRetainsOpaqueTextAndSuppressesReplayedReferences(t *testing.T) {
	f := newBundleFixture(t)
	f.adopt(t, "boundary", "boundary-private", "user", "Keep private files local.", "Keep private files local.")
	first := f.memoryRun(t, func(r *core.Request) {
		r.MemoryGate = &core.RunMemoryGate{Point: "plan_agreement"}
	})
	if _, found := firstKind(runEvents(t, f.engine, first.run.ID), "memory_gate"); !found {
		t.Fatal("initial plan gate was not recorded")
	}
	setMemoryMode(t, f.engine, first.run, memory.MemoryOff)
	before := len(f.requests())
	next := f.submit(t, func(r *core.Request) {
		r.SessionID, r.MemoryScope = first.run.SessionID, "all"
		r.Instructions = "Opaque instructions: Keep private files local."
		r.Prompt = "Decision-point memory is ordinary user text here."
	})
	if ended := completed(t, f.engine, next.ID); ended.State != core.Completed {
		t.Fatalf("off stopped work: %s", ended.Error)
	}
	calls := f.requests()[before:]
	if len(calls) != 1 || !strings.Contains(calls[0].System, next.Request.Instructions) ||
		strings.Contains(calls[0].System, memory.BundleHeader) {
		t.Fatalf("opaque instructions changed or automatic recall remained: %+v", calls)
	}
	ownerText := false
	for _, message := range calls[0].Messages {
		ownerText = ownerText || message.Content == next.Request.Prompt
		if message.MemoryReference || gated(message) {
			t.Fatalf("a replayed reference leaked while off: %+v", message)
		}
	}
	if !ownerText {
		t.Fatal("ordinary user text was mistaken for a memory gate")
	}
	before = len(f.requests())
	compacted := f.submit(t, func(r *core.Request) {
		r.SessionID, r.MemoryScope, r.Compact, r.Prompt = first.run.SessionID, "all", true, "continue normally"
	})
	if ended := completed(t, f.engine, compacted.ID); ended.State != core.Completed {
		t.Fatalf("off stopped compaction: %s", ended.Error)
	}
	for _, input := range f.requests()[before:] {
		if strings.Contains(input.System, memory.BundleHeader) {
			t.Fatal("compaction reintroduced recall")
		}
		for _, message := range input.Messages {
			if message.MemoryReference {
				t.Fatal("compaction gate reached an off request")
			}
		}
	}
}

func TestOfferedMemoryCallRunsBeforeNextTurnDropsIt(t *testing.T) {
	search := provider.ToolCall{ID: "recall", Name: "memory_search", Arguments: []byte(`{"scope":"workspace","query":"fixture"}`)}
	adapter, seen := recordCalls(provider.Turn{ToolCalls: []provider.ToolCall{search, questionCall(t, false, false)}})
	engine := budgetEngine(t, adapter)
	input := request(t)
	input.MemoryScope = "workspace"
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	event := runEvent(t, engine, run.ID, func(e core.Event) bool { return e.Kind == "question_requested" })
	setMemoryMode(t, engine, run, memory.MemoryOff)
	answer := answerFor(event)
	answer.Skipped = true
	if _, err := engine.AnswerQuestion(t.Context(), run.ID, answer); err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, run.ID); final.State != core.Completed {
		t.Fatalf("run ended %s: %s", final.State, final.Error)
	}
	calls := seen()
	if len(calls) != 2 || !slices.Contains(calls[0].tools, search.Name) || slices.Contains(calls[1].tools, search.Name) {
		t.Fatalf("unexpected consecutive offers: %+v", calls)
	}
	result := runEvent(t, engine, run.ID, func(e core.Event) bool { return e.Message != nil && e.Message.ToolCallID == search.ID })
	if result.Message.IsError || !json.Valid([]byte(result.Message.Content)) {
		t.Fatalf("listed search did not run: %+v", result.Message)
	}
}

func TestMemoryControlInitialModeAndExclusionsSurviveRestart(t *testing.T) {
	input := request(t)
	config := core.Config{Directory: t.TempDir(), Credentials: credentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: backend{func(context.Context, provider.Input) (provider.Turn, error) {
			return provider.Turn{Text: "done"}, nil
		}}}}
	engine, err := newTestEngine(t, t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if engine != nil {
			if err := engine.Close(); err != nil {
				t.Error(err)
			}
		}
	})
	input.RequestID, input.MemoryScope, input.MemoryMode = "initial-off", "workspace", memory.MemoryOff
	input.AllowMemoryWrite = true
	if _, err := core.ParseRequest(input); err == nil {
		t.Fatal("contradictory initial grant was accepted")
	}
	input.AllowMemoryWrite = false
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	completed(t, engine, run.ID)
	original := runEvent(t, engine, run.ID, func(e core.Event) bool {
		return e.Message != nil && e.Message.Role == provider.User
	})
	key := memory.ControlKey{Workspace: input.Workspace, SessionID: string(run.SessionID)}
	state, err := engine.MemoryControl(t.Context(), key)
	if err != nil || state.Mode != memory.MemoryOff || state.Revision == 0 || state.MemoryScope != "workspace" {
		t.Fatalf("initial off was not durable: %+v %v", state, err)
	}
	if err := engine.Close(); err != nil {
		t.Fatal(err)
	}
	engine = nil
	engine, err = newTestEngine(t, t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	after, err := engine.MemoryControl(t.Context(), key)
	if err != nil || after.Mode != state.Mode || after.Revision != state.Revision {
		t.Fatalf("restart lost mode: %+v %v", after, err)
	}
	setMemoryMode(t, engine, run, memory.MemoryOn)
	if got := eligibility(t, engine, run, run.ID, original.Sequence); got != "excluded" {
		t.Fatalf("restart/on revived initial excluded input: %s", got)
	}
}

func TestMemoryReferenceProvenanceCannotEnterProviderJSON(t *testing.T) {
	original := provider.Message{Role: provider.User, Content: "reference", MemoryReference: true}
	encoded, err := json.Marshal(original)
	if err != nil || strings.Contains(string(encoded), "MemoryReference") || strings.Contains(string(encoded), "memory_reference") {
		t.Fatalf("private marker escaped: %s %v", encoded, err)
	}
	var decoded provider.Message
	if err := json.Unmarshal([]byte(`{"role":"user","content":"reference","MemoryReference":true,"memory_reference":true}`), &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.MemoryReference {
		t.Fatal("application JSON forged core provenance")
	}
}
