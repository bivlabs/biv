package computerhost

import (
	"context"
	"os"
	"os/exec"
)

func System() Starter { return execStarter{} }

type execStarter struct{}

func (execStarter) Start(s Spec) (Process, error) {
	cmd := exec.Command(s.Path, s.Args...)
	cmd.ExtraFiles = []*os.File{s.Pipe}
	cmd.Stderr = s.Stderr
	cmd.WaitDelay = closeWait
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return execProcess{cmd}, nil
}

func (execStarter) Output(ctx context.Context, path string, args ...string) ([]byte, error) {
	return exec.CommandContext(ctx, path, args...).Output()
}

type execProcess struct{ cmd *exec.Cmd }

func (p execProcess) Wait() int {
	_ = p.cmd.Wait()
	return p.cmd.ProcessState.ExitCode()
}

func (p execProcess) Kill() error { return p.cmd.Process.Kill() }
