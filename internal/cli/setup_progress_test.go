package cli_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bivlabs/biv/internal/cli"
)

func talkRows(out string) []string {
	_, rows := cli.SetupSaid("en", out)
	return rows
}

func talkHome(t *testing.T, lang string) setupHome {
	t.Helper()
	h := newSetupHome(t)
	for key, value := range map[string]string{"BIV_INSTALL_LANG": lang, "BIV_SETUP_FROM_INSTALLER": "", "SHELL": "/bin/zsh",
		"ZDOTDIR": "", "BIV_TEST_PYTHON": "missing", "TERM": "xterm-256color", "NO_COLOR": ""} {
		t.Setenv(key, value)
	}
	serveSetupEngine(t, filepath.Join(h.data, "core.sock"), "missing")
	codeChecksProject(t, h, "go.mod")
	return h
}

func talkSetup(t *testing.T, lang string, args ...string) (out, errs string) {
	t.Helper()
	return talkSetupIn(t, talkHome(t, lang), args...)
}

func talkSetupIn(t *testing.T, h setupHome, args ...string) (out, errs string) {
	t.Helper()
	var o, e bytes.Buffer
	_ = cli.SetupWithLoginStart(codeChecksBounded(t), append([]string{"--biv-core", h.bivCore, "--no-input"}, args...),
		cli.Streams{In: strings.NewReader(""), Out: &o, Err: &e}, h.data, &cli.LoginStartFake{State: "off"})
	return o.String(), e.String()
}

func TestSetupSaysEachStepOnceInOrder(t *testing.T) {
	want := []string{"title", "core", "skills", "git", "claude-code-missing", "apps", "deps-fetching", "deps-downloaded", "python-fetching", "python-ready", "code-checks-before",
		"code-checks-installed", "hints-added", "login-on"}
	for _, lang := range []string{"en", "ko"} {
		t.Run(lang, func(t *testing.T) {
			out, errs := talkSetup(t, lang)
			steps, rows := cli.SetupSaid(lang, out)
			lines := strings.Split(out, "\n")
			first := slices.Index(lines, rows[0])
			if !slices.Equal(steps, want) || errs != "" || rows[len(rows)-1] != "biv setup --sign-in" || lines[first-1] != "" ||
				strings.Contains(out, "\n\n\n") || strings.ContainsAny(out, "\x1b\r") {
				t.Fatalf("steps %q rows %q errs %q:\n%s", steps, rows, errs, out)
			}
			t.Logf("%s:\n%s", lang, out)
		})
	}
}

func TestSetupAfterTheInstallerHasNoTitle(t *testing.T) {
	h := newSetupHome(t)
	t.Setenv("BIV_SETUP_FROM_INSTALLER", "1")
	serveSetupEngine(t, filepath.Join(h.data, "core.sock"), "missing")
	var out bytes.Buffer
	_ = cli.RunSetup(bounded(t), []string{"setup", "--data-dir", h.data, "--no-input", "--biv-core", h.bivCore},
		cli.Streams{In: strings.NewReader(""), Out: &out, Err: &out})
	if steps, _ := cli.SetupSaid("en", out.String()); len(steps) == 0 || steps[0] != "core" || strings.HasPrefix(out.String(), "\n") {
		t.Fatalf("%q:\n%s", steps, out.String())
	}
}

func TestSetupJSONPrintsOnlyTheReceipt(t *testing.T) {
	out, errs := talkSetup(t, "en", "--json")
	if !json.Valid([]byte(out)) || !strings.HasPrefix(out, "{") || errs != "" {
		t.Fatalf("stdout %q stderr %q", out, errs)
	}
	if r := readSetupResult(t, out); r.Details["login_start"] != "on" || r.Details["shell_hints"] != "added" ||
		r.Components["python"].State != "ready" || r.Components["code-checks"].State != "ready" {
		t.Fatal("the steps did not run", r)
	}
}

func TestSetupSaysWhetherItDownloadedTheBrowserAndRunners(t *testing.T) {
	deps := func(steps []string) []string {
		return slices.DeleteFunc(slices.Clone(steps), func(id string) bool { return !strings.HasPrefix(id, "deps-") })
	}
	h := talkHome(t, "en")
	for _, want := range [][]string{{"deps-fetching", "deps-downloaded"}, {"deps-here"}} {
		out, _ := talkSetupIn(t, h)
		if steps, _ := cli.SetupSaid("en", out); !slices.Equal(deps(steps), want) {
			t.Fatalf("want %q, said %q:\n%s", want, steps, out)
		}
	}
	for _, tc := range []struct {
		env  string
		want []string
	}{
		{"BIV_TEST_DEPS_FAIL", []string{"deps-fetching"}},
		{"BIV_TEST_DEPS_CHECK", []string{"deps-downloaded"}},
	} {
		h := talkHome(t, "en")
		t.Setenv(tc.env, "fail")
		out, _ := talkSetupIn(t, h)
		steps, rows := cli.SetupSaid("en", out)
		if !slices.Equal(deps(steps), tc.want) {
			t.Fatalf("%s: want %q, said %q:\n%s", tc.env, tc.want, steps, out)
		}
		if tc.env == "BIV_TEST_DEPS_CHECK" && (len(rows) != 2 || rows[1] != "biv setup --sign-in") {
			t.Fatalf("an unread check changed what setup asks for: %q", rows)
		}
		t.Setenv(tc.env, "")
	}
}

func talkFakeDeps(dir string, args []string) (code int, ok bool) {
	fetched := filepath.Join(dir, "deps-fetched")
	_, err := os.Stat(fetched)
	state := map[string]string{"browser": "ready", "uv": "ready", "bun": "ready"}
	switch {
	case slices.Equal(args, []string{"deps", "fetch", "--json", "--check"}):
		if os.Getenv("BIV_TEST_DEPS_CHECK") == "fail" {
			return 2, true
		}
		if err != nil {
			state = map[string]string{"browser": "missing", "uv": "missing", "bun": "missing"}
		}
	case slices.Equal(args, []string{"deps", "fetch", "--json"}):
		if err != nil {
			if os.WriteFile(fetched, nil, 0o600) != nil {
				return 2, true
			}
			state["downloaded"] = "browser,bun,uv"
		}
		if os.Getenv("BIV_TEST_DEPS_FAIL") != "" {
			state["uv"], state["downloaded"], code = "unavailable", "browser,bun", 1
		}
	default:
		return 0, false
	}
	if json.NewEncoder(os.Stdout).Encode(state) != nil {
		return 2, true
	}
	return code, true
}
