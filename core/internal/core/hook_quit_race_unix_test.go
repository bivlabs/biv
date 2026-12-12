//go:build unix

package core_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/ext/hooks"
	"github.com/bivlabs/biv/core/internal/provider"
	"golang.org/x/sys/unix"
)

func TestCloseRacingQuitHooksJoinsAdmittedQuitAndRejectsLateQuit(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	q := request(t)
	q.Loop.Version = 1
	pipe := func(name string) *os.File {
		path := filepath.Join(q.Workspace, name)
		if err := unix.Mkfifo(path, 0600); err != nil {
			t.Fatal(err)
		}
		f, err := os.OpenFile(path, os.O_RDWR|unix.O_NONBLOCK, 0)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { f.Close() })
		return f
	}
	start, release := pipe("entered"), pipe("release")
	entered := func(want byte) {
		t.Helper()
		deadline, _ := ctx.Deadline()
		timeout := max(0, int(time.Until(deadline).Milliseconds()))
		if n, err := unix.Poll([]unix.PollFd{{Fd: int32(start.Fd()), Events: unix.POLLIN}}, timeout); err != nil || n != 1 {
			t.Fatalf("waiting for %c hook: poll %d, %v", want, n, err)
		}
		var b [1]byte
		if _, err := start.Read(b[:]); err != nil || b[0] != want {
			t.Fatalf("expected %c hook to enter, got %q: %v", want, b, err)
		}
	}
	modelStarted := make(chan struct{})
	e, closeEngine := hookEngine(t, backend{func(ctx context.Context, in provider.Input) (provider.Turn, error) {
		if latestUser(in) == "hold" {
			close(modelStarted)
			<-ctx.Done()
			return provider.Turn{}, ctx.Err()
		}
		return provider.Turn{Text: "done"}, nil
	}}, admittedHooks{{Event: hooks.SessionEnd, Origin: hooks.User, Timeout: 10 * time.Second, Command: `
read -r input
printf '%s\n' "$input" >> hook-inputs
case "$input" in
  *'"reason":"quit"'*) printf Q > entered; read -r token < release ;;
  *'"reason":"shutdown"'*) printf S > entered ;;
esac`}})
	idle := completed(t, e, hookSubmit(t, e, q).ID)
	q.RequestID, q.Prompt = "active", "hold"
	active := hookSubmit(t, e, q)
	waitStarted(t, modelStarted)
	quit := core.Quit{Workspace: q.Workspace, RequestID: "quit"}
	quitting := make(chan error, 1)
	go func() {
		_, err := e.Quit(ctx, quit)
		quitting <- err
	}()
	entered('Q')
	closed := make(chan struct{})
	go func() { defer close(closed); closeEngine() }()
	entered('S')
	late := make(chan error, 1)
	go func() {
		_, err := e.Quit(ctx, quit)
		late <- err
	}()
	select {
	case err := <-late:
		if !errors.Is(err, core.ErrClosed) {
			t.Fatalf("Quit after Close admission: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("late Quit blocked behind SessionEnd")
	}
	select {
	case <-closed:
		t.Fatal("Close returned while the admitted Quit hook was blocked")
	case err := <-quitting:
		t.Fatalf("Quit returned before SessionEnd was released: %v", err)
	default:
	}
	if _, err := release.WriteString("done\n"); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-quitting:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("admitted Quit did not finish")
	}
	select {
	case <-closed:
	case <-ctx.Done():
		t.Fatal("Close did not join Quit")
	}
	seen := hookInputs(t, q.Workspace)
	if len(seen) != 2 || seen[0].SessionID != string(active.SessionID) || seen[1].SessionID != string(idle.SessionID) {
		t.Fatalf("overlapping Quit/Close delivered %+v", seen)
	}
}
