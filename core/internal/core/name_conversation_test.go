package core_test

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

const nameTool = "name_conversation"

type nameScript struct {
	mu      sync.Mutex
	args    map[string]string
	offered map[string]bool
	helper  chan struct{}
}

func (s *nameScript) backend() backend {
	return backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		first := in.Messages[0].Content
		last := in.Messages[len(in.Messages)-1]
		s.mu.Lock()
		defer s.mu.Unlock()
		if last.Role == provider.ToolRole && last.ToolCallID == "spawn" {
			id := regexp.MustCompile(`"id":"([^"]+)","session_id"`).FindStringSubmatch(last.Content)
			if id == nil {
				return provider.Turn{}, fmt.Errorf("spawn result has no run ID")
			}
			return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "wait", Name: "task_wait", Arguments: json.RawMessage(`{"id":"` + id[1] + `"}`)}}}, nil
		}
		if last.Role == provider.User {
			key := last.Content
			if first == "helper work" {
				key = "helper work"
				select {
				case <-s.helper:
				default:
					close(s.helper)
				}
			}
			s.offered[key] = slices.ContainsFunc(in.Tools, func(d provider.Tool) bool { return d.Name == nameTool })
			if last.Content == "spawn" {
				return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "spawn", Name: "task_spawn", Arguments: json.RawMessage(`{"request_id":"helper","prompt":"helper work","mode":"plan","allow_write":false,"allow_exec":false,"allow_delegate":false,"max_turns":2,"max_tokens":10,"timeout_seconds":5}`)}}}, nil
			}
			if args, ok := s.args[last.Content]; ok {
				return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "call-" + first, Name: nameTool, Arguments: json.RawMessage(args)}}}, nil
			}
		}
		return provider.Turn{Text: "done"}, nil
	}}
}

func nameFixture(t *testing.T, args map[string]string) (*core.Engine, *nameScript) {
	t.Helper()
	script := &nameScript{args: args, offered: map[string]bool{}, helper: make(chan struct{})}
	return budgetEngine(t, script.backend()), script
}

func nameRequest(t *testing.T, id, prompt string) core.Request {
	t.Helper()
	r := request(t)
	r.RequestID, r.Prompt, r.Loop = id, prompt, core.LoopRequest{Version: 1}
	return r
}

func nameResult(t *testing.T, e *core.Engine, run core.Run) provider.Message {
	t.Helper()
	for _, ev := range runEvents(t, e, run.ID) {
		if m := ev.Message; m != nil && m.Role == provider.ToolRole {
			return *m
		}
	}
	t.Fatal("no tool result")
	return provider.Message{}
}

func nameLabels(t *testing.T, e *core.Engine, workspace string) map[core.SessionID]core.SessionLabel {
	t.Helper()
	labels, err := e.SessionLabels(workspace)
	if err != nil {
		t.Fatal(err)
	}
	out := map[core.SessionID]core.SessionLabel{}
	for _, l := range labels {
		out[l.SessionID] = l
	}
	return out
}

func TestNameConversationRenamesOnlyThisConversation(t *testing.T) {
	e, _ := nameFixture(t, map[string]string{"rename": `{"name":"가게 홈페이지"}`, "restore": `{"name":""}`})
	first := nameRequest(t, "first", "rename")
	run := offerRun(t, e, first)
	if res := nameResult(t, e, run); res.IsError {
		t.Fatalf("rename failed: %+v", res)
	}
	other := nameRequest(t, "other", "something else")
	other.Workspace = first.Workspace
	otherRun := offerRun(t, e, other)
	labels := nameLabels(t, e, first.Workspace)
	if got := labels[run.SessionID]; got.Label != "가게 홈페이지" || got.Record == nil || got.Revision == 0 {
		t.Fatalf("label = %+v", got)
	}
	if got := labels[otherRun.SessionID]; got.Label != "" || got.Record != nil {
		t.Fatalf("another conversation changed: %+v", got)
	}
	var changes int
	for _, ev := range runEvents(t, e, run.ID) {
		if ev.Kind == "session_label_changed" {
			changes++
		}
	}
	if changes != 1 {
		t.Fatalf("label changes = %d", changes)
	}

	back := nameRequest(t, "back", "restore")
	back.Workspace, back.SessionID = first.Workspace, run.SessionID
	backRun := offerRun(t, e, back)
	if res := nameResult(t, e, backRun); res.IsError {
		t.Fatalf("restore failed: %+v", res)
	}
	if got := nameLabels(t, e, first.Workspace)[run.SessionID]; got.Label != "" || got.Record == nil {
		t.Fatalf("empty name did not bring the automatic title back: %+v", got)
	}
}

func TestNameConversationRefusesBadNames(t *testing.T) {
	args := map[string]string{}
	for prompt, name := range map[string]string{"long": strings.Repeat("a", 121), "lines": "one\ntwo", "control": "one\atwo"} {
		raw, _ := json.Marshal(map[string]string{"name": name})
		args[prompt] = string(raw)
	}
	e, _ := nameFixture(t, args)
	for prompt := range args {
		r := nameRequest(t, "bad-"+prompt, prompt)
		run := offerRun(t, e, r)
		if res := nameResult(t, e, run); !res.IsError || res.Content == "" {
			t.Fatalf("%s: name accepted or no reason: %+v", prompt, res)
		}
		if got := nameLabels(t, e, r.Workspace)[run.SessionID]; got.Label != "" || got.Record != nil {
			t.Fatalf("%s: label changed: %+v", prompt, got)
		}
	}
}

func TestNameConversationOfferedToTopLevelLoopRunsOnly(t *testing.T) {
	e, script := nameFixture(t, map[string]string{"lead": `{"name":"x"}`})
	legacy := request(t)
	legacy.RequestID, legacy.Prompt = "legacy", "legacy"
	offerRun(t, e, legacy)
	lead := nameRequest(t, "lead", "lead")
	lead.MaxTasks = 1
	offerRun(t, e, lead)
	print := nameRequest(t, "print", "print")
	print.Unattended = true
	offerRun(t, e, print)
	spawn := nameRequest(t, "spawn", "spawn")
	spawn.MaxTasks, spawn.MaxTurns = 1, 8
	run := offerRun(t, e, spawn)
	if res := nameResult(t, e, run); res.IsError {
		t.Fatalf("helper not started: %+v", res)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	select {
	case <-script.helper:
	case <-ctx.Done():
		t.Fatal("helper never ran")
	}
	script.mu.Lock()
	defer script.mu.Unlock()
	if script.offered["legacy"] || !script.offered["lead"] || !script.offered["spawn"] || !script.offered["print"] {
		t.Fatalf("offers = %v", script.offered)
	}
	if offered, ran := script.offered["helper work"]; !ran || offered {
		t.Fatalf("helper offers = %v", script.offered)
	}
}
