package core_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/protocol"
)

type failureRecord struct {
	State     core.State         `json:"state"`
	Error     string             `json:"run_error"`
	Kinds     []string           `json:"event_kinds"`
	Approvals int                `json:"approval_requests"`
	Results   []provider.Message `json:"tool_messages"`
}

func TestMalformedToolCallBetweenValidReads(t *testing.T) {
	for _, policy := range []string{"ask", "guarded", "granted"} {
		t.Run(policy, func(t *testing.T) {
			r := request(t)
			r.AllowWrite, r.ApprovalPolicy = true, policy
			for _, name := range []string{"first", "last"} {
				if err := os.WriteFile(filepath.Join(r.Workspace, name), []byte(name), 0600); err != nil {
					t.Fatal(err)
				}
			}
			const malformed = `{"path":"last","content":"overwritten"}{}`
			const reason = "invalid tool arguments: not valid JSON"
			engine := budgetEngine(t, backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
				if in.Messages[len(in.Messages)-1].Role != provider.ToolRole {
					return provider.Turn{ToolCalls: []provider.ToolCall{
						{ID: "a", Name: "read_file", Arguments: []byte(`{"path":"first"}`)},
						{ID: "b", Name: "write_file", Arguments: []byte(malformed)},
						{ID: "c", Name: "read_file", Arguments: []byte(`{"path":"last"}`)},
					}}, nil
				}
				results := in.Messages[len(in.Messages)-3:]
				for i, id := range []string{"a", "b", "c"} {
					got := results[i]
					if got.Role != provider.ToolRole || got.ToolCallID != id || got.IsError != (id == "b") ||
						!strings.Contains(got.Content, []string{"first", reason, "last"}[i]) {
						return provider.Turn{}, fmt.Errorf("unexpected tool result at %d: %+v", i, got)
					}
				}
				return provider.Turn{Text: "done"}, nil
			}})
			run, err := engine.Submit(t.Context(), r)
			if err != nil {
				t.Fatal(err)
			}
			if final := completed(t, engine, run.ID); final.State != core.Completed {
				t.Fatalf("second turn did not finish: %s %s", final.State, final.Error)
			}
			events := runEvents(t, engine, run.ID)
			kind := core.ToolItemKindLookup(engine)
			stream := present.NewRun(present.English, kind)
			var started []string
			var failed []protocol.Item
			for _, ev := range events {
				if ev.Kind == "action_classified" && ev.Action.ToolCallID == "b" || ev.Kind == "approval_requested" {
					t.Fatalf("malformed write reached policy: %+v", ev)
				}
				if ev.Kind == "tool_started" {
					call := ev.ToolCall
					started = append(started, call.ID)
					if call.ID == "b" && (call.Name != "write_file" || string(call.Arguments) != "{}" ||
						call.MalformedArguments == nil || *call.MalformedArguments != malformed) {
						t.Fatalf("journal lost malformed call: %+v", call)
					}
				}
				for _, c := range stream.Apply(ev) {
					if c.Kind == present.ItemCompleted && c.Item.State == protocol.ItemFailed {
						failed = append(failed, *c.Item)
					}
				}
			}
			if !slices.Equal(started, []string{"a", "b", "c"}) {
				t.Fatalf("tool start order: %v", started)
			}
			if len(failed) != 1 || failed[0].Kind != protocol.ItemTool || failed[0].Detail.Tool != "write_file" ||
				!strings.Contains(failed[0].Detail.Output, reason) {
				t.Fatalf("streamed failed items: %+v", failed)
			}
			turn, _, _ := present.Convert(present.English, events, kind)
			var replayed []protocol.Item
			for _, item := range turn.Items {
				if item.State == protocol.ItemFailed {
					replayed = append(replayed, item)
				}
			}
			if !reflect.DeepEqual(replayed, failed) {
				t.Fatalf("replay: %+v; stream: %+v", replayed, failed)
			}
		})
	}
}

