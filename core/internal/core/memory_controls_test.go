package core_test

import (
	"errors"
	"fmt"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/provider"
)

func setMemoryMode(t *testing.T, engine *core.Engine, run core.Run, mode memory.ControlMode) memory.ControlReceipt {
	t.Helper()
	key := memory.ControlKey{Workspace: run.Request.Workspace, SessionID: string(run.SessionID)}
	state, err := engine.MemoryControl(t.Context(), key)
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := engine.ChangeMemoryControl(t.Context(), memory.ControlChange{ControlKey: key,
		RequestID: fmt.Sprintf("mode-%s-%d", mode, state.Revision), ExpectedRevision: state.Revision, Mode: mode},
		core.MemoryControlAccess{User: true, Workspace: true})
	if err != nil {
		t.Fatal(err)
	}
	return receipt
}

func eligibility(t *testing.T, engine *core.Engine, session core.Run, run core.RunID, sequence uint64) string {
	t.Helper()
	result, err := engine.MemorySourceEligibility(t.Context(), core.MemoryEligibilityRequest{Workspace: session.Request.Workspace,
		MemoryExtraction: core.MemoryExtraction{SessionID: session.SessionID,
			Sources: []core.MemoryEventReference{{RunID: run, Sequence: sequence}}}})
	if err != nil || len(result.Sources) != 1 {
		t.Fatalf("eligibility: %+v %v", result, err)
	}
	return result.Sources[0].Status
}

func TestMemoryControlSeparatesLateLearningFromCommittedReplay(t *testing.T) {
	for _, mode := range []memory.ControlMode{memory.MemoryOff, memory.RecallOnly} {
		t.Run(string(mode), func(t *testing.T) {
			f := newRecordFixture(t)
			id, event := f.owner(t, "The compiler uses Go modules.")
			source, _, _ := f.engine.Status(id)
			change := proposed("add", "fact", "fact-modules", "workspace", "observed", "The compiler uses Go modules.",
				memory.ExtractionSource{RunID: string(id), Sequence: event.Sequence})
			adoptedRun := f.extraction(t, change)
			first := expectStatus(t, decideWithin(t, f.engine, adoptedRun, core.MemoryAccess{}).Items, "adopted", "")
			change.Name = "fact-delayed"
			late := f.extraction(t, change)
			setMemoryMode(t, f.engine, source, mode)
			expectStatus(t, decideWithin(t, f.engine, late, core.MemoryAccess{}).Items, "rejected", "source_excluded")
			replay := expectStatus(t, decideWithin(t, f.engine, adoptedRun, core.MemoryAccess{}).Items, "adopted", "")
			if replay.Entry.Revision != first.Entry.Revision {
				t.Fatal("a committed adoption was re-applied")
			}
			entry, err := f.engine.ReadMemory(t.Context(), first.Entry.Key)
			if err != nil || entry.RecallStatus != "eligible" {
				t.Fatalf("control damaged an existing note: %+v %v", entry, err)
			}
			setMemoryMode(t, f.engine, source, memory.MemoryOn)
			expectStatus(t, decideWithin(t, f.engine, late, core.MemoryAccess{}).Items, "rejected", "source_excluded")
			if got := eligibility(t, f.engine, source, id, event.Sequence); got != "excluded" {
				t.Fatalf("old source revived after on: %s", got)
			}
			fresh := f.submit(t, func(r *core.Request) {
				r.SessionID, r.OwnerInput, r.Prompt = source.SessionID, &core.OwnerInput{}, "A newly stated fact."
			})
			completed(t, f.engine, fresh.ID)
			original := runEvent(t, f.engine, fresh.ID, func(e core.Event) bool { return e.Owner != nil && e.Message != nil })
			if got := eligibility(t, f.engine, fresh, fresh.ID, original.Sequence); got != "eligible" {
				t.Fatalf("fresh direct owner input excluded: %s", got)
			}
			reply := runEvent(t, f.engine, fresh.ID, func(e core.Event) bool {
				return e.Message != nil && e.Message.Role == provider.Assistant
			})
			if got := eligibility(t, f.engine, fresh, fresh.ID, reply.Sequence); got != "unknown" {
				t.Fatalf("generated restatement laundered excluded history: %s", got)
			}
		})
	}
}

