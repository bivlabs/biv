package core_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/agent/looprules"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/turnvcs"
	"github.com/bivlabs/biv/core/internal/vcs"
)

func changePorts() core.Config {
	return core.Config{
		TurnStart: func(_ context.Context, run core.Run) (core.SavePoint, error) {
			return core.SavePoint{Root: run.Request.Workspace, Branch: "main", Head: "start"}, nil
		},
		TurnEnd: func(_ context.Context, run core.Run, p core.SavePoint, goal string, _ vcs.Writes) (core.TurnRange, error) {
			if goal == "" {
				return core.TurnRange{Start: p.Head, End: p.Head}, nil
			}
			return core.TurnRange{Start: p.Head, End: string(run.ID), Commits: 1, Subject: goal, Files: []string{"page"}, Attributed: true}, nil
		},
		TurnUndo: func(context.Context, core.RunID, core.SavePoint, core.TurnRange) (core.TurnUndo, error) {
			return core.TurnUndo{}, fmt.Errorf("unexpected undo")
		},
		TurnKeep: func(context.Context, core.Run, core.SavePoint, string, vcs.Writes) (vcs.Kept, error) {
			return vcs.Kept{}, fmt.Errorf("unexpected keep")
		},
	}
}

func changeEngine(t *testing.T, cfg core.Config, b backend) *core.Engine {
	t.Helper()
	cfg.Directory, cfg.Credentials = t.TempDir(), credentials{}
	cfg.Backends = map[provider.Name]provider.Backend{provider.OpenAI: b}
	e, err := newTestEngine(t, t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := e.Close(); err != nil {
			t.Error(err)
		}
	})
	return e
}

func TestChangesToolOffers(t *testing.T) {
	for _, name := range []string{"loop-changes-read", "loop-changes-write", "no-loop", "missing-start", "missing-end", "missing-undo"} {
		t.Run(name, func(t *testing.T) {
			cfg, r := changePorts(), request(t)
			r.AllowWrite = name != "loop-changes-read"
			if name != "no-loop" {
				r.Loop.Version = 1
			}
			switch name {
			case "missing-start":
				cfg.TurnStart = nil
			case "missing-end":
				cfg.TurnEnd = nil
			case "missing-undo":
				cfg.TurnUndo = nil
			}
			var capture offerCapture
			list, undo := name == "loop-changes-read" || name == "loop-changes-write", name == "loop-changes-write"
			e := changeEngine(t, cfg, backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
				capture.record(in)
				for tool, want := range map[string]bool{"list_changes": list, "name_save_point": list, "undo_changes": undo, "keep_on_branch": undo} {
					if slices.ContainsFunc(in.Tools, func(d provider.Tool) bool { return d.Name == tool }) != want {
						return provider.Turn{}, fmt.Errorf("offer %s: want %t", tool, want)
					}
				}
				return provider.Turn{Text: "done"}, nil
			}})
			run := offerRun(t, e, r)
			if run.State != core.Completed {
				t.Fatal(run.Error)
			}
			if list {
				capture.freeze(t, e, run, name, 1)
			}
		})
	}
}

func changeBrief(goal string) provider.ToolCall {
	return provider.ToolCall{ID: "brief", Name: "set_brief", Arguments: json.RawMessage(fmt.Sprintf(
		`{"kind":"change","scale":"small_change","goal":%q,"for_whom":"owner","done_when":["file checked"],"files_estimate":1}`, goal))}
}

func undoCall(target core.RunID) provider.ToolCall {
	return provider.ToolCall{ID: "undo", Name: "undo_changes", Arguments: json.RawMessage(fmt.Sprintf(`{"turn_id":%q}`, target))}
}

func changeThread(t *testing.T, cfg core.Config) (*core.Engine, func(core.Request, ...provider.ToolCall) core.Run) {
	t.Helper()
	var calls []provider.ToolCall
	e := changeEngine(t, cfg, backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		if len(calls) != 0 && in.Messages[len(in.Messages)-1].Role == provider.User {
			return provider.Turn{ToolCalls: calls}, nil
		}
		return provider.Turn{Text: "done"}, nil
	}})
	seq := 0
	return e, func(r core.Request, next ...provider.ToolCall) core.Run {
		t.Helper()
		seq++
		calls, r.RequestID = next, fmt.Sprintf("turn-%d", seq)
		run := offerRun(t, e, r)
		if run.State != core.Completed {
			t.Fatalf("%s: %s", run.State, run.Error)
		}
		return run
	}
}

