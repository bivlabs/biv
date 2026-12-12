package cli

import (
	"fmt"
	"os"
	"path/filepath"
)

func defaultWorkspace(dir string) (_ string, moved bool, _ error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return dir, false, nil
	}
	if real, err := filepath.EvalSymlinks(home); err == nil {
		home = real
	}
	at := dir
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		at = real
	}
	if rel, err := filepath.Rel(at, home); err != nil || !filepath.IsLocal(rel) {
		return dir, false, nil
	}
	folder, err := realFolder(filepath.Join(home, "Biv"), 0o755)
	if err != nil {
		return "", false, fmt.Errorf("make the default workspace ~/Biv: %w", err)
	}
	return folder, true, nil
}
