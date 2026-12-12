//go:build unix

package computerhost

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"syscall"
	"testing"
	"time"
)

type hostFakeStarter struct {
	mu         sync.Mutex
	specs      []Spec
	fifo       []bool
	procs      []*hostFakeProcess
	ignorePipe bool
	stderr     []string
}

type hostFakeProcess struct {
	eof   chan struct{}
	exit  chan int
	mu    sync.Mutex
	kills int
}

func (f *hostFakeStarter) Start(s Spec) (Process, error) {
	info, err := s.Pipe.Stat()
	if err != nil {
		return nil, err
	}
	fd, err := syscall.Dup(int(s.Pipe.Fd()))
	if err != nil {
		return nil, err
	}
	own := os.NewFile(uintptr(fd), "fd3")
	p := &hostFakeProcess{eof: make(chan struct{}), exit: make(chan int, 1)}
	go func() {
		_, _ = io.Copy(io.Discard, own)
		own.Close()
		close(p.eof)
		for _, piece := range f.stderr {
			_, _ = io.WriteString(s.Stderr, piece)
		}
		if !f.ignorePipe {
			p.leave(0)
		}
	}()
	f.mu.Lock()
	defer f.mu.Unlock()
	f.specs = append(f.specs, Spec{Path: s.Path, Args: slices.Clone(s.Args)})
	f.fifo = append(f.fifo, info.Mode()&os.ModeNamedPipe != 0)
	f.procs = append(f.procs, p)
	return p, nil
}

func (f *hostFakeStarter) Output(context.Context, string, ...string) ([]byte, error) {
	return nil, errors.New("not used")
}

func (f *hostFakeStarter) starts() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.specs)
}

func (p *hostFakeProcess) leave(code int) {
	select {
	case p.exit <- code:
	default:
	}
}

func (p *hostFakeProcess) Wait() int { return <-p.exit }

func (p *hostFakeProcess) Kill() error {
	p.mu.Lock()
	p.kills++
	p.mu.Unlock()
	p.leave(-1)
	return nil
}

func (p *hostFakeProcess) killCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.kills
}

func hostProgram(t *testing.T) string {
	t.Helper()
	program := filepath.Join(t.TempDir(), Program)
	if err := os.WriteFile(program, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	return program
}

func hostBounded(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func hostAwait[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-hostBounded(t).Done():
		t.Fatal("timed out")
		panic("unreachable")
	}
}

func TestComputerHostStartsWithArgumentsAndPipe(t *testing.T) {
	program, data := hostProgram(t), filepath.Join(t.TempDir(), "data")
	fake := &hostFakeStarter{}
	h := NewWith(program, data, fake)
	t.Cleanup(func() { h.closeWithin(hostBounded(t)) })
	for _, language := range []string{"ko", "en", "", "fr"} {
		if _, err := h.Start(language); err != nil {
			t.Fatal(err)
		}
	}
	base := []string{"--data-dir", data, "--token-file", filepath.Join(data, "helper", "token")}
	want := [][]string{append(slices.Clone(base), "--language", "ko"), append(slices.Clone(base), "--language", "en"), base, base}
	for i, s := range fake.specs {
		if s.Path != program || !slices.Equal(s.Args, want[i]) || !fake.fifo[i] {
			t.Fatalf("start %d: path %q args %q fifo %v", i, s.Path, s.Args, fake.fifo[i])
		}
	}
	if len(fake.specs) != len(want) {
		t.Fatalf("%d starts", len(fake.specs))
	}
}

func TestComputerHostMissingProgramStartsNothing(t *testing.T) {
	dir := t.TempDir()
	plain := filepath.Join(dir, "plain")
	if err := os.WriteFile(plain, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, program := range []string{"", filepath.Join(dir, "absent"), dir, plain} {
		fake := &hostFakeStarter{}
		if _, err := NewWith(program, dir, fake).Start("en"); !errors.Is(err, ErrMissing) || fake.starts() != 0 {
			t.Fatalf("%q: err %v, starts %d", program, err, fake.starts())
		}
	}
}

func TestComputerHostCloseEndsThePipe(t *testing.T) {
	fake := &hostFakeStarter{}
	h := NewWith(hostProgram(t), t.TempDir(), fake)
	exit, err := h.Start("en")
	if err != nil {
		t.Fatal(err)
	}
	h.closeWithin(hostBounded(t))
	p := fake.procs[0]
	hostAwait(t, p.eof)
	if left := hostAwait(t, exit); left != (Exit{}) || p.killCount() != 0 {
		t.Fatalf("exit %+v, kills %d", left, p.killCount())
	}
	if _, err := h.Start("en"); err == nil || fake.starts() != 1 {
		t.Fatalf("start after close: err %v, starts %d", err, fake.starts())
	}
}

func TestComputerHostKillsTheChildThatStays(t *testing.T) {
	fake := &hostFakeStarter{ignorePipe: true}
	h := NewWith(hostProgram(t), t.TempDir(), fake)
	exit, err := h.Start("en")
	if err != nil {
		t.Fatal(err)
	}
	done, cancel := context.WithCancel(t.Context())
	cancel()
	h.closeWithin(done)
	p := fake.procs[0]
	hostAwait(t, p.eof)
	if left := hostAwait(t, exit); left.Code != -1 || p.killCount() != 1 {
		t.Fatalf("exit %+v, kills %d", left, p.killCount())
	}
}

func TestComputerHostExitCarriesTheLastErrorLine(t *testing.T) {
	fake := &hostFakeStarter{stderr: []string{"starting\n", "biv-computer: the Biv ", "Core is not beside\n\n"}}
	h := NewWith(hostProgram(t), t.TempDir(), fake)
	exit, err := h.Start("en")
	if err != nil {
		t.Fatal(err)
	}
	h.closeWithin(hostBounded(t))
	if left := hostAwait(t, exit); left != (Exit{Line: "biv-computer: the Biv Core is not beside"}) {
		t.Fatalf("exit %+v", left)
	}
}

func TestComputerHostNewStartEndsTheEarlierChild(t *testing.T) {
	fake := &hostFakeStarter{}
	h := NewWith(hostProgram(t), t.TempDir(), fake)
	t.Cleanup(func() { h.closeWithin(hostBounded(t)) })
	first, err := h.Start("en")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.Start("en"); err != nil {
		t.Fatal(err)
	}
	hostAwait(t, fake.procs[0].eof)
	if left := hostAwait(t, first); left.Code != 0 || fake.procs[0].killCount() != 0 {
		t.Fatalf("first: exit %+v, kills %d", left, fake.procs[0].killCount())
	}
	select {
	case <-fake.procs[1].eof:
		t.Fatal("the new child lost its pipe")
	default:
	}
}
