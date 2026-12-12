package serveenv

import (
	"bufio"
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

var kept = []string{"USER", "LOGNAME", "SHELL", "TMPDIR", "SSH_AUTH_SOCK", "__CF_USER_TEXT_ENCODING"}

var systemPaths = []string{"/usr/local/bin", "/usr/bin", "/bin", "/usr/sbin", "/sbin"}

func Build(environ []string, home, root string) []string {
	values := map[string]string{"HOME": home, "LC_CTYPE": "UTF-8", "PATH": searchPath(home, root)}
	for _, entry := range environ {
		name, value, ok := strings.Cut(entry, "=")
		if _, seen := values[name]; ok && !seen && slices.Contains(kept, name) {
			values[name] = value
		}
	}
	names := make([]string, 0, len(values))
	for name := range values {
		names = append(names, name)
	}
	slices.Sort(names)
	env := make([]string, 0, len(names))
	for _, name := range names {
		env = append(env, name+"="+values[name])
	}
	return env
}

func Apply() error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	env := Build(os.Environ(), home, "/")
	os.Clearenv()
	for _, entry := range env {
		name, value, _ := strings.Cut(entry, "=")
		if err := os.Setenv(name, value); err != nil {
			return err
		}
	}
	return nil
}

func searchPath(home, root string) string {
	folders := []string{
		filepath.Join(home, ".biv", "bin"), filepath.Join(home, ".local", "bin"),
		"/opt/homebrew/bin", "/opt/homebrew/sbin",
	}
	if lines, ok := pathLines(filepath.Join(root, "etc", "paths")); ok {
		folders = append(folders, lines...)
	} else {
		folders = append(folders, systemPaths...)
	}
	if entries, err := os.ReadDir(filepath.Join(root, "etc", "paths.d")); err == nil {
		for _, entry := range entries {
			lines, _ := pathLines(filepath.Join(root, "etc", "paths.d", entry.Name()))
			folders = append(folders, lines...)
		}
	}
	folders = append(folders, filepath.Join(home, "go", "bin"), filepath.Join(home, ".cargo", "bin"),
		filepath.Join(home, ".bun", "bin"))
	var path []string
	for _, folder := range folders {
		folder = filepath.Clean(folder)
		if !filepath.IsAbs(folder) || slices.Contains(path, folder) {
			continue
		}
		if info, err := os.Stat(filepath.Join(root, folder)); err == nil && info.IsDir() {
			path = append(path, folder)
		}
	}
	return strings.Join(path, string(os.PathListSeparator))
}

func pathLines(file string) (lines []string, ok bool) {
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, false
	}
	scanner := bufio.NewScanner(bytes.NewReader(data))
	for scanner.Scan() {
		if line := strings.TrimSpace(scanner.Text()); line != "" {
			lines = append(lines, line)
		}
	}
	return lines, true
}
