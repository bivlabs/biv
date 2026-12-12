package core

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/evidence"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
)

func TestFileEffectJournalPrecedesDirectoriesAndReportsUncertainty(t *testing.T) {
	for _, scenario := range []string{"storage", "root-replaced", "changed", "after-changed", "parents-only", "created"} {
		t.Run(scenario, func(t *testing.T) {
			workspace, dir := t.TempDir(), t.TempDir()
			j, err := openJournal(filepath.Join(dir, "run.jsonl"))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = j.close() })
			engine := &Engine{config: Config{Directory: dir}}
			run := Run{ID: "run", Request: Request{Workspace: workspace}}
			executor := tools.Executor{Workspace: workspace, Policy: tools.Policy{Write: true}}
			engine.observeFileWrites(t.Context(), j, run, &executor, true)
			if scenario == "storage" {
				j.evidenceBytes = (32 << 20) - (64 << 10)
			}
			originalStart := executor.FileStarted
			retained := filepath.Join(t.TempDir(), "retained")
			executor.FileStarted = func(root *os.Root, id, path, hash string) (tools.FileWriteHooks, error) {
				if scenario == "root-replaced" {
					if err := os.Rename(workspace, retained); err != nil {
						return tools.FileWriteHooks{}, err
					}
					if err := os.Mkdir(workspace, 0700); err != nil {
						return tools.FileWriteHooks{}, err
					}
				}
				hooks, err := originalStart(root, id, path, hash)
				if err != nil {
					return hooks, err
				}
				if scenario == "changed" {
					check := hooks.Check
					hooks.Check = func() error {
						if err := os.WriteFile(filepath.Join(workspace, path), []byte("external"), 0600); err != nil {
							return err
						}
						return check()
					}
				}
				if scenario == "after-changed" {
					finish := hooks.Finish
					hooks.Finish = func(replaced bool, writeErr error) error {
						if !replaced || writeErr != nil {
							t.Errorf("rename outcome was lost: replaced=%v err=%v", replaced, writeErr)
						}
						if err := os.WriteFile(filepath.Join(workspace, path), []byte("external"), 0600); err != nil {
							return err
						}
						return finish(replaced, writeErr)
					}
				}
				if scenario == "parents-only" {
					hooks.Check = func() error { return errors.New("fixture refuses publication after parent creation") }
				}
				return hooks, nil
			}
			_, err = workspaceBinding(t, executor).Execute(context.Background(), provider.ToolCall{ID: "write", Name: "write_file",
				Arguments: []byte(`{"path":"new/doc.txt","content":"requested"}`)})
			_, events, _, readErr := j.snapshot(0)
			if readErr != nil {
				t.Fatal(readErr)
			}
			switch scenario {
			case "root-replaced":
				if err == nil || len(events) != 0 {
					t.Fatalf("writer used proof from a different root: %v events=%+v", err, events)
				}
				for _, root := range []string{workspace, retained} {
					if _, err := os.Stat(filepath.Join(root, "new")); !errors.Is(err, os.ErrNotExist) {
						t.Fatalf("rejected root identity produced effects: %v", err)
					}
				}
			case "storage":
				if err == nil || !strings.Contains(err.Error(), "storage limit") {
					t.Fatalf("write passed without terminal space: %v", err)
				}
				if _, statErr := os.Stat(filepath.Join(workspace, "new")); !errors.Is(statErr, os.ErrNotExist) || len(events) != 0 {
					t.Fatalf("rejected start created effects: %v events=%d", statErr, len(events))
				}
			default:
				if len(events) != 2 || events[0].Kind != "file_write_started" || events[1].Kind != "file_write_finished" ||
					events[0].File.Before != nil || events[1].File.StartedSequence != events[0].Sequence {
					t.Fatalf("wrong lifecycle: %+v", events)
				}
				want := "applied"
				if scenario == "changed" || scenario == "after-changed" || scenario == "parents-only" {
					want = "unknown"
				}
				if events[1].File.Outcome != want || (err == nil) != (scenario == "created") {
					t.Fatalf("outcome=%+v err=%v", events[1].File, err)
				}
				if scenario == "parents-only" {
					if info, err := os.Stat(filepath.Join(workspace, "new")); err != nil || !info.IsDir() {
						t.Fatalf("fixture did not leave the actual directory effect: %v %v", info, err)
					}
					if _, err := os.Stat(filepath.Join(workspace, "new/doc.txt")); !errors.Is(err, os.ErrNotExist) {
						t.Fatalf("fixture published a file: %v", err)
					}
					return
				}
				got, readErr := os.ReadFile(filepath.Join(workspace, "new/doc.txt"))
				if readErr != nil || scenario != "created" && string(got) != "external" ||
					scenario == "created" && string(got) != "requested" {
					t.Fatalf("unexpected final bytes: %q %v", got, readErr)
				}
			}
		})
	}
}

