package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/bivlabs/biv/core/internal/ext/runtimes"
)

func lspFakeTools(t *testing.T, goVersion string, pythonErr error, tools ...string) (string, lspTools) {
	t.Helper()
	folder := t.TempDir()
	record := filepath.Join(folder, "record")
	scripts := map[string]string{
		"go": `echo "go $* GOTOOLCHAIN=$GOTOOLCHAIN" >> RECORD
[ -n "$FAKE_TOOL_BROKEN" ] && exit 1
mkdir -p "$GOBIN" && printf '#!/bin/sh\n' > "$GOBIN/gopls" && chmod +x "$GOBIN/gopls"`,
		"uv": `echo "uv $*" >> RECORD
bin="$UV_TOOL_BIN_DIR/basedpyright-langserver"
mkdir -p "$UV_TOOL_BIN_DIR" && printf '#!/bin/sh\n' > "$bin" && chmod +x "$bin"`,
		"npm": `echo "npm $*" >> RECORD
while [ $# -gt 0 ]; do if [ "$1" = "--prefix" ]; then prefix="$2"; fi; shift; done
bin="$prefix/node_modules/.bin/typescript-language-server"
mkdir -p "$(dirname "$bin")" && printf '#!/bin/sh\n' > "$bin" && chmod +x "$bin"`,
	}
	own := filepath.Join(folder, "own")
	pinned := filepath.Join(folder, "pinned")
	for _, dir := range []string{own, pinned} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for name, body := range scripts {
		dir := own
		if name == "uv" {
			dir = pinned
		} else if !strings.Contains(" "+strings.Join(tools, " ")+" ", " "+name+" ") {
			continue
		}
		script := "#!/bin/sh\n" + strings.ReplaceAll(body, "RECORD", `"`+record+`"`) + "\n"
		if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	appendRecord := func(line string) {
		f, err := os.OpenFile(record, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			t.Error(err)
			return
		}
		defer f.Close()
		fmt.Fprintln(f, line)
	}
	return record, lspTools{
		find: func(name string) (string, error) {
			if path := filepath.Join(own, name); lspExecutable(path) {
				return path, nil
			}
			return "", fs.ErrNotExist
		},
		pinned: func(_ context.Context, name string) (string, error) {
			appendRecord("pinned " + name)
			if name == "python" {
				return filepath.Join(pinned, "python3"), pythonErr
			}
			return filepath.Join(pinned, name), nil
		},
		version: func(context.Context, string) (string, error) { return goVersion, nil },
	}
}

func lspExecutable(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0
}

func lspRecorded(t *testing.T, record string) string {
	t.Helper()
	data, err := os.ReadFile(record)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	return string(data)
}

func lspRun(t *testing.T, dir string, tools lspTools, args ...string) (map[string]string, error) {
	t.Helper()
	var out, errOut bytes.Buffer
	err := lspInstallWith(t.Context(), dir, args, &out, &errOut, tools)
	var states map[string]string
	if decodeErr := json.Unmarshal(out.Bytes(), &states); decodeErr != nil {
		t.Fatalf("%v: %v %q %q", args, decodeErr, out.String(), errOut.String())
	}
	return states, err
}

func lspTree(t *testing.T, root string) map[string]string {
	t.Helper()
	tree := map[string]string{}
	err := filepath.WalkDir(root, func(path string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		target, _ := os.Readlink(path)
		tree[path] = fmt.Sprintf("%v %s %d", info.Mode(), target, info.Sys().(*syscall.Stat_t).Ino)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return tree
}

func lspHome(t *testing.T) string {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	return t.TempDir()
}

func TestLspInstallChecksFirstAndInstallsOnlyWhatIsMissing(t *testing.T) {
	if _, ok := runtimes.PinnedPython(); !ok {
		t.Skip("no Python is pinned for this computer")
	}
	dir := lspHome(t)
	record, tools := lspFakeTools(t, "go1.27.4", nil, "go", "npm")
	languages := []string{"go", "python", "typescript", "rust"}
	checked, err := lspRun(t, dir, tools, append([]string{"--json", "--check"}, languages...)...)
	if want := map[string]string{"go": "missing", "python": "missing", "typescript": "missing", "rust": "not_managed"}; err != nil || !maps.Equal(checked, want) {
		t.Fatalf("check %v, %v", checked, err)
	}
	if _, err := os.Lstat(filepath.Join(dir, "language-servers")); !errors.Is(err, os.ErrNotExist) || lspRecorded(t, record) != "" {
		t.Fatalf("a check installed or ran something: %v %q", err, lspRecorded(t, record))
	}
	installed, err := lspRun(t, dir, tools, append([]string{"--json"}, languages...)...)
	if want := map[string]string{"go": "installed", "python": "installed", "typescript": "installed", "rust": "not_managed"}; err != nil || !maps.Equal(installed, want) {
		t.Fatalf("install %v, %v", installed, err)
	}
	text := lspRecorded(t, record)
	for _, want := range []string{"GOTOOLCHAIN=local", "pinned python", "pinned uv", "--no-python-downloads --python ", "--with nodejs-wheel-binaries=="} {
		if !strings.Contains(text, want) {
			t.Fatalf("%q not in %s", want, text)
		}
	}
	before := lspTree(t, filepath.Join(dir, "language-servers"))
	again, err := lspRun(t, dir, tools, append([]string{"--json"}, languages...)...)
	if want := map[string]string{"go": "ready", "python": "ready", "typescript": "ready", "rust": "not_managed"}; err != nil || !maps.Equal(again, want) {
		t.Fatalf("second install %v, %v", again, err)
	}
	if lspRecorded(t, record) != text || !maps.Equal(lspTree(t, filepath.Join(dir, "language-servers")), before) {
		t.Fatal("a second install ran a tool or changed the installed servers")
	}
}

func TestLspInstallSaysWhatIsMissingAndTouchesNothing(t *testing.T) {
	dir := lspHome(t)
	record, tools := lspFakeTools(t, "go1.26.3", nil, "go")
	for _, args := range [][]string{{"--json", "--check", "go", "typescript"}, {"--json", "go", "typescript"}} {
		states, err := lspRun(t, dir, tools, args...)
		if want := map[string]string{"go": "needs_tool", "typescript": "needs_tool"}; err != nil || !maps.Equal(states, want) {
			t.Fatalf("%v: %v, %v", args, states, err)
		}
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 || lspRecorded(t, record) != "" {
		t.Fatalf("an old go or no npm still installed: %v %v %q", entries, err, lspRecorded(t, record))
	}
}

func TestLspInstallFailureLinksNothingAndIsDoneAgain(t *testing.T) {
	if _, ok := runtimes.PinnedPython(); !ok {
		t.Skip("no Python is pinned for this computer")
	}
	dir := lspHome(t)
	record, tools := lspFakeTools(t, "go1.27.4", errors.New("fixture"), "go")
	t.Setenv("FAKE_TOOL_BROKEN", "1")
	states, err := lspRun(t, dir, tools, "--json", "go", "python")
	if want := map[string]string{"go": "failed", "python": "failed"}; err == nil || !maps.Equal(states, want) {
		t.Fatalf("%v, %v", states, err)
	}
	if strings.Contains(lspRecorded(t, record), "uv ") || lspExecutable(filepath.Join(dir, "language-servers", "bin", "gopls")) {
		t.Fatalf("uv ran without Biv's Python, or a failed go was linked: %s", lspRecorded(t, record))
	}
	t.Setenv("FAKE_TOOL_BROKEN", "")
	if states, err := lspRun(t, dir, tools, "--json", "go"); err != nil || states["go"] != "installed" {
		t.Fatalf("not done again: %v, %v", states, err)
	}
}

func TestLspInstallTakesOnlyItsForms(t *testing.T) {
	for _, args := range [][]string{{"--json"}, {"--json", "--check"}, {"--json", "cobol"},
		{"--json", "go", "go"}, {"--check", "go"}, {"-x"}, {"go", "python"}} {
		dir := lspHome(t)
		record, tools := lspFakeTools(t, "go1.27.4", nil, "go")
		var out bytes.Buffer
		err := lspInstallWith(t.Context(), dir, args, &out, &out, tools)
		if !errors.Is(err, errUsage) {
			t.Fatalf("%v: %v", args, err)
		}
		if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 || lspRecorded(t, record) != "" {
			t.Fatalf("%v wrote %v, %v, ran %q", args, entries, err, lspRecorded(t, record))
		}
	}
}

func TestLspVersionAtLeast(t *testing.T) {
	for _, tc := range []struct {
		have string
		ok   bool
	}{{"go1.27.0", true}, {"go1.27.4", true}, {"go1.28", true}, {"go1.27rc1", true}, {"go1.26.9", false}, {"go1.9", false}, {"devel", true}} {
		if lspVersionAtLeast(tc.have, "1.27.0") != tc.ok {
			t.Fatal(tc.have)
		}
	}
}
