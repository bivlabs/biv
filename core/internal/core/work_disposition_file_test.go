package core

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
)

func TestWorkFileRepairRequiresCompleteSequentialSingleFileStates(t *testing.T) {
	for _, scenario := range []string{"complete", "different before", "missing after", "parent effects"} {
		t.Run(scenario, func(t *testing.T) {
			engine, run, j := workBoundaryFixture(t)
			path := "note.txt"
			if scenario == "parent effects" {
				path = "new/note.txt"
			} else if err := os.WriteFile(filepath.Join(run.Request.Workspace, path), []byte("initial"), 0600); err != nil {
				t.Fatal(err)
			}
			executor := tools.Executor{Workspace: run.Request.Workspace, Policy: tools.Policy{Write: true}}
			engine.observeFileWrites(t.Context(), j, run, &executor, true)
			observe := executor.FileStarted
			executor.FileStarted = func(root *os.Root, id, path, hash string) (tools.FileWriteHooks, error) {
				hooks, err := observe(root, id, path, hash)
				if err != nil || id != "uncertain" {
					return hooks, err
				}
				if scenario == "parent effects" {
					hooks.Check = func() error { return errors.New("fixture rejects replacement after creating parents") }
				} else {
					finish := hooks.Finish
					hooks.Finish = func(replaced bool, writeErr error) error {
						target := filepath.Join(run.Request.Workspace, path)
						if scenario == "missing after" {
							if err := os.Remove(target); err != nil {
								return err
							}
							if err := os.Symlink("missing", target); err != nil {
								return err
							}
						} else if err := os.WriteFile(target, []byte("observed intermediate"), 0600); err != nil {
							return err
						}
						return finish(replaced, writeErr)
					}
				}
				return hooks, nil
			}
			for _, id := range []string{"uncertain", "repair"} {
				if id == "repair" {
					target := filepath.Join(run.Request.Workspace, path)
					if scenario == "missing after" {
						if err := os.Remove(target); err != nil {
							t.Fatal(err)
						}
						if err := os.WriteFile(target, []byte("restored"), 0600); err != nil {
							t.Fatal(err)
						}
					} else if scenario == "different before" {
						if err := os.WriteFile(target, []byte("not the observed after"), 0600); err != nil {
							t.Fatal(err)
						}
					}
				}
				args, err := json.Marshal(map[string]string{"path": path, "content": "requested"})
				if err != nil {
					t.Fatal(err)
				}
				call := provider.ToolCall{ID: id, Name: "write_file", Arguments: args}
				if err := j.append(Event{Kind: "tool_started", ToolCall: &call}); err != nil {
					t.Fatal(err)
				}
				reply, err := workspaceBinding(t, executor).Execute(t.Context(), call)
				if (err != nil) != (id == "uncertain") {
					t.Fatalf("fixture %s error=%v", id, err)
				}
				if err != nil {
					reply = err.Error()
				}
				if appendErr := j.append(Event{Kind: "message", Message: &provider.Message{
					Role: provider.ToolRole, ToolCallID: id, Content: reply, IsError: err != nil}}); appendErr != nil {
					t.Fatal(appendErr)
				}
			}
			_, events, _, err := j.snapshot(0)
			if err != nil {
				t.Fatal(err)
			}
			state := workResolution{checks: map[string]Event{}}
			state.inspect(run, events, false)
			blocked := slices.ContainsFunc(state.check.Blockers, func(b WorkResolutionBlock) bool { return b.Code == "file_effect_unresolved" })
			if blocked != (scenario != "complete") {
				t.Fatalf("file state repair %s: %+v", scenario, state.check)
			}
			if scenario == "complete" {
				if len(state.check.Repairs) != 1 || state.check.Repairs[0].Kind != "file_state" ||
					state.check.Repairs[0].Earlier.Sequence != 4 || state.check.Repairs[0].Later.Sequence != 8 {
					t.Fatalf("repair lost its exact producer receipts: %+v", state.check)
				}
			} else if len(state.check.Repairs) != 0 {
				t.Fatalf("incomplete states produced repair proof: %+v", state.check)
			}
		})
	}
}
