package vcs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

type git struct {
	bin, path, dir, index string
	env                   []string
	lfs                   bool
}

func (s *systemGit) executable(ctx context.Context) (git, error) {
	bin, err := s.lookup("git")
	if err != nil {
		return git{}, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	real, err := filepath.EvalSymlinks(bin)
	if err != nil {
		return git{}, err
	}
	if runtime.GOOS == "darwin" && real == "/usr/bin/git" {
		cmd := exec.CommandContext(ctx, "/usr/bin/xcode-select", "-p")
		cmd.Env = []string{"LC_ALL=C"}
		out, err := cmd.Output()
		if ctx.Err() != nil {
			return git{}, ctx.Err()
		}
		if err != nil {
			return git{}, ErrUnavailable
		}
		bin = filepath.Join(strings.TrimSuffix(string(out), "\n"), "usr", "bin", "git")
		if _, err = os.Stat(bin); err != nil {
			return git{}, ErrUnavailable
		}
	}
	path := []string{filepath.Dir(bin), "/usr/bin", "/bin"}
	lfs, err := s.lookup("git-lfs")
	if err == nil {
		path = append([]string{filepath.Dir(lfs)}, path...)
	}
	return git{bin: bin, path: strings.Join(path, string(os.PathListSeparator)), env: s.testEnv, lfs: err == nil}, nil
}

func (s *systemGit) Detect(parent context.Context) error {
	ctx, cancel := context.WithTimeout(parent, s.timeout)
	defer cancel()
	g, err := s.executable(ctx)
	if err != nil {
		return err
	}
	_, err = g.run(ctx, "--version")
	if err != nil && ctx.Err() == nil {
		return fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	return err
}

func (g git) run(ctx context.Context, args ...string) (string, error) {
	return g.input(ctx, "", args...)
}

func (g git) input(ctx context.Context, input string, args ...string) (string, error) {
	flags := []string{"--no-pager", "--no-replace-objects", "-c", "core.hooksPath=" + os.DevNull, "-c", "core.fsmonitor=false", "-c", "commit.gpgSign=false", "-c", "gc.auto=0", "-c", "maintenance.auto=false", "-c", "submodule.recurse=false", "-c", "rerere.enabled=false"}
	if !g.lfs {
		flags = append(flags, "-c", "filter.lfs.required=false", "-c", "filter.lfs.process=", "-c", "filter.lfs.clean=", "-c", "filter.lfs.smudge=")
	} else {
		flags = append(flags, "-c", "filter.lfs.required=true", "-c", "filter.lfs.process=git-lfs filter-process")
	}
	cmd := exec.CommandContext(ctx, g.bin, append(flags, args...)...)
	cmd.Dir = g.dir
	cmd.Env = []string{"LC_ALL=C", "PATH=" + g.path, "HOME=" + os.DevNull, "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_NOSYSTEM=1", "GIT_ATTR_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0", "GIT_PAGER=cat", "GIT_ALLOW_PROTOCOL=", "GIT_LFS_SKIP_SMUDGE=1"}
	if args[0] != "check-ignore" {
		cmd.Env = append(cmd.Env, "GIT_LITERAL_PATHSPECS=1")
	}
	if g.index != "" {
		cmd.Env = append(cmd.Env, "GIT_INDEX_FILE="+g.index)
	}
	cmd.Env = append(cmd.Env, g.env...)
	cmd.Stdin = strings.NewReader(input)
	cmd.WaitDelay = time.Second
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return "", fmt.Errorf("no save point: %w", ctx.Err())
	}
	if err != nil {
		return "", fmt.Errorf("git: %s: %w", strings.TrimSpace(stderr.String()), err)
	}
	return string(out), nil
}

func exited(err error, code int) bool {
	var e *exec.ExitError
	return errors.As(err, &e) && e.ExitCode() == code
}

func records(out string) []string {
	if out == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(out, "\x00"), "\x00")
}
