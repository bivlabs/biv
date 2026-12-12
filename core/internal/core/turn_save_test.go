package core_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/turnvcs"
	"github.com/bivlabs/biv/core/internal/vcs"
)

func saveBrief() provider.ToolCall {
	return provider.ToolCall{ID: "brief", Name: "set_brief", Arguments: json.RawMessage(
		`{"kind":"change","scale":"small_change","goal":"Save the page","for_whom":"owner","done_when":["the page is saved"],"files_estimate":1,"plan_page":"Write the page and verify its saved contents."}`)}
}

func saveWrite(id, path string) provider.ToolCall {
	return provider.ToolCall{ID: id, Name: "write_file",
		Arguments: json.RawMessage(`{"path":"` + path + `","content":"saved"}`)}
}

func TestTurnSaveLifecycle(t *testing.T) {
	for _, tc := range []struct {
		name       string
		want       core.State
		start, end int
	}{
		{"success", core.Completed, 1, 1}, {"failure", core.Failed, 1, 1},
		{"cancel", core.Cancelled, 1, 1}, {"start error", core.Completed, 1, 0},
		{"end error", core.Completed, 1, 1}, {"no loop", core.Completed, 0, 0},
		{"no ports", core.Completed, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := existingBriefRequest(t)
			if tc.name != "no loop" {
				req.Loop = core.LoopRequest{Version: 1}
				req.Unattended = true
			}
			req.AllowWrite = true
			path := filepath.Join(req.Workspace, "page")
			waiting := make(chan struct{})
			saving, release := make(chan struct{}), make(chan struct{})
			starts, ends, calls := 0, 0, 0
			b := backend{func(ctx context.Context, _ provider.Input) (provider.Turn, error) {
				calls++
				if calls == 1 {
					if starts != tc.start {
						t.Errorf("first model call saw %d starts, want %d", starts, tc.start)
					}
					calls := []provider.ToolCall{saveWrite("write", "page")}
					if req.Loop.Version == 1 {
						calls = append([]provider.ToolCall{saveBrief()}, calls...)
					}
					return provider.Turn{ToolCalls: calls}, nil
				}
				switch tc.name {
				case "failure":
					return provider.Turn{}, errors.New("model stopped")
				case "cancel":
					close(waiting)
					<-ctx.Done()
					return provider.Turn{}, ctx.Err()
				}
				return provider.Turn{Text: "done"}, nil
			}}
			cfg := core.Config{Directory: t.TempDir(), Credentials: credentials{},
				Backends: map[provider.Name]provider.Backend{provider.OpenAI: b}}
			if tc.name != "no ports" {
				cfg.TurnStart = func(_ context.Context, run core.Run) (core.SavePoint, error) {
					starts++
					if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
						t.Errorf("save started after write: %v", err)
					}
					if tc.name == "start error" {
						return core.SavePoint{}, vcs.ErrUnavailable
					}
					return core.SavePoint{Root: run.Request.Workspace, Head: "before"}, nil
				}
				cfg.TurnEnd = func(ctx context.Context, _ core.Run, p core.SavePoint, _ string, written vcs.Writes) (core.TurnRange, error) {
					ends++
					if _, bounded := ctx.Deadline(); !bounded || ctx.Err() != nil {
						t.Errorf("end context: bounded=%t err=%v", bounded, ctx.Err())
					}
					if data, err := os.ReadFile(path); err != nil || string(data) != "saved" ||
						len(written.Files) != 1 || written.Files["page"].After.SHA256 == "" || p.Head != "before" {
						t.Errorf("end before completed write: paths=%v point=%+v file=%q err=%v", written, p, data, err)
					}
					if tc.name == "end error" {
						return core.TurnRange{}, errors.New("commit refused")
					}
					if tc.name == "success" {
						close(saving)
						select {
						case <-release:
						case <-ctx.Done():
							return core.TurnRange{}, ctx.Err()
						}
					}
					return core.TurnRange{Start: p.Head, End: "after", Commits: 1}, nil
				}
				cfg.TurnUndo = func(context.Context, core.RunID, core.SavePoint, core.TurnRange) (core.TurnUndo, error) {
					t.Error("turn execution invoked undo")
					return core.TurnUndo{}, nil
				}
			}
			e, err := newTestEngine(t, t.Context(), cfg)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := e.Close(); err != nil {
					t.Error(err)
				}
			})
			r, err := e.Submit(t.Context(), req)
			if err != nil {
				t.Fatal(err)
			}
			if tc.name == "cancel" {
				select {
				case <-waiting:
				case <-time.After(5 * time.Second):
					t.Fatal("model did not reach post-write cancellation point")
				}
				if err := e.Cancel(r.ID); err != nil {
					t.Fatal(err)
				}
			}
			if tc.name == "success" {
				select {
				case <-saving:
				case <-time.After(5 * time.Second):
					t.Fatal("end port never reached")
				}
				current, _, err := e.Status(r.ID)
				if err != nil || current.State != core.Running {
					t.Errorf("terminal state visible before save: %+v, %v", current, err)
				}
				if _, err := e.Steer(t.Context(), r.ID, core.Instruction{RequestID: "late", Text: "more work"}); !errors.Is(err, core.ErrConflict) {
					t.Errorf("accepted input after the final save began: %v", err)
				}
				close(release)
			}
			final := completed(t, e, r.ID)
			if final.State != tc.want || starts != tc.start || ends != tc.end ||
				tc.name == "failure" && !strings.Contains(final.Error, "model stopped") {
				t.Fatalf("state=%s error=%q starts=%d ends=%d", final.State, final.Error, starts, ends)
			}
			_, events, _, err := e.Snapshot(r.ID, 0)
			if err != nil {
				t.Fatal(err)
			}
			var order []string
			for _, ev := range events {
				switch ev.Kind {
				case "save_point":
					if tc.name == "start error" && !strings.Contains(ev.SavePoint.Notice, vcs.ErrUnavailable.Error()) {
						t.Errorf("missing start notice: %+v", ev.SavePoint)
					}
				case "turn_range":
					if tc.name == "end error" && !strings.Contains(ev.TurnRange.Notice, "commit refused") {
						t.Errorf("missing end notice: %+v", ev.TurnRange)
					}
				case "file_write_finished":
				case "state":
					if ev.Run.State == core.Running {
						continue
					}
				default:
					continue
				}
				order = append(order, ev.Kind)
			}
			var want []string
			if tc.start != 0 {
				want = append(want, "save_point")
			}
			want = append(want, "file_write_finished")
			if tc.end != 0 {
				want = append(want, "turn_range")
			}
			want = append(want, "state")
			if !slices.Equal(order, want) {
				t.Fatalf("journal order %v, want %v", order, want)
			}
		})
	}
}

