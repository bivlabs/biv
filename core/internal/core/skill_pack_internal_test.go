package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/bivlabs/biv/core/internal/skills"
)

func budgetDescriptors(count, nameBytes int, description func(int) string) []skills.Descriptor {
	descriptors := make([]skills.Descriptor, count)
	for i := range descriptors {
		descriptors[i] = skills.Descriptor{Scope: "pack", ID: fmt.Sprintf("c%02d", i),
			Name: strings.Repeat("n", nameBytes), Description: description(i)}
	}
	return descriptors
}

func decodeBudget(t *testing.T, data []byte) []skillCandidateMetadata {
	t.Helper()
	var metadata []skillCandidateMetadata
	if err := json.Unmarshal(data, &metadata); err != nil || len(data) > skillCandidateBudget {
		t.Fatalf("metadata over budget or invalid (%d bytes): %v", len(data), err)
	}
	return metadata
}

func TestSkillCandidateBudgetShortensEvenlyThenLeavesOutInOrder(t *testing.T) {
	short := budgetDescriptors(13, 10, func(i int) string { return fmt.Sprintf("Pick when task %d needs this guidance.", i) })
	data, kept, err := fitSkillCandidates(short)
	if metadata := decodeBudget(t, data); err != nil || kept != 13 || metadata[12].Description != short[12].Description {
		t.Fatalf("fitting metadata changed: %d %v", kept, err)
	}

	words := strings.Repeat("alpha beta gamma delta ", 20)
	long := budgetDescriptors(64, 8, func(i int) string {
		if i%2 == 0 {
			return words
		}
		return "Short enough to keep whole."
	})
	data, kept, err = fitSkillCandidates(long)
	metadata := decodeBudget(t, data)
	if err != nil || kept != 64 {
		t.Fatalf("shortening left out candidates: %d %v", kept, err)
	}
	limit := 0
	for i, item := range metadata {
		if i%2 == 1 {
			if item.Description != long[i].Description {
				t.Fatalf("short description changed: %q", item.Description)
			}
			continue
		}
		cut, found := strings.CutSuffix(item.Description, "\u2026")
		if !found || !strings.HasPrefix(words, cut) || words[len(cut)] != ' ' || len(item.Description) < skillDescriptionFloor {
			t.Fatalf("description not cut at a word boundary with an ellipsis: %q", item.Description)
		}
		if limit != 0 && len(item.Description) != limit {
			t.Fatalf("descriptions shortened unevenly: %d and %d", limit, len(item.Description))
		}
		limit = len(item.Description)
	}
	longer, err := json.Marshal(func() []skillCandidateMetadata {
		wider := append([]skillCandidateMetadata(nil), metadata...)
		for i := 0; i < len(wider); i += 2 {
			cut := strings.TrimSuffix(wider[i].Description, "\u2026")
			next := strings.Index(words[len(cut)+1:], " ")
			wider[i].Description = words[:len(cut)+1+next] + "\u2026"
		}
		return wider
	}())
	if err != nil || len(longer) <= skillCandidateBudget {
		t.Fatalf("shortened more than the budget needs: %d bytes would fit", len(longer))
	}

	crowded := budgetDescriptors(64, 200, func(int) string { return words })
	data, kept, err = fitSkillCandidates(crowded)
	metadata = decodeBudget(t, data)
	if err != nil || kept == 0 || kept == 64 || len(metadata) != kept {
		t.Fatalf("over-budget candidates were not left out: %d %v", kept, err)
	}
	for i, item := range metadata {
		if item.ID != crowded[i].ID || len(item.Description) > skillDescriptionFloor {
			t.Fatalf("kept candidates are not the leading ones at the floor: %+v", item)
		}
	}
	if _, wider, _ := fitSkillCandidates(crowded[:kept+1]); wider != kept {
		t.Fatalf("left out a candidate that fits: %d", wider)
	}

	text := shortenDescription(strings.Repeat("한국어설명", 40), skillDescriptionFloor)
	if !utf8.ValidString(text) || len(text) > skillDescriptionFloor || !strings.HasSuffix(text, "\u2026") {
		t.Fatalf("spaceless multibyte description: %q", text)
	}
}

func TestGoalTemplateAutoSkillsReachEveryStep(t *testing.T) {
	goal := goalJournalFixture(t).goal
	policy := &AutoSkillPolicy{Candidates: []skills.Ref{{Scope: "pack", ID: "code-craft", SHA256: strings.Repeat("c", 64)}},
		MaxCalls: 2, MaxBytes: 65536, Tasks: true}
	goal.Spec.Template.AutoSkills = policy
	spec, err := normalizeGoalSpec(goal.Spec)
	if err != nil || !reflect.DeepEqual(spec.Template.AutoSkills, policy) {
		t.Fatalf("template auto_skills not admitted: %+v %v", spec.Template.AutoSkills, err)
	}
	goal.Spec = spec
	step := func(id string, policy *AutoSkillPolicy) Request {
		request := goal.Spec.Template
		request.RequestID, request.Prompt, request.AutoSkills = id, "next step", policy
		request.Goal = &GoalReference{ID: goal.ID, OperationID: id}
		return request
	}
	for _, submitted := range []*AutoSkillPolicy{nil, cloneAutoSkills(policy)} {
		parsed, err := normalizeGoalSubmission(goal, step("step", submitted))
		if err != nil || !reflect.DeepEqual(parsed.AutoSkills, policy) || parsed.AutoSkills == policy {
			t.Fatalf("step did not receive the template's candidates: %+v %v", parsed.AutoSkills, err)
		}
	}
	changed := cloneAutoSkills(policy)
	changed.MaxCalls = 8
	if _, err := normalizeGoalSubmission(goal, step("changed", changed)); !errors.Is(err, ErrConflict) {
		t.Fatalf("policy changed the template's candidates: %v", err)
	}

	goal.Spec.Template.MemoryScope = "workspace"
	goal.Grants.MemoryWrite = true
	goal.Completion = &GoalCompletion{Finish: GoalFinishOperation{RunID: "accepted", AcceptanceSequence: 3}}
	reflection, err := normalizeGoalReflection(goal, GoalOperation{ID: "reflect", RequestID: "reflect"},
		Request{Provider: goal.Spec.Template.Provider, Auth: goal.Spec.Template.Auth, Model: goal.Spec.Template.Model,
			Workspace: goal.Spec.Template.Workspace, Mode: "plan", Prompt: "Reflect"})
	if err != nil || reflection.AutoSkills != nil {
		t.Fatalf("memory reflection kept automatic candidates: %+v %v", reflection.AutoSkills, err)
	}
}
