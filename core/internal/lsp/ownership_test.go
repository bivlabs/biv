package lsp

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func descendantMain() {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		os.Exit(24)
	}
	if _, err := fmt.Fprintln(os.Stdout, listener.Addr()); err != nil {
		os.Exit(24)
	}
	conn, err := listener.Accept()
	if err != nil {
		os.Exit(24)
	}
	if _, err := io.Copy(io.Discard, conn); err != nil {
		os.Exit(24)
	}
}

func (h *helper) descendant() {
	cmd := exec.Command(os.Args[0], "-test.run=^TestLSPHelperProcess$", "--", "--lsp-descendant")
	stdout, err := cmd.StdoutPipe()
	h.must(err)
	h.must(cmd.Start())
	line, err := bufio.NewReader(stdout).ReadString('\n')
	h.must(err)
	h.signal("descendant:" + strings.TrimSpace(line))
	go func() {
		if err := cmd.Wait(); err != nil {
			fmt.Fprintln(os.Stderr, err)
		}
	}()
}

func TestStopReapsLeaderAndClosesDescendantConnections(t *testing.T) {
	f := startFixture(t, "descendant")
	if _, err := f.m.Query(boundedTestContext(t), f.server.ID, definitionRequest()); err != nil {
		t.Fatal(err)
	}
	event := controlEvent(t, f.control)
	if !strings.HasPrefix(event, "descendant:") {
		t.Fatal(event)
	}
	conn, err := net.DialTimeout("tcp", strings.TrimPrefix(event, "descendant:"), 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := f.m.Stop(boundedTestContext(t), f.server.ID); err != nil {
		t.Fatal(err)
	}
	var b [1]byte
	if _, err := conn.Read(b[:]); !errors.Is(err, io.EOF) {
		t.Fatalf("descendant survived process-group cleanup: %v", err)
	}
}

func TestCancellationDuringInitializationKeepsAcceptedProcess(t *testing.T) {
	t.Setenv("GORACE", "atexit_sleep_ms=0")
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	if err := listener.(*net.TCPListener).SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	m := New(t.Context())
	defer m.Close()
	ctx, cancel := context.WithCancel(boundedTestContext(t))
	defer cancel()
	type outcome struct {
		server Server
		err    error
	}
	done := make(chan outcome, 1)
	request := StartRequest{RequestID: "init-cancel", Workspace: t.TempDir(),
		Argv: helperArgv("init-delay", listener.Addr().String()), LanguageID: "go"}
	go func() {
		server, err := m.Start(ctx, request)
		done <- outcome{server, err}
	}()
	conn, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if event := controlEvent(t, conn); event != "initialize" {
		t.Fatal(event)
	}
	cancel()
	got := <-done
	if !errors.Is(got.err, context.Canceled) || got.server.State != "starting" || got.server.ID == "" {
		t.Fatalf("initialize cancellation: %+v %v", got.server, got.err)
	}
	continueHelper(t, conn)
	ready, err := m.Start(boundedTestContext(t), request)
	if err != nil || ready.ID != got.server.ID || ready.State != "running" {
		t.Fatalf("accepted initialization did not continue: %+v %v", ready, err)
	}
}