func TestFileExecutorRecordsGoalAndExplicitEvidenceWrites(t *testing.T) {
	for _, goal := range []bool{false, true} {
		for _, explicit := range []bool{false, true} {
			name := "ordinary"
			if goal {
				name = "goal"
			}
			if explicit {
				name += "-explicit-evidence"
			}
			t.Run(name, func(t *testing.T) {
				workspace, directory := t.TempDir(), t.TempDir()
				j, err := openJournal(filepath.Join(directory, "run.jsonl"))
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() {
					if err := j.close(); err != nil {
						t.Error(err)
					}
				})
				request := Request{Workspace: workspace, AllowWrite: true}
				if goal {
					request.Goal = &GoalReference{ID: "goal", OperationID: "operation"}
				}
				if explicit {
					request.Evidence = &evidence.Scope{Paths: []string{"."}}
				}
				engine := &Engine{config: Config{Directory: directory}}
				_, executor := engine.runExecutor(t.Context(), j, Run{ID: "run", Request: request}, request)

				_, err = workspaceBinding(t, executor).Execute(t.Context(), provider.ToolCall{ID: "write", Name: "write_file",
					Arguments: json.RawMessage(`{"path":"document.txt","content":"applied"}`)})

				_, events, _, readErr := j.snapshot(0)
				if err != nil || readErr != nil || len(events) != 2 ||
					events[0].Kind != "file_write_started" || events[1].Kind != "file_write_finished" ||
					events[1].File == nil || events[1].File.Outcome != "applied" ||
					events[1].File.StartedSequence != events[0].Sequence {
					t.Fatalf("executor lost file evidence: events=%+v error=%v read=%v", events, err, readErr)
				}
				if explicit && (executor.CommandStarted == nil || executor.CommandFinished == nil) {
					t.Fatal("file observation replaced command observation")
				}
			})
		}
	}
}

func TestNewFileObservationPreservesContainedLinkWritesAndRefusesUnjournaledEffects(t *testing.T) {
	for _, scenario := range []string{"leaf-link", "parent-link", "storage", "cancel", "strict"} {
		t.Run(scenario, func(t *testing.T) {
			workspace, directory := t.TempDir(), t.TempDir()
			if err := os.Mkdir(filepath.Join(workspace, "real"), 0700); err != nil {
				t.Fatal(err)
			}
			target := filepath.Join(workspace, "real", "document.txt")
			if err := os.WriteFile(target, []byte("original"), 0600); err != nil {
				t.Fatal(err)
			}
			path, linkTarget := "alias.txt", "real/document.txt"
			if scenario == "parent-link" {
				path, linkTarget = "alias/document.txt", "real"
			}
			link := "alias.txt"
			if scenario == "parent-link" {
				link = "alias"
			}
			if err := os.Symlink(linkTarget, filepath.Join(workspace, link)); err != nil {
				t.Fatal(err)
			}
			j, err := openJournal(filepath.Join(directory, "run.jsonl"))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := j.close(); err != nil {
					t.Error(err)
				}
			})
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			request := Request{Workspace: workspace, AllowWrite: true, Goal: &GoalReference{ID: "goal", OperationID: "operation"}}
			if scenario == "strict" {
				request.Goal = nil
			}
			engine := &Engine{config: Config{Directory: directory}}
			_, executor := engine.runExecutor(ctx, j, Run{ID: "run", Request: request}, request)
			if scenario == "storage" {
				j.evidenceBytes = (32 << 20) - (64 << 10)
			}
			if scenario == "cancel" {
				start := executor.FileStarted
				executor.FileStarted = func(root *os.Root, callID, path, hash string) (tools.FileWriteHooks, error) {
					hooks, err := start(root, callID, path, hash)
					cancel()
					return hooks, err
				}
			}
			args, err := json.Marshal(struct {
				Path    string `json:"path"`
				Content string `json:"content"`
			}{path, "applied"})
			if err != nil {
				t.Fatal(err)
			}

			_, writeErr := workspaceBinding(t, executor).Execute(ctx, provider.ToolCall{ID: "write", Name: "write_file", Arguments: args})

			succeeded := scenario == "leaf-link" || scenario == "parent-link"
			got, err := os.ReadFile(filepath.Join(workspace, path))
			want := "original"
			if succeeded {
				want = "applied"
			}
			if err != nil || string(got) != want || (writeErr == nil) != succeeded {
				t.Fatalf("existing writer behavior changed: got=%q want=%q error=%v read=%v", got, want, writeErr, err)
			}
			_, events, _, err := j.snapshot(0)
			if err != nil {
				t.Fatal(err)
			}
			if scenario == "strict" || scenario == "storage" {
				if len(events) != 0 {
					t.Fatalf("refused observation committed records: %+v", events)
				}
				return
			}
			if len(events) != 2 || events[0].Kind != "file_write_unobserved" ||
				events[1].Kind != "file_write_unobserved" || events[1].File.StartedSequence != events[0].Sequence ||
				events[1].File.Outcome == "applied" {
				t.Fatalf("unobservable write invented positive proof or lost its outcome: %+v", events)
			}
			if scenario == "cancel" && !errors.Is(writeErr, context.Canceled) {
				t.Fatalf("cancellation was hidden: %v", writeErr)
			}
		})
	}
}
