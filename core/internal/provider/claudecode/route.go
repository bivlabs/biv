package claudecode

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"

	"github.com/bivlabs/biv/core/internal/provider"
)

const (
	TermsNotice = "Claude subscription runs through your own Claude Code. Anthropic's terms say Claude Free, Pro and Max sign-in is meant only for Claude Code and Claude.ai, and that using it in any other product, tool or service, including the Agent SDK, is not permitted. Read https://code.claude.com/docs/en/legal-and-compliance before enabling. Biv Core never reads or stores your Claude token."
	TermsURL    = "https://code.claude.com/docs/en/legal-and-compliance"
	InstallURL  = "https://code.claude.com/docs/en/setup"
)

var (
	ErrTermsNotAccepted = errors.New("turning the Claude Code route on needs the terms notice accepted")
	ErrNotInstalled     = provider.ErrClaudeCodeNotInstalled
)

type SignIn struct {
	Argv []string          `json:"argv"`
	Env  map[string]string `json:"env"`
}

type Status struct {
	BindingID     string `json:"-"`
	AccountLabel  string `json:"-"`
	Installed     bool   `json:"installed"`
	Executable    string `json:"executable,omitempty"`
	Version       string `json:"version,omitempty"`
	Enabled       bool   `json:"enabled"`
	SignedIn      bool   `json:"signed_in"`
	Directory     string `json:"directory"`
	SignInCommand string `json:"sign_in_command"`
	SignIn        SignIn `json:"sign_in"`
	TermsNotice   string `json:"terms_notice"`
	TermsURL      string `json:"terms_url"`
	InstallURL    string `json:"install_url,omitempty"`
}

func Inspect(ctx context.Context, directory string, settings Settings) Status {
	executable := settings.Executable
	if executable == "" {
		executable, _ = exec.LookPath("claude")
	}
	status := Status{Enabled: settings.Enabled, Executable: executable, Directory: directory,
		TermsNotice: TermsNotice, TermsURL: TermsURL}
	if installed(executable) {
		status.Installed = true
		if out, err := exec.CommandContext(ctx, executable, "--version").Output(); err == nil {
			status.Version, _, _ = strings.Cut(strings.TrimSpace(string(out)), "\n")
		}
		binding, label, err := login(ctx, executable, directory)
		status.BindingID, status.AccountLabel, status.SignedIn = binding, label, err == nil
	} else {
		status.InstallURL = InstallURL
	}
	command := cmp.Or(executable, "claude")
	status.SignInCommand = SignInCommand(command, directory)
	status.SignIn = SignIn{Argv: []string{command, "auth", "login"}, Env: map[string]string{"CLAUDE_CONFIG_DIR": directory}}
	return status
}

func installed(executable string) bool {
	info, err := os.Stat(executable)
	return executable != "" && err == nil && !info.IsDir()
}

func EnableSettings(settings Settings, executable string, acceptTerms bool) (Settings, error) {
	if !acceptTerms {
		return settings, ErrTermsNotAccepted
	}
	path := cmp.Or(executable, settings.Executable)
	if path == "" {
		found, err := exec.LookPath("claude")
		if err != nil {
			return settings, fmt.Errorf("%w: %w", ErrNotInstalled, err)
		}
		path = found
	}
	path, err := filepath.Abs(path)
	if err != nil {
		return settings, err
	}
	if !installed(path) {
		return settings, ErrNotInstalled
	}
	return Settings{Enabled: true, Executable: path}, nil
}

type Route struct {
	mu        sync.Mutex
	directory string
	bridge    []string
	apply     func(provider.Backend)
	store     SettingsStore
	settings  Settings
	client    *Client
	changed   chan struct{}
}

func OpenRouteWithStore(ctx context.Context, directory string, bridge []string, store SettingsStore) (*Route, error) {
	settings, err := store.Read(ctx)
	if err != nil {
		return nil, err
	}
	r := &Route{directory: directory, bridge: bridge, store: store, settings: settings}
	if err := r.switchLocked(ctx, settings); err != nil {
		return nil, err
	}
	return r, nil
}

func (r *Route) Serve(apply func(provider.Backend)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.apply = apply
	apply(r.backendLocked())
}

func (r *Route) backendLocked() provider.Backend {
	if !r.settings.Enabled || r.client == nil {
		return nil
	}
	return r.client
}

func (r *Route) Login() provider.OwnLogin {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.settings.Enabled || r.client == nil {
		return nil
	}
	return r.client
}

func (r *Route) Status(ctx context.Context) Status {
	r.mu.Lock()
	settings := r.settings
	r.mu.Unlock()
	return Inspect(ctx, r.directory, settings)
}

func (r *Route) Changed() <-chan struct{} {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.changed == nil {
		r.changed = make(chan struct{})
	}
	return r.changed
}

func (r *Route) Enable(ctx context.Context, executable string, acceptTerms bool) (Status, error) {
	r.mu.Lock()
	settings, err := EnableSettings(r.settings, executable, acceptTerms)
	if err == nil {
		err = r.switchLocked(ctx, settings)
	}
	r.mu.Unlock()
	if err != nil {
		return Status{}, err
	}
	return r.Status(ctx), nil
}

func (r *Route) Disable(ctx context.Context) (Status, error) {
	r.mu.Lock()
	settings := r.settings
	settings.Enabled = false
	err := r.switchLocked(ctx, settings)
	r.mu.Unlock()
	if err != nil {
		return Status{}, err
	}
	return r.Status(ctx), nil
}

func (r *Route) switchLocked(ctx context.Context, settings Settings) error {
	if settings.Enabled {
		if r.client == nil {
			client, err := New(Config{Executable: settings.Executable, Directory: r.directory, Bridge: r.bridge})
			if err != nil {
				return fmt.Errorf("start the Claude Code route: %w", err)
			}
			r.client = client
		}
		r.client.setExecutable(settings.Executable)
	}
	if settings != r.settings {
		if err := r.store.Write(ctx, settings); err != nil {
			return err
		}
		if r.changed != nil {
			close(r.changed)
			r.changed = nil
		}
	}
	r.settings = settings
	if r.apply != nil {
		r.apply(r.backendLocked())
	}
	return nil
}

func (r *Route) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.client == nil {
		return nil
	}
	return r.client.Close()
}
