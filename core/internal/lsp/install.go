package lsp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
)

type ManagedServer struct {
	Language    string `json:"language"`
	Server      string `json:"server"`
	Version     string `json:"version"`
	Tool        string `json:"tool"`
	ToolVersion string `json:"tool_version,omitempty"`
}

var ManagedServers = []ManagedServer{
	{Language: "go", Server: "gopls", Version: "v0.24.0", Tool: "go", ToolVersion: "1.27.0"},
	{Language: "python", Server: "basedpyright-langserver", Version: "1.40.2", Tool: "uv"},
	{Language: "typescript", Server: "typescript-language-server", Version: "5.3.0", Tool: "npm"},
}

const typeScriptVersion = "6.0.3"

const pythonNodeVersion = "24.19.0"

var ErrNotManaged = errors.New("language server comes with another installer")

type InstallConfig struct {
	Root   string
	Find   func(name string) (string, error)
	Python string
	Output io.Writer
}

func Install(ctx context.Context, config InstallConfig, language string) (string, error) {
	index := slices.IndexFunc(ManagedServers, func(m ManagedServer) bool { return m.Language == language })
	if index < 0 {
		switch language {
		case "rust":
			return "", fmt.Errorf("%w: rust-analyzer comes with rustup (rustup component add rust-analyzer)", ErrNotManaged)
		case "c", "cpp", "swift":
			return "", fmt.Errorf("%w: clangd and sourcekit-lsp come with the Xcode command line tools (xcode-select --install)", ErrNotManaged)
		}
		return "", fmt.Errorf("%w: no managed server for %q; choose go, python or typescript", ErrUnsupported, language)
	}
	server := ManagedServers[index]
	if server.Tool == "uv" && config.Python == "" {
		return "", fmt.Errorf("%w: installing the %s server needs Biv's own Python", ErrUnavailable, language)
	}
	tool, err := config.Find(server.Tool)
	if err != nil {
		return "", fmt.Errorf("%w: installing the %s server needs %s", ErrUnavailable, language, server.Tool)
	}
	if err := os.MkdirAll(filepath.Join(config.Root, "bin"), 0o700); err != nil {
		return "", err
	}
	lock, err := os.OpenFile(filepath.Join(config.Root, "install.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return "", err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return "", fmt.Errorf("%w: another language server install is running", ErrConflict)
	}
	dir := filepath.Join(config.Root, server.Language+"-"+server.Version)
	argv, env, built := []string{tool}, []string(nil), filepath.Join(dir, "bin", server.Server)
	switch server.Tool {
	case "go":
		argv = append(argv, "install", "golang.org/x/tools/gopls@"+server.Version)
		env = []string{"GOBIN=" + filepath.Join(dir, "bin"), "GOTOOLCHAIN=local"}
	case "uv":
		argv = append(argv, "tool", "install", "--force", "--no-python-downloads", "--python", config.Python,
			"basedpyright=="+server.Version, "--with", "nodejs-wheel-binaries=="+pythonNodeVersion)
		env = []string{"UV_TOOL_DIR=" + filepath.Join(dir, "tools"), "UV_TOOL_BIN_DIR=" + filepath.Join(dir, "bin")}
	case "npm":
		argv = append(argv, "install", "--prefix", dir, "--global=false", "--bin-links=true", "--ignore-scripts", "--no-audit", "--no-fund",
			"typescript-language-server@"+server.Version, "typescript@"+typeScriptVersion)
		built = filepath.Join(dir, "node_modules", ".bin", server.Server)
	}
	env = append(env, "GOOS="+runtime.GOOS, "GOARCH="+runtime.GOARCH)
	if _, err := os.Stat(filepath.Join(dir, ".complete")); err != nil || !executableFile(built) {
		if err := os.RemoveAll(dir); err != nil {
			return "", err
		}
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return "", err
		}
		cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
		cmd.Dir, cmd.Env = dir, append(withoutProviderSecrets(os.Environ()), env...)
		cmd.Stdout, cmd.Stderr = config.Output, config.Output
		if err := cmd.Run(); err != nil {
			return "", fmt.Errorf("%s: %w", strings.Join(argv, " "), err)
		}
		if !executableFile(built) {
			return "", fmt.Errorf("%s did not produce %s", strings.Join(argv, " "), built)
		}
		if err := os.WriteFile(filepath.Join(dir, ".complete"), []byte(server.Version+"\n"), 0o600); err != nil {
			return "", err
		}
	}
	link := filepath.Join(config.Root, "bin", server.Server)
	temporary := link + ".new"
	if err := os.Remove(temporary); err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if err := os.Symlink(built, temporary); err != nil {
		return "", err
	}
	return link, os.Rename(temporary, link)
}

func ManagedFind(root string) func(string) (string, error) {
	return ManagedFindIn(root, FindServer)
}

func ManagedFindIn(root string, then func(string) (string, error)) func(string) (string, error) {
	return func(name string) (string, error) {
		if path := filepath.Join(root, "bin", name); executableFile(path) {
			return path, nil
		}
		return then(name)
	}
}

func executableFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0
}

func withoutProviderSecrets(environ []string) []string {
	kept := make([]string, 0, len(environ))
	for _, entry := range environ {
		key, _, _ := strings.Cut(entry, "=")
		switch key {
		case "OPENAI_API_KEY", "ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN":
			continue
		}
		kept = append(kept, entry)
	}
	return kept
}
