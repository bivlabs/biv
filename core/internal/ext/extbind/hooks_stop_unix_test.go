//go:build unix

package extbind

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/ext/hooks"
	"github.com/bivlabs/biv/core/internal/provider"
	"golang.org/x/sys/unix"
)

func hookPipe(t *testing.T, dir, name string) *os.File {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := syscall.Mkfifo(path, 0600); err != nil {
		t.Fatal(err)
	}
	file, err := os.OpenFile(path, os.O_RDWR|syscall.O_NONBLOCK, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := file.Close(); err != nil {
			t.Error(err)
		}
	})
	return file
}

func TestHookStopRechecksSteerBeforeClosing(t *testing.T) {
	var started, release *os.File
	f := configuredFixture(t, func(f *fixture, b *Binder) {
		started, release = hookPipe(t, f.workspace, "started"), hookPipe(t, f.workspace, "release")
		userConfig(f, b, map[hooks.Event][]hookGroup{
			hooks.Stop:             command("", `printf x > started; read -r line < release; printf '%s' '{"continue":false}'`),
			hooks.UserPromptSubmit: command("", `read -r input; case "$input" in *private-steer*) echo 'steer refused' >&2; exit 2;; esac`),
		})
		f.config.Backends[provider.OpenAI] = hookBackend{complete: func(_ context.Context, in provider.Input) (provider.Turn, error) {
			for _, m := range in.Messages {
				if strings.Contains(m.Content, "private-steer") {
					return provider.Turn{}, core.ErrInvalid
				}
			}
			return provider.Turn{Text: "answer: " + in.Messages[len(in.Messages)-1].Content}, nil
		}}
	})
	q := loop()
	q.MaxTurns = 2
	run := f.submit(q)
	deadline := time.Now().Add(5 * time.Second)
	poll := []unix.PollFd{{Fd: int32(started.Fd()), Events: unix.POLLIN}}
	for {
		left := time.Until(deadline)
		if left <= 0 {
			t.Fatal("Stop hook did not enter before the deadline")
		}
		n, err := unix.Poll(poll, int(left.Milliseconds())+1)
		if err == unix.EINTR {
			continue
		}
		if err != nil || n != 1 {
			t.Fatalf("Stop hook did not enter: %d, %v", n, err)
		}
		break
	}
	if _, err := io.ReadFull(started, make([]byte, 1)); err != nil {
		t.Fatalf("Stop hook did not enter: %v", err)
	}
	if _, err := f.engine.Steer(f.ctx, run.ID, core.Instruction{RequestID: "blocked", Text: "private-steer"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.engine.Steer(f.ctx, run.ID, core.Instruction{RequestID: "new", Text: "new direction"}); err != nil {
		t.Fatal(err)
	}
	if _, err := release.WriteString("ok\n"); err != nil {
		t.Fatal(err)
	}
	events := f.wait(run.ID, "")
	if !slices.ContainsFunc(events, func(e core.Event) bool {
		return e.Purpose == "hook_blocked_steer" && e.Owner == nil && e.Message != nil && e.Message.Content == "steer refused"
	}) {
		t.Fatal("missing blocked delivery receipt")
	}
	if !slices.ContainsFunc(events, func(e core.Event) bool {
		return e.Message != nil && e.Message.Role == provider.Assistant && e.Message.Content == "answer: new direction"
	}) {
		t.Fatal("settled with stale answer")
	}
}

func TestHookEngineEnvironmentAndFailureNotices(t *testing.T) {
	t.Setenv("BIV_FIXTURE_SECRET", "must not escape")
	for k, v := range map[string]string{"LANG": "C", "LC_CTYPE": "UTF-8", "USER": "fixture", "TMPDIR": t.TempDir(), "SHELL": "/bin/sh"} {
		t.Setenv(k, v)
	}
	f := configuredFixture(t, func(f *fixture, b *Binder) {
		hookPipe(t, f.workspace, "blocked")
		groups := map[hooks.Event][]hookGroup{
			hooks.SessionStart: command("", `printf '%s\n' "$PATH" "$HOME" "$USER" "$LANG" "$LC_CTYPE" "$TMPDIR" "$SHELL" "$BIV" "$BIV_PROJECT_DIR" "${BIV_FIXTURE_SECRET-unset}" > seen; exit 9`),
			hooks.Stop:         command("", `read -r line < blocked`),
		}
		groups[hooks.Stop][0].Hooks[0].Timeout = 1
		userConfig(f, b, groups)
	})
	path := "/bin:/usr/bin"
	q := loop()
	q.ExecutionPath = &path
	evs := f.wait(f.submit(q).ID, "")
	var notices, kinds []string
	for _, ev := range evs {
		if ev.Kind == "ext_notice" {
			notices = append(notices, ev.Text)
			if ev.Extension != nil {
				kinds = append(kinds, ev.Extension.Event)
			}
		}
	}
	joined := strings.Join(notices, "\n")
	if strings.Join(kinds, ",") != "hook_failed,hook_timeout" {
		t.Fatal(kinds)
	}
	if len(notices) != 2 || !strings.Contains(joined, "status 9") || !strings.Contains(joined, "deadline") {
		t.Fatal(notices)
	}
	data, err := os.ReadFile(filepath.Join(f.workspace, "seen"))
	want := strings.Join([]string{path, os.Getenv("HOME"), "fixture", "C", "UTF-8", os.Getenv("TMPDIR"), "/bin/sh", "1", f.workspace, "unset", ""}, "\n")
	if err != nil || string(data) != want {
		t.Fatalf("environment %q; want %q; %v", data, want, err)
	}
}
