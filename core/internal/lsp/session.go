package lsp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"
)

type session struct {
	mu             sync.Mutex
	record         Server
	ctx            context.Context
	cancel         context.CancelFunc
	queryCtx       context.Context
	cancelQuery    context.CancelFunc
	root           *os.Root
	rootInfo       os.FileInfo
	workspace      string
	stdin          *os.File
	writer         chan struct{}
	queryGate      chan struct{}
	pending        map[string]chan wireMessage
	nextID         uint64
	docs           map[string]*document
	uses           uint64
	stamps         map[string]fileStamp
	stampsComplete bool
	work           map[string]bool
	statusReported bool
	quiescent      bool
	waitedOut      bool
	workChanged    chan struct{}
	caps           capabilities
	syncKind       int
	openClose      bool
	ready          chan struct{}
	done           chan struct{}
	release        func()
	stopping       bool
	stopOnce       sync.Once
	stopErr        error
	stderr         boundedStderr
}

func newSession(ctx context.Context, record Server) *session {
	ctx, cancel := context.WithCancel(ctx)
	queryCtx, cancelQuery := context.WithCancel(ctx)
	return &session{record: record, ctx: ctx, cancel: cancel, queryCtx: queryCtx,
		cancelQuery: cancelQuery, writer: make(chan struct{}, 1), queryGate: make(chan struct{}, 1),
		pending: make(map[string]chan wireMessage), docs: make(map[string]*document),
		work: make(map[string]bool), workChanged: make(chan struct{}),
		ready: make(chan struct{}), done: make(chan struct{})}
}

func (s *session) launch() (err error) {
	s.workspace, err = filepathCanonical(s.record.Request.Workspace)
	if err != nil {
		return err
	}
	s.root, err = os.OpenRoot(s.workspace)
	if err != nil {
		return err
	}
	var opened []*os.File
	started := false
	defer func() {
		if !started {
			for _, f := range opened {
				err = errors.Join(err, closeFile(f))
			}
			err = errors.Join(err, s.root.Close())
		}
	}()
	s.rootInfo, err = s.root.Stat(".")
	if err != nil {
		return err
	}
	inRead, inWrite, err := os.Pipe()
	if err != nil {
		return err
	}
	opened = append(opened, inRead, inWrite)
	outRead, outWrite, err := os.Pipe()
	if err != nil {
		return err
	}
	opened = append(opened, outRead, outWrite)
	s.stdin = inWrite
	r := s.record.Request
	cmd := exec.CommandContext(s.ctx, r.Argv[0], r.Argv[1:]...)
	cmd.Dir = s.workspace
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = inRead, outWrite, &s.stderr
	cmd.WaitDelay = time.Second
	cmd.Env = withoutProviderSecrets(os.Environ())
	cmd.Cancel = func() error { return killGroup(cmd.Process.Pid) }
	if err = cmd.Start(); err != nil {
		return err
	}
	started = true
	s.mu.Lock()
	s.record.PID = cmd.Process.Pid
	s.mu.Unlock()
	if err = errors.Join(closeFile(inRead), closeFile(outWrite)); err != nil {
		s.fail(err)
	}
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		s.readLoop(bufio.NewReaderSize(outRead, maxHeader))
	}()
	go func() {
		runErr := cmd.Wait()
		killErr := killGroup(cmd.Process.Pid)
		s.cancel()
		deadlineErr := outRead.SetReadDeadline(time.Now().Add(time.Second))
		<-readDone
		<-s.ready
		s.queryGate <- struct{}{}
		cleanupErr := errors.Join(killErr, deadlineErr, closeFile(inWrite),
			closeFile(outRead), s.root.Close())
		s.mu.Lock()
		switch {
		case s.record.State == "failed":
			if runErr != nil {
				s.record.Error += fmt.Sprintf("; process: %v; stderr: %s", runErr, s.stderr.String())
			}
		case s.stopping:
			s.record.State = "stopped"
		default:
			s.record.State = "failed"
			s.record.Error = fmt.Sprintf("language server exited: %v; stderr: %s", runErr, s.stderr.String())
		}
		if cleanupErr != nil {
			s.record.State, s.record.Error = "failed", cleanupErr.Error()
		}
		s.mu.Unlock()
		<-s.queryGate
		s.release()
		close(s.done)
	}()
	return nil
}

func killGroup(pid int) error {
	err := syscall.Kill(-pid, syscall.SIGKILL)
	if errors.Is(err, syscall.ESRCH) {
		return nil
	}
	return err
}

func (s *session) fail(err error) {
	s.mu.Lock()
	if !s.stopping && s.record.State != "failed" {
		s.record.State, s.record.Error = "failed", err.Error()
	}
	s.mu.Unlock()
	s.cancel()
}

func (s *session) stop(ctx context.Context) error {
	s.stopOnce.Do(func() {
		ctx, cancel := context.WithTimeout(ctx, shutdownMax)
		defer cancel()
		s.mu.Lock()
		running := s.record.State == "running"
		s.stopping = true
		s.mu.Unlock()
		s.cancelQuery()
		select {
		case <-s.done:
			return
		default:
		}
		if running && s.ctx.Err() == nil {
			_, s.stopErr = s.call(ctx, "shutdown", json.RawMessage("null"))
			if s.stopErr == nil {
				s.stopErr = s.notify(ctx, "exit", json.RawMessage("null"))
			}
			if s.stopErr == nil {
				select {
				case <-s.done:
					return
				case <-ctx.Done():
					s.stopErr = ctx.Err()
				}
			}
		}
		s.cancel()
		<-s.done
	})
	return s.stopErr
}

type boundedStderr struct {
	mu   sync.Mutex
	data []byte
}

func (b *boundedStderr) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := len(p)
	const limit = 32 << 10
	if len(p) >= limit {
		b.data = append(b.data[:0], p[len(p)-limit:]...)
	} else {
		if len(b.data)+len(p) > limit {
			b.data = b.data[len(b.data)+len(p)-limit:]
		}
		b.data = append(b.data, p...)
	}
	return n, nil
}

func (b *boundedStderr) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return string(b.data)
}
