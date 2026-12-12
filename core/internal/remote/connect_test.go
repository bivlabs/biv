package remote

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/client"
)

func TestRemoteSSHHelper(t *testing.T) {
	if os.Getenv("BIV_CORE_SSH_HELPER") != "1" {
		return
	}
	at := slices.Index(os.Args, "-L")
	if at < 0 || at+1 >= len(os.Args) {
		t.Fatal("no forwarding argument")
	}
	socket, _, ok := strings.Cut(os.Args[at+1], ":")
	if !ok {
		t.Fatal("invalid forwarding argument")
	}
	target, err := url.Parse(os.Getenv("BIV_CORE_TEST_TARGET"))
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	if err := http.Serve(listener, httputil.NewSingleHostReverseProxy(target)); err != nil {
		t.Fatal(err)
	}
}

func remoteDirectory(t *testing.T) string {
	t.Helper()
	path, err := os.MkdirTemp("/tmp", "pp-remote-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(path); err != nil {
			t.Error(err)
		}
	})
	return path
}

func helperCommand(target string) func(context.Context, ...string) *exec.Cmd {
	return func(ctx context.Context, args ...string) *exec.Cmd {
		command := exec.CommandContext(ctx, os.Args[0], append([]string{"-test.run=^TestRemoteSSHHelper$", "--"}, args...)...)
		command.Env = append(os.Environ(), "BIV_CORE_SSH_HELPER=1", "BIV_CORE_TEST_TARGET="+target)
		return command
	}
}