func changeResult(t *testing.T, e *core.Engine, run core.Run, id string, wantErr bool) string {
	t.Helper()
	for _, ev := range runEvents(t, e, run.ID) {
		if m := ev.Message; m != nil && m.Role == provider.ToolRole && m.ToolCallID == id {
			if m.IsError != wantErr {
				t.Fatalf("%s: error=%t, %s", id, m.IsError, m.Content)
			}
			return m.Content
		}
	}
	t.Fatalf("no result for %s", id)
	return ""
}

func undoReceipt(t *testing.T, e *core.Engine, run core.Run, target core.RunID) core.TurnUndo {
	t.Helper()
	var result core.TurnUndo
	if err := json.Unmarshal([]byte(changeResult(t, e, run, "undo", false)), &result); err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, ev := range runEvents(t, e, run.ID) {
		if ev.Kind == "turn_undo" {
			n++
			if result.Target != target || !reflect.DeepEqual(&result, ev.TurnUndo) {
				t.Fatalf("tool result %+v does not match target %s and receipt %+v", result, target, ev.TurnUndo)
			}
		}
	}
	if n != 1 {
		t.Fatalf("got %d undo receipts, want one", n)
	}
	return result
}

func TestChangesSelectThreadRangeAndReportConflict(t *testing.T) {
	cfg := changePorts()
	r := existingBriefRequest(t)
	r.AllowWrite, r.Loop.Version = true, 1
	var targets []core.RunID
	choices := []string{"Undo everything back to that point", "Undo by hand and re-check", "Leave the files as they are"}
	cfg.TurnUndo = func(ctx context.Context, id core.RunID, p core.SavePoint, span core.TurnRange) (core.TurnUndo, error) {
		targets = append(targets, id)
		if _, ok := ctx.Deadline(); !ok || p.Root != r.Workspace || p.Branch != "main" || p.Head != "start" ||
			span.Start != p.Head || span.End != string(id) || span.Subject != "Add the page" || !slices.Equal(span.Files, []string{"page"}) {
			t.Errorf("unexpected undo input: %s %+v %+v", id, p, span)
		}
		return core.TurnUndo{Conflicts: []string{"page"}, Choices: choices, Notice: "Files only; nothing changed."}, nil
	}
	e, submit := changeThread(t, cfg)
	other := submit(r, changeBrief("Other thread"))
	first := submit(r, changeBrief("Add the page"))
	r.SessionID = first.SessionID
	empty := submit(r)
	list := provider.ToolCall{ID: "list", Name: "list_changes", Arguments: json.RawMessage(`{}`)}
	view := submit(r, list, undoCall(other.ID))
	var rows []struct {
		ID   core.RunID `json:"turn_id"`
		Time time.Time  `json:"time"`
		core.TurnRange
		CanUndo bool `json:"can_undo"`
	}
	if err := json.Unmarshal([]byte(changeResult(t, e, view, "list", false)), &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].ID != first.ID || rows[0].Time.IsZero() || rows[0].Subject != "Add the page" ||
		rows[0].End != string(first.ID) || !rows[0].CanUndo || !slices.Equal(rows[0].Files, []string{"page"}) {
		t.Fatalf("wrong thread history: %+v", rows)
	}
	changeResult(t, e, view, "undo", true)
	changeResult(t, e, submit(r, undoCall(empty.ID)), "undo", true)
	readonly := r
	readonly.AllowWrite = false
	changeResult(t, e, submit(readonly, undoCall(first.ID)), "undo", true)
	conflict := submit(r, changeBrief("Undo the page"), undoCall(first.ID))
	u := undoReceipt(t, e, conflict, first.ID)
	if !slices.Equal(targets, []core.RunID{first.ID}) || u.Commit != "" || !slices.Equal(u.Conflicts, []string{"page"}) ||
		!slices.Equal(u.Choices, choices) {
		t.Fatalf("targets %v, conflict %+v", targets, u)
	}
}

func TestUnattributedRangeCannotBeUndone(t *testing.T) {
	cfg := changePorts()
	cfg.TurnEnd = func(_ context.Context, run core.Run, p core.SavePoint, _ string, _ vcs.Writes) (core.TurnRange, error) {
		return core.TurnRange{Start: p.Head, End: string(run.ID), Commits: 1}, nil
	}
	e, submit := changeThread(t, cfg)
	r := existingBriefRequest(t)
	r.AllowWrite, r.Loop.Version = true, 1
	first := submit(r)
	r.SessionID = first.SessionID
	list := provider.ToolCall{ID: "list", Name: "list_changes", Arguments: json.RawMessage(`{}`)}
	next := submit(r, changeBrief("Undo"), list, undoCall(first.ID))
	var rows []struct {
		ID      core.RunID `json:"turn_id"`
		CanUndo bool       `json:"can_undo"`
	}
	if err := json.Unmarshal([]byte(changeResult(t, e, next, "list", false)), &rows); err != nil {
		t.Fatal(err)
	}
	u := undoReceipt(t, e, next, first.ID)
	if len(rows) != 1 || rows[0].ID != first.ID || rows[0].CanUndo || u.Commit != "" || u.Reason != vcs.Uncertain {
		t.Fatal(rows, u)
	}
}

