package lsp

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
)

func fakeTools(t *testing.T) (InstallConfig, string) {
	t.Helper()
	tools := t.TempDir()
	record := filepath.Join(tools, "record")
	scripts := map[string]string{
		"go": `echo "go $* GOBIN=$GOBIN GOTOOLCHAIN=$GOTOOLCHAIN GOOS=$GOOS GOARCH=$GOARCH" >> RECORD
[ -n "$FAKE_TOOL_BROKEN" ] && exit 1
mkdir -p "$GOBIN" && printf '#!/bin/sh\n' > "$GOBIN/gopls" && chmod +x "$GOBIN/gopls"`,
		"uv": `echo "uv $* TOOLS=$UV_TOOL_DIR BIN=$UV_TOOL_BIN_DIR" >> RECORD
[ -n "$FAKE_TOOL_BROKEN" ] && exit 1
bin="$UV_TOOL_BIN_DIR/basedpyright-langserver"
mkdir -p "$UV_TOOL_BIN_DIR" && printf '#!/bin/sh\n' > "$bin" && chmod +x "$bin"`,
		"npm": `echo "npm $*" >> RECORD
[ -n "$FAKE_TOOL_BROKEN" ] && exit 1
while [ $# -gt 0 ]; do if [ "$1" = "--prefix" ]; then prefix="$2"; fi; shift; done
bin="$prefix/node_modules/.bin/typescript-language-server"
mkdir -p "$(dirname "$bin")" && printf '#!/bin/sh\n' > "$bin" && chmod +x "$bin"`,
	}
	for name, body := range scripts {
		script := "#!/bin/sh\n" + strings.ReplaceAll(body, "RECORD", `"`+record+`"`) + "\n"
		if err := os.WriteFile(filepath.Join(tools, name), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return InstallConfig{Root: filepath.Join(t.TempDir(), "language-servers"), Output: io.Discard,
		Python: filepath.Join(tools, "python3"),
		Find:   func(name string) (string, error) { return filepath.Join(tools, name), nil }}, record
}

func TestInstallFetchesNoGoToolchainAndNoPython(t *testing.T) {
	config, record := fakeTools(t)
	noPython := config
	noPython.Python = ""
	if _, err := Install(t.Context(), noPython, "python"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("python without a Python: %v", err)
	}
	if _, err := os.Lstat(config.Root); !errors.Is(err, os.ErrNotExist) || recorded(t, record) != "" {
		t.Fatalf("python without a Python touched %s or ran %q", config.Root, recorded(t, record))
	}
	for _, language := range []string{"go", "python"} {
		if _, err := Install(t.Context(), config, language); err != nil {
			t.Fatal(language, err)
		}
	}
	text := recorded(t, record)
	for _, want := range []string{"GOTOOLCHAIN=local", "--no-python-downloads --python " + config.Python + " ",
		"--with nodejs-wheel-binaries==" + pythonNodeVersion} {
		if !strings.Contains(text, want) {
			t.Fatalf("%q not in %s", want, text)
		}
	}
}

func TestInstallPinsTheSettingsThatWouldMisplaceTheServer(t *testing.T) {
	config, record := fakeTools(t)
	t.Setenv("GOOS", "linux")
	t.Setenv("GOARCH", "riscv64")
	for _, language := range []string{"go", "typescript"} {
		if _, err := Install(t.Context(), config, language); err != nil {
			t.Fatal(language, err)
		}
	}
	text := recorded(t, record)
	for _, want := range []string{"GOOS=" + runtime.GOOS + " GOARCH=" + runtime.GOARCH + "\n", "--global=false --bin-links=true "} {
		if !strings.Contains(text, want) {
			t.Fatalf("%q not in %s", want, text)
		}
	}
}

func recorded(t *testing.T, record string) string {
	t.Helper()
	data, err := os.ReadFile(record)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	return string(data)
}

func TestInstallPutsPinnedServersWhereTheCodeMapLooksFirst(t *testing.T) {
	config, record := fakeTools(t)
	for _, c := range []struct{ language, server, pinned string }{
		{"go", "gopls", "golang.org/x/tools/gopls@v0.24.0"},
		{"python", "basedpyright-langserver", "basedpyright==1.40.2"},
		{"typescript", "typescript-language-server", "typescript-language-server@5.3.0 typescript@6.0.3"},
	} {
		link, err := Install(t.Context(), config, c.language)
		if err != nil {
			t.Fatalf("%s: %v", c.language, err)
		}
		if link != filepath.Join(config.Root, "bin", c.server) || !executableFile(link) {
			t.Fatalf("%s: link %q", c.language, link)
		}
		if found, err := ManagedFind(config.Root)(c.server); err != nil || found != link {
			t.Fatalf("%s: the code map would start %q (%v), not the managed server", c.language, found, err)
		}
		if !strings.Contains(recorded(t, record), c.pinned) {
			t.Fatalf("%s: the channel was not asked for %s: %s", c.language, c.pinned, recorded(t, record))
		}
	}
	if text := recorded(t, record); !strings.Contains(text, "GOBIN="+filepath.Join(config.Root, "go-v0.24.0", "bin")) ||
		!strings.Contains(text, "TOOLS="+filepath.Join(config.Root, "python-1.40.2", "tools")) {
		t.Fatalf("a channel wrote outside the managed directory: %s", text)
	}
	calls := strings.Count(recorded(t, record), "\n")
	if _, err := Install(t.Context(), config, "go"); err != nil || strings.Count(recorded(t, record), "\n") != calls {
		t.Fatalf("a complete install ran its channel again: %v", err)
	}
}

func TestAFailedInstallLinksNothingAndIsDoneAgain(t *testing.T) {
	config, _ := fakeTools(t)
	t.Setenv("FAKE_TOOL_BROKEN", "1")
	if _, err := Install(t.Context(), config, "go"); err == nil {
		t.Fatal("a failed channel was reported as installed")
	}
	if _, err := os.Stat(filepath.Join(config.Root, "go-v0.24.0", ".complete")); err == nil ||
		executableFile(filepath.Join(config.Root, "bin", "gopls")) {
		t.Fatal("a failed install was marked complete or linked")
	}
	t.Setenv("FAKE_TOOL_BROKEN", "")
	if link, err := Install(t.Context(), config, "go"); err != nil || !executableFile(link) {
		t.Fatalf("the partial install was not done again: %q %v", link, err)
	}
}

func TestInstallRefusesOtherInstallersMissingToolsAndAConcurrentInstall(t *testing.T) {
	config, _ := fakeTools(t)
	for _, language := range []string{"rust", "c", "cpp", "swift"} {
		if _, err := Install(t.Context(), config, language); !errors.Is(err, ErrNotManaged) {
			t.Fatalf("%s: %v", language, err)
		}
	}
	if _, err := Install(t.Context(), config, "cobol"); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("an unknown language: %v", err)
	}
	missing := config
	missing.Find = func(string) (string, error) { return "", os.ErrNotExist }
	if _, err := Install(t.Context(), missing, "go"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("a missing go: %v", err)
	}
	if err := os.MkdirAll(config.Root, 0o700); err != nil {
		t.Fatal(err)
	}
	lock, err := os.OpenFile(filepath.Join(config.Root, "install.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	if _, err := Install(t.Context(), config, "go"); !errors.Is(err, ErrConflict) {
		t.Fatalf("an install ran beside another: %v", err)
	}
}
