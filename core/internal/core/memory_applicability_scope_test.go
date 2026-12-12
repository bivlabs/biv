package core_test

import (
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/memory"
)

func TestExistingUserLearningCannotBeRevisedMergedOrActivatedByModels(t *testing.T) {
	for _, test := range []struct {
		name, kind, grade, op string
		self                  bool
	}{
		{"explicit revision", "preference", "explicit", "revise", false},
		{"presumption activation", "preference", "inferred", "revise", false},
		{"self activation", "lesson", "observed", "revise", true},
		{"merge", "preference", "explicit", "merge", false},
		{"retraction", "preference", "explicit", "retract", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newRecordFixture(t)
			run, event := f.owner(t, "Concise reports fit this project.")
			add := proposed("add", test.kind, test.kind+"-existing", "user", test.grade,
				"Concise reports support the current work.", pointAt(run, event, event.Message.Content))
			if test.self {
				add.Subject, add.Side = "self", "improve"
			}
			status := "adopted"
			if test.self || test.grade == "inferred" {
				status = "held"
			}
			local := expectStatus(t, f.decide(t, add), status, "").Entry
			if local.Scope != "workspace" {
				t.Fatal("new general learning did not start in the workspace")
			}
			if test.grade == "inferred" {
				for i := 1; i < memory.PresumptionSessions-1; i++ {
					run, event := f.owner(t, "Another project report benefited from concise text.")
					next := add
					next.Op, next.Scope, next.ExpectedRevision = "revise", "workspace", local.Revision
					next.Sources = []memory.ExtractionSource{pointAt(run, event, event.Message.Content)}
					local = expectStatus(t, f.decide(t, next), "held", "").Entry
				}
			}
			metadata := local.Metadata.Clone()
			metadata.Project, metadata.UID = "", "m-"+strings.Repeat("b", 20)
			legacy, err := f.engine.Memory.Apply(t.Context(), memory.Change{
				Key: memory.Key{Scope: "user", ID: local.ID}, RequestID: "legacy-user",
				Content: local.Content, Metadata: metadata}, local.Origin)
			if err != nil {
				t.Fatal(err)
			}
			run, event = f.owner(t, "Concise reports helped again.")
			next := add
			next.Op, next.Scope, next.ExpectedRevision = test.op, "user", legacy.Revision
			next.Sources = []memory.ExtractionSource{pointAt(run, event, event.Message.Content)}
			if test.op == "retract" {
				next.Content, next.Detail = "", ""
			}
			if test.op == "merge" {
				otherMeta := metadata.Clone()
				otherMeta.UID = "m-" + strings.Repeat("c", 20)
				other, err := f.engine.Memory.Apply(t.Context(), memory.Change{
					Key: memory.Key{Scope: "user", ID: test.kind + "-other"}, RequestID: "legacy-other",
					Content: local.Content, Metadata: otherMeta}, local.Origin)
				if err != nil {
					t.Fatal(err)
				}
				next.Merge = []memory.ExtractionTarget{{Name: other.ID, ExpectedRevision: other.Revision}}
			}
			if test.self || test.grade == "inferred" {
				localChange := next
				localChange.Scope, localChange.ExpectedRevision = "workspace", local.Revision
				active := expectStatus(t, f.decide(t, localChange), "adopted", "").Entry
				if active.Metadata.State != "active" {
					t.Fatal("the control case did not cross the local activation threshold")
				}
			}
			if test.op == "retract" {
				item := expectStatus(t, f.decide(t, next), "adopted", "")
				if !item.Entry.Retracted || item.Entry.Scope != "user" {
					t.Fatalf("a narrowing user retraction was blocked: %+v", item)
				}
				return
			}
			item := expectStatus(t, f.decide(t, next), "rejected", core.ErrGlobalMemoryApplication.Error())
			current, err := f.engine.Memory.Get(legacy.Key)
			if err != nil || current.Revision != legacy.Revision || current.Metadata.State != legacy.Metadata.State ||
				item.Entry != nil || item.Key == nil || *item.Key != legacy.Key {
				t.Fatalf("a denied proposal changed or rebound the legacy record: %+v %+v %v", item, current, err)
			}
		})
	}
}

func TestCommittedUserRevisionReplaysBeforeTheNewApplicabilityBoundary(t *testing.T) {
	f := newRecordFixture(t)
	run, event := f.owner(t, "Concise reports fit this project.")
	add := proposed("add", "preference", "preference-existing", "workspace", "explicit",
		"The project favors concise reports.", pointAt(run, event, event.Message.Content))
	local := expectStatus(t, f.decide(t, add), "adopted", "").Entry
	metadata := local.Metadata.Clone()
	metadata.Project = ""
	first, err := f.engine.Memory.Apply(t.Context(), memory.Change{Key: memory.Key{Scope: "user", ID: local.ID},
		RequestID: "legacy", Content: local.Content, Metadata: metadata}, local.Origin)
	if err != nil {
		t.Fatal(err)
	}
	revision := add
	revision.Op, revision.Scope, revision.ExpectedRevision = "revise", "user", first.Revision
	extraction := f.extraction(t, revision)
	prior, err := f.engine.Memory.Apply(t.Context(), memory.Change{Key: first.Key, RequestID: "extract-0",
		ExpectedRevision: first.Revision, Content: first.Content, Metadata: metadata},
		memory.Origin{Kind: "memory_policy", RunID: string(extraction)})
	if err != nil {
		t.Fatal(err)
	}
	result, err := f.engine.DecideMemory(t.Context(), core.MemoryDecisionRequest{RunID: extraction},
		core.MemoryAccess{Key: func(key memory.Key) bool { return key == first.Key }})
	if err != nil {
		t.Fatal(err)
	}
	item := expectStatus(t, result.Items, "adopted", "")
	current, err := f.engine.Memory.Get(first.Key)
	if err != nil || item.Entry.Revision != prior.Revision || item.Entry.Key != first.Key || current.Revision != prior.Revision {
		t.Fatalf("committed user revision was blocked or repeated: %+v %+v %v", item, current, err)
	}
}
