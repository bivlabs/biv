package core_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/skills"
)

func TestProjectedSkillReferenceRejectsRootRedirectWithIdenticalBody(t *testing.T) {
	input := request(t)
	workspace, err := filepath.EvalSymlinks(input.Workspace)
	if err != nil {
		t.Fatal(err)
	}
	input.Workspace, input.Mode = workspace, "plan"
	roots := []string{t.TempDir(), t.TempDir()}
	for i := range roots {
		roots[i], err = filepath.EvalSymlinks(roots[i])
		if err != nil {
			t.Fatal(err)
		}
		directory := filepath.Join(roots[i], "selected")
		if err := os.Mkdir(directory, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(directory, "SKILL.md"), []byte("identical selected text"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(directory, "reference.txt"), []byte([]string{"original reference", "redirected reference"}[i]), 0600); err != nil {
			t.Fatal(err)
		}
	}
	var engine *core.Engine
	results := make(chan provider.Message, 1)
	calls := 0
	adapter := backend{func(ctx context.Context, in provider.Input) (provider.Turn, error) {
		calls++
		if calls == 1 {
			_, err := engine.Skills.Reload(ctx, skills.ReloadRequest{Workspace: workspace, RequestID: "redirect",
				ExpectedRevision: 1, ApprovedRoots: []skills.Root{{Scope: "user", Path: roots[1]}}})
			if err != nil {
				return provider.Turn{}, err
			}
			return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "reference", Name: "skill_read",
				Arguments: json.RawMessage(`{"scope":"user","id":"selected","path":"reference.txt"}`)}}}, nil
		}
		for _, message := range in.Messages {
			if message.Role == provider.ToolRole && message.ToolCallID == "reference" {
				results <- message
			}
		}
		return provider.Turn{Text: "done"}, nil
	}}
	engine = budgetEngine(t, adapter)
	engine.Skills.UserRoot = t.TempDir()
	if _, err := engine.Skills.Reload(t.Context(), skills.ReloadRequest{Workspace: workspace, RequestID: "approve",
		ApprovedRoots: []skills.Root{{Scope: "user", Path: roots[0]}}}); err != nil {
		t.Fatal(err)
	}
	document, err := engine.Skills.Get(t.Context(), workspace, "user", "selected")
	if err != nil {
		t.Fatal(err)
	}
	input.Skills = []skills.Ref{{Scope: "user", ID: "selected", SHA256: document.SHA256}}
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, run.ID); final.State != core.Completed {
		t.Fatalf("redirect scenario failed: %s", final.Error)
	}
	select {
	case result := <-results:
		if !result.IsError {
			t.Fatalf("projected reference did not refuse root replacement: %+v", result)
		}
	default:
		t.Fatal("provider never received the reference refusal")
	}
	projection := runEvent(t, engine, run.ID, func(event core.Event) bool { return event.Kind == "skills_projection" })
	if len(projection.Skills) != 1 || projection.Skills[0].Path != filepath.Join(roots[0], "selected", "SKILL.md") {
		t.Fatalf("projected source was not pinned: %+v", projection)
	}
}
