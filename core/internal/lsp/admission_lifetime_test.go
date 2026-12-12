package lsp

import (
	"context"
	"errors"
	"io"
	"net"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core/admission"
)

func TestLaunchAndInitializationFailuresReleaseAdmission(t *testing.T) {
	for _, mode := range []string{"launch", "utf8"} {
		t.Run(mode, func(t *testing.T) {
			m := admissionManager(t, admission.Limits{Total: 1, PerWorkspace: 1, QueueTotal: 1, QueuePerWorkspace: 1})
			request := StartRequest{RequestID: "failed", Workspace: t.TempDir(),
				Argv: helperArgv(mode, "-"), LanguageID: "go"}
			if mode == "launch" {
				request.Argv = []string{filepath.Join(t.TempDir(), "missing-server")}
			}
			failed, err := m.Start(boundedTestContext(t), request)
			if err == nil || failed.State != "failed" || failed.ID == "" {
				t.Fatalf("failed start: %+v %v", failed, err)
			}
			if mode == "utf8" && !errors.Is(err, ErrUnsupported) {
				t.Fatalf("initialization error lost: %v", err)
			}
			schedulingCounts(t, m, 0, 0)
			replay, err := m.Start(boundedTestContext(t), request)
			if err != nil || replay.ID != failed.ID || replay.State != "failed" {
				t.Fatalf("failed accepted snapshot not replayed: %+v %v", replay, err)
			}
			request.RequestID, request.Argv = "replacement", helperArgv("full", "-")
			replacement, err := m.Start(boundedTestContext(t), request)
			if err != nil || replacement.State != "running" {
				t.Fatalf("failure leaked admission: %+v %v", replacement, err)
			}
		})
	}
}

func TestCloseDuringAcceptedInitializationReleasesLease(t *testing.T) {
	t.Setenv("GORACE", "atexit_sleep_ms=0")
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	if err := listener.(*net.TCPListener).SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		t.Fatal(err)
	}
	m := admissionManager(t, admission.Limits{Total: 1, PerWorkspace: 1, QueueTotal: 1, QueuePerWorkspace: 1})
	request := StartRequest{RequestID: "initializing", Workspace: t.TempDir(),
		Argv: helperArgv("init-delay", listener.Addr().String()), LanguageID: "go"}
	creator := startAsync(boundedTestContext(t), m, request)
	conn, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if event := controlEvent(t, conn); event != "initialize" {
		t.Fatal(event)
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	got := awaitResult(t, creator)
	if got.err == nil || got.server.State != "stopped" {
		t.Fatalf("initialization outlived Close: %+v", got)
	}
	if err := syscall.Kill(got.server.PID, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("initializing process survived Close: %v", err)
	}
	schedulingCounts(t, m, 0, 0)
}

func TestAdmissionWaitsForDocumentEffectCleanupAfterProcessExit(t *testing.T) {
	f := startFixture(t, "full")
	result, err := f.m.Query(boundedTestContext(t), f.server.ID, definitionRequest())
	if err != nil {
		t.Fatal(err)
	}
	entered, cancelled, leave := make(chan struct{}), make(chan struct{}), make(chan struct{})
	defer close(leave)
	effect := make(chan error, 1)
	go func() {
		effect <- f.m.WithCurrentDocuments(boundedTestContext(t), f.server.ID, []DocumentSnapshot{{
			Path: "main.go", URI: result.URI, Version: result.DocumentVersion,
			SHA256: result.DocumentSHA256, AfterSHA256: result.AfterSHA256, Current: true,
		}}, func(ctx context.Context) error {
			close(entered)
			<-ctx.Done()
			close(cancelled)
			<-leave
			return ctx.Err()
		})
	}()
	ctx := boundedTestContext(t)
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("document effect did not start")
	}
	stopped := make(chan error, 1)
	go func() { stopped <- f.m.Stop(ctx, f.server.ID) }()
	select {
	case <-cancelled:
	case <-ctx.Done():
		t.Fatal("stop did not cancel document effect")
	}
	var b [1]byte
	if _, err := f.control.Read(b[:]); !errors.Is(err, io.EOF) {
		t.Fatalf("server did not exit: %v", err)
	}
	snapshot, _ := f.m.Scheduling("")
	if len(snapshot.Active) != 1 {
		t.Fatalf("lease released before document cleanup: %+v", snapshot)
	}
	select {
	case err := <-stopped:
		t.Fatalf("stop returned before document cleanup: %v", err)
	default:
	}
	leave <- struct{}{}
	select {
	case err := <-effect:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("document cancellation lost: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("document effect did not finish")
	}
	select {
	case err := <-stopped:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("stop did not join document cleanup")
	}
	schedulingCounts(t, f.m, 0, 0)
}
