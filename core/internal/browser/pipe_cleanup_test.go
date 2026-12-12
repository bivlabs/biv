package browser

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestPipeDescendantPeer(t *testing.T) {
	if len(os.Args) < 3 {
		return
	}
	mode, address := os.Args[len(os.Args)-2], os.Args[len(os.Args)-1]
	switch mode {
	case "descendant":
		conn, err := net.Dial("unix", address)
		if err != nil {
			os.Exit(2)
		}
		if _, err := conn.Write([]byte("ready\n")); err != nil {
			os.Exit(3)
		}
		_, _ = io.Copy(io.Discard, conn)
		os.Exit(0)
	case "leader":
		child := exec.Command(os.Args[0], "-test.run=^TestPipeDescendantPeer$", "--", "descendant", address)
		if err := child.Start(); err != nil {
			os.Exit(4)
		}
		input := bufio.NewReader(os.NewFile(3, "cdp-input"))
		raw, err := input.ReadBytes(0)
		if err != nil {
			os.Exit(5)
		}
		var request packet
		if json.Unmarshal(raw[:len(raw)-1], &request) != nil || request.Method != "leave" {
			os.Exit(6)
		}
		os.Exit(0)
	}
}

func TestPipeCloseReapsDescendantsAfterLeaderExit(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	directory, err := os.MkdirTemp("/tmp", "pp-cdp-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(directory)
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: filepath.Join(directory, "peer"), Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	deadline, _ := ctx.Deadline()
	if err := listener.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	unrelated, err := startPipe(ctx, executable, []string{"-test.run=^TestPipePeer$", "--", "cdp-peer"})
	if err != nil {
		t.Fatal(err)
	}
	defer unrelated.Close()
	conn, err := startPipe(ctx, executable, []string{
		"-test.run=^TestPipeDescendantPeer$", "--", "leader", listener.Addr().String(),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.Kill(-conn.cmd.Process.Pid, syscall.SIGKILL)
	defer conn.Close()
	descendant, err := listener.AcceptUnix()
	if err != nil {
		t.Fatal(err)
	}
	defer descendant.Close()
	if err := descendant.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(descendant)
	if line, err := reader.ReadString('\n'); err != nil || line != "ready\n" {
		t.Fatalf("descendant handshake: %q, %v", line, err)
	}
	_ = conn.call(ctx, "", "leave", nil, nil)
	select {
	case <-conn.exited:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	conn.Close()
	if err := descendant.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := reader.ReadByte(); !errors.Is(err, io.EOF) {
		t.Fatalf("owned descendant survived leader exit and Close: %v", err)
	}
	var reply struct{ Value string }
	if err := unrelated.call(ctx, "", "read", nil, &reply); err != nil || reply.Value != "reply" {
		t.Fatalf("cleanup affected another browser group: %+v, %v", reply, err)
	}
}
