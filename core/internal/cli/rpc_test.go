package cli_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/cli"
	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/server"
	"github.com/bivlabs/biv/core/internal/server/rpc"
	"github.com/bivlabs/biv/core/protocol"
)

type readinessProbe func([]byte) (int, error)

func (f readinessProbe) Write(p []byte) (int, error) { return f(p) }

func TestServingBothSocketsAndEndpointBoundSetup(t *testing.T) {
	cli.ServeEnvKeep(t)
	dir, err := os.MkdirTemp("/tmp", "biv-dual-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	dir, err = filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := control.Initialize(filepath.Join(dir, "control")); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	httpPath, rpcPath := server.Socket(dir), rpc.Socket(dir)
	delivery := map[string]string{"client_name": "screen", "capability_file": filepath.Join(dir, "task.json"), "management_capability_file": filepath.Join(dir, "manage.json"), "rpc_capability_file": filepath.Join(dir, "rpc.json")}
	setup := func() (string, error) {
		input, err := json.Marshal(map[string]any{"version": 1, "setup": delivery})
		if err != nil {
			return "", err
		}
		var output bytes.Buffer
		err = cli.Run(ctx, []string{"--data-dir", dir, "prepare", "--request-stdin"}, cli.Streams{In: bytes.NewReader(input), Out: &output, Err: &output})
		return output.String(), err
	}
	last := ""
	var version bytes.Buffer
	if err := cli.Run(ctx, []string{"version"}, cli.Streams{Out: &version, Err: io.Discard}); err != nil {
		t.Fatal(err)
	}
	managementRPC := filepath.Join(dir, "rpc-management.json")
	for start := range 2 {
		delivery["initial_language"] = "ko"
		if start == 1 {
			delivery["initial_language"] = "en"
			delivery["rpc_management_capability_file"] = managementRPC
		}
		ready := make(chan struct{})
		done := make(chan error, 1)
		run, stop := context.WithCancel(ctx)
		defer stop()
		signal := readinessProbe(func(p []byte) (int, error) {
			for _, path := range []string{httpPath, rpcPath} {
				info, err := os.Lstat(path)
				if err != nil || info.Mode()&os.ModeSocket == 0 || info.Mode().Perm() != 0600 {
					return 0, errors.New("readiness before both private sockets exist")
				}
			}
			close(ready)
			return len(p), nil
		})
		go func() {
			done <- cli.Run(run, []string{"--data-dir", dir, "serve"}, cli.Streams{Out: signal, Err: io.Discard})
		}()
		select {
		case <-ready:
		case err := <-done:
			t.Fatalf("startup: %v", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		output, err := setup()
		if err != nil {
			t.Fatal(err)
		}
		readToken := func(key, endpoint string) string {
			t.Helper()
			path := delivery[key]
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			info, err := os.Stat(path)
			var file struct {
				Socket, Token string
				Version       int
			}
			if err != nil || info.Mode().Perm() != 0600 || json.Unmarshal(data, &file) != nil || file.Socket != endpoint || file.Token == "" || file.Version != 1 || strings.Contains(output, file.Token) {
				t.Fatal("invalid or exposed endpoint-bound capability")
			}
			return file.Token
		}
		token := readToken("rpc_capability_file", rpcPath)
		if token != readToken("capability_file", httpPath) || token == readToken("management_capability_file", httpPath) {
			t.Fatal("wrong authority delivered to RPC")
		}
		record, err := os.ReadFile(filepath.Join(dir, "delivered-tokens.json"))
		var paths struct{ Paths []string }
		if err != nil || json.Unmarshal(record, &paths) != nil || !slices.Contains(paths.Paths, delivery["rpc_capability_file"]) || bytes.Contains(record, []byte(token)) {
			t.Fatal("RPC capability file is not protected")
		}
		if start == 0 {
			if len(paths.Paths) != 3 {
				t.Fatal("setup recorded an unrequested management RPC delivery")
			}
			if _, err := os.Stat(managementRPC); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("setup created an unrequested management RPC delivery")
			}
		} else {
			management := readToken("rpc_management_capability_file", rpcPath)
			if management != readToken("management_capability_file", httpPath) ||
				!slices.Contains(paths.Paths, managementRPC) || bytes.Contains(record, []byte(management)) {
				t.Fatal("wrong or unprotected management RPC delivery")
			}
			alias := filepath.Join(dir, "alias.json")
			if err := os.Link(delivery["rpc_capability_file"], alias); err != nil {
				t.Fatal(err)
			}
			for _, bad := range []string{delivery["capability_file"], delivery["management_capability_file"],
				delivery["rpc_capability_file"], alias, "relative.json", dir + "/./unclean.json"} {
				delivery["rpc_management_capability_file"] = bad
				if _, err := setup(); err == nil {
					t.Fatalf("setup accepted management RPC delivery at %q", bad)
				}
			}
			if readToken("rpc_capability_file", rpcPath) != token {
				t.Fatal("rejected setup changed the RPC task credential")
			}
			delivery["rpc_management_capability_file"] = managementRPC
		}
		dial := func() net.Conn {
			t.Helper()
			c, err := new(net.Dialer).DialContext(ctx, "unix", rpcPath)
			if err != nil {
				t.Fatal(err)
			}
			d, _ := ctx.Deadline()
			if err := c.SetDeadline(d); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { c.Close() })
			return c
		}
		boot := ""
		for range 2 {
			c := dial()
			data, err := json.Marshal(protocol.InitializeParams{Protocol: protocol.Version, Credential: token, Client: protocol.ClientInfo{Name: "screen", Version: "1"}})
			if err != nil {
				t.Fatal(err)
			}
			line, err := protocol.Encode(protocol.Message{ID: "init", Method: "session/initialize", Params: data})
			if err != nil {
				t.Fatal(err)
			}
			if _, err = c.Write(line); err != nil {
				t.Fatal(err)
			}
			r := bufio.NewReader(c)
			line, err = r.ReadBytes('\n')
			if err != nil {
				t.Fatal(err)
			}
			m, fault := protocol.Decode(line)
			var hello protocol.InitializeResult
			if fault != nil || m.Error != nil || json.Unmarshal(m.Result, &hello) != nil || hello.Incarnation == "" || hello.Incarnation == last || boot != "" && hello.Incarnation != boot {
				t.Fatal("incarnation did not identify exactly one start")
			}
			boot = hello.Incarnation
			if hello.Language != "ko" {
				t.Fatalf("setup language after start %d: %q", start, hello.Language)
			}
			if hello.Engine.Version == "" || hello.Engine.Version != strings.TrimSpace(version.String()) {
				t.Fatalf("initialize build %q differs from CLI version %q", hello.Engine.Version, version.String())
			}
			if _, err := io.WriteString(c, "[]\n"); err != nil {
				t.Fatal(err)
			}
			if _, err := r.ReadBytes('\n'); err != nil {
				t.Fatal(err)
			}
			if _, err := r.ReadByte(); !errors.Is(err, io.EOF) {
				t.Fatal("bad RPC frame did not close its connection")
			}
		}
		last = boot
		var status bytes.Buffer
		if err := cli.Run(ctx, []string{"--data-dir", dir, "health"}, cli.Streams{Out: &status, Err: io.Discard}); err != nil || !strings.Contains(status.String(), `"product":"biv-core"`) {
			t.Fatalf("HTTP health after bad RPC: %v", err)
		}
		separate := delivery["rpc_capability_file"]
		delivery["rpc_capability_file"] = delivery["capability_file"]
		if _, err := setup(); err == nil {
			t.Fatal("setup accepted one file for both endpoints")
		}
		delivery["rpc_capability_file"] = filepath.Join(dir, "other.json")
		historical, err := os.ReadFile(delivery["capability_file"])
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(delivery["rpc_capability_file"], historical, 0600); err != nil {
			t.Fatal(err)
		}
		clear(historical)
		if _, err := setup(); err == nil {
			t.Fatal("setup repurposed an HTTP-bound delivery file")
		}
		delivery["rpc_capability_file"] = separate
		pending := dial()
		stop()
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		var b [1]byte
		if _, err := pending.Read(b[:]); !errors.Is(err, io.EOF) {
			t.Fatal("shutdown left an RPC connection open")
		}
		for _, path := range []string{httpPath, rpcPath} {
			if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("socket left behind after shutdown")
			}
		}
	}
}

