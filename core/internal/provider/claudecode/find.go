package claudecode

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

var homePlaces = []string{
	".local/bin/claude",
	".claude/local/claude",
	".nvm/versions/node/*/bin/claude",
	".local/share/fnm/node-versions/*/installation/bin/claude",
	"Library/Application Support/fnm/node-versions/*/installation/bin/claude",
	".volta/bin/claude",
	".asdf/shims/claude",
	".local/share/mise/shims/claude",
	".npm-global/bin/claude",
	"Library/pnpm/claude",
	".bun/bin/claude",
}

func program(kept string) string {
	if installed(kept) {
		return kept
	}
	if path := find(); path != "" {
		return path
	}
	return kept
}

func find() string {
	if path, err := exec.LookPath("claude"); err == nil {
		return path
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	for _, place := range homePlaces {
		copies, _ := fs.Glob(os.DirFS(home), place)
		found, last := "", time.Time{}
		for _, name := range copies {
			path := filepath.Join(home, name)
			info, err := os.Lstat(path)
			if err != nil || found != "" && !info.ModTime().After(last) {
				continue
			}
			if _, err := exec.LookPath(path); err == nil {
				found, last = path, info.ModTime()
			}
		}
		if found != "" {
			return found
		}
	}
	return ""
}