func TestChangesRespectNestedForkCuts(t *testing.T) {
	cfg := changePorts()
	var applied []core.RunID
	cfg.TurnUndo = func(_ context.Context, id core.RunID, _ core.SavePoint, _ core.TurnRange) (core.TurnUndo, error) {
		applied = append(applied, id)
		return core.TurnUndo{Commit: "inverse"}, nil
	}
	e, submit := changeThread(t, cfg)
	r := existingBriefRequest(t)
	r.AllowWrite, r.Loop.Version = true, 1
	other := submit(r, changeBrief("Independent"))
	first := submit(r, changeBrief("First"))
	r.SessionID = first.SessionID
	cut := submit(r, changeBrief("Second"))
	rangeSeq := func(run core.Run) uint64 {
		return runEvent(t, e, run.ID, func(ev core.Event) bool { return ev.TurnRange != nil }).Sequence
	}
	r.SessionID, r.Fork = "", &core.ForkReference{RunID: cut.ID, Sequence: rangeSeq(cut) - 1}
	branch := submit(r, changeBrief("Branch"))
	r.SessionID, r.Fork = first.SessionID, nil
	later := submit(r, changeBrief("Later"))
	r.SessionID, r.Fork = "", &core.ForkReference{RunID: branch.ID, Sequence: rangeSeq(branch)}
	own := submit(r, changeBrief("Own"))
	r.SessionID, r.Fork = own.SessionID, nil

	calls := []provider.ToolCall{changeBrief("Undo"), {ID: "list", Name: "list_changes", Arguments: json.RawMessage(`{}`)}, undoCall(first.ID)}
	for _, denied := range []core.Run{cut, later, other} {
		call := undoCall(denied.ID)
		call.ID = string(denied.ID)
		calls = append(calls, call)
	}
	view := submit(r, calls...)
	var rows []struct {
		ID      core.RunID `json:"turn_id"`
		CanUndo bool       `json:"can_undo"`
	}
	if err := json.Unmarshal([]byte(changeResult(t, e, view, "list", false)), &rows); err != nil {
		t.Fatal(err)
	}
	var ids []core.RunID
	for _, row := range rows {
		if !row.CanUndo {
			t.Fatalf("ineligible listed range: %s", row.ID)
		}
		ids = append(ids, row.ID)
	}
	if !slices.Equal(ids, []core.RunID{own.ID, branch.ID, first.ID}) {
		t.Fatalf("wrong history at fork cuts: %v", ids)
	}
	undoReceipt(t, e, view, first.ID)
	for _, denied := range []core.Run{cut, later, other} {
		changeResult(t, e, view, string(denied.ID), true)
	}
	if !slices.Equal(applied, []core.RunID{first.ID}) {
		t.Fatalf("unexpected restore targets: %v", applied)
	}
}