func TestMemoryControlRejectsTypedExtractionBeforeAnyModelCall(t *testing.T) {
	f := newRecordFixture(t)
	id, event := f.owner(t, "A source to exclude.")
	source, _, _ := f.engine.Status(id)
	setMemoryMode(t, f.engine, source, memory.RecallOnly)
	input := request(t)
	input.Workspace, input.RequestID, input.Mode, input.MaxTurns = f.workspace, "typed-extraction", "plan", 1
	input.MemoryExtraction = &core.MemoryExtraction{SessionID: source.SessionID,
		Sources: []core.MemoryEventReference{{RunID: id, Sequence: event.Sequence}}}
	if _, err := f.engine.Submit(t.Context(), input); !errors.Is(err, core.ErrMemoryLearningDisabled) {
		t.Fatalf("disabled extraction admitted: %v", err)
	}
	setMemoryMode(t, f.engine, source, memory.MemoryOn)
	if _, err := f.engine.Submit(t.Context(), input); !errors.Is(err, core.ErrMemorySourceIneligible) {
		t.Fatalf("excluded extraction revived: %v", err)
	}
	input.MemoryExtraction = nil
	run, err := f.engine.Submit(t.Context(), input)
	if err != nil || completed(t, f.engine, run.ID).State != core.Completed {
		t.Fatalf("normal Plan was blocked: %v", err)
	}
}

func TestMemoryControlImportAndForkCannotRestoreLearning(t *testing.T) {
	f := newRecordFixture(t)
	root, err := f.engine.ImportSession(t.Context(), core.SessionImportRequest{RequestID: "unknown-import",
		Workspace: f.workspace, File: "history.jsonl", Data: []byte(carriedExport)})
	if err != nil {
		t.Fatal(err)
	}
	if got := eligibility(t, f.engine, root, root.ID, 2); got != "unknown" {
		t.Fatalf("import acquired learning permission: %s", got)
	}
	branch := f.submit(t, func(r *core.Request) {
		r.Fork = &core.ForkReference{RunID: root.ID, Sequence: root.Sequence}
		r.Prompt, r.OwnerInput = "A fresh owner statement.", &core.OwnerInput{}
	})
	completed(t, f.engine, branch.ID)
	for _, event := range runEvents(t, f.engine, branch.ID) {
		if event.Message == nil {
			continue
		}
		want := "unknown"
		if event.Owner != nil {
			want = "eligible"
		}
		if got := eligibility(t, f.engine, branch, branch.ID, event.Sequence); got != want {
			t.Fatalf("%s source: got %s, want %s", event.Message.Role, got, want)
		}
	}
}

func TestMemoryExtractionManifestOwnsSubmitAndSnapshotSlices(t *testing.T) {
	f := newRecordFixture(t)
	id, event := f.owner(t, "An eligible original.")
	source, _, _ := f.engine.Status(id)
	input := request(t)
	input.Workspace, input.RequestID, input.Prompt, input.Mode, input.MaxTurns = f.workspace, "manifest-owner", "extract", "plan", 1
	input.MemoryExtraction = &core.MemoryExtraction{SessionID: source.SessionID,
		Sources: []core.MemoryEventReference{{RunID: id, Sequence: event.Sequence}}}
	run, err := f.engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	input.MemoryExtraction.Sources[0].RunID = "caller-mutation"
	run.Request.MemoryExtraction.Sources[0].RunID = "receipt-mutation"
	view, _, err := f.engine.Status(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	view.Request.MemoryExtraction.Sources[0].RunID = "status-mutation"
	stored, _, err := f.engine.Status(run.ID)
	if err != nil || stored.Request.MemoryExtraction.Sources[0].RunID != id {
		t.Fatalf("caller mutated the admitted source identity: %+v %v", stored.Request.MemoryExtraction, err)
	}
	if final := completed(t, f.engine, run.ID); final.State != core.Completed {
		t.Fatalf("owned manifest no longer admitted: %s", final.Error)
	}
}

func TestMemoryControlExcludesQueuedOwnerInputAcrossReenable(t *testing.T) {
	f := newRecordFixture(t)
	run := f.submit(t, func(r *core.Request) { r.Prompt = "hold" })
	runEvent(t, f.engine, run.ID, func(e core.Event) bool { return e.Kind == "model_request" })
	setMemoryMode(t, f.engine, run, memory.MemoryOff)
	receipt, err := f.engine.Steer(t.Context(), run.ID, core.Instruction{RequestID: "private-interjection",
		Text: "This input arrived while learning was disabled.", OwnerInput: &core.OwnerInput{}})
	if err != nil {
		t.Fatal(err)
	}
	setMemoryMode(t, f.engine, run, memory.MemoryOn)
	close(f.release)
	if final := completed(t, f.engine, run.ID); final.State != core.Completed {
		t.Fatalf("the real interjection stopped normal work: %s", final.Error)
	}
	if got := eligibility(t, f.engine, run, run.ID, receipt.Sequence); got != "excluded" {
		t.Fatalf("queued owner input became learnable after on: %s", got)
	}
}