func TestRemoteConnectionPreservesProtocolAndDoesNotCancelRemoteWork(t *testing.T) {
	const original = `{"state":"running","native":{"integer":9007199254740993,"items":[null,true]}}`
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("connection management wrote to the remote core: %s %s", r.Method, r.URL)
		}
		switch r.URL.Path {
		case "/v1/health":
			fmt.Fprint(w, `{"product":"biv-core","version":1,"pid":42}`)
		case "/v1/runs/R1":
			fmt.Fprint(w, original)
		default:
			t.Errorf("unexpected remote operation: %s", r.URL)
			w.WriteHeader(404)
		}
	}))
	defer target.Close()
	ctx, stop := context.WithTimeout(t.Context(), 8*time.Second)
	defer stop()
	linkCtx, disconnect := context.WithCancel(ctx)
	defer disconnect()
	statuses, done := make(chan Status, 4), make(chan error, 1)
	directory := remoteDirectory(t)
	go func() {
		done <- connect(linkCtx, Options{Host: "user@example.invalid", Port: 22, RemoteSocket: "/remote/core.sock",
			SocketDirectory: directory}, func(status Status) error { statuses <- status; return nil }, helperCommand(target.URL))
	}()
	var connected Status
	for connected.State != "connected" {
		select {
		case connected = <-statuses:
		case err := <-done:
			t.Fatalf("connection failed before readiness: %v", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	if connected.RemotePID != 42 || connected.Version != 1 {
		t.Fatalf("readiness was not bound to the actual endpoint: %+v", connected)
	}
	var raw json.RawMessage
	if err := client.New(connected.LocalSocket).Call(ctx, "GET", "/v1/runs/R1", nil, &raw); err != nil || string(raw) != original {
		t.Fatalf("forwarding changed native JSON: %s %v", raw, err)
	}
	disconnect()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("disconnect: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("SSH helper was not reaped")
	}
	if _, err := os.Lstat(connected.LocalSocket); !os.IsNotExist(err) {
		t.Fatalf("owned socket was not removed: %v", err)
	}
	entries, err := os.ReadDir(directory)
	if err != nil || len(entries) != 0 {
		t.Fatalf("owned connection directory remained: %v %v", entries, err)
	}
	response, err := target.Client().Get(target.URL + "/v1/runs/R1")
	if err != nil {
		t.Fatal(err)
	}
	data, readErr := io.ReadAll(response.Body)
	if err := errors.Join(readErr, response.Body.Close()); err != nil || string(data) != original {
		t.Fatalf("disconnect changed remote work: %s %v", data, err)
	}
}

func TestRemoteConnectionRefusesWrongCoreWithoutClaimingReady(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"product":"OTHER","version":1,"pid":42}`)
	}))
	defer target.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	connected := false
	err := connect(ctx, Options{Host: "example.invalid", Port: 22, RemoteSocket: "/remote/core.sock",
		SocketDirectory: remoteDirectory(t)}, func(s Status) error { connected = connected || s.State == "connected"; return nil },
		helperCommand(target.URL))
	if err == nil || !strings.Contains(err.Error(), "not a Biv Core v1 core") || connected {
		t.Fatalf("wrong endpoint accepted: connected %v, error %v", connected, err)
	}
}

func TestRemoteDoesNotRetryAnEstablishedTunnelFailure(t *testing.T) {
	var calls atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
		fmt.Fprint(w, `{"error":"selected core is unavailable"}`)
	}))
	defer target.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	err := connect(ctx, Options{Host: "example.invalid", Port: 22, RemoteSocket: "/remote/core.sock",
		SocketDirectory: remoteDirectory(t)}, func(Status) error { return nil }, helperCommand(target.URL))
	if err == nil || !strings.Contains(err.Error(), "selected core is unavailable") || calls.Load() != 1 {
		t.Fatalf("failed tunnel was retried: calls %d error %v", calls.Load(), err)
	}
}

func TestRemoteArgumentsAndInvalidInputCannotEnableOtherEffects(t *testing.T) {
	options := Options{Host: "user@example.invalid", Port: 2222, RemoteSocket: "/remote/Application Support/core.sock",
		SocketDirectory: "/tmp/local", Identity: "/tmp/test identity", KnownHosts: "/tmp/known hosts"}
	args := options.arguments("/tmp/local path/core.sock")
	for _, pair := range [][2]string{{"-F", "none"}, {"-o", "StrictHostKeyChecking=yes"},
		{"-o", "BatchMode=yes"}, {"-o", "StreamLocalBindUnlink=no"}, {"-o", "ExitOnForwardFailure=yes"},
		{"-L", "/tmp/local path/core.sock:/remote/Application Support/core.sock"}, {"-i", "/tmp/test identity"}} {
		found := false
		for i := 0; i+1 < len(args); i++ {
			found = found || args[i] == pair[0] && args[i+1] == pair[1]
		}
		if !found {
			t.Fatalf("missing SSH contract %v: %v", pair, args)
		}
	}
	if args[len(args)-1] != options.Host || !slices.Contains(args, "-N") || !slices.Contains(args, "-T") {
		t.Fatalf("remote command or PTY could be started: %v", args)
	}
	for _, mutate := range []func(*Options){
		func(o *Options) { o.Host = "-oProxyCommand=anything" },
		func(o *Options) { o.Host = "host;command" },
		func(o *Options) { o.Host = "ssh://host" },
		func(o *Options) { o.RemoteSocket = "relative" },
		func(o *Options) { o.RemoteSocket = "/tmp/a:/tmp/b" },
		func(o *Options) { o.SocketDirectory = "." },
		func(o *Options) { o.Port = 0 },
		func(o *Options) { o.Identity = "relative" },
	} {
		bad := options
		mutate(&bad)
		if err := bad.validate(); err == nil {
			t.Fatalf("unsafe remote input accepted: %+v", bad)
		}
	}
}

func TestRemoteRefusesSharedOrSymlinkSocketDirectory(t *testing.T) {
	base := remoteDirectory(t)
	shared := filepath.Join(base, "shared")
	if err := os.Mkdir(shared, 0755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(base, link); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{shared, link} {
		err := connect(t.Context(), Options{Host: "example.invalid", Port: 22, RemoteSocket: "/remote/core.sock",
			SocketDirectory: path}, func(Status) error { t.Fatal("started unsafe connection"); return nil },
			func(context.Context, ...string) *exec.Cmd { t.Fatal("started SSH"); return nil })
		if err == nil {
			t.Fatalf("unsafe directory accepted: %s", path)
		}
	}
}
