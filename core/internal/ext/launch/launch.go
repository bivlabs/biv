package launch

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

type Spec struct {
	Path, Dir string
	Args, Env []string
}

type Process struct {
	Stdin          *os.File
	Stdout, Stderr *os.File
	cancel         context.CancelFunc
	done           chan struct{}
	err            error
}

func (p *Process) Wait() error {
	<-p.done
	return p.err
}

func (p *Process) Close() error {
	p.cancel()
	p.Stdin.Close()
	p.Stdout.Close()
	p.Stderr.Close()
	return p.Wait()
}

func Start(ctx context.Context, spec Spec) (*Process, error) {
	if !filepath.IsAbs(spec.Path) || !filepath.IsAbs(spec.Dir) {
		return nil, errors.New("extension executable and directory must be absolute paths")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	life, cancel := context.WithCancel(ctx)
	start, finish := context.WithTimeout(life, 5*time.Second)
	defer finish()
	cmd := exec.CommandContext(life, spec.Path, spec.Args...)
	cmd.Dir = spec.Dir
	cmd.Env = append([]string{}, spec.Env...)
	configureGroup(cmd)
	type result struct {
		p   *Process
		err error
	}
	ready := make(chan result)
	go func() {
		p, err := spawn(life, cancel, cmd)
		select {
		case ready <- result{p, err}:
		case <-start.Done():
			if p != nil {
				p.Close()
			}
		}
	}()
	select {
	case r := <-ready:
		if r.err != nil {
			cancel()
		}
		return r.p, r.err
	case <-start.Done():
		cancel()
		return nil, fmt.Errorf("start extension: %w", start.Err())
	}
}

func spawn(ctx context.Context, cancel context.CancelFunc, cmd *exec.Cmd) (*Process, error) {
	var child, parent []*os.File
	for i := range 3 {
		r, w, err := os.Pipe()
		if err != nil {
			for _, f := range slices.Concat(child, parent) {
				f.Close()
			}
			return nil, err
		}
		if i == 0 {
			r, w = w, r
		}
		parent = append(parent, r)
		child = append(child, w)
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = child[0], child[1], child[2]
	err := cmd.Start()
	for _, f := range child {
		f.Close()
	}
	if err != nil {
		for _, f := range parent {
			f.Close()
		}
		return nil, err
	}
	p := &Process{Stdin: parent[0], Stdout: parent[1], Stderr: parent[2], cancel: cancel, done: make(chan struct{})}
	go func() {
		err := cmd.Wait()
		groupErr := killGroup(cmd)
		switch {
		case ctx.Err() != nil:
			p.err = ctx.Err()
		case groupErr != nil && !errors.Is(groupErr, os.ErrProcessDone):
			p.err = groupErr
		default:
			p.err = err
		}
		close(p.done)
	}()
	return p, nil
}

type Result struct {
	Stdout, Stderr []byte
	ExitCode       int
}

func Run(ctx context.Context, spec Spec, stdin []byte) (Result, error) {
	p, err := Start(ctx, spec)
	if err != nil {
		return Result{}, err
	}
	defer p.Close()
	stopDrainTimer := context.AfterFunc(ctx, func() {
		deadline := time.Now().Add(time.Second)
		p.Stdin.SetWriteDeadline(deadline)
		p.Stdout.SetReadDeadline(deadline)
		p.Stderr.SetReadDeadline(deadline)
	})
	defer stopDrainTimer()
	var res Result
	var inErr, outErr, diagErr error
	var wg sync.WaitGroup
	wg.Go(func() {
		_, inErr = p.Stdin.Write(stdin)
		p.Stdin.Close()
	})
	wg.Go(func() { res.Stdout, outErr = io.ReadAll(p.Stdout) })
	res.Stderr, diagErr = io.ReadAll(p.Stderr)
	wg.Wait()
	err = p.Wait()
	var status *exec.ExitError
	if errors.As(err, &status) {
		res.ExitCode = status.ExitCode()
		err = nil
	}
	if errors.Is(inErr, errBrokenPipe) {
		inErr = nil
	}
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	return res, errors.Join(err, inErr, outErr, diagErr)
}
