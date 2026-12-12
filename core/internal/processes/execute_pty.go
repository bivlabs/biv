package processes

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"syscall"
	"time"

	"github.com/bivlabs/biv/core/internal/execenv"
)

func (m *Manager) launchPTY(p *session, cmd *exec.Cmd, resolved execenv.Resolution) error {
	started := false
	defer func() {
		if !started {
			p.release()
		}
	}()
	master, slave, err := openPTY(p.launchSize())
	if err != nil {
		return p.launchFailed(resolved.LaunchFailure(err))
	}
	p.terminal, p.stdin = master, master
	cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
	cmd.Cancel = func() error {
		killErr := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(killErr, syscall.ESRCH) {
			killErr = os.ErrProcessDone
		}
		return errors.Join(killErr, closeTerminal(master))
	}
	if err := cmd.Start(); err != nil {
		return errors.Join(p.launchFailed(resolved.LaunchFailure(err)), slave.Close(), master.Close())
	}
	started = true
	p.mu.Lock()
	record := p.record
	record.PID = cmd.Process.Pid
	record.Cols, record.Rows = p.launchSize()
	persistErr := p.appendLocked(Event{Kind: "state", Process: &record})
	p.mu.Unlock()
	if persistErr != nil {
		p.cancel()
	}
	outputDone := make(chan error, 1)
	go func() {
		if m.ptyReaderGate != nil {
			<-m.ptyReaderGate
		}
		_, err := io.Copy(outputWriter{p, "pty"}, terminalReader{master})
		if err != nil && p.ctx.Err() == nil {
			p.cancel()
		}
		outputDone <- err
	}()
	go p.writeInputs()
	m.workers.Add(1)
	go func() {
		defer m.workers.Done()
		defer p.release()
		runErr := cmd.Wait()
		cause := p.ctx.Err()
		p.cancel()
		if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
			runErr = errors.Join(runErr, err)
		}
		writeErr := master.SetWriteDeadline(time.Now())
		deadlineErr := master.SetReadDeadline(time.Now().Add(cmd.WaitDelay))
		closeErr := slave.Close()
		readErr := <-outputDone
		terminalErr := closeTerminal(master)
		<-p.inputDone
		if cause != nil {
			if errors.Is(readErr, os.ErrClosed) {
				readErr = nil
			}
			if errors.Is(writeErr, os.ErrClosed) {
				writeErr = nil
			}
			if errors.Is(deadlineErr, os.ErrClosed) {
				deadlineErr = nil
			}
		}
		if readErr != nil && !errors.Is(readErr, os.ErrClosed) {
			cause = nil
		}
		p.finish(cmd.ProcessState.ExitCode(), cause,
			errors.Join(runErr, closeErr, readErr, writeErr, deadlineErr, terminalErr))
	}()
	return persistErr
}

func closeTerminal(master *os.File) error {
	err := master.Close()
	if errors.Is(err, os.ErrClosed) {
		return nil
	}
	return err
}

type terminalReader struct{ master *os.File }

func (r terminalReader) Read(data []byte) (int, error) {
	n, err := r.master.Read(data)
	if errors.Is(err, syscall.EIO) {
		err = io.EOF
	}
	return n, err
}
