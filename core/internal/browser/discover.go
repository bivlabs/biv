package browser

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/bivlabs/biv/core/internal/browser/cft"
	"github.com/bivlabs/biv/core/internal/ext/runtimes"
)

func (m *Manager) ResolveLoopExecutable(ctx context.Context) (string, *runtimes.Download, error) {
	return m.resolveLoop(ctx, m.home, m.apps, cft.Ensure)
}

func (m *Manager) RepairExecutable(ctx context.Context) (string, *runtimes.Download, error) {
	return m.repairExecutable(ctx, cft.Repair)
}

func (m *Manager) repairExecutable(ctx context.Context, repair func(context.Context, string) (string, *runtimes.Download, error)) (string, *runtimes.Download, error) {
	path, notice, err := m.resolveLoop(ctx, m.home, m.apps, repair)
	if !errors.Is(err, ErrExecutable) && !errors.Is(err, ErrConfiguration) {
		return path, notice, err
	}
	cfg, cfgErr := m.Configuration()
	if cfgErr != nil && !errors.Is(cfgErr, ErrConfiguration) {
		return "", nil, cfgErr
	}
	path, notice, err = repair(ctx, m.root)
	if err == nil {
		err = saveJSON(filepath.Join(m.root, "setup-fallback.json"), cfg)
	}
	return path, notice, err
}

func (m *Manager) executable(ctx context.Context, loop bool) (string, error) {
	if loop && m.Installed {
		return PreviewExecutable(ctx, m)
	}
	config, err := m.Configuration()
	return config.Executable, err
}

func PreviewExecutable(ctx context.Context, m *Manager) (string, error) {
	path, _, err := m.resolveLoop(ctx, m.home, m.apps, cft.Installed)
	return path, err
}

func LoopCapability(ctx context.Context, m *Manager) (string, error) {
	executable, err := m.executable(ctx, true)
	if err == nil && !regularExecutable(executable) {
		return "", ErrExecutable
	}
	return executable, err
}

func (m *Manager) resolveLoop(ctx context.Context, home func() (string, error), applications string,
	fallback func(context.Context, string) (string, *runtimes.Download, error)) (string, *runtimes.Download, error) {
	if err := ctx.Err(); err != nil {
		return "", nil, err
	}
	cfg, err := m.Configuration()
	if errors.Is(err, ErrConfiguration) || err == nil && !regularExecutable(cfg.Executable) {
		marker := filepath.Join(m.root, "setup-fallback.json")
		if st, statErr := os.Lstat(marker); statErr == nil && st.Mode().IsRegular() && st.Size() <= 16<<10 {
			b, readErr := os.ReadFile(marker)
			var selected Config
			if readErr == nil && json.Unmarshal(b, &selected) == nil && selected == cfg {
				return fallback(ctx, m.root)
			}
		}
	}
	switch {
	case err == nil:
		if !regularExecutable(cfg.Executable) {
			return "", nil, ErrExecutable
		}
		return cfg.Executable, nil, nil
	case !errors.Is(err, ErrNotConfigured):
		return "", nil, err
	}
	user, err := home()
	if err != nil {
		return "", nil, err
	}
	for _, name := range []string{"Google Chrome", "Microsoft Edge", "Brave Browser", "Chromium"} {
		for _, root := range []string{applications, filepath.Join(user, "Applications")} {
			path := filepath.Join(root, name+".app", "Contents", "MacOS", name)
			if regularExecutable(path) {
				return path, nil, nil
			}
		}
	}
	return fallback(ctx, m.root)
}

func regularExecutable(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.Mode().IsRegular() && st.Mode().Perm()&0111 != 0
}
