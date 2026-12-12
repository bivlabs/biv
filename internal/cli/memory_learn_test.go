package cli_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/bivlabs/biv/internal/activation"
	"github.com/bivlabs/biv/internal/cli"
	"github.com/bivlabs/biv/internal/client"
	"github.com/bivlabs/biv/internal/screen"
)

func TestScreenLearnsOnlyOnARegisteredStart(t *testing.T) {
	h := newScreenHome(t)
	var opened []screen.Options
	t.Cleanup(cli.SetOpenScreen(func(_ context.Context, opts screen.Options) error {
		opened = append(opened, opts)
		return nil
	}))
	if err := os.MkdirAll(h.config, 0o700); err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	expires := time.Now().Add(20 * 24 * time.Hour)
	reg := activation.Registration{Version: 1, Executable: h.bivCore, SHA256: strings.Repeat("0", 64), BivCoreVersion: "v1",
		Directory: h.data, CapabilityFile: filepath.Join(h.config, "client.json"),
		RPCCapabilityFile: filepath.Join(h.config, "rpc-task"), RPCManagementCapabilityFile: filepath.Join(h.config, "rpc-manage"),
		ManagementCapabilityFile: filepath.Join(h.config, "management.json"), ExpiresAt: &expires, BivSHA256: fileDigest(t, self)}
	if err := activation.WriteRegistration(h.registration(), reg); err != nil {
		t.Fatal(err)
	}
	headless := filepath.Join(h.data, "core.sock")
	if err := os.WriteFile(reg.CapabilityFile, fmt.Appendf(nil, `{"version":1,"socket":%q,"token":"fixture-client"}`, headless), 0o600); err != nil {
		t.Fatal(err)
	}
	rpc := filepath.Join(h.data, "core-rpc.sock")
	serveScreen(t, rpc, "")
	project := t.TempDir()
	start := func(args ...string) screen.Options {
		t.Helper()
		opened = nil
		if err := cli.Run(bounded(t), args, cli.Streams{In: strings.NewReader(""), Out: io.Discard, Err: io.Discard}); err != nil || len(opened) != 1 {
			t.Fatalf("%v: %v, opened %d", args, err, len(opened))
		}
		return opened[0]
	}
	learn := start("--workspace", project).Learn
	if learn.Extract == nil || learn.Idle != client.MemoryExtractionIdle {
		t.Fatalf("a registered start does not learn: idle %v", learn.Idle)
	}
	if err := learn.Extract(bounded(t), project, "attended-fixture"); !errors.Is(err, syscall.ENOENT) {
		t.Fatalf("learning did more than connect to %s: %v", headless, err)
	}
	if _, err := os.Stat(headless); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("learning started an engine: %v", err)
	}
	if err := os.WriteFile(reg.RPCCapabilityFile, fmt.Appendf(nil, `{"version":1,"socket":%q,"token":"fixture-task"}`, rpc), 0o600); err != nil {
		t.Fatal(err)
	}
	if explicit := start("--core-socket", rpc, "--capability-file", reg.RPCCapabilityFile, "--workspace", project).Learn; explicit.Extract != nil {
		t.Fatal("an explicit socket learns")
	}
}