func TestListChangesShowsDiffsWithinOneBudget(t *testing.T) {
	cfg := changePorts()
	var budgets []int
	cfg.TurnDiff = func(_ context.Context, p core.SavePoint, span core.TurnRange, budget int) (vcs.Diff, error) {
		budgets = append(budgets, budget)
		return vcs.Diff{Files: []vcs.DiffFile{{Path: "page", Status: "modified", Text: span.End}}, Bytes: 100}, nil
	}
	plain := provider.ToolCall{ID: "plain", Name: "list_changes", Arguments: json.RawMessage(`{}`)}
	diff := provider.ToolCall{ID: "diff", Name: "list_changes", Arguments: json.RawMessage(`{"diff":true}`)}
	var mu sync.Mutex
	steps := [][]provider.ToolCall{{changeBrief("First")}, nil, {changeBrief("Second")}, nil,
		{saveBrief(), saveWrite("write", "page")}, {plain, diff}}
	e := changeEngine(t, cfg, backend{func(context.Context, provider.Input) (provider.Turn, error) {
		mu.Lock()
		defer mu.Unlock()
		if len(steps) == 0 || len(steps[0]) == 0 {
			steps = steps[min(len(steps), 1):]
			return provider.Turn{Text: "done"}, nil
		}
		step := steps[0]
		steps = steps[1:]
		return provider.Turn{ToolCalls: step}, nil
	}})
	r := existingBriefRequest(t)
	r.AllowWrite, r.Loop.Version, r.MaxTurns = true, 1, 4
	var runs []core.Run
	for i := range 3 {
		r.RequestID, r.Unattended = fmt.Sprintf("diff-%d", i), i == 2
		run := offerRun(t, e, r)
		if run.State != core.Completed {
			t.Fatalf("%s: %s", run.State, run.Error)
		}
		r.SessionID, runs = run.SessionID, append(runs, run)
	}
	changeResult(t, e, runs[2], "write", false)
	var rows []map[string]json.RawMessage
	if err := json.Unmarshal([]byte(changeResult(t, e, runs[2], "plain", false)), &rows); err != nil || len(rows) != 2 {
		t.Fatalf("plain list: %v %v", rows, err)
	}
	for _, row := range rows {
		if _, ok := row["diff"]; ok {
			t.Fatalf("plain list carries a diff: %v", row)
		}
	}
	var shown struct {
		Changes []struct {
			ID   core.RunID `json:"turn_id"`
			Diff *vcs.Diff  `json:"diff"`
		} `json:"changes"`
		Running int `json:"running_turn_files"`
	}
	if err := json.Unmarshal([]byte(changeResult(t, e, runs[2], "diff", false)), &shown); err != nil {
		t.Fatal(err)
	}
	var ids []core.RunID
	for _, c := range shown.Changes {
		if c.Diff == nil || len(c.Diff.Files) != 1 || c.Diff.Files[0].Text != string(c.ID) {
			t.Fatalf("turn %s shows %+v", c.ID, c.Diff)
		}
		ids = append(ids, c.ID)
	}
	if !slices.Equal(ids, []core.RunID{runs[1].ID, runs[0].ID}) || !slices.Equal(budgets, []int{vcs.DiffTotalBytes, vcs.DiffTotalBytes - 100}) ||
		shown.Running != 1 {
		t.Fatalf("ids %v budgets %v running %d", ids, budgets, shown.Running)
	}
}

func TestUndoChangesRealGit(t *testing.T) {
	cfg := core.Config{}
	turnvcs.Bind(&cfg, vcs.New())
	e, submit := changeThread(t, cfg)
	r := request(t)
	r.Unattended = true
	r.AllowWrite, r.Loop.Version = true, 1
	git := func(args ...string) string {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir, cmd.Env = r.Workspace, []string{"HOME=" + r.Workspace, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_ALLOW_PROTOCOL="}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	first := submit(r, studyBrief(t, looprules.NewProduct), saveWrite("write", "page"))
	changeResult(t, e, first, "write", false)
	r.SessionID = first.SessionID
	undo := func(target core.RunID, goal string) core.Run {
		t.Helper()
		run := submit(r, changeBrief(goal), undoCall(target))
		u := undoReceipt(t, e, run, target)
		if u.Commit == "" || git("rev-parse", "HEAD") != u.Commit || !slices.Equal(u.Files, []string{"page"}) ||
			git("log", "-1", "--format=%(trailers:key=Biv-Undo,valueonly)") != string(target) ||
			!strings.Contains(u.Notice, "files only") || git("status", "--porcelain") != "" {
			t.Fatalf("undo did not publish one clean file change: %+v", u)
		}
		return run
	}
	second := undo(first.ID, "Remove the added page")
	if _, err := os.Stat(filepath.Join(r.Workspace, "page")); !os.IsNotExist(err) {
		t.Fatalf("page still present after undo: %v", err)
	}
	undo(second.ID, "Restore the page")
	if git("show", "HEAD:page") != "saved" || git("rev-list", "--count", "HEAD") != "3" {
		t.Fatal("undo of undo did not restore the page in one new commit")
	}
	path := filepath.Join(r.Workspace, "page")
	if err := os.WriteFile(path, []byte("later edits"), 0600); err != nil {
		t.Fatal(err)
	}
	conflict := submit(r, changeBrief("Remove the original page"), undoCall(first.ID))
	u := undoReceipt(t, e, conflict, first.ID)
	if u.Commit != "" || !slices.Equal(u.Conflicts, []string{"page"}) || len(u.Choices) != 3 ||
		git("rev-list", "--count", "HEAD") != "4" || git("show", "HEAD:page") != "later edits" || git("status", "--porcelain") != "" {
		t.Fatalf("unclean or unreported conflict: %+v", u)
	}
}
