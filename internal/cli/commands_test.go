package cli_test

import (
	"bytes"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/internal/activation"
	"github.com/bivlabs/biv/internal/cli"
	"github.com/bivlabs/biv/internal/client"
	"github.com/bivlabs/biv/internal/protocol"
)

func TestDefaultSocketUsesOnlyBivCoreConfigDirectory(t *testing.T) {
	directory := t.TempDir()
	t.Setenv("HOME", directory)
	t.Setenv("XDG_CONFIG_HOME", directory)
	want := filepath.Join(directory, ".biv", "core", "core.sock")
	var screen bytes.Buffer
	if err := cli.Run(bounded(t), nil, cli.Streams{In: strings.NewReader(""), Out: &screen, Err: io.Discard}); !errors.Is(err, activation.ErrNotSetUp) ||
		err.Error() != "not set up · run biv setup" || cli.ExitCode(err) != cli.ExitUnreachable || screen.Len() != 0 {
		t.Fatalf("the TUI before setup: %v", err)
	}
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"status", []string{"status"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var output bytes.Buffer
			err := cli.Run(bounded(t), tc.args, cli.Streams{
				In: strings.NewReader(""), Out: &output, Err: io.Discard,
			})
			var connection *client.ConnectionError
			var transport *net.OpError
			if !errors.As(err, &connection) || !errors.As(err, &transport) ||
				transport.Op != "dial" || transport.Addr == nil || transport.Addr.String() != want {
				t.Fatalf("default endpoint or remediation changed: want %s; err=%v", want, err)
			}
			if len(output.Bytes()) != 0 {
				t.Fatalf("disconnected client emitted output: %s", output.Bytes())
			}
		})
	}
	entries, err := os.ReadDir(directory)
	if err != nil || len(entries) != 0 {
		t.Fatalf("client created runtime files: %v, %v", entries, err)
	}
}

func TestInvalidScreenSessionIsRejectedBeforeConnecting(t *testing.T) {
	h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
		t.Error("invalid session reached the socket")
	})
	output, err := h.run(bounded(t), "--session", "invalid/session")
	if !errors.Is(err, protocol.ErrInvalid) || len(output) != 0 {
		t.Fatalf("invalid session opened a terminal: %q, %v", output, err)
	}
}

func TestHelpAndCompletionOfferResume(t *testing.T) {
	h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("help contacted the runtime: %s", r.URL.Path)
	})
	data, err := h.run(bounded(t), "--help")
	if out := string(data); err != nil || !strings.Contains(out, "[-c | -r | --session ID]") || !strings.Contains(out, "-r (--resume)") {
		t.Fatalf("help: %v\n%s", err, data)
	}
	for _, shell := range []string{"bash", "zsh", "fish"} {
		if out, err := h.run(bounded(t), "completion", shell); err != nil || !strings.Contains(string(out), "--resume") {
			t.Fatalf("%s completion lacks --resume: %v", shell, err)
		}
	}
}

func TestHelpAndInvalidCommandsNeverContactRuntime(t *testing.T) {
	for _, tc := range []struct {
		args []string
		ok   bool
	}{
		{[]string{"help"}, true}, {[]string{"-h"}, true},
		{[]string{"help", "run"}, true}, {[]string{"help", "models"}, true}, {[]string{"models", "-h"}, true}, {[]string{"--version"}, true},
		{[]string{"config", "show"}, true},
		{[]string{"completion", "bash"}, true}, {[]string{"completion", "zsh"}, true},
		{[]string{"completion", "fish"}, true}, {[]string{"completion", "unknown"}, false},
		{[]string{"run", "-h"}, true}, {[]string{"plan", "-h"}, true},
		{[]string{"attach", "-h"}, true}, {[]string{"status", "-h"}, true},
		{[]string{"cancel", "-h"}, true},
		{[]string{"terminal", "-h"}, true},
		{[]string{"terminal"}, false},
		{[]string{"terminal", "../process"}, false},
		{[]string{"terminal", "process", "extra"}, false},
		{[]string{"steer", "-h"}, true},
		{[]string{"plan", "-h"}, true}, {[]string{"plan"}, false},
		{[]string{"plan", "../auth"}, false}, {[]string{"plan", "r", "extra"}, false},
		{[]string{"steer"}, false}, {[]string{"steer", "--text", "update", "r/../shutdown"}, false},
		{[]string{"steer", "--text", "update", "--request-id", "../x", "r"}, false},
		{[]string{"steer", "--text", " ", "r"}, false},
		{[]string{"steer", "--text", "update", "--stdin", "r"}, false},
		{[]string{"steer", "--text", "update", "r", "extra"}, false},
		{[]string{"start"}, false}, {[]string{"core", "start"}, false},
		{[]string{"auth", "login"}, false}, {[]string{"serve"}, false},
		{[]string{"health"}, false}, {[]string{"stop"}, false},
		{[]string{"status", "../auth"}, false}, {[]string{"cancel", "r/../shutdown"}, false},
		{[]string{"attach", "--after", "-1", "r"}, false},
		{[]string{"status", "r", "extra"}, false}, {[]string{"cancel"}, false},
		{[]string{"attach"}, false}, {[]string{"help", "extra"}, false},
		{[]string{"--data-dir", "legacy", "status"}, false},
		{[]string{"--session", ""}, false},
		{[]string{"--session", "session", "status"}, false},
		{[]string{"--session", "session", "help"}, false},
		{[]string{"-c", "status"}, false}, {[]string{"--continue", "help"}, false},
		{[]string{"-c", "--session", "session"}, false}, {[]string{"-c", "--version"}, false},
		{[]string{"-r", "status"}, false}, {[]string{"--resume", "help"}, false},
		{[]string{"-r", "-c"}, false}, {[]string{"-r", "--session", "session"}, false}, {[]string{"-r", "--version"}, false},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			var calls atomic.Int32
			h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.WriteHeader(http.StatusInternalServerError)
			})
			_, err := h.run(bounded(t), tc.args...)
			if (err == nil) != tc.ok || calls.Load() != 0 {
				t.Fatalf("command result=%v want success=%v network calls=%d", err, tc.ok, calls.Load())
			}
		})
	}
}