func TestToolFailureCharacterization(t *testing.T) {
	const badWrite = `{"path":"fixture.txt","content":"unused","extra":true}`
	for _, tc := range []struct {
		name, tool, args, policy string
		write, offered           bool
	}{
		{"unknown", "not_a_tool", `{}`, "guarded", false, false},
		{"ungranted-write", "write_file", `{}`, "ask", false, false},
		{"ungranted-exec", "run_command", `{}`, "guarded", false, false},
		{"unavailable-runtime", "skill_read", `{}`, "granted", false, false},
		{"invalid-json", "list_files", `{`, "granted", false, true},
		{"trailing-json", "list_files", `{"path":"."}{}`, "granted", false, true},
		{"unknown-field", "list_files", `{"path":".","extra":true}`, "guarded", false, true},
		{"case-folded-field", "list_files", `{"PATH":"."}`, "guarded", false, true},
		{"wrong-type", "list_files", `{"path":1}`, "granted", false, true},
		{"runtime-field", "read_input", `{"extra":true}`, "guarded", false, true},
		{"empty-team", "task_team", `{"request_id":"empty","tasks":[]}`, "granted", false, true},
		{"filtered-memory", "memory_search", `{"scope":"workspace","query":"fixture"}`, "guarded", false, false},
		{"hosted-filtered-search", "search_web", `{}`, "granted", false, false},
		{"bad-write-ask", "write_file", badWrite, "ask", true, true},
		{"bad-write-denied", "write_file", badWrite, "ask", true, true},
		{"bad-write-guarded", "write_file", badWrite, "guarded", true, true},
		{"bad-write-granted", "write_file", badWrite, "granted", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			call := provider.ToolCall{ID: "fixture-call", Name: tc.tool, Arguments: json.RawMessage(tc.args)}
			plain := backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
				if in.Messages[len(in.Messages)-1].Role == provider.ToolRole {
					return provider.Turn{Text: "done"}, nil
				}
				offered := slices.ContainsFunc(in.Tools, func(tool provider.Tool) bool { return tool.Name == call.Name })
				if offered != tc.offered {
					return provider.Turn{}, fmt.Errorf("fixture requires offered=%t for %s", tc.offered, call.Name)
				}
				return provider.Turn{ToolCalls: []provider.ToolCall{call}}, nil
			}}
			var adapter provider.Backend = plain
			r := request(t)
			if tc.name == "hosted-filtered-search" {
				r = searchRequest(t, provider.OAuth, "search")
				adapter = searchBackend{plain}
			}
			engine := budgetEngine(t, adapter)
			r.AllowWrite, r.ApprovalPolicy = tc.write, tc.policy
			switch tc.name {
			case "empty-team":
				r.MaxTasks = 1
			case "filtered-memory":
				r.MemoryScope, r.MemoryMode = "workspace", memory.MemoryOff
			case "case-folded-field":
				if err := os.WriteFile(filepath.Join(r.Workspace, "fixture.txt"), []byte("fixture"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			run, err := engine.Submit(t.Context(), r)
			if err != nil {
				t.Fatal(err)
			}
			final := completed(t, engine, run.ID)
			if final.State != core.Completed {
				t.Fatalf("fixture did not reach the final answer: %s %s", final.State, final.Error)
			}
			row := failureRecord{State: final.State, Error: final.Error}
			for _, ev := range runEvents(t, engine, run.ID) {
				row.Kinds = append(row.Kinds, ev.Kind)
				if ev.Kind == "approval_requested" {
					row.Approvals++
				}
				if ev.Message != nil && ev.Message.Role == provider.ToolRole {
					row.Results = append(row.Results, *ev.Message)
				}
			}
			body, err := json.MarshalIndent(row, "", "  ")
			if err != nil {
				t.Fatal(err)
			}
			characterizationGolden(t, "failure-"+tc.name+".json", append(body, '\n'))
		})
	}
}
