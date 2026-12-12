package activation

import (
	"bufio"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func depsEngine(t *testing.T, mode string) (Registration, net.Listener, string) {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "biv-deps-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	listener, err := net.Listen("unix", filepath.Join(dir, "s"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(executable)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("BIV_TEST_DEPS_HELPER", mode)
	t.Setenv("BIV_TEST_DEPS_SOCKET", listener.Addr().String())
	t.Setenv("BIV_TEST_DEPS_MARK", dir)
	return Registration{Version: 1, Executable: executable, SHA256: fmt.Sprintf("%x", sha256.Sum256(data)), Directory: dir}, listener, dir
}

func depsHeard(t *testing.T, listener net.Listener) net.Conn {
	t.Helper()
	conn, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	if _, err := bufio.NewReader(conn).ReadString('\n'); err != nil {
		t.Fatal(err)
	}
	return conn
}

func depsReturned(t *testing.T, done <-chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(10 * time.Second):
		t.Fatal("setup kept waiting for the engine")
		return nil
	}
}

func TestSetupAsksTheEngineToStopWhenItsBoundEnds(t *testing.T) {
	registration, listener, dir := depsEngine(t, "term")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := runCore(ctx, registration, "deps", "fetch", "--json")
		done <- err
	}()
	depsHeard(t, listener)
	cancel()
	if err := depsReturned(t, done); err == nil {
		t.Fatal("a stopped engine was reported as done")
	}
	if _, err := os.Lstat(filepath.Join(dir, "stopped")); err != nil {
		t.Fatalf("the engine was killed without being asked to stop: %v", err)
	}
}

func TestSetupDoesNotWaitOnAnInstallerLeftBehind(t *testing.T) {
	registration, listener, _ := depsEngine(t, "orphan")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := runCoreStopping(ctx, registration, 100*time.Millisecond, "lsp", "install", "--json", "go")
		done <- err
	}()
	first, second := depsHeard(t, listener), depsHeard(t, listener)
	cancel()
	err := depsReturned(t, done)
	for _, conn := range []net.Conn{first, second} {
		conn.(*net.UnixConn).CloseWrite()
		io.Copy(io.Discard, conn)
	}
	if err == nil {
		t.Fatal("a stopped engine was reported as done")
	}
}

func TestSetupReadsAVerboseInstallerToTheEnd(t *testing.T) {
	registration, _, dir := depsEngine(t, "flood")
	states, err := runCore(t.Context(), registration, "lsp", "install", "--json", "go")
	if err != nil || states["go"] != "ready" {
		t.Fatalf("report %v, %v", states, err)
	}
	if _, err := os.Lstat(filepath.Join(dir, "finished")); err != nil {
		t.Fatalf("the engine's output stopped being read: %v", err)
	}
}

func TestDrainingOutputKeepsOnlyTheFirstBytes(t *testing.T) {
	out := preparationOutput{limit: 4}
	for _, part := range []string{"ab", "cdef", "gh"} {
		if n, err := out.Write([]byte(part)); n != len(part) || err != nil {
			t.Fatalf("%q: %d, %v", part, n, err)
		}
	}
	if out.String() != "abcd" || !out.exceeded {
		t.Fatalf("kept %q, exceeded %v", out.String(), out.exceeded)
	}
}

func TestProgramOutputKeepsOnlyTheFirstBytes(t *testing.T) {
	registration, _, dir := depsEngine(t, "flood")
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, registration.Executable)
	var out, stderr preparationOutput
	cmd.Stdout, cmd.Stderr = &out, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	if stderr.Len() != 64<<10 || !stderr.exceeded || out.exceeded {
		t.Fatalf("kept %d bytes, exceeded %v; report exceeded %v", stderr.Len(), stderr.exceeded, out.exceeded)
	}
	if _, err := os.Lstat(filepath.Join(dir, "finished")); err != nil {
		t.Fatalf("the program's output stopped being read: %v", err)
	}
}

func TestCheckSetupDepsReadsWhatAFetchWouldDownload(t *testing.T) {
	for _, tc := range []struct {
		report string
		want   map[string]string
		fails  bool
	}{
		{`{"browser":"missing","bun":"ready","uv":"ready"}`, map[string]string{"browser": "missing", "bun": "ready", "uv": "ready"}, false},
		{`{"browser":"ready","bun":"unavailable","uv":"missing"}`, map[string]string{"browser": "ready", "bun": "unavailable", "uv": "missing"}, true},
		{`{"browser":"ready","bun":"ready"}`, nil, true},
		{`{"browser":"downloaded","bun":"ready","uv":"ready"}`, nil, true},
		{`not a report`, nil, true},
	} {
		registration, _, _ := depsEngine(t, "check")
		t.Setenv("BIV_TEST_DEPS_REPORT", tc.report)
		states, err := CheckSetupDeps(t.Context(), registration)
		if !reflect.DeepEqual(states, tc.want) || (err != nil) != tc.fails {
			t.Fatalf("%s: %v, %v", tc.report, states, err)
		}
	}
}
