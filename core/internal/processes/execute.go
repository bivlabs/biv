package processes

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/bivlabs/biv/core/internal/execenv"
)

func (m *Manager) launch(p *session) (err error) {
	request := p.record.Request
	resolved := execenv.Resolve(p.record.Owner.Workspace, *p.record.ExecutionPath, request.Argv[0])
	if err := resolved.Err(); err != nil {
		p.release()
		return p.launchFailed(err)
	}
	cmd := exec.CommandContext(p.ctx, resolved.Executable, request.Argv[1:]...)
	cmd.Args[0] = request.Argv[0]
	cmd.Dir = p.record.Owner.Workspace
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = 2 * time.Second
	unbuffered := false
	for _, variable := range cmd.Environ() {
		name, _, _ := strings.Cut(variable, "=")
		switch name {
		case "OPENAI_API_KEY", "ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN":
			continue
		case "PYTHONUNBUFFERED":
			unbuffered = true
		}
		cmd.Env = append(cmd.Env, variable)
	}
	cmd.Env = append(cmd.Env, "PATH="+resolved.SearchPath)
	if request.PTY {
		return m.launchPTY(p, cmd, resolved)
	}
	if !unbuffered {
		cmd.Env = append(cmd.Env, "PYTHONUNBUFFERED=1")
	}
	started := false
	var pipes []*os.File
	defer func() {
		if !started {
			for _, pipe := range pipes {
				err = errors.Join(err, pipe.Close())
			}
			p.release()
		}
	}()
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return p.launchFailed(resolved.LaunchFailure(err))
	}
	p.stdin = stdin
	defer func() {
		if !started {
			if closeErr := stdin.Close(); !errors.Is(closeErr, os.ErrClosed) {
				err = errors.Join(err, closeErr)
			}
		}
	}()
	cmd.Cancel = func() error {
		closeErr := stdin.Close()
		if errors.Is(closeErr, os.ErrClosed) {
			closeErr = nil
		}
		killErr := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(killErr, syscall.ESRCH) {
			killErr = os.ErrProcessDone
		}
		return errors.Join(killErr, closeErr)
	}
	stdout, stdoutChild, err := os.Pipe()
	if err != nil {
		return p.launchFailed(resolved.LaunchFailure(err))
	}
	pipes = append(pipes, stdout, stdoutChild)
	stderr, stderrChild, err := os.Pipe()
	if err != nil {
		return p.launchFailed(resolved.LaunchFailure(err))
	}
	pipes = append(pipes, stderr, stderrChild)
	cmd.Stdout, cmd.Stderr = stdoutChild, stderrChild
	if err := cmd.Start(); err != nil {
		return p.launchFailed(resolved.LaunchFailure(err))
	}
	started = true
	closeErr := errors.Join(stdoutChild.Close(), stderrChild.Close())
	outputDone := make(chan error, 2)
	go outputWriter{p, "stdout"}.copyOutput(stdout, outputDone)
	go outputWriter{p, "stderr"}.copyOutput(stderr, outputDone)
	p.mu.Lock()
	record := p.record
	record.PID = cmd.Process.Pid
	persistErr := p.appendLocked(Event{Kind: "state", Process: &record})
	p.mu.Unlock()
	if persistErr != nil || closeErr != nil {
		p.cancel()
	}
	go p.writeInputs()
	m.workers.Add(1)
	go func() {
		defer m.workers.Done()
		defer p.release()
		runErr := cmd.Wait()
		cause := p.ctx.Err()
		p.cancel()
		if killErr := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); killErr != nil && !errors.Is(killErr, syscall.ESRCH) {
			runErr = errors.Join(runErr, killErr)
		}
		inputErr := stdin.Close()
		if errors.Is(inputErr, os.ErrClosed) {
			inputErr = nil
		}
		for _, reader := range []*os.File{stdout, stderr} {
			if deadlineErr := reader.SetReadDeadline(time.Now().Add(cmd.WaitDelay)); deadlineErr != nil {
				runErr = errors.Join(runErr, deadlineErr)
			}
		}
		readErr := errors.Join(<-outputDone, <-outputDone)
		pipeErr := errors.Join(stdout.Close(), stderr.Close())
		<-p.inputDone
		p.finish(cmd.ProcessState.ExitCode(), cause, errors.Join(runErr, closeErr, inputErr, readErr, pipeErr))
	}()
	return errors.Join(persistErr, closeErr)
}

func (w outputWriter) copyOutput(reader *os.File, done chan<- error) {
	_, err := io.Copy(w, reader)
	if err != nil {
		w.session.cancel()
	}
	done <- err
}

func (p *session) finish(code int, cause, runErr error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.record.State != Running {
		return
	}
	record := p.record
	record.ExitCode = &code
	switch {
	case errors.Is(cause, context.DeadlineExceeded):
		record.State, record.Error = Failed, "process deadline exceeded"
	case cause != nil:
		record.State, record.Error = Cancelled, "process cancelled"
	case runErr != nil:
		record.State, record.Error = Failed, "process exited unsuccessfully: "+runErr.Error()
	default:
		record.State = Completed
	}
	if err := p.appendLocked(Event{Kind: "state", Process: &record}); err != nil {
		return
	}
}

func (p *session) launchFailed(err error) error {
	p.cancel()
	record := p.record
	record.State, record.Error = Failed, "process could not start: "+err.Error()
	return errors.Join(err, p.appendLocked(Event{Kind: "state", Process: &record}))
}
