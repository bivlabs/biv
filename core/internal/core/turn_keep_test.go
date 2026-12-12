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
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/turnvcs"
	"github.com/bivlabs/biv/core/internal/vcs"
)

func keepTestHome(t *testing.T) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
}

func keepCall(id, name string) provider.ToolCall {
	return provider.ToolCall{ID: id, Name: "keep_on_branch", Arguments: json.RawMessage(fmt.Sprintf(`{"name":%q}`, name))}
}

type keepReply struct {
	Branch  string   `json:"branch"`
	Files   []string `json:"files"`
	LeftOut []string `json:"left_out"`
	Notice  string   `json:"notice"`
}

func keepResult(t *testing.T, e *core.Engine, run core.Run, id string) keepReply {
	t.Helper()
	var reply keepReply
	if err := json.Unmarshal([]byte(changeResult(t, e, run, id, false)), &reply); err != nil {
		t.Fatal(err)
	}
	return reply
}

func TestKeepOnBranchOffer(t *testing.T) {
	keepTestHome(t)
	for _, tc := range []struct {
		name                    string
		loop, write, port, want bool
	}{
		{"offered", true, true, true, true}, {"read-only", true, false, true, false},
		{"no-loop", false, true, true, false}, {"no-port", true, true, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, r := changePorts(), request(t)
			cfg.TurnKeep = nil
			if tc.port {
				cfg.TurnKeep = func(context.Context, core.Run, core.SavePoint, string, vcs.Writes) (vcs.Kept, error) {
					return vcs.Kept{}, errors.New("unexpected keep")
				}
			}
			r.AllowWrite = tc.write
			if tc.loop {
				r.Loop.Version = 1
			}
			offered := make(chan bool, 1)
			e := changeEngine(t, cfg, backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
				select {
				case offered <- slices.ContainsFunc(in.Tools, func(d provider.Tool) bool { return d.Name == "keep_on_branch" }):
				default:
				}
				return provider.Turn{Text: "done"}, nil
			}})
			if run := offerRun(t, e, r); run.State != core.Completed {
				t.Fatal(run.Error)
			}
			select {
			case got := <-offered:
				if got != tc.want {
					t.Fatalf("offered %t, want %t", got, tc.want)
				}
			default:
				t.Fatal("no model call")
			}
		})
	}
}

func TestKeepOnBranchReservesAndHandsTheBranchToTurnEnd(t *testing.T) {
	keepTestHome(t)
	cfg := changePorts()
	var names, ended []string
	var seen vcs.Writes
	cfg.TurnKeep = func(_ context.Context, _ core.Run, p core.SavePoint, name string, w vcs.Writes) (vcs.Kept, error) {
		names, seen = append(names, name), w
		return vcs.Kept{Branch: "biv/page", Files: []string{"page"}, LeftOut: []string{"out"}}, nil
	}
	cfg.TurnEnd = func(_ context.Context, _ core.Run, p core.SavePoint, goal string, _ vcs.Writes) (core.TurnRange, error) {
		ended = append(ended, p.Keep)
		if p.Keep == "" {
			return core.TurnRange{Start: p.Head, End: p.Head}, nil
		}
		return core.TurnRange{Start: p.Head, End: p.Head, Subject: goal, Branch: p.Keep, Files: []string{"page"}, Attributed: true}, nil
	}
	e, submit := changeThread(t, cfg)
	r := existingBriefRequest(t)
	r.Unattended, r.AllowWrite, r.Loop.Version = true, true, 1
	first := submit(r, saveBrief(), saveWrite("write", "page"), keepCall("keep", "page"), keepCall("again", "other"))
	reply := keepResult(t, e, first, "keep")
	changeResult(t, e, first, "again", true)
	if reply.Branch != "biv/page" || !slices.Equal(reply.Files, []string{"page"}) || !slices.Equal(reply.LeftOut, []string{"out"}) ||
		reply.Notice == "" || !slices.Equal(names, []string{"page"}) || len(seen.Files) != 1 || !slices.Equal(ended, []string{"biv/page"}) {
		t.Fatalf("reply %+v, names %v, writes %v, ended %v", reply, names, seen.Files, ended)
	}
	var reserved []string
	for _, ev := range runEvents(t, e, first.ID) {
		if ev.Kind == "branch_kept" {
			reserved = append(reserved, ev.SavePoint.Keep)
		}
	}
	if !slices.Equal(reserved, []string{"biv/page"}) {
		t.Fatalf("reservations %v", reserved)
	}
	r.SessionID = first.SessionID
	list := provider.ToolCall{ID: "list", Name: "list_changes", Arguments: json.RawMessage(`{}`)}
	readonly := r
	readonly.AllowWrite = false
	view := submit(readonly, list, keepCall("keep", "again"))
	changeResult(t, e, view, "keep", true)
	var rows []struct {
		ID      core.RunID `json:"turn_id"`
		Branch  string     `json:"branch"`
		CanUndo bool       `json:"can_undo"`
	}
	if err := json.Unmarshal([]byte(changeResult(t, e, view, "list", false)), &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].ID != first.ID || rows[0].Branch != "biv/page" || rows[0].CanUndo || len(names) != 1 {
		t.Fatalf("rows %+v, names %v", rows, names)
	}
}

func TestKeepOnBranchRealGit(t *testing.T) {
	keepTestHome(t)
	cfg := core.Config{}
	turnvcs.Bind(&cfg, vcs.New())
	e, submit := changeThread(t, cfg)
	r := request(t)
	r.Unattended, r.AllowWrite, r.Loop.Version = true, true, 1
	if err := os.WriteFile(filepath.Join(r.Workspace, "notes"), []byte("mine"), 0600); err != nil {
		t.Fatal(err)
	}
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
	run := submit(r, saveBrief(), saveWrite("write", "page"), keepCall("keep", "Page work"))
	if reply := keepResult(t, e, run, "keep"); reply.Branch != "biv/page-work" || !slices.Equal(reply.Files, []string{"page"}) {
		t.Fatalf("reply %+v", reply)
	}
	span := runEvent(t, e, run.ID, func(ev core.Event) bool { return ev.TurnRange != nil }).TurnRange
	if span.Branch != "biv/page-work" || !slices.Equal(span.Files, []string{"page"}) || span.Notice != "" || span.Commits != 0 {
		t.Fatalf("range %+v", span)
	}
	if git("branch", "--show-current") != "main" || git("rev-list", "--count", "HEAD") != "1" || git("status", "--porcelain") != "" ||
		git("show", "biv/page-work:page") != "saved" || git("rev-parse", "biv/page-work^") != git("rev-parse", "HEAD") {
		t.Fatal("the work is not on its own branch, or the checkout changed")
	}
	if _, err := os.Stat(filepath.Join(r.Workspace, "page")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the kept page stayed in the folder: %v", err)
	}
	if b, err := os.ReadFile(filepath.Join(r.Workspace, "notes")); err != nil || string(b) != "mine" {
		t.Fatalf("the person's file changed: %q %v", b, err)
	}
}
