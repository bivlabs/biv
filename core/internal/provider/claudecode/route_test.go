package claudecode_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/provider/anthropic"
	"github.com/bivlabs/biv/core/internal/provider/claudecode"
	"github.com/bivlabs/biv/core/internal/server"
	"github.com/bivlabs/biv/core/internal/testdata/activefixture"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
)

type noCredentials struct{}

func (noCredentials) Get(context.Context, provider.Name, provider.AuthMode) (provider.Credential, error) {
	return provider.Credential{}, errors.New("a stored credential was read")
}

func TestTheRouteIsSwitchedOnAndOffWhileTheRuntimeServes(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "ppsw")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	t.Setenv("PATH", t.TempDir())
	t.Setenv("PP_FAKE_CLAUDE", "plain")
	t.Setenv("PP_FAKE_LOG", filepath.Join(dir, "fake.json"))
	t.Setenv("GORACE", "atexit_sleep_ms=0")
	if err := control.Initialize(filepath.Join(dir, "control")); err != nil {
		t.Fatal(err)
	}
	store, err := control.Open(filepath.Join(dir, "control"))
	if err != nil {
		t.Fatal(err)
	}
	token, err := control.ReadOperatorToken(filepath.Join(dir, "control"))
	if err != nil {
		t.Fatal(err)
	}
	routeDir := filepath.Join(dir, "cc")
	settingsStore, err := claudecode.OpenSQL(t.Context(), storagecheck.ProfileDB(t, dir))
	storagecheck.OK(t, err)
	route, err := claudecode.OpenRouteWithStore(t.Context(), routeDir, []string{os.Args[0]}, settingsStore)
	if err != nil {
		t.Fatal(err)
	}
	engine, err := activefixture.New(t, t.Context(), core.Config{Directory: filepath.Join(dir, "core"), Control: store,
		Credentials: noCredentials{}, Backends: map[provider.Name]provider.Backend{provider.Anthropic: anthropic.New(nil)}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := errors.Join(engine.Close(), route.Close(), store.Close()); err != nil {
			t.Error(err)
		}
	})
	route.Serve(func(backend provider.Backend) { engine.SetOAuthBackend(provider.Anthropic, backend) })
	host := httptest.NewServer((&server.Server{Engine: engine, Control: store, ClaudeCode: route}).Handler())
	t.Cleanup(host.Close)
	call := func(method, path string, body any, want int) []byte {
		t.Helper()
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		request, err := http.NewRequestWithContext(t.Context(), method, host.URL+path, bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		request.Header.Set("Authorization", "Bearer "+token)
		response, err := host.Client().Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		var out bytes.Buffer
		if _, err := out.ReadFrom(response.Body); err != nil {
			t.Fatal(err)
		}
		if response.StatusCode != want {
			t.Fatalf("%s %s answered %d, want %d: %s", method, path, response.StatusCode, want, out.Bytes())
		}
		return out.Bytes()
	}
	features := func() []string {
		t.Helper()
		var info server.RuntimeInfo
		if err := json.Unmarshal(call(http.MethodGet, "/v1/capabilities", nil, http.StatusOK), &info); err != nil {
			t.Fatal(err)
		}
		return info.Features
	}
	var refusal struct {
		Code        string `json:"code"`
		TermsNotice string `json:"terms_notice"`
		TermsURL    string `json:"terms_url"`
		InstallURL  string `json:"install_url"`
	}
	refused := func(data []byte, code string) {
		t.Helper()
		refusal.Code = ""
		if err := json.Unmarshal(data, &refusal); err != nil || refusal.Code != code {
			t.Fatalf("refused with %s, want code %s: %v", data, code, err)
		}
	}
	workspace, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	run := func(id string) core.Request {
		t.Helper()
		request, err := core.ParseRequest(core.Request{RequestID: id, Provider: provider.Anthropic, Auth: provider.OAuth,
			Model: "claude-x", Prompt: "hello", Mode: "work", Workspace: workspace, MaxTokens: 100, MaxTurns: 2, Timeout: 30})
		if err != nil {
			t.Fatal(err)
		}
		return request
	}
	status := func(data []byte) claudecode.Status {
		t.Helper()
		var status claudecode.Status
		if err := json.Unmarshal(data, &status); err != nil {
			t.Fatal(err)
		}
		return status
	}

	if got := features(); !slices.Contains(got, server.ClaudeCodeSwitchFeature) || slices.Contains(got, server.ClaudeCodeRouteFeature) ||
		server.ClaudeCodeSwitchFeature != "runtime.claude-code-switch.v1" {
		t.Fatalf("with the route off the runtime advertised %v", got)
	}
	off := status(call(http.MethodGet, "/v1/auth/claude-code", nil, http.StatusOK))
	if off.Installed || off.Enabled || off.SignedIn || off.InstallURL != claudecode.InstallURL ||
		off.TermsNotice != claudecode.TermsNotice || off.TermsURL != claudecode.TermsURL {
		t.Fatalf("the route without Claude Code was reported as %+v", off)
	}
	refused(call(http.MethodPost, "/v1/runs", run("while-off"), http.StatusConflict), "claude_code_route_off")

	refused(call(http.MethodPost, "/v1/auth/claude-code", map[string]any{"enabled": true, "executable": os.Args[0]},
		http.StatusBadRequest), "claude_code_terms_required")
	if refusal.TermsNotice != claudecode.TermsNotice || refusal.TermsURL != claudecode.TermsURL {
		t.Fatalf("the refusal without the terms accepted did not carry them: %+v", refusal)
	}
	refused(call(http.MethodPost, "/v1/auth/claude-code", map[string]any{"enabled": true, "accept_terms": true},
		http.StatusConflict), "claude_code_not_installed")
	if refusal.InstallURL != claudecode.InstallURL {
		t.Fatalf("the refusal without Claude Code did not say where to get it: %+v", refusal)
	}
	if settings, err := settingsStore.Read(t.Context()); err != nil || settings.Enabled {
		t.Fatalf("a refused change was kept as %+v: %v", settings, err)
	}

	on := status(call(http.MethodPost, "/v1/auth/claude-code",
		map[string]any{"enabled": true, "executable": os.Args[0], "accept_terms": true}, http.StatusOK))
	executable, err := filepath.Abs(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	if !on.Enabled || !on.Installed || !on.SignedIn || on.Executable != executable || on.Version != "2.1.308 (Claude Code)" ||
		!slices.Equal(on.SignIn.Argv, []string{executable, "auth", "login"}) || len(on.SignIn.Env) != 1 ||
		on.SignIn.Env["CLAUDE_CONFIG_DIR"] != routeDir || on.SignInCommand != claudecode.SignInCommand(executable, routeDir) ||
		on.InstallURL != "" || on.TermsNotice != claudecode.TermsNotice {
		t.Fatalf("the route turned on was reported as %+v", on)
	}
	if settings, err := settingsStore.Read(t.Context()); err != nil || !settings.Enabled || settings.Executable != executable {
		t.Fatalf("turning the route on was kept as %+v: %v", settings, err)
	}
	if got := features(); !slices.Contains(got, server.ClaudeCodeRouteFeature) || !slices.Contains(got, server.ClaudeCodeSwitchFeature) {
		t.Fatalf("with the route on the runtime advertised %v", got)
	}
	var admitted core.Run
	if err := json.Unmarshal(call(http.MethodPost, "/v1/runs", run("while-on"), http.StatusAccepted), &admitted); err != nil {
		t.Fatal(err)
	}
	if final := finished(t, engine, admitted.ID); final.State != core.Completed {
		t.Fatalf("the run on the route ended %v: %s", final.State, final.Error)
	}
	var seen fakeLog
	if data, err := os.ReadFile(filepath.Join(dir, "fake.json")); err != nil || json.Unmarshal(data, &seen) != nil ||
		seen.ConfigDir != routeDir || !strings.Contains(seen.Prompt, "hello") {
		t.Fatalf("the run did not go through Claude Code in the route's folder: %+v %v", seen, err)
	}

	if off := status(call(http.MethodPost, "/v1/auth/claude-code", map[string]any{"enabled": false}, http.StatusOK)); off.Enabled {
		t.Fatalf("the route turned off was reported as %+v", off)
	}
	if settings, err := settingsStore.Read(t.Context()); err != nil || settings.Enabled {
		t.Fatalf("turning the route off was kept as %+v: %v", settings, err)
	}
	if got := features(); slices.Contains(got, server.ClaudeCodeRouteFeature) || !slices.Contains(got, server.ClaudeCodeSwitchFeature) {
		t.Fatalf("with the route off again the runtime advertised %v", got)
	}
	refused(call(http.MethodPost, "/v1/runs", run("off-again"), http.StatusConflict), "claude_code_route_off")

	other := filepath.Join(dir, "claude-other")
	if err := os.Symlink(executable, other); err != nil {
		t.Fatal(err)
	}
	if on := status(call(http.MethodPost, "/v1/auth/claude-code",
		map[string]any{"enabled": true, "executable": other, "accept_terms": true}, http.StatusOK)); !on.Enabled || on.Executable != other {
		t.Fatalf("the route turned on again was reported as %+v", on)
	}
	if err := json.Unmarshal(call(http.MethodPost, "/v1/runs", run("other-executable"), http.StatusAccepted), &admitted); err != nil {
		t.Fatal(err)
	}
	if final := finished(t, engine, admitted.ID); final.State != core.Completed {
		t.Fatalf("the run on the other executable ended %v: %s", final.State, final.Error)
	}
	if data, err := os.ReadFile(filepath.Join(dir, "fake.json")); err != nil || json.Unmarshal(data, &seen) != nil || seen.Exe != other {
		t.Fatalf("the run after the executable changed started %q: %v", seen.Exe, err)
	}
}

func finished(t *testing.T, engine *core.Engine, id core.RunID) core.Run {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	for {
		run, _, changed, err := engine.Snapshot(id, 0)
		if err != nil {
			t.Fatal(err)
		}
		if run.State != core.Running {
			return run
		}
		select {
		case <-changed:
		case <-ctx.Done():
			t.Fatal("the run did not end")
		}
	}
}

func TestEnablingNeedsTheTermsAcceptedAndAnInstalledClaudeCode(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	if _, err := claudecode.EnableSettings(claudecode.Settings{}, os.Args[0], false); !errors.Is(err, claudecode.ErrTermsNotAccepted) {
		t.Fatalf("the route was turned on without the terms accepted: %v", err)
	}
	for _, executable := range []string{"", filepath.Join(t.TempDir(), "claude"), t.TempDir()} {
		if _, err := claudecode.EnableSettings(claudecode.Settings{}, executable, true); !errors.Is(err, claudecode.ErrNotInstalled) {
			t.Fatalf("the route was turned on with %q: %v", executable, err)
		}
	}
	got, err := claudecode.EnableSettings(claudecode.Settings{}, os.Args[0], true)
	if want, _ := filepath.Abs(os.Args[0]); err != nil || got != (claudecode.Settings{Enabled: true, Executable: want}) {
		t.Fatalf("the route was turned on as %+v: %v", got, err)
	}
	if !strings.Contains(claudecode.TermsNotice, claudecode.TermsURL) {
		t.Fatal("the terms notice does not name the page it asks the owner to read")
	}
}

func TestRouteSettingsRoundTrip(t *testing.T) {
	want := claudecode.Settings{Enabled: true, Executable: "/opt/claude"}
	settings, err := claudecode.OpenSQL(t.Context(), storagecheck.ProfileDB(t, t.TempDir()))
	storagecheck.OK(t, err)
	if err := settings.Write(t.Context(), want); err != nil {
		t.Fatal(err)
	}
	if got, err := settings.Read(t.Context()); err != nil || got != want {
		t.Fatalf("the route setting was read back as %+v: %v", got, err)
	}
	empty, err := claudecode.OpenSQL(t.Context(), storagecheck.ProfileDB(t, t.TempDir()))
	storagecheck.OK(t, err)
	if none, err := empty.Read(t.Context()); err != nil || none.Enabled {
		t.Fatalf("a folder without a setting was read as %+v: %v", none, err)
	}
}
