package plugins

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/bivlabs/biv/core/internal/ext/launch"
)

var systemGit = sync.OnceValues(func() (string, error) {
	return filepath.EvalSymlinks("/usr/bin/git")
})

func clone(ctx context.Context, stage, source string) error {
	u, err := url.Parse(source)
	if err != nil || u.User != nil || u.RawQuery != "" || u.Fragment != "" ||
		!(u.Scheme == "https" && u.Hostname() != "" ||
			u.Scheme == "file" && u.Host == "" && filepath.IsAbs(u.Path)) {
		return errors.New("use an HTTPS git URL without credentials or an absolute local file URL")
	}
	git, err := systemGit()
	if err != nil {
		return fmt.Errorf("system git is unavailable: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	res, err := launch.Run(ctx, launch.Spec{Path: git, Dir: stage,
		Env: []string{"PATH=/usr/bin:/bin", "HOME=" + stage, "GIT_CONFIG_GLOBAL=/dev/null",
			"GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0", "GIT_ALLOW_PROTOCOL=" + u.Scheme},
		Args: []string{"-c", "credential.helper=", "-c", "core.hooksPath=/dev/null", "clone",
			"--template=", "--quiet", "--no-local", "--no-recurse-submodules", "--depth=1", "--", source, payload},
	}, nil)
	if err != nil {
		return err
	}
	if res.ExitCode != 0 {
		return fmt.Errorf("git could not clone this plugin (exit %d)", res.ExitCode)
	}
	return os.RemoveAll(filepath.Join(stage, payload, ".git"))
}
