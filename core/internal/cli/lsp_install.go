package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/bivlabs/biv/core/internal/ext/runtimes"
	"github.com/bivlabs/biv/core/internal/lsp"
)

var lspSetupServers = map[string]string{"go": "gopls", "python": "basedpyright-langserver",
	"typescript": "typescript-language-server", "rust": "rust-analyzer", "c": "clangd", "swift": "sourcekit-lsp"}

type lspTools struct {
	find    func(name string) (string, error)
	pinned  func(ctx context.Context, name string) (string, error)
	version func(ctx context.Context, tool string) (string, error)
}

func lspInstall(ctx context.Context, dir string, args []string, out, progress io.Writer) error {
	runners, err := runtimes.New(dir)
	if err != nil {
		return err
	}
	return lspInstallWith(ctx, dir, args, out, progress, lspTools{find: lsp.FindServer, version: lspGoVersion,
		pinned: func(ctx context.Context, name string) (string, error) {
			path, _, err := runners.Repair(ctx, name)
			return path, err
		}})
}

func lspInstallWith(ctx context.Context, dir string, args []string, out, progress io.Writer, tools lspTools) error {
	structured := len(args) >= 2 && args[0] == "--json"
	if !structured && (len(args) != 1 || strings.HasPrefix(args[0], "-")) {
		return errUsage
	}
	check := structured && args[1] == "--check"
	languages := args[1:]
	if check {
		languages = args[2:]
	}
	for i, language := range languages {
		if _, ok := lspSetupServers[language]; structured && (!ok || slices.Contains(languages[:i], language)) {
			return errUsage
		}
	}
	if structured && len(languages) == 0 {
		return errUsage
	}
	root := filepath.Join(dir, "language-servers")
	if !structured {
		link, err := lspInstallOne(ctx, root, tools, args[0], progress)
		if err != nil {
			return err
		}
		return json.NewEncoder(out).Encode(map[string]string{"language": args[0], "server": link})
	}
	states := make(map[string]string, len(languages))
	var errs []error
	for _, language := range languages {
		state := lspState(ctx, root, tools, language)
		if state == "missing" && !check {
			state = "installed"
			if _, err := lspInstallOne(ctx, root, tools, language, progress); err != nil {
				state, errs = "failed", append(errs, fmt.Errorf("%s: %w", language, err))
			}
		}
		states[language] = state
	}
	return errors.Join(errors.Join(errs...), json.NewEncoder(out).Encode(states))
}

func lspState(ctx context.Context, root string, tools lspTools, language string) string {
	if _, err := lsp.ManagedFindIn(root, tools.find)(lspSetupServers[language]); err == nil {
		return "ready"
	}
	i := slices.IndexFunc(lsp.ManagedServers, func(m lsp.ManagedServer) bool { return m.Language == language })
	if i < 0 {
		return "not_managed"
	}
	server := lsp.ManagedServers[i]
	if server.Tool == "uv" {
		if _, ok := runtimes.PinnedPython(); !ok {
			return "needs_tool"
		}
		return "missing"
	}
	tool, err := tools.find(server.Tool)
	if err != nil {
		return "needs_tool"
	}
	if server.ToolVersion != "" {
		if have, err := tools.version(ctx, tool); err == nil && !lspVersionAtLeast(have, server.ToolVersion) {
			return "needs_tool"
		}
	}
	return "missing"
}

func lspInstallOne(ctx context.Context, root string, tools lspTools, language string, progress io.Writer) (string, error) {
	config := lsp.InstallConfig{Root: root, Output: progress, Find: func(name string) (string, error) {
		if name == "uv" {
			return tools.pinned(ctx, "uv")
		}
		return tools.find(name)
	}}
	if language == "python" {
		python, err := tools.pinned(ctx, "python")
		if err != nil {
			return "", fmt.Errorf("%w: Biv's own Python: %w", lsp.ErrUnavailable, err)
		}
		config.Python = python
	}
	return lsp.Install(ctx, config, language)
}

func lspGoVersion(ctx context.Context, tool string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, tool, "env", "GOVERSION")
	cmd.Dir, cmd.Env = "/", append(os.Environ(), "GOTOOLCHAIN=local")
	out, err := cmd.Output()
	return strings.TrimSpace(string(out)), err
}

func lspVersionAtLeast(have, want string) bool {
	had, wanted := strings.Split(strings.TrimPrefix(have, "go"), "."), strings.Split(want, ".")
	for i, part := range wanted {
		w, _ := strconv.Atoi(part)
		h := 0
		if i < len(had) {
			digits := strings.IndexFunc(had[i], func(r rune) bool { return r < '0' || r > '9' })
			if digits < 0 {
				digits = len(had[i])
			}
			n, err := strconv.Atoi(had[i][:digits])
			if err != nil {
				return true
			}
			h = n
		}
		if h != w {
			return h > w
		}
	}
	return true
}
