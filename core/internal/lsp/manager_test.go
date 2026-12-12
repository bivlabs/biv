package lsp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

const originalText = "a😀target\r\nlast\n"

type fixture struct {
	m       *Manager
	server  Server
	dir     string
	control net.Conn
}

func startFixture(t *testing.T, mode string) fixture {
	t.Helper()
	t.Setenv("GORACE", "atexit_sleep_ms=0")
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	tcp := listener.(*net.TCPListener)
	if err := tcp.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		t.Fatal(err)
	}
	f := fixture{m: New(t.Context()), dir: t.TempDir()}
	t.Cleanup(func() {
		if err := f.m.Close(); err != nil {
			t.Error(err)
		}
	})
	writeTestDocument(t, f.dir, originalText)
	f.server, err = f.m.Start(boundedTestContext(t), StartRequest{RequestID: "fixture", Workspace: f.dir,
		Argv: helperArgv(mode, listener.Addr().String()), LanguageID: "go"})
	if err != nil {
		t.Fatalf("start: %+v: %v", f.server, err)
	}
	f.control, err = listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.control.Close() })
	if err := f.control.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		t.Fatal(err)
	}
	return f
}

func writeTestDocument(t *testing.T, dir, text string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
}

func definitionRequest() QueryRequest {
	return QueryRequest{Method: "definition", Path: "main.go", Character: 3}
}

func controlEvent(t *testing.T, conn net.Conn) string {
	t.Helper()
	var event string
	if err := json.NewDecoder(conn).Decode(&event); err != nil {
		t.Fatal(err)
	}
	return event
}

func continueHelper(t *testing.T, conn net.Conn) {
	t.Helper()
	if err := json.NewEncoder(conn).Encode("continue"); err != nil {
		t.Fatal(err)
	}
}

func TestStartIsIdempotentCopiesRecordsAndOwnsLifetime(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "fixture-secret")
	t.Setenv("ANTHROPIC_API_KEY", "fixture-secret")
	t.Setenv("ANTHROPIC_AUTH_TOKEN", "fixture-secret")
	f := startFixture(t, "full")
	request := f.server.Request
	ctx, cancel := context.WithCancel(t.Context())
	again, err := f.m.Start(ctx, request)
	cancel()
	if err != nil || again.ID != f.server.ID || len(f.m.List()) != 1 {
		t.Fatalf("idempotency: %+v %v", again, err)
	}
	again.Request.Argv[0] = "mutated"
	again.Capabilities[0] = 'x'
	listed := f.m.List()
	listed[0].Request.Argv[1] = "mutated"
	snapshot, err := f.m.Snapshot(f.server.ID)
	if err != nil || snapshot.Request.Argv[0] != os.Args[0] ||
		snapshot.Request.Argv[1] == "mutated" || !json.Valid(snapshot.Capabilities) {
		t.Fatalf("caller mutated manager: %+v %v", snapshot, err)
	}
	request.LanguageID = "changed"
	if _, err := f.m.Start(t.Context(), request); !errors.Is(err, ErrConflict) {
		t.Fatalf("changed body accepted: %v", err)
	}
	result, err := f.m.Query(boundedTestContext(t), f.server.ID, definitionRequest())
	if err != nil || !result.Current {
		t.Fatalf("observer cancellation killed server: %+v %v", result, err)
	}
	if err := f.m.Stop(boundedTestContext(t), f.server.ID); err != nil {
		t.Fatal(err)
	}
	stopped, err := f.m.Start(t.Context(), f.server.Request)
	if err != nil || stopped.ID != f.server.ID || stopped.State != "stopped" {
		t.Fatalf("terminal request restarted: %+v %v", stopped, err)
	}
	if err := syscall.Kill(f.server.PID, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("owned process not reaped: %v", err)
	}
}

func TestNativeDefinitionAndReferencesRemainExact(t *testing.T) {
	for _, mode := range []string{"full", "null", "array", "links", "long-stream"} {
		t.Run(mode, func(t *testing.T) {
			f := startFixture(t, mode)
			result, err := f.m.Query(boundedTestContext(t), f.server.ID, definitionRequest())
			if err != nil || !result.Current || result.DocumentVersion != 1 ||
				result.PositionEncoding != "utf-16" || result.DocumentSHA256 != result.AfterSHA256 {
				t.Fatalf("query binding: %+v %v", result, err)
			}
			expected := nativeLocation
			switch mode {
			case "null":
				expected = "null"
			case "array":
				expected = "[" + nativeLocation + "]"
			case "links":
				if !bytes.Contains(result.Payload, []byte(`"targetUri"`)) {
					t.Fatal("LocationLink converted or lost")
				}
				expected = string(result.Payload)
			}
			if string(result.Payload) != expected || !bytes.HasPrefix(result.Message, []byte(`{ "jsonrpc"`)) ||
				!bytes.Contains(result.Message, []byte("9007199254740993123")) {
				t.Fatalf("native JSON changed: %s / %s", result.Message, result.Payload)
			}
			refs, err := f.m.Query(boundedTestContext(t), f.server.ID,
				QueryRequest{Method: "references", Path: "main.go", Character: 3, IncludeDeclaration: true})
			if err != nil || string(refs.Payload) != "["+nativeLocation+"]" {
				t.Fatalf("references: %s %v", refs.Payload, err)
			}
		})
	}
}

func TestVersionedFullAndIncrementalChanges(t *testing.T) {
	for _, mode := range []string{"full", "incremental"} {
		t.Run(mode, func(t *testing.T) {
			f := startFixture(t, mode)
			first, err := f.m.Query(boundedTestContext(t), f.server.ID, definitionRequest())
			if err != nil {
				t.Fatal(err)
			}
			writeTestDocument(t, f.dir, "a😀replacement")
			next, err := f.m.Query(boundedTestContext(t), f.server.ID, definitionRequest())
			if err != nil || next.DocumentVersion != 2 || !next.Current ||
				next.DocumentSHA256 == first.DocumentSHA256 {
				t.Fatalf("sync: %+v %v", next, err)
			}
		})
	}
}

func TestQueryCancellationSendsMatchingIDWithoutStoppingServer(t *testing.T) {
	f := startFixture(t, "cancel")
	ctx, cancel := context.WithCancel(boundedTestContext(t))
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := f.m.Query(ctx, f.server.ID, definitionRequest())
		done <- err
	}()
	if event := controlEvent(t, f.control); !strings.HasPrefix(event, "request:") {
		t.Fatal(event)
	}
	cancel()
	continueHelper(t, f.control)
	if event := controlEvent(t, f.control); event != "cancelled" {
		t.Fatal(event)
	}
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel result: %v", err)
	}
	result, err := f.m.Query(boundedTestContext(t), f.server.ID,
		QueryRequest{Method: "references", Path: "main.go", Character: 3, IncludeDeclaration: true})
	if err != nil || !result.Current {
		t.Fatalf("healthy server was cancelled: %+v %v", result, err)
	}
}
