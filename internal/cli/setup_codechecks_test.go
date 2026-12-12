package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/internal/cli"
)

func fakeCodeChecks(dir string, args []string) (code int, ok bool) {
	if len(args) < 2 || args[0] != "lsp" || args[1] != "install" {
		return 0, false
	}
	file, err := os.OpenFile(filepath.Join(dir, "code-check-calls"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return 1, true
	}
	fmt.Fprintln(file, strings.Join(args[2:], " "))
	file.Close()
	mode := os.Getenv("BIV_TEST_CODE_CHECKS")
	if mode == "old" {
		fmt.Fprintln(os.Stderr, "biv-core: usage")
		return 2, true
	}
	initial := map[string]string{}
	for _, pair := range strings.Fields(mode) {
		language, state, _ := strings.Cut(pair, "=")
		initial[language] = state
	}
	check := len(args) > 3 && args[3] == "--check"
	languages := args[3:]
	if check {
		languages = args[4:]
	}
	states := map[string]string{}
	for _, language := range languages {
		marker := filepath.Join(dir, "code-check-"+language)
		_, err := os.Stat(marker)
		switch {
		case err == nil:
			states[language] = "ready"
		case initial[language] != "":
			states[language] = initial[language]
		case check:
			states[language] = "missing"
		case os.Getenv("BIV_TEST_CODE_CHECKS_FAIL") != "":
			states[language], code = "failed", 1
		default:
			if os.WriteFile(marker, nil, 0o600) != nil {
				return 1, true
			}
			states[language] = "installed"
		}
	}
	if json.NewEncoder(os.Stdout).Encode(states) != nil {
		return 1, true
	}
	return code, true
}

func codeChecksProject(t *testing.T, h setupHome, files ...string) {
	t.Helper()
	project := filepath.Join(h.dir, "project")
	if err := os.Mkdir(project, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range files {
		var err error
		switch link, target, isLink := strings.Cut(name, "->"); {
		case isLink:
			err = os.Symlink(target, filepath.Join(project, link))
		case strings.HasSuffix(name, "/"):
			err = os.Mkdir(filepath.Join(project, name), 0o700)
		default:
			err = os.WriteFile(filepath.Join(project, name), nil, 0o600)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(project)
}

func codeChecksBounded(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	t.Cleanup(cancel)
	return ctx
}

func codeChecksSetup(t *testing.T, h setupHome) (setupResult, error) {
	t.Helper()
	var out bytes.Buffer
	err := cli.RunSetup(codeChecksBounded(t), []string{"setup", "--data-dir", h.data, "--no-input", "--json", "--biv-core", h.bivCore},
		cli.Streams{In: strings.NewReader(""), Out: &out, Err: &out})
	return readSetupResult(t, out.String()), err
}

func TestSetupCodeChecksRow(t *testing.T) {
	baseline := func(t *testing.T) (setupResult, error) {
		h := newSetupHome(t)
		serveSetupEngine(t, filepath.Join(h.data, "core.sock"), "missing")
		codeChecksProject(t, h)
		return codeChecksSetup(t, h)
	}
	plain, plainErr := baseline(t)
	for _, tc := range []struct {
		name, env, python, state, details, pythonLine string
		files, calls                                  []string
		fail                                          bool
	}{
		{name: "go", files: []string{"go.mod"}, state: "ready", details: "go=installed",
			calls: []string{"--json --check go", "--json go"}},
		{name: "python with a Python", files: []string{"pyproject.toml"}, state: "ready", details: "python=installed",
			pythonLine: "checker_and_python", calls: []string{"--json --check python", "--json python"}},
		{name: "python with Biv's own", python: "missing", files: []string{"pyproject.toml"}, state: "ready",
			details: "python=installed", pythonLine: "checker", calls: []string{"--json --check python", "--json python"}},
		{name: "python without a Python", python: "fail", files: []string{"requirements.txt"}, state: "unsupported",
			details: "python=needs_tool"},
		{name: "several", env: "typescript=needs_tool rust=not_managed swift=not_managed", files: []string{"go.mod", "package.json", "Cargo.toml", "Package.swift"},
			state: "unsupported", details: "go=installed typescript=needs_tool rust=not_managed swift=not_managed",
			calls: []string{"--json --check go typescript rust swift", "--json go"}},
		{name: "failed", fail: true, files: []string{"go.mod"}, state: "unavailable", details: "go=failed",
			calls: []string{"--json --check go", "--json go"}},
		{name: "an earlier engine", env: "old", files: []string{"go.mod"}, state: "unchecked", calls: []string{"--json --check go"}},
		{name: "no project", state: "not_needed"},
		{name: "markers that are not files", files: []string{"go.mod->/etc/hosts", "Cargo.toml/"}, state: "not_needed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("BIV_TEST_CODE_CHECKS", tc.env)
			t.Setenv("BIV_TEST_PYTHON", tc.python)
			if tc.fail {
				t.Setenv("BIV_TEST_CODE_CHECKS_FAIL", "1")
			}
			h := newSetupHome(t)
			serveSetupEngine(t, filepath.Join(h.data, "core.sock"), "missing")
			codeChecksProject(t, h, tc.files...)
			r, err := codeChecksSetup(t, h)
			if c := r.Components["code-checks"]; c.State != tc.state || c.Repair != "" {
				t.Fatalf("code-checks row %+v", c)
			}
			if tc.env == "old" && r.Details["code_checks"] == "" || tc.env != "old" && r.Details["code_checks"] != tc.details {
				t.Fatalf("details %q", r.Details["code_checks"])
			}
			if tc.python == "" && (r.Next != plain.Next || (err == nil) != (plainErr == nil)) {
				t.Fatalf("next %q (%v), without a project %q (%v)", r.Next, err, plain.Next, plainErr)
			}
			if calls := h.calls(t, "code-check-calls"); !slices.Equal(calls, tc.calls) {
				t.Fatal(calls)
			}
			if r.Details["code_checks_python"] != tc.pythonLine {
				t.Fatalf("python line %q", r.Details["code_checks_python"])
			}
		})
	}
}

func TestSetupCodeChecksIgnoresTheHomeFolder(t *testing.T) {
	h := newSetupHome(t)
	serveSetupEngine(t, filepath.Join(h.data, "core.sock"), "missing")
	if err := os.WriteFile(filepath.Join(h.dir, "go.mod"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(h.dir)
	r, _ := codeChecksSetup(t, h)
	if r.Components["code-checks"].State != "not_needed" || h.calls(t, "code-check-calls") != nil {
		t.Fatal(r.Components["code-checks"], h.calls(t, "code-check-calls"))
	}
}

type codeChecksLines struct {
	h       setupHome
	t       *testing.T
	out     bytes.Buffer
	said    int
	callsAt []string
}

func (w *codeChecksLines) Write(p []byte) (int, error) {
	w.out.Write(p)
	line := strings.TrimSuffix(string(p), "\n")
	if strings.HasSuffix(line, cli.CodeChecksLine("en", "before", "go")) || strings.HasSuffix(line, cli.CodeChecksLine("ko", "before", "go")) {
		w.said++
		w.callsAt = w.h.calls(w.t, "code-check-calls")
	}
	return len(p), nil
}

func TestSetupCodeChecksSaysBeforeDownloadingAndNothingTheSecondTime(t *testing.T) {
	h := newSetupHome(t)
	serveSetupEngine(t, filepath.Join(h.data, "core.sock"), "missing")
	codeChecksProject(t, h, "go.mod")
	text := []string{"setup", "--data-dir", h.data, "--no-input", "--biv-core", h.bivCore}
	first := &codeChecksLines{h: h, t: t}
	_ = cli.RunSetup(codeChecksBounded(t), text, cli.Streams{In: strings.NewReader(""), Out: first, Err: first})
	if first.said != 1 || !slices.Equal(first.callsAt, []string{"--json --check go"}) ||
		!slices.Equal(h.calls(t, "code-check-calls"), []string{"--json --check go", "--json go"}) {
		t.Fatalf("said %d times with calls %v before it, calls %v:\n%s", first.said, first.callsAt,
			h.calls(t, "code-check-calls"), first.out.String())
	}
	second := &codeChecksLines{h: h, t: t}
	_ = cli.RunSetup(codeChecksBounded(t), text, cli.Streams{In: strings.NewReader(""), Out: second, Err: second})
	if calls := h.calls(t, "code-check-calls"); !slices.Equal(calls, []string{"--json --check go", "--json go", "--json --check go"}) {
		t.Fatal(calls)
	}
	for _, lang := range []string{"en", "ko"} {
		for _, state := range []string{"before", "installed", "failed", "needs_tool"} {
			if line := cli.CodeChecksLine(lang, state, "go"); strings.Contains(second.out.String(), line) {
				t.Fatalf("the second setup said %q", line)
			}
		}
	}
}
