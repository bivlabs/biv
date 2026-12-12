package core_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

type approvalPreviewScript struct {
	mu      sync.Mutex
	offered map[string]bool
	steps   map[string]string
}

func (s *approvalPreviewScript) complete(_ context.Context, in provider.Input) (provider.Turn, error) {
	last := in.Messages[len(in.Messages)-1]
	if last.Role != provider.User {
		return provider.Turn{Text: "done"}, nil
	}
	s.mu.Lock()
	s.offered[last.Content] = slices.ContainsFunc(in.Tools, func(d provider.Tool) bool { return d.Name == "preview_approvals" })
	s.mu.Unlock()
	if steps, ok := s.steps[last.Content]; ok {
		return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "call-preview", Name: "preview_approvals", Arguments: json.RawMessage(`{"steps":[` + steps + `]}`)}}}, nil
	}
	return provider.Turn{Text: "done"}, nil
}

func TestApprovalPreviewNamesTheAskingStepAndRunsNothing(t *testing.T) {
	script := &approvalPreviewScript{offered: map[string]bool{}, steps: map[string]string{"preview": `{"tool":"read_file","arguments":{"path":"notes.txt"}},` +
		`{"tool":"run_command","arguments":{"argv":["rm","-rf","drafts"]}},{"tool":"write_file","arguments":{"path":"new.txt","content":"x"}}`}}
	e, err := newTestEngine(t, t.Context(), fixtureConfig(t, core.Config{Directory: t.TempDir(), Credentials: credentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: backend{script.complete}}}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := e.Close(); err != nil {
			t.Error(err)
		}
	})
	legacy := request(t)
	legacy.RequestID, legacy.Prompt = "legacy", "legacy"
	offerRun(t, e, legacy)
	loop := request(t)
	loop.RequestID, loop.Prompt, loop.Loop = "preview", "preview", core.LoopRequest{Version: 1}
	loop.ApprovalPolicy, loop.AllowWrite, loop.AllowExec = "guarded", true, true
	drafts := filepath.Join(loop.Workspace, "drafts")
	if err := os.MkdirAll(drafts, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, path := range map[string]string{"draft": filepath.Join(drafts, "draft.txt"), "notes": filepath.Join(loop.Workspace, "notes.txt")} {
		if err := os.WriteFile(path, []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	run := offerRun(t, e, loop)
	script.mu.Lock()
	offered := map[string]bool{"legacy": script.offered["legacy"], "preview": script.offered["preview"]}
	script.mu.Unlock()
	if offered["legacy"] || !offered["preview"] {
		t.Fatalf("offers = %v", offered)
	}
	var results []string
	for _, ev := range runEvents(t, e, run.ID) {
		if ev.Approval != nil || ev.Kind == "action_classified" || ev.Kind == "approval_requested" {
			t.Fatalf("preview recorded or asked: %+v", ev)
		}
		if m := ev.Message; m != nil && m.Role == provider.ToolRole && m.ToolCallID == "call-preview" {
			if m.IsError {
				t.Fatal(m.Content)
			}
			results = append(results, m.Content)
		}
	}
	var got struct {
		Steps []struct {
			Handling, Reason string
		}
		Asks, Refused []int
		NothingRan    bool `json:"nothing_ran"`
	}
	if len(results) != 1 || json.Unmarshal([]byte(results[0]), &got) != nil {
		t.Fatalf("tool results %q", results)
	}
	handling := []string{got.Steps[0].Handling, got.Steps[1].Handling, got.Steps[1].Reason, got.Steps[2].Handling}
	if !slices.Equal(got.Asks, []int{2}) || len(got.Refused) != 0 || !got.NothingRan ||
		!slices.Equal(handling, []string{"runs", "asks", "delete_recursive", "runs"}) {
		t.Fatalf("answer = %s", results[0])
	}
	if _, err := os.Stat(filepath.Join(drafts, "draft.txt")); err != nil {
		t.Fatalf("drafts removed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(loop.Workspace, "new.txt")); !os.IsNotExist(err) {
		t.Fatalf("new.txt written: %v", err)
	}
}

func TestApprovalPreviewFollowsTheRequestToolMask(t *testing.T) {
	script := &approvalPreviewScript{offered: map[string]bool{}, steps: map[string]string{
		"masked": `{"tool":"read_file","arguments":{"path":"notes.txt"}},{"tool":"run_command","arguments":{"argv":["ls"]}}`}}
	e, err := newTestEngine(t, t.Context(), fixtureConfig(t, core.Config{Directory: t.TempDir(), Credentials: credentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: backend{script.complete}}}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := e.Close(); err != nil {
			t.Error(err)
		}
	})
	masked := func(prompt string, tools ...string) core.Run {
		r := request(t)
		r.RequestID, r.Prompt, r.Loop, r.ToolMask = prompt, prompt, core.LoopRequest{Version: 1}, &core.ToolMask{Tools: tools}
		r.ApprovalPolicy, r.AllowExec = "guarded", true
		return offerRun(t, e, r)
	}
	masked("hidden", "read_file", "run_command")
	run := masked("masked", "preview_approvals", "read_file")
	script.mu.Lock()
	offered := map[string]bool{"hidden": script.offered["hidden"], "masked": script.offered["masked"]}
	script.mu.Unlock()
	if offered["hidden"] || !offered["masked"] {
		t.Fatalf("offers = %v", offered)
	}
	var got struct {
		Steps []struct {
			Handling, Reason string
		}
		Refused []int
	}
	for _, ev := range runEvents(t, e, run.ID) {
		if m := ev.Message; m != nil && m.Role == provider.ToolRole && m.ToolCallID == "call-preview" {
			if m.IsError || json.Unmarshal([]byte(m.Content), &got) != nil {
				t.Fatal(m.Content)
			}
		}
	}
	if len(got.Steps) != 2 || got.Steps[0].Handling != "runs" || got.Steps[1].Handling != "refused" ||
		got.Steps[1].Reason != "not_offered" || !slices.Equal(got.Refused, []int{2}) {
		t.Fatalf("answer = %+v", got)
	}
}
