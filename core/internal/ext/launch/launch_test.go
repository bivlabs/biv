//go:build unix

package launch

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestExactExecutableCleanEnvAndFullStreams(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "worker")
	body := `#!/bin/sh
test "${PARENT_ONLY-unset}" = unset && test "$TAG" = explicit || exit 9
/bin/cat > input || exit 8
/bin/cat input
/bin/cat input >&2
exit 7
`
	if err := os.WriteFile(path, []byte(body), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	t.Setenv("PARENT_ONLY", "secret")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	spec := Spec{Path: "worker", Dir: dir, Env: []string{"TAG=explicit"}}
	if _, err := Start(ctx, spec); err == nil {
		t.Fatal("bare name executed via PATH")
	}
	spec.Path = path
	input := bytes.Repeat([]byte{0x00, 0xff, 0x7f}, 512*1024)
	r, err := Run(ctx, spec, input)
	if err != nil || r.ExitCode != 7 || !bytes.Equal(r.Stdout, input) || !bytes.Equal(r.Stderr, input) {
		t.Fatalf("exit=%d stdout=%d stderr=%d err=%v", r.ExitCode, len(r.Stdout), len(r.Stderr), err)
	}
	got, err := os.ReadFile(filepath.Join(dir, "input"))
	if err != nil || !bytes.Equal(got, input) {
		t.Fatal("wrong working directory or incomplete stdin", err)
	}
	spec.Args = []string{"-c", `printf '%s' "${PARENT_ONLY-unset}"`}
	spec.Path = "/bin/sh"
	spec.Env = nil
	r, err = Run(ctx, spec, nil)
	if err != nil || string(r.Stdout) != "unset" {
		t.Fatal("nil environment inherited parent", r, err)
	}
}

func TestStreamingExchangeThroughEOF(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	p, err := Start(ctx, Spec{Path: "/bin/sh", Dir: t.TempDir(), Args: []string{"-c", `while IFS= read -r s; do printf '%s\n' "$s"; done; printf done >&2`}})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	reader := bufio.NewReader(p.Stdout)
	for _, msg := range []string{"first", "second"} {
		if _, err = fmt.Fprintln(p.Stdin, msg); err != nil {
			t.Fatal(err)
		}
		got, err := reader.ReadString('\n')
		if err != nil || got != msg+"\n" {
			t.Fatal(got, err)
		}
	}
	if err = p.Stdin.Close(); err != nil {
		t.Fatal(err)
	}
	if err = p.Wait(); err != nil {
		t.Fatal(err)
	}
	b, err := io.ReadAll(p.Stderr)
	if err != nil || string(b) != "done" {
		t.Fatal(string(b), err)
	}
}

func TestCancellationKillsGroupIncludingBlockedGrandchild(t *testing.T) {
	dir := t.TempDir()
	if err := syscall.Mkfifo(filepath.Join(dir, "hold"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	p, err := Start(ctx, Spec{Path: "/bin/sh", Dir: dir, Args: []string{"-c",
		`/bin/sh -c 'echo $$; read x < hold' & wait`}})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	r := bufio.NewReader(p.Stdout)
	line, err := r.ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil || pid <= 1 {
		t.Fatalf("bad child pid %q: %v", line, err)
	}
	cancel()
	err = p.Wait()
	if !errors.Is(err, context.Canceled) {
		t.Errorf("wait: %v", err)
	}
	done := make(chan error, 1)
	go func() { _, err := r.ReadByte(); done <- err }()
	select {
	case err := <-done:
		if err != io.EOF {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		syscall.Kill(pid, syscall.SIGKILL)
		t.Fatal("descendant retained stdout after cancellation")
	}
}

func TestLeaderExitDoesNotLeaveDescendantHoldingOutput(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"ready", "hold"} {
		if err := syscall.Mkfifo(filepath.Join(dir, name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	p, err := Start(ctx, Spec{Path: "/bin/sh", Dir: dir, Args: []string{"-c",
		`/bin/sh -c 'echo $$; echo go > ready; read x < hold' & read ready < ready`}})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	r := bufio.NewReader(p.Stdout)
	line, err := r.ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil || pid <= 1 {
		t.Fatalf("bad child pid %q: %v", line, err)
	}
	if err := p.Stdout.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := r.ReadByte(); err != io.EOF {
		syscall.Kill(pid, syscall.SIGKILL)
		t.Fatalf("descendant retained stdout after leader exit: %v", err)
	}
	if err := p.Wait(); err != nil {
		t.Fatal(err)
	}
}
