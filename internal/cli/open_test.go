package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/bivlabs/biv/internal/activation"
	"github.com/bivlabs/biv/internal/client"
	"github.com/bivlabs/biv/internal/protocol"
)

func TestOpenFaultSaysWhyTheTUIDidNotOpen(t *testing.T) {
	via := func(err error) error {
		return &client.ConnectionError{Cause: &url.Error{Op: "Get", URL: "http://biv-core/v1/runs", Err: err}}
	}
	for _, tc := range []struct {
		kind string
		err  error
	}{
		{"unreachable", via(&net.OpError{Op: "dial", Net: "unix", Err: syscall.ENOENT})},
		{"changed", via(&activation.PreparationError{Err: activation.ErrBuildChanged})},
		{"unstarted", via(&activation.PreparationError{Err: errors.New("execution service preparation did not complete: exit status 1")})},
		{"key", activation.ErrCapability},
		{"key", &client.HTTPError{Status: http.StatusUnauthorized, Message: "capability rejected"}},
		{"refused", &client.HTTPError{Status: http.StatusServiceUnavailable, Message: "fixture unavailable"}},
		{"unreadable", fmt.Errorf("%w: runs response", protocol.ErrProtocol)},
		{"timeout", context.DeadlineExceeded},
		{"stopped", context.Canceled},
	} {
		got := openFault(tc.err, "/run/core.sock")
		var oe *openError
		if !errors.As(got, &oe) || oe.kind != tc.kind {
			t.Errorf("%v: got %v, want the %s case", tc.err, got, tc.kind)
			continue
		}
		for _, raw := range []string{"dial unix", "http://", "execution service", "Biv Core HTTP", "exit status", "capability rejected", "fixture unavailable", "runs response", "context "} {
			if strings.Contains(got.Error(), raw) {
				t.Errorf("the %s case shows the user %q: %s", tc.kind, raw, got)
			}
		}
		if !errors.Is(got, tc.err) {
			t.Errorf("the %s case lost its cause", tc.kind)
		}
	}
	if err := openFault(errUsage, ""); err != errUsage {
		t.Fatalf("an error already written for the user was reworded: %v", err)
	}
}

func TestOnlyABareLaunchSpeaksToTheOwner(t *testing.T) {
	directory := t.TempDir()
	t.Setenv("HOME", directory)
	t.Setenv("XDG_CONFIG_HOME", directory)
	broken := filepath.Join(directory, ".biv", "settings", "runtime.json")
	missing := filepath.Join(directory, "core.sock")
	key := filepath.Join(directory, "task.json")
	if err := os.WriteFile(key, []byte(fmt.Sprintf(`{"version":1,"socket":%q,"token":"task"}`, missing)), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	streams := Streams{In: strings.NewReader(""), Out: io.Discard, Err: io.Discard}
	for _, tc := range []struct {
		name, kind, shows string
		flags             []string
		setup             func()
	}{
		{"engine not answering", "unreachable", missing, []string{"--core-socket", missing, "--capability-file", key}, func() {}},
		{"registration unusable", "registration", broken, nil, func() {
			if err := os.MkdirAll(filepath.Dir(broken), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(broken, []byte("{not json"), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		tc.setup()
		var oe *openError
		err := Run(ctx, tc.flags, streams)
		if !errors.As(err, &oe) || oe.kind != tc.kind || !strings.Contains(err.Error(), tc.shows) {
			t.Fatalf("%s: a bare launch said %v", tc.name, err)
		}
		if err := Run(ctx, append(tc.flags, "status"), streams); err == nil || errors.As(err, &oe) {
			t.Fatalf("%s: status got the user's words: %v", tc.name, err)
		}
	}
}

func TestABareLaunchWithoutATerminalEndsAtOnce(t *testing.T) {
	directory, err := os.MkdirTemp("", "sa")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(directory) })
	socket := filepath.Join(directory, "core.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		_, _ = io.WriteString(w, "[]")
	})}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })
	in, out, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = in.Close(); _ = out.Close() })
	null, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = null.Close() })
	if isTerminal(in) || isTerminal(out) || isTerminal(null) {
		t.Fatal("a pipe or the null device was taken as a terminal")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	streams := Streams{In: null, Out: out, Err: io.Discard}
	var oe *openError
	for _, core := range []string{socket, filepath.Join(directory, "missing.sock")} {
		if err := Run(ctx, []string{"--core-socket", core}, streams); !errors.As(err, &oe) || oe.kind != "terminal" {
			t.Fatalf("%s: a bare launch without a terminal said %v", core, err)
		}
	}
	if calls.Load() != 0 {
		t.Fatalf("asked the core %d times before ending", calls.Load())
	}
	if err := Run(ctx, []string{"--version"}, streams); err != nil {
		t.Fatalf("--version: %v", err)
	}
	if err := Run(ctx, []string{"--core-socket", socket, "status"}, streams); errors.As(err, &oe) || calls.Load() == 0 {
		t.Fatalf("status did not reach the core: %v", err)
	}
}

func TestTheRelayPolicyIsTheRunningProgram(t *testing.T) {
	sha, err := executableSHA()
	if err != nil {
		t.Fatal(err)
	}
	path, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if sum := sha256.Sum256(data); sha != hex.EncodeToString(sum[:]) || !protocol.GoalDigest(sha) {
		t.Fatalf("relay policy digest %q is not the running program's SHA-256", sha)
	}
}
