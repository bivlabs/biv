package browser

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core/admission"
)

type resourcePeer struct {
	Directory string
	PID       int
	Args      []string
}

func TestResourceBrowserPeer(t *testing.T) {
	address := os.Getenv("BIV_CORE_TEST_BROWSER_PEER")
	if address == "" || !strings.Contains(strings.Join(os.Args, " "), "--user-data-dir=") {
		return
	}
	var directory string
	for _, arg := range os.Args {
		if value, ok := strings.CutPrefix(arg, "--user-data-dir="); ok {
			directory = value
		}
	}
	conn, err := net.Dial("unix", address)
	if err != nil {
		os.Exit(2)
	}
	if err := json.NewEncoder(conn).Encode(resourcePeer{Directory: directory, PID: os.Getpid(), Args: os.Args}); err != nil {
		os.Exit(3)
	}
	input := bufio.NewReader(os.NewFile(3, "cdp-input"))
	for {
		raw, err := input.ReadBytes(0)
		if err != nil {
			os.Exit(0)
		}
		var request packet
		if json.Unmarshal(raw[:len(raw)-1], &request) != nil {
			os.Exit(4)
		}
		if request.Method == "Browser.close" {
			os.Exit(0)
		}
	}
}

func resourceBrowser(t *testing.T) (*Manager, *net.UnixListener, context.Context) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	t.Cleanup(cancel)
	directory, err := os.MkdirTemp("/tmp", "pp-browser-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(directory) })
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: filepath.Join(directory, "control"), Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	deadline, _ := ctx.Deadline()
	if err := listener.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BIV_CORE_TEST_BROWSER_PEER", listener.Addr().String())
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	wrapper := filepath.Join(directory, "chromium-fixture")
	script := fmt.Sprintf("#!/bin/sh\nexec '%s' -test.run='^TestResourceBrowserPeer$' -- \"$@\"\n",
		strings.ReplaceAll(executable, "'", "'\\''"))
	if err := os.WriteFile(wrapper, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	m := New(t.TempDir())
	m.allowLocal = true
	if err := m.Configure(Config{Executable: wrapper}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := m.Close(); err != nil {
			t.Error(err)
		}
	})
	return m, listener, ctx
}

func acceptResourcePeer(t *testing.T, listener *net.UnixListener) resourcePeer {
	t.Helper()
	conn, err := listener.AcceptUnix()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if err := conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	var peer resourcePeer
	if err := json.NewDecoder(conn).Decode(&peer); err != nil {
		t.Fatal(err)
	}
	return peer
}

func awaitBrowserSchedule(t *testing.T, ctx context.Context, m *Manager, predicate func(admission.Snapshot) bool) admission.Snapshot {
	t.Helper()
	for {
		snapshot, changed := m.Scheduling("")
		if predicate(snapshot) {
			return snapshot
		}
		select {
		case <-changed:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
}

func awaitBrowserFailure(t *testing.T, ctx context.Context, done <-chan error) {
	t.Helper()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("cancelled browser call reported success")
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}
