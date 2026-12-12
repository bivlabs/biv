package core_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/quota"
	"github.com/bivlabs/biv/core/internal/turnvcs"
	"github.com/bivlabs/biv/core/internal/vcs"
)

func copyTestHome(t *testing.T) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
}

func copyPrompt(in provider.Input) string {
	for _, m := range slices.Backward(in.Messages) {
		if m.Role == provider.User && slices.Contains([]string{"parent", "combine", "undo", "left", "right"}, m.Content) {
			return m.Content
		}
	}
	return ""
}

func copyGit(t *testing.T, dir string) func(...string) string {
	return func(args ...string) string {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir, cmd.Env = dir, []string{"HOME=" + dir, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_ALLOW_PROTOCOL="}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
}

var copyFeatureBrief = provider.ToolCall{ID: "brief", Name: "set_brief", Arguments: json.RawMessage(`{"kind":"change","scale":"feature",` +
	`"goal":"Two pieces kept apart","for_whom":"owner","done_when":["file checked"],"files_estimate":1,` +
	`"alternatives":{"options":[{"id":"apart","approach":"Two copies","trade_off":"More to combine"},` +
	`{"id":"shared","approach":"One shared folder","trade_off":"Writes collide"}],"recommended":"apart","why":"Pieces stay apart","by":"biv"}}`)}

func TestCopiedHelpersRunTogetherAndCombineOnTheWord(t *testing.T) {
	copyTestHome(t)
	cfg := core.Config{ModelConcurrency: core.ModelConcurrency{Total: 4, PerWorkspace: 4, PerAuthRoute: 4}}
	turnvcs.Bind(&cfg, vcs.New())
	arrived, both := make(chan string, 2), make(chan struct{})
	leadStarted, leadGo, leadWrote, release := make(chan struct{}), make(chan struct{}), make(chan bool, 1), make(chan struct{})
	var announce, wrote sync.Once
	var mu sync.Mutex
	script := map[string][]provider.ToolCall{}
	e := changeEngine(t, cfg, backend{func(ctx context.Context, in provider.Input) (provider.Turn, error) {
		prompt, last := copyPrompt(in), in.Messages[len(in.Messages)-1]
		switch {
		case (prompt == "left" || prompt == "right") && last.Role == provider.User:
			arrived <- prompt
			select {
			case <-both:
			case <-ctx.Done():
				return provider.Turn{}, ctx.Err()
			}
			calls := []provider.ToolCall{{ID: "write", Name: "write_file",
				Arguments: json.RawMessage(fmt.Sprintf(`{"path":"same.txt","content":"from %s"}`, prompt))}}
			if prompt == "right" {
				calls = append(calls, provider.ToolCall{ID: "overlap", Name: "write_file", Arguments: json.RawMessage(`{"path":"lead.txt","content":"from right"}`)})
			}
			return provider.Turn{ToolCalls: calls}, nil
		case prompt == "parent" && last.Role == provider.User:
			return provider.Turn{ToolCalls: []provider.ToolCall{copyFeatureBrief}}, nil
		case prompt == "parent" && last.ToolCallID == "brief":
			announce.Do(func() { close(leadStarted) })
			select {
			case <-leadGo:
			case <-ctx.Done():
				return provider.Turn{}, ctx.Err()
			}
			return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "lead", Name: "write_file", Arguments: json.RawMessage(`{"path":"lead.txt","content":"lead"}`)}}}, nil
		case prompt == "parent" && last.ToolCallID == "lead":
			wrote.Do(func() { leadWrote <- !last.IsError })
			select {
			case <-release:
			case <-ctx.Done():
				return provider.Turn{}, ctx.Err()
			}
		case last.Role == provider.User:
			mu.Lock()
			calls := script[prompt]
			mu.Unlock()
			if len(calls) != 0 {
				return provider.Turn{ToolCalls: calls}, nil
			}
		}
		return provider.Turn{Text: "done"}, nil
	}})
	r := request(t)
	r.Unattended, r.AllowWrite, r.Loop.Version, r.Auth = true, true, 1, provider.OAuth
	r.MaxTasks, r.MaxTurns, r.TaskTurns, r.Timeout, r.Prompt = 4, 20, 16, 120, "parent"
	for name, text := range map[string]string{"notes": "mine", ".env": "secret"} {
		if err := os.WriteFile(filepath.Join(r.Workspace, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	git := copyGit(t, r.Workspace)
	if err := e.Quota.Record(quota.Status{Provider: string(r.Provider), Auth: string(r.Auth), Source: "response", ObservedAt: time.Now(),
		Windows: []quota.Window{{Name: "weekly", UsedPercent: 10}}}); err != nil {
		t.Fatal(err)
	}
	lead, err := e.Submit(t.Context(), r)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-leadStarted:
	case <-time.After(30 * time.Second):
		t.Fatal("the lead did not start")
	}
	task := core.TaskRequest{Mode: "work", AllowWrite: true, OwnCopy: true, MaxTurns: 2, Timeout: 60}
	invalid := task
	invalid.RequestID, invalid.Prompt, invalid.AllowDelegate = "invalid", "invalid", true
	if _, err := e.Delegate(t.Context(), lead.ID, invalid); !errors.Is(err, core.ErrInvalid) {
		t.Fatalf("own_copy with allow_delegate: %v", err)
	}
	left, right := task, task
	left.RequestID, left.Prompt, right.RequestID, right.Prompt = "left", "left", "right", "right"
	team, err := e.DelegateTeam(t.Context(), lead.ID, core.TeamRequest{RequestID: "pieces", Tasks: []core.TaskRequest{left, right}})
	if err != nil || len(team.Members) != 2 {
		t.Fatalf("two copied writers were refused together: %v", err)
	}
	helpers := team.Members
	for range 2 {
		select {
		case <-arrived:
		case <-time.After(30 * time.Second):
			for _, helper := range helpers {
				if run, _, _, err := e.Snapshot(helper.ID, 0); err == nil {
					t.Logf("helper %s: %s %s", run.ID, run.State, run.Error)
				}
			}
			t.Fatal("the copied helpers did not both start before either finished")
		}
	}
	for _, helper := range helpers {
		c := runEvent(t, e, helper.ID, func(ev core.Event) bool { return ev.Kind == "working_copy" }).WorkingCopy
		if b, err := os.ReadFile(filepath.Join(c.Workspace, "notes")); err != nil || string(b) != "mine" {
			t.Fatalf("the copy does not hold the tracked file: %q %v", b, err)
		}
		if _, err := os.Lstat(filepath.Join(c.Workspace, ".env")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("an ignored secret is in the copy: %v", err)
		}
	}
	shared := core.TaskRequest{RequestID: "shared", Prompt: "shared", Mode: "work", AllowWrite: true, MaxTurns: 2, Timeout: 60}
	plain, err := e.Delegate(t.Context(), lead.ID, shared)
	if err != nil {
		t.Fatalf("a shared writer was refused beside copied helpers: %v", err)
	}
	if final := completed(t, e, plain.ID); final.State != core.Completed {
		t.Fatalf("shared helper %s: %s", final.State, final.Error)
	}
	close(leadGo)
	select {
	case ok := <-leadWrote:
		if !ok {
			t.Fatal("the lead could not change its folder while copied helpers ran")
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the lead did not write")
	}
	close(both)
	for i, helper := range helpers {
		if final := completed(t, e, helper.ID); final.State != core.Completed {
			t.Fatalf("helper %s: %s", final.State, final.Error)
		}
		status, err := e.TaskStatus(t.Context(), lead.ID, helper.ID, false)
		if want := "biv/" + []string{"left", "right"}[i]; err != nil || status.WorkingCopy == nil || status.WorkingCopy.Branch != want {
			t.Fatalf("the lead's result does not name the branch: %+v %v", status.WorkingCopy, err)
		}
	}
	if _, err := os.Lstat(filepath.Join(r.Workspace, "same.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a helper's file reached the folder: %v", err)
	}
	close(release)
	if final := completed(t, e, lead.ID); final.State != core.Completed {
		t.Fatalf("lead %s: %s", final.State, final.Error)
	}
	span := runEvent(t, e, lead.ID, func(ev core.Event) bool { return ev.TurnRange != nil }).TurnRange
	var kept []string
	for _, k := range span.Copies {
		if want := []string{"same.txt"}; k.Branch == "biv/right" {
			want = []string{"lead.txt", "same.txt"}
			if !slices.Equal(k.Files, want) || k.Problem != "" {
				t.Fatalf("copy %+v", k)
			}
		} else if !slices.Equal(k.Files, want) || k.Problem != "" {
			t.Fatalf("copy %+v", k)
		}
		kept = append(kept, k.Branch)
	}
	slices.Sort(kept)
	if !slices.Equal(kept, []string{"biv/left", "biv/right"}) || git("show", "biv/left:same.txt") != "from left" ||
		git("show", "biv/right:same.txt") != "from right" || span.Notice != "" || !span.Attributed || span.Commits != 1 ||
		!slices.Equal(span.Files, []string{"lead.txt"}) || git("show", "HEAD:lead.txt") != "lead" {
		t.Fatalf("range %+v", span)
	}
	head := git("rev-parse", "HEAD")
	if git("branch", "--show-current") != "main" || git("status", "--porcelain") != "" || git("worktree", "list", "--porcelain") != "worktree "+r.Workspace+"\nHEAD "+head+"\nbranch refs/heads/main" {
		t.Fatal("the person's checkout changed, or a working copy stayed")
	}

	submit := func(prompt string, calls ...provider.ToolCall) core.Run {
		t.Helper()
		mu.Lock()
		script[prompt] = calls
		mu.Unlock()
		next := r
		next.RequestID, next.Prompt, next.SessionID = prompt, prompt, lead.SessionID
		run := offerRun(t, e, next)
		if run.State != core.Completed {
			t.Fatalf("%s: %s", run.State, run.Error)
		}
		return run
	}
	combineCall := func(id string, branches ...string) provider.ToolCall {
		args, _ := json.Marshal(map[string][]string{"branches": branches})
		return provider.ToolCall{ID: id, Name: "combine_work", Arguments: args}
	}
	list := provider.ToolCall{ID: "list", Name: "list_changes", Arguments: json.RawMessage(`{}`)}
	type row struct {
		ID       core.RunID `json:"turn_id"`
		Combined []string   `json:"combined"`
		Copies   []vcs.Kept `json:"copies"`
	}
	rows := func(run core.Run) map[core.RunID]row {
		t.Helper()
		var got []row
		if err := json.Unmarshal([]byte(changeResult(t, e, run, "list", false)), &got); err != nil {
			t.Fatal(err)
		}
		m := map[core.RunID]row{}
		for _, x := range got {
			m[x.ID] = x
		}
		return m
	}
	combining := submit("combine", changeBrief("Combine the kept pieces"), combineCall("stranger", "biv/nope"), combineCall("combine", "biv/left", "biv/right"), list)
	changeResult(t, e, combining, "stranger", true)
	var out vcs.Combined
	if err := json.Unmarshal([]byte(changeResult(t, e, combining, "combine", false)), &out); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(out.Combined, []string{"biv/left"}) || len(out.Conflicted) != 1 || out.Conflicted[0].Branch != "biv/right" ||
		!slices.Equal(out.Conflicted[0].Files, []string{"lead.txt", "same.txt"}) || out.Commit == "" {
		t.Fatalf("combined %+v", out)
	}
	if b, err := os.ReadFile(filepath.Join(r.Workspace, "same.txt")); err != nil || string(b) != "from left" ||
		git("rev-parse", "HEAD^") != head || git("show", "biv/right:same.txt") != "from right" || git("show", "biv/left:same.txt") != "from left" {
		t.Fatalf("the combine did not land as one commit, or a kept branch was removed: %q %v", b, err)
	}
	if first := rows(combining)[lead.ID]; !slices.Equal(first.Combined, []string{"biv/left"}) || len(first.Copies) != 2 {
		t.Fatalf("listed %+v", first)
	}
	if done := runEvent(t, e, combining.ID, func(ev core.Event) bool { return ev.TurnRange != nil }).TurnRange; !done.Attributed || done.Commits != 1 {
		t.Fatalf("the combine is not this turn's own undoable change: %+v", done)
	}
	undone := submit("undo", changeBrief("Undo the combine"), undoCall(combining.ID), list)
	if _, err := os.Lstat(filepath.Join(r.Workspace, "same.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("undo left the combined file: %v", err)
	}
	if first := rows(undone)[lead.ID]; len(first.Combined) != 0 || git("show", "biv/left:same.txt") != "from left" {
		t.Fatalf("after undo %+v", first)
	}
}
