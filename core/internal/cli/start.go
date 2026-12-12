package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"github.com/bivlabs/biv/core/internal/server"
)

func (c command) start(ctx context.Context) (err error) {
	result, err := c.ensureRuntime(ctx, preparationRequest{Version: 1})
	if err != nil {
		return err
	}
	return c.print(result.Runtime)
}

func (c command) ensureRuntime(ctx context.Context, request preparationRequest) (_ preparationResult, err error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	result := preparationResult{Version: 1}
	info, ready, err := c.probeRuntime(ctx, request)
	if err != nil || ready {
		result.Runtime = info
		return result, err
	}
	if err := server.Prepare(c.directory); err != nil {
		return result, err
	}
	lock, err := preparationLock(ctx, c.directory)
	if err != nil {
		return result, err
	}
	defer func() { err = errors.Join(err, lock.Close()) }()
	info, ready, err = c.probeRuntime(ctx, request)
	if err != nil || ready {
		result.Runtime = info
		return result, err
	}
	held, err := runtimeLockHeld(c.directory)
	if err != nil {
		return result, err
	}
	if held {
		result.Runtime, err = c.awaitRuntime(ctx, request)
		return result, err
	}
	pid, err := c.startRuntime(ctx, lock)
	if err != nil {
		return result, err
	}
	result.Runtime, err = c.awaitRuntime(ctx, request)
	result.Started = err == nil && result.Runtime.PID == pid
	return result, err
}

func (c command) startRuntime(ctx context.Context, lock *os.File) (_ int, err error) {
	executable, err := os.Executable()
	if err != nil {
		return 0, fmt.Errorf("locate executable: %w", err)
	}
	reader, writer, err := os.Pipe()
	if err != nil {
		return 0, err
	}
	defer func() { err = errors.Join(err, reader.Close()) }()
	log, err := os.OpenFile(filepath.Join(c.directory, "core.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return 0, errors.Join(err, writer.Close())
	}
	defer func() { err = errors.Join(err, log.Close()) }()
	process := exec.Command(executable, "--data-dir", c.directory, "serve",
		"--ready-fd", "3", "--prepare-lock-fd", "4")
	process.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	process.Stdout, process.Stderr = log, log
	process.ExtraFiles = []*os.File{writer, lock}
	if err := process.Start(); err != nil {
		return 0, errors.Join(err, writer.Close())
	}
	pid := process.Process.Pid
	if err := errors.Join(writer.Close(), process.Process.Release()); err != nil {
		return pid, err
	}
	ready := make(chan error, 1)
	go func() {
		line, err := bufio.NewReader(reader).ReadString('\n')
		if err == nil && line != "READY\n" {
			err = errors.New("unexpected readiness response")
		}
		ready <- err
	}()
	select {
	case err := <-ready:
		if err != nil {
			return pid, fmt.Errorf("runtime preparation failed; inspect core.log: %w", err)
		}
		return pid, nil
	case <-ctx.Done():
		return pid, fmt.Errorf("preparation observer stopped; the shared runtime was not cancelled: %w", ctx.Err())
	}
}
