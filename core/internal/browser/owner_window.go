package browser

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"runtime"
	"syscall"
	"time"
)

func loginCommand(ctx context.Context, executable, directory, url string, flags ...string) *exec.Cmd {
	args := []string{"--user-data-dir=" + directory, "--no-first-run", "--no-default-browser-check"}
	args = append(append(args, flags...), url)
	cmd := exec.CommandContext(ctx, executable, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return cmd
}

type ownerProcess struct {
	pid  int
	done <-chan struct{}
}

type ownerWindows struct {
	start        func(*exec.Cmd) (ownerProcess, error)
	terminate    func(context.Context, int) error
	wait         func(context.Context, ownerProcess) bool
	signinExited func()
}

func systemOwnerWindows() ownerWindows {
	return ownerWindows{
		start: func(cmd *exec.Cmd) (ownerProcess, error) {
			if err := cmd.Start(); err != nil {
				return ownerProcess{}, err
			}
			done := make(chan struct{})
			go func() {
				_ = cmd.Wait()
				close(done)
			}()
			return ownerProcess{cmd.Process.Pid, done}, nil
		},
		terminate: func(ctx context.Context, pid int) error {
			if runtime.GOOS != "darwin" {
				return errors.New("quit the sign-in browser manually")
			}
			script := fmt.Sprintf(`ObjC.import("AppKit"); var a=$.NSRunningApplication.runningApplicationWithProcessIdentifier(%d); a.isNil()?"nil":String(a.terminate)`, pid)
			return exec.CommandContext(ctx, "/usr/bin/osascript", "-l", "JavaScript", "-e", script).Run()
		},
		wait: func(ctx context.Context, p ownerProcess) bool {
			select {
			case <-p.done:
				return true
			case <-ctx.Done():
				return false
			}
		},
	}
}

var errWindowOpen = errors.New("the sign-in browser is still open; quit it manually before using the Biv window again")

func (w ownerWindows) close(ctx context.Context, p ownerProcess, ask func(context.Context, string) (bool, error)) error {
	select {
	case <-p.done:
		return nil
	default:
	}
	op, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	_ = w.terminate(op, p.pid)
	exited := w.wait(op, p)
	cancel()
	if exited {
		return nil
	}
	if ctx.Err() != nil {
		return errors.Join(errWindowOpen, ctx.Err())
	}
	_, err := ask(ctx, "Please press Cmd+Q in the Biv sign-in window, then choose Continue.")
	op, cancel = context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if !w.wait(op, p) {
		return errors.Join(errWindowOpen, err)
	}
	return err
}
