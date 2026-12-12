package cli_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/bivlabs/biv/internal/cli"
	"github.com/bivlabs/biv/internal/protocol"
)

func submittedBrowser(t *testing.T, request map[string]json.RawMessage) (*protocol.BrowserPolicy, string) {
	t.Helper()
	var browser *protocol.BrowserPolicy
	var instructions string
	if raw, ok := request["browser"]; ok && json.Unmarshal(raw, &browser) != nil || json.Unmarshal(request["instructions"], &instructions) != nil {
		t.Fatalf("undecodable request: %s %s", request["browser"], request["instructions"])
	}
	return browser, instructions
}

func TestBrowserDefaultsFollowTheEngineFeatures(t *testing.T) {
	for _, tc := range []struct {
		name  string
		args  []string
		modes []string
		tool  string
	}{
		{"plan", []string{"plan"}, []string{"search", "fresh"}, "browser_snapshot"},
		{"build with exec", []string{"run"}, []string{"search", "fresh", "local", "dev"}, "browser_act"},
		{"build without exec", []string{"run", "--allow-exec=false"}, []string{"search", "fresh", "local"}, "browser_screenshot"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			core := completedCore()
			args := append(tc.args, "--provider", "openai", "--auth", "oauth", "--model", "m",
				"--prompt", "check the page", "--workspace", "/core/work", "--code-map=false", "--detach")
			if _, err := core.serve(t).run(bounded(t), args...); err != nil {
				t.Fatal(err)
			}
			core.mu.Lock()
			defer core.mu.Unlock()
			browser, instructions := submittedBrowser(t, core.requests[0])
			if browser == nil || !slices.Equal(browser.Modes, tc.modes) || !strings.Contains(instructions, tc.tool) {
				t.Fatalf("browser %+v (policy names %s: %v), want modes %v", browser, tc.tool, strings.Contains(instructions, tc.tool), tc.modes)
			}
		})
	}
}

func TestBrowserDevNeedsBuildWithExec(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		exit int
	}{
		{"plan", []string{"plan"}, cli.ExitUsage},
		{"plan asking for exec", []string{"plan", "--allow-exec"}, cli.ExitUsage},
		{"build without exec", []string{"run", "--allow-exec=false"}, cli.ExitUsage},
		{"build with exec", []string{"run"}, cli.ExitCompleted},
	} {
		t.Run(tc.name, func(t *testing.T) {
			core := completedCore()
			args := append(tc.args, "--provider", "openai", "--auth", "oauth", "--model", "m", "--prompt", "check the app",
				"--workspace", "/core/work", "--browser", "dev", "--browser-limit", "12", "--detach")
			_, err := core.serve(t).run(bounded(t), args...)
			if got := cli.ExitCode(err); got != tc.exit {
				t.Fatalf("exit %d, want %d: %v", got, tc.exit, err)
			}
			core.mu.Lock()
			defer core.mu.Unlock()
			if tc.exit == cli.ExitUsage && !strings.Contains(err.Error(), "--browser dev") {
				t.Fatalf("the usage error does not name --browser dev: %v", err)
			}
			if tc.exit != cli.ExitCompleted {
				if len(core.requests) != 0 {
					t.Fatalf("a refused dev selection reached the core: %v", core.requests)
				}
				return
			}
			browser, instructions := submittedBrowser(t, core.requests[0])
			if browser == nil || !slices.Equal(browser.Modes, []string{"dev"}) || browser.MaxReads != 12 ||
				!strings.Contains(instructions, "browser_act") {
				t.Fatalf("explicit dev selection changed: %+v", browser)
			}
		})
	}
}

func TestBrowserFlagsTransmitExplicitFreshOnlySelection(t *testing.T) {
	h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/runs" || r.Method != http.MethodPost {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL)
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		policy := body["browser"].(map[string]any)
		modes := policy["modes"].([]any)
		if len(modes) != 2 || modes[0] != "search" || modes[1] != "fresh" ||
			policy["caller"] != "plan" || policy["max_reads"] != float64(4) ||
			policy["priority"] != "interactive" || policy["profile"] != nil ||
			body["allow_write"] != false || body["allow_exec"] != false {
			t.Errorf("browser policy/grants changed: %+v", body)
		}
		sendJSON(t, w, `{"id":"browser","session_id":"browser","state":"running","sequence":1}`)
	})
	_, err := h.run(bounded(t), "plan", "--provider", "openai", "--auth", "oauth",
		"--model", "fixture", "--prompt", "research", "--workspace", t.TempDir(),
		"--browser", "search", "--browser", "fresh", "--browser-caller", "plan",
		"--browser-limit", "4", "--allow-exec=false", "--detach")
	if err != nil {
		t.Fatal(err)
	}
}

func TestLocalBrowserFlagKeepsCommandAndWriteGrantsDisabled(t *testing.T) {
	h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			AllowWrite bool `json:"allow_write"`
			AllowExec  bool `json:"allow_exec"`
			Browser    struct {
				Modes   []string `json:"modes"`
				Profile string   `json:"profile"`
			} `json:"browser"`
		}
		if r.Method != http.MethodPost || r.URL.Path != "/v1/runs" ||
			json.NewDecoder(r.Body).Decode(&body) != nil || body.AllowWrite || body.AllowExec ||
			len(body.Browser.Modes) != 1 || body.Browser.Modes[0] != "local" || body.Browser.Profile != "" {
			t.Errorf("local observation changed admission: %+v", body)
		}
		sendJSON(t, w, `{"id":"local","session_id":"local","state":"running","sequence":1}`)
	})
	_, err := h.run(bounded(t), "plan", "--provider", "openai", "--auth", "oauth",
		"--model", "fixture", "--prompt", "inspect report", "--workspace", t.TempDir(),
		"--browser", "local", "--allow-exec=false", "--detach")
	if err != nil {
		t.Fatal(err)
	}
}
