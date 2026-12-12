package computerhost

import (
	"context"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

const Program = "biv-computer"

var ErrMissing = errors.New("computerhost: the computer program is missing")

var errClosed = errors.New("computerhost: closed")

const closeWait = 2 * time.Second

type Spec struct {
	Path   string
	Args   []string
	Pipe   *os.File
	Stderr io.Writer
}

type Exit struct {
	Code int
	Line string
}

type Process interface {
	Wait() int
	Kill() error
}

type Starter interface {
	Start(Spec) (Process, error)
	Output(ctx context.Context, path string, args ...string) ([]byte, error)
}

type Host struct {
	program, dataDir string
	starter          Starter

	mu     sync.Mutex
	closed bool
	live   map[*child]struct{}
}

type child struct {
	pipe  *os.File
	ended bool
	proc  Process
	done  chan struct{}
}

func Path() string {
	self, err := os.Executable()
	if err != nil {
		return ""
	}
	if self, err = filepath.EvalSymlinks(self); err != nil {
		return ""
	}
	return filepath.Join(filepath.Dir(self), Program)
}

func New(dataDir string) *Host {
	s := System()
	if s == nil {
		return nil
	}
	return NewWith(Path(), dataDir, s)
}

func NewWith(program, dataDir string, s Starter) *Host {
	return &Host{program: program, dataDir: dataDir, starter: s, live: map[*child]struct{}{}}
}

func (h *Host) Start(language string) (<-chan Exit, error) {
	if !runnable(h.program) {
		return nil, ErrMissing
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return nil, errClosed
	}
	for c := range h.live {
		h.endLocked(c)
	}
	read, write, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	args := []string{"--data-dir", h.dataDir, "--token-file", filepath.Join(h.dataDir, "helper", "token")}
	if language == "ko" || language == "en" {
		args = append(args, "--language", language)
	}
	line := &lastLine{}
	proc, err := h.starter.Start(Spec{Path: h.program, Args: args, Pipe: read, Stderr: line})
	read.Close()
	if err != nil {
		write.Close()
		return nil, err
	}
	c := &child{pipe: write, proc: proc, done: make(chan struct{})}
	h.live[c] = struct{}{}
	exit := make(chan Exit, 1)
	go func() {
		code := proc.Wait()
		h.mu.Lock()
		h.endLocked(c)
		delete(h.live, c)
		h.mu.Unlock()
		close(c.done)
		exit <- Exit{Code: code, Line: line.String()}
	}()
	return exit, nil
}

func (h *Host) Close() {
	ctx, cancel := context.WithTimeout(context.Background(), closeWait)
	defer cancel()
	h.closeWithin(ctx)
}

func (h *Host) closeWithin(ctx context.Context) {
	h.mu.Lock()
	h.closed = true
	children := slices.Collect(maps.Keys(h.live))
	for _, c := range children {
		h.endLocked(c)
	}
	h.mu.Unlock()
	for _, c := range children {
		select {
		case <-c.done:
		case <-ctx.Done():
			_ = c.proc.Kill()
		}
	}
}

func (h *Host) endLocked(c *child) {
	if !c.ended {
		c.ended = true
		c.pipe.Close()
	}
}

func runnable(path string) bool {
	if path == "" {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0
}
