package mcpclient

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestStdioSessionOwnsExactProcess(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	dir := t.TempDir()
	bin := filepath.Join(dir, "test server")
	build := exec.CommandContext(ctx, "go", "build", "-o", bin, "./testdata/stdio")
	build.Env = append(os.Environ(), "GOWORK=off", "GOPROXY=off")
	if b, e := build.CombinedOutput(); e != nil {
		t.Fatalf("build: %v: %s", e, b)
	}
	t.Setenv("MCP_PARENT_ONLY", "absent")
	cfg := Config{Name: "local", Origin: "user", Transport: "stdio", Command: bin, Cwd: dir, Args: []string{"argument with space"}, Env: []string{"MCP_TEST_VALUE=explicit"}}
	connectCtx, end := context.WithCancel(ctx)
	s, e := Connect(connectCtx, cfg, Ports{})
	end()
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	specs, e := s.Tools(ctx)
	if e != nil || len(specs) != 1 || specs[0].Name != "mcp__local__where" {
		t.Fatalf("stdio tools: %v %v", specs, e)
	}
	r, e := s.Call(ctx, specs[0].RemoteName, nil)
	if e != nil {
		t.Fatal(e)
	}
	parts := strings.Split(r.Text, "|")
	realDir, e := filepath.EvalSymlinks(dir)
	if e != nil {
		t.Fatal(e)
	}
	if len(parts) != 6 || parts[0] != realDir || parts[1] != "explicit" || parts[2] != "" || parts[3] != "argument with space" || parts[4] != parts[5] {
		t.Fatal(parts)
	}
	pid, e := strconv.Atoi(parts[4])
	if e != nil || pid <= 0 {
		t.Fatal(parts)
	}
	if e := s.Close(); e != nil {
		t.Fatal(e)
	}
	if e = syscall.Kill(-pid, 0); !errors.Is(e, syscall.ESRCH) {
		t.Fatalf("process group after close: %v", e)
	}
}
