package cli_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bivlabs/biv/internal/cli"
)

func TestAuthClaudeCodeSaysTheRouteAndTurnsItOnOnlyWithTheTerms(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	status := `{"installed":true,"executable":"/opt/claude/bin/claude","enabled":false,"signed_in":false,"terms_notice":"Claude runs only through your own Claude Code.","terms_url":"https://example.com/terms","sign_in":{"argv":["/opt/claude/bin/claude","auth","login"]}}`
	run := func(t *testing.T, missing bool, args ...string) (string, string, []string, error) {
		return runClaudeCode(t, status, missing, false, "", args...)
	}
	enabled := func(t *testing.T, out string) bool {
		t.Helper()
		var got struct {
			Enabled *bool `json:"enabled"`
		}
		if err := json.Unmarshal([]byte(out), &got); err != nil || got.Enabled == nil {
			t.Fatalf("not the status JSON: %q %v", out, err)
		}
		return *got.Enabled
	}
	out, _, posts, err := run(t, false, "status")
	if err != nil || enabled(t, out) || len(posts) != 0 {
		t.Fatalf("status: %v %q %v", err, out, posts)
	}
	out, errs, posts, err := run(t, false, "enable")
	if cli.ExitCode(err) != cli.ExitRefused || out != "" || len(posts) != 0 ||
		!strings.Contains(errs, "Claude runs only through your own Claude Code.\nhttps://example.com/terms\n") {
		t.Fatalf("enable without the terms: %v %q %q %v", err, out, errs, posts)
	}
	out, _, posts, err = run(t, false, "enable", "--accept-terms")
	if err != nil || !enabled(t, out) || !slices.Equal(posts, []string{`{"enabled":true,"accept_terms":true}`}) {
		t.Fatalf("enable --accept-terms: %v %q %v", err, out, posts)
	}
	out, _, posts, err = run(t, false, "disable")
	if err != nil || enabled(t, out) || !slices.Equal(posts, []string{`{"enabled":false}`}) {
		t.Fatalf("disable: %v %q %v", err, out, posts)
	}
	_, errs, _, err = run(t, true, "enable", "--accept-terms")
	if cli.ExitCode(err) != cli.ExitRefused || !strings.Contains(errs, "Claude Code is not installed: https://example.com/install") {
		t.Fatalf("not installed: %v %q", err, errs)
	}
	for _, args := range [][]string{{}, {"status", "x"}, {"disable", "x"}, {"enable", "x"}, {"switch"}} {
		if _, _, _, err := run(t, false, args...); cli.ExitCode(err) != cli.ExitUsage {
			t.Errorf("%q: %v", args, err)
		}
	}
}

func TestAuthClaudeCodeNamesTheTerminalsOwnWhereBivCoreFindsNone(t *testing.T) {
	status := `{"installed":true,"executable":"/opt/claude/bin/claude","enabled":false,"signed_in":false,"sign_in":{"argv":["/opt/claude/bin/claude"]}}`
	here := putTerminalClaude(t)
	plain := `{"enabled":true,"accept_terms":true}`
	named := `{"enabled":true,"accept_terms":true,"executable":"` + here + `"}`
	if _, errs, posts, err := runClaudeCode(t, status, true, false, "", "enable", "--accept-terms"); err != nil || errs != "" || !slices.Equal(posts, []string{plain, named}) {
		t.Fatalf("Biv Core found none: %v %q %v", err, errs, posts)
	}
	if _, _, posts, err := runClaudeCode(t, status, false, false, "", "enable", "--accept-terms"); err != nil || !slices.Equal(posts, []string{plain}) {
		t.Fatalf("Biv Core found its own: %v %v", err, posts)
	}
}

func putTerminalClaude(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	path := filepath.Join(dir, "claude")
	if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestAuthHelpListsClaudeCode(t *testing.T) {
	for _, args := range [][]string{{"auth", "-h"}, {"help"}, {"completion", "bash"}} {
		var out bytes.Buffer
		if err := cli.Run(bounded(t), args, cli.Streams{In: strings.NewReader(""), Out: &out, Err: io.Discard}); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out.String(), "claude-code") {
			t.Fatalf("%q does not list claude-code:\n%s", args, out.String())
		}
	}
}

func runClaudeCode(t *testing.T, status string, missing, stuck bool, token string, args ...string) (string, string, []string, error) {
	t.Helper()
	var posts []string
	h := newFeatureHarness(t, func(w http.ResponseWriter, r *http.Request) {
		if token != "" && r.URL.Path == "/v1/auth/claude-code" && r.Header.Get("Authorization") != "Bearer "+token {
			w.WriteHeader(http.StatusForbidden)
			sendJSON(t, w, `{"error":"management required"}`)
			return
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/auth/claude-code":
			if missing {
				sendJSON(t, w, `{"installed":false,"enabled":false,"signed_in":false,"install_url":"https://example.com/install"}`)
				return
			}
			sendJSON(t, w, status)
		case "POST /v1/auth/claude-code":
			body, _ := io.ReadAll(r.Body)
			posts = append(posts, string(body))
			if missing && !strings.Contains(string(body), `"executable"`) {
				w.WriteHeader(http.StatusConflict)
				sendJSON(t, w, `{"error":"Claude Code is not installed","code":"claude_code_not_installed"}`)
				return
			}
			on := strings.Contains(string(body), `"enabled":true`) && !stuck
			sendJSON(t, w, strings.Replace(status, `"enabled":false`, `"enabled":`+map[bool]string{true: "true", false: "false"}[on], 1))
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	flags := []string{"--core-socket", h.socket}
	if token != "" {
		file := filepath.Join(t.TempDir(), "management.json")
		data, _ := json.Marshal(map[string]any{"version": 1, "socket": h.socket, "token": token})
		if err := os.WriteFile(file, data, 0o600); err != nil {
			t.Fatal(err)
		}
		flags = append(flags, "--management-capability-file", file)
	}
	var out, errs bytes.Buffer
	err := cli.Run(bounded(t), append(append(flags, "auth", "claude-code"), args...), cli.Streams{In: strings.NewReader(""), Out: &out, Err: &errs})
	return out.String(), errs.String(), posts, err
}

func TestAuthClaudeCodeUsesTheManagementConnectionAndChecksTheChange(t *testing.T) {
	status := `{"installed":true,"executable":"/opt/claude/bin/claude","enabled":false,"signed_in":false,"terms_notice":"n","sign_in":{"argv":["/opt/claude/bin/claude"]}}`
	if _, _, _, err := runClaudeCode(t, status, false, false, "fixture-token", "status"); err != nil {
		t.Fatalf("status through the management connection: %v", err)
	}
	if _, _, posts, err := runClaudeCode(t, status, false, true, "", "enable", "--accept-terms"); err == nil || len(posts) != 1 {
		t.Fatalf("an engine that did not turn the route on: %v %v", err, posts)
	}
}
