package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/bivlabs/biv/core/internal/cli"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/provider/claudecode"
)

type claudeCodeReport struct {
	claudecode.Status
	Note string `json:"note"`
}

func claudeCodeCommand(t *testing.T, directory string, args ...string) (claudeCodeReport, string, error) {
	t.Helper()
	var out, stderr bytes.Buffer
	err := cli.Run(t.Context(), append([]string{"--data-dir", directory, "claude-code"}, args...),
		cli.Streams{In: strings.NewReader(""), Out: &out, Err: &stderr})
	var report claudeCodeReport
	if err == nil {
		if decodeErr := json.Unmarshal(out.Bytes(), &report); decodeErr != nil {
			t.Fatalf("claude-code printed %q: %v", out.Bytes(), decodeErr)
		}
	}
	return report, stderr.String(), err
}

func fakeClaudeCode(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "claude")
	if err := os.WriteFile(path, []byte("#!/bin/sh\necho '2.1.308 (Claude Code)'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestClaudeCodeEnableShowsTheTermsAndNeedsThemAccepted(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	directory := t.TempDir()
	executable := fakeClaudeCode(t)
	_, stderr, err := claudeCodeCommand(t, directory, "enable", executable)
	if !errors.Is(err, claudecode.ErrTermsNotAccepted) || !strings.Contains(stderr, claudecode.TermsNotice) {
		t.Fatalf("enable without --accept-terms ended with %v and showed %q", err, stderr)
	}
	if settings, _, err := claudeCodeCommand(t, directory, "status"); err != nil || settings.Enabled {
		t.Fatalf("enable without --accept-terms kept %+v: %v", settings, err)
	}
	report, stderr, err := claudeCodeCommand(t, directory, "enable", "--accept-terms", executable)
	if err != nil || !strings.Contains(stderr, claudecode.TermsNotice) || !report.Enabled || !report.Installed ||
		report.Executable != executable || report.Version != "2.1.308 (Claude Code)" || report.TermsNotice != claudecode.TermsNotice ||
		!strings.Contains(report.Note, "next starts") {
		t.Fatalf("enable --accept-terms ended with %v, showed %q and reported %+v", err, stderr, report)
	}
	if settings, _, err := claudeCodeCommand(t, directory, "status"); err != nil || !settings.Enabled || settings.Executable != executable {
		t.Fatalf("enable --accept-terms kept %+v: %v", settings, err)
	}
	legacy := filepath.Join(directory, claudecode.ProfileFile)
	if _, err := os.Lstat(legacy); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("offline enable wrote a file setting", err)
	}
	storagecheck.OK(t, os.MkdirAll(filepath.Dir(legacy), 0700))
	original := []byte("ignored legacy setting")
	storagecheck.OK(t, os.WriteFile(legacy, original, 0600))
	if report, _, err := claudeCodeCommand(t, directory, "disable"); err != nil || report.Enabled {
		t.Fatalf("disable reported %+v: %v", report, err)
	}
	unchanged, err := os.ReadFile(legacy)
	storagecheck.OK(t, err)
	if !bytes.Equal(original, unchanged) {
		t.Fatal("offline disable overwrote the legacy setting")
	}
	for _, args := range [][]string{{"enable", "--accept", executable}, {"enable", "--accept-terms", executable, executable}, {"disable", "now"}} {
		if _, _, err := claudeCodeCommand(t, directory, args...); err == nil {
			t.Fatalf("claude-code %v was taken", args)
		}
	}
}

type recordingRoute struct {
	mu      sync.Mutex
	status  claudecode.Status
	changes []string
	only    string
}

func (r *recordingRoute) Status(context.Context) claudecode.Status {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.status
}

func (r *recordingRoute) Enable(_ context.Context, executable string, acceptTerms bool) (claudecode.Status, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.changes = append(r.changes, "enable "+executable)
	if !acceptTerms {
		return claudecode.Status{}, claudecode.ErrTermsNotAccepted
	}
	if r.only != "" && executable != r.only {
		return claudecode.Status{}, claudecode.ErrNotInstalled
	}
	r.status.Enabled, r.status.Executable = true, executable
	return r.status, nil
}

func (r *recordingRoute) Disable(context.Context) (claudecode.Status, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.changes = append(r.changes, "disable")
	r.status.Enabled = false
	return r.status, nil
}

func (*recordingRoute) Login() provider.OwnLogin { return nil }

func TestClaudeCodeChangesAreAppliedThroughTheRunningRuntime(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	route := &recordingRoute{}
	h := newHarness(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) }, route)
	report, _, err := claudeCodeCommand(t, h.directory, "enable", "--accept-terms", "/opt/claude")
	if err != nil || !report.Enabled || report.Executable != "/opt/claude" || !strings.Contains(report.Note, "next run") {
		t.Fatalf("enable through the runtime reported %+v: %v", report, err)
	}
	if report, _, err = claudeCodeCommand(t, h.directory, "status"); err != nil || !report.Enabled {
		t.Fatalf("status through the runtime reported %+v: %v", report, err)
	}
	if report, _, err = claudeCodeCommand(t, h.directory, "disable"); err != nil || report.Enabled {
		t.Fatalf("disable through the runtime reported %+v: %v", report, err)
	}
	route.mu.Lock()
	changes := strings.Join(route.changes, ", ")
	route.mu.Unlock()
	if changes != "enable /opt/claude, disable" {
		t.Fatalf("the runtime's route was asked for %s", changes)
	}
	if _, err := os.Stat(filepath.Join(h.directory, "claude-code")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a change applied through the runtime also wrote the setting itself: %v", err)
	}
}

func TestClaudeCodeEnableNamesTheTerminalsOwnWhereTheRuntimeFindsNone(t *testing.T) {
	directory := t.TempDir()
	t.Setenv("PATH", directory)
	here := filepath.Join(directory, "claude")
	if err := os.WriteFile(here, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	route := &recordingRoute{only: here}
	h := newHarness(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) }, route)
	if report, _, err := claudeCodeCommand(t, h.directory, "enable", "--accept-terms"); err != nil || !report.Enabled || report.Executable != here {
		t.Fatalf("enable reported %+v: %v", report, err)
	}
	if _, _, err := claudeCodeCommand(t, h.directory, "enable", "--accept-terms", "/opt/gone"); err == nil {
		t.Fatal("a named path that is not there was replaced")
	}
	route.mu.Lock()
	changes := strings.Join(route.changes, ", ")
	route.mu.Unlock()
	if changes != "enable , enable "+here+", enable /opt/gone" {
		t.Fatalf("the runtime's route was asked for %s", changes)
	}
}
