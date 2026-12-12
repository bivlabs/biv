package processes

import (
	"context"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

func TestPTYExitHelperProcess(t *testing.T) {
	if len(os.Args) < 3 {
		return
	}
	switch role, socket := os.Args[len(os.Args)-2], os.Args[len(os.Args)-1]; role {
	case "pty-exit-leader":
		os.Exit(exitLeader(socket))
	case "pty-exit-watcher":
		os.Exit(exitWatcher(socket))
	}
}

func exitLeader(socket string) int {
	ready, done, err := os.Pipe()
	if err != nil {
		return 2
	}
	watcher := exec.Command(os.Args[0], "-test.run=^TestPTYExitHelperProcess$", "pty-exit-watcher", socket)
	watcher.ExtraFiles = []*os.File{done}
	if err := watcher.Start(); err != nil {
		return 2
	}
	done.Close()
	var b [1]byte
	if _, err := ready.Read(b[:]); err != nil {
		return 2
	}
	if _, err := os.Stdout.WriteString("late output\n"); err != nil {
		return 2
	}
	return 0
}

func exitWatcher(socket string) int {
	hangup := make(chan os.Signal, 1)
	signal.Notify(hangup, syscall.SIGHUP)
	ready := os.NewFile(3, "ready")
	if _, err := ready.Write([]byte{'r'}); err != nil {
		return 2
	}
	ready.Close()
	<-hangup
	conn, err := net.Dial("unix", socket)
	if err != nil {
		return 2
	}
	defer conn.Close()
	if _, err := conn.Write([]byte{'h'}); err != nil {
		return 2
	}
	return 0
}

func TestPTYOutputOfAChildThatExitsAtOnceIsKept(t *testing.T) {
	dir, err := os.MkdirTemp("/private/tmp", "pty-exit")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	socket := filepath.Join(dir, "hangup")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	hangup := make(chan struct{})
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		var b [1]byte
		if n, _ := conn.Read(b[:]); n == 1 && b[0] == 'h' {
			close(hangup)
		}
	}()
	m, err := New(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := m.Close(); err != nil {
			t.Error(err)
		}
	})
	gate := make(chan struct{})
	m.ptyReaderGate = gate
	var once sync.Once
	open := func() { once.Do(func() { close(gate) }) }
	t.Cleanup(open)
	owner := Owner{RunID: "run", SessionID: "session", Workspace: t.TempDir()}
	record, err := m.Start(t.Context(), owner, Start{RequestID: "exit", Timeout: 30, PTY: true, Cols: 80, Rows: 24,
		Argv: []string{os.Args[0], "-test.run=^TestPTYExitHelperProcess$", "pty-exit-leader", socket}})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-hangup:
	case <-time.After(5 * time.Second):
		t.Error("the child's exit sent its foreground group no hangup: the engine no longer held the terminal")
	}
	open()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	for {
		view, changed, err := m.Snapshot(record.ID, 0)
		if err != nil {
			t.Fatal(err)
		}
		if view.Process.State != Running {
			var output []byte
			for _, event := range view.Events {
				if event.Kind == "output" {
					output = append(output, event.Data...)
				}
			}
			if view.Process.State != Completed || !strings.Contains(string(output), "late output") {
				t.Fatalf("a child that wrote and exited at once: state=%s error=%q output=%q",
					view.Process.State, view.Process.Error, output)
			}
			return
		}
		select {
		case <-changed:
		case <-ctx.Done():
			t.Fatal("the process did not end")
		}
	}
}