func TestSecondBindFailureRollsBackBeforeReady(t *testing.T) {
	cli.ServeEnvKeep(t)
	for _, kind := range []string{"regular", "symlink", "live"} {
		t.Run(kind, func(t *testing.T) {
			dir, err := os.MkdirTemp("/tmp", "biv-bind-")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := os.RemoveAll(dir); err != nil {
					t.Error(err)
				}
			})
			path := rpc.Socket(dir)
			switch kind {
			case "regular":
				err = os.WriteFile(path, []byte("keep"), 0600)
			case "symlink":
				err = os.Symlink("missing-target", path)
			case "live":
				var ln net.Listener
				ln, err = net.Listen("unix", path)
				if err == nil {
					t.Cleanup(func() { ln.Close() })
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			before, err := os.Lstat(path)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			if err := control.Initialize(filepath.Join(dir, "control")); err != nil {
				t.Fatal(err)
			}
			var ready bytes.Buffer
			err = cli.Run(ctx, []string{"--data-dir", dir, "serve"}, cli.Streams{Out: &ready, Err: io.Discard})
			if err == nil || !strings.Contains(err.Error(), "socket") || ready.Len() != 0 {
				t.Fatal("failed bind announced readiness")
			}
			if _, err := os.Lstat(server.Socket(dir)); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("first listener was not removed")
			}
			after, err := os.Lstat(path)
			if err != nil || !os.SameFile(before, after) {
				t.Fatal("occupied RPC target was removed")
			}
			l, release, err := server.Listen(dir)
			if err != nil {
				t.Fatal("instance lock not released:", err)
			}
			if err := errors.Join(l.Close(), release()); err != nil {
				t.Fatal(err)
			}
		})
	}
}
