package activation_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/internal/activation"
	"github.com/bivlabs/biv/internal/cli"
	"github.com/bivlabs/biv/internal/protocol"
)

func TestRegisteredPreparationReachesTheSelectedRuntimeOnce(t *testing.T) {
	fixture := runtimeBoundary(t, false)
	path := filepath.Join(t.TempDir(), "runtime.json")
	fixture.writeRegistration(t, path)
	connection := activation.New(path, filepath.Join(t.TempDir(), "not-the-selected.sock"))
	client := &http.Client{Transport: &http.Transport{DialContext: connection.DialContext, DisableKeepAlives: true}}
	for range 2 {
		request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://fixture/v1/runs", nil)
		if err != nil {
			t.Fatal(err)
		}
		response, err := client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		data, readErr := io.ReadAll(response.Body)
		closeErr := response.Body.Close()
		if readErr != nil || closeErr != nil || string(data) != "[]\n" {
			t.Fatalf("selected runtime observation: %q %v %v", data, readErr, closeErr)
		}
	}
	if fixture.health.Load() != 1 || fixture.runs.Load() != 2 {
		t.Fatalf("preparation was lost or repeated: health=%d runs=%d", fixture.health.Load(), fixture.runs.Load())
	}
}

func TestInvalidPreparationNeverSendsTheApplicationRequest(t *testing.T) {
	for _, mode := range []string{"directory", "socket", "version", "feature", "trailing", "oversize", "fail"} {
		t.Run(mode, func(t *testing.T) {
			fixture := runtimeBoundary(t, false)
			path := filepath.Join(t.TempDir(), "runtime.json")
			fixture.writeRegistration(t, path)
			t.Setenv("BIV_TEST_PREPARATION_MODE", mode)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			connection := activation.New(path, fixture.socket)
			conn, err := connection.DialContext(ctx, "unused", "unused")
			if conn != nil {
				closeErr := conn.Close()
				t.Fatalf("invalid preparation established an application connection: %v", closeErr)
			}
			if err == nil || errors.Is(err, context.DeadlineExceeded) ||
				mode != "fail" && !errors.Is(err, protocol.ErrProtocol) {
				t.Fatalf("preparation failed for the wrong reason: %v", err)
			}
			if strings.Contains(err.Error(), "PRIVATE_FIXTURE_VALUE") || fixture.runs.Load() != 0 {
				t.Fatalf("helper output leaked or work was submitted: %v", err)
			}
		})
	}
}

func TestCancelledPreparationCanBeRetried(t *testing.T) {
	fixture := runtimeBoundary(t, true)
	path := filepath.Join(t.TempDir(), "runtime.json")
	fixture.writeRegistration(t, path)
	connection := activation.New(path, fixture.socket)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		conn, err := connection.DialContext(ctx, "unused", "unused")
		if conn != nil {
			err = errors.Join(err, conn.Close())
		}
		done <- err
	}()
	select {
	case <-fixture.entered:
		cancel()
	case <-time.After(10 * time.Second):
		cancel()
		t.Fatal("helper did not reach the controlled runtime boundary")
	}
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("preparation cancellation was lost: %v", err)
	}
	conn, err := connection.DialContext(t.Context(), "unused", "unused")
	if err != nil {
		t.Fatalf("cancelled preparation poisoned reconnect: %v", err)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	if fixture.health.Load() != 2 {
		t.Fatalf("reconnect did not retry the preparation once: %d", fixture.health.Load())
	}
}

func TestCLIRegistrationIsLazyAndExplicitSocketsStayConnectOnly(t *testing.T) {
	fixture := runtimeBoundary(t, false)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	path := filepath.Join(home, ".biv", "settings", "runtime.json")
	fixture.writeRegistration(t, path)
	for _, args := range [][]string{{"help"}, {"run", "-h"}, {"plan", "-h"}, {"not-a-command"}, {"cancel"}} {
		var out, diagnostic bytes.Buffer
		err := cli.Run(t.Context(), args, cli.Streams{In: strings.NewReader(""), Out: &out, Err: &diagnostic})
		if args[0] == "help" || len(args) == 2 {
			if err != nil {
				t.Fatalf("help depended on runtime preparation: %v", err)
			}
		} else if err == nil {
			t.Fatalf("invalid command succeeded: %v", args)
		}
	}
	if fixture.health.Load() != 0 || fixture.runs.Load() != 0 {
		t.Fatal("help or invalid commands contacted a runtime")
	}
	if err := os.WriteFile(path, []byte("invalid registration"), 0600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	err := cli.Run(t.Context(), []string{"--core-socket", fixture.socket, "status"},
		cli.Streams{In: strings.NewReader(""), Out: &out, Err: io.Discard})
	if err != nil || out.String() != "[]\n" || fixture.health.Load() != 0 || fixture.runs.Load() != 1 {
		t.Fatalf("explicit socket consulted or activated registration: %s %v", out.String(), err)
	}
}

func TestCLIUsesTheRegisteredEndpointWithoutRuntimeCommands(t *testing.T) {
	fixture := runtimeBoundary(t, false)
	fixture.requireToken.Store(true)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	fixture.writeRegistration(t, filepath.Join(home, ".biv", "settings", "runtime.json"))
	var out bytes.Buffer
	err := cli.Run(t.Context(), []string{"status"},
		cli.Streams{In: strings.NewReader(""), Out: &out, Err: io.Discard})
	if err != nil || out.String() != "[]\n" || fixture.health.Load() != 1 || fixture.runs.Load() != 1 {
		t.Fatalf("registered runtime was not used: %s %v health=%d runs=%d",
			out.String(), err, fixture.health.Load(), fixture.runs.Load())
	}
}