func TestTurnSaveRealDriverRestart(t *testing.T) {
	repo := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir, cmd.Env = repo, []string{"HOME=" + repo, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_ALLOW_PROTOCOL="}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s: %v", args, out, err)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "--template=", "-b", "main")
	req := request(t)
	req.Workspace = filepath.Join(repo, "site")
	if err := os.Mkdir(req.Workspace, 0700); err != nil {
		t.Fatal(err)
	}
	for path, data := range map[string]string{"owner": "draft", "site/.gitignore": "*.local\n"} {
		if err := os.WriteFile(filepath.Join(repo, path), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	req.AllowWrite, req.Loop = true, core.LoopRequest{Version: 1}
	req.Unattended = true
	b := backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		if in.Messages[len(in.Messages)-1].Role != provider.ToolRole {
			return provider.Turn{ToolCalls: []provider.ToolCall{saveBrief(), saveWrite("first", "page"), saveWrite("second", "cache.local")}}, nil
		}
		return provider.Turn{Text: "done"}, nil
	}}
	cfg := core.Config{Directory: t.TempDir(), Credentials: credentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: b}}
	turnvcs.Bind(&cfg, vcs.New())
	e, err := newTestEngine(t, t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if e != nil {
			if err := e.Close(); err != nil {
				t.Error(err)
			}
		}
	})
	r, err := e.Submit(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, e, r.ID); final.State != core.Completed {
		t.Fatalf("turn: %+v", final)
	}
	get := func() (*core.SavePoint, *core.TurnRange) {
		t.Helper()
		_, events, _, err := e.Snapshot(r.ID, 0)
		if err != nil {
			t.Fatal(err)
		}
		var p *core.SavePoint
		var span *core.TurnRange
		for _, ev := range events {
			if ev.SavePoint != nil {
				p = ev.SavePoint
			}
			if ev.TurnRange != nil {
				span = ev.TurnRange
			}
		}
		if p == nil || span == nil {
			t.Fatalf("missing save receipts: %+v %+v", p, span)
		}
		return p, span
	}
	p, span := get()
	if p.Head != git("rev-parse", "HEAD^") || p.UserCommit != p.Head || git("show", p.Head+":owner") != "draft" ||
		p.Branch != "main" || p.Created || p.Notice != "" || span.Notice != "" || span.Start != p.Head ||
		span.End != git("rev-parse", "HEAD") || span.Commits != 1 || !slices.Equal(span.Files, []string{"site/page"}) ||
		!slices.Equal(span.LeftOut, []string{"site/cache.local"}) || git("show", "HEAD:site/page") != "saved" ||
		git("log", "-1", "--format=%(trailers:key=Biv-Turn,valueonly)") != string(r.ID) {
		t.Fatalf("incorrect saved history: %+v %+v", p, span)
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	e, err = newTestEngine(t, t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	recovered, history := get()
	if !reflect.DeepEqual(recovered, p) || !reflect.DeepEqual(history, span) || git("rev-parse", "HEAD") != span.End {
		t.Fatalf("restart changed save point or range: %+v %+v", recovered, history)
	}
}
