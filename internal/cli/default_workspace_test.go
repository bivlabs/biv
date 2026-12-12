package cli_test

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/internal/activation"
	"github.com/bivlabs/biv/internal/cli"
	"github.com/bivlabs/biv/internal/screen"
)

func TestABareStartInTheHomeFolderWorksInTheDefaultWorkspace(t *testing.T) {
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
	if err := activation.WriteRegistration(h.registration(), activation.Registration{Version: 1, Executable: h.bivCore,
		SHA256: strings.Repeat("0", 64), BivCoreVersion: "v1", Directory: h.data, CapabilityFile: filepath.Join(h.config, "client.json"),
		RPCCapabilityFile: filepath.Join(h.config, "rpc-task"), RPCManagementCapabilityFile: filepath.Join(h.config, "rpc-manage"),
		ManagementCapabilityFile: filepath.Join(h.config, "management.json"), ExpiresAt: &expires, BivSHA256: fileDigest(t, self)}); err != nil {
		t.Fatal(err)
	}
	serveScreen(t, filepath.Join(h.data, "core-rpc.sock"), "")
	home := os.Getenv("HOME")
	project := filepath.Join(home, "project")
	if err := os.Mkdir(project, 0o755); err != nil {
		t.Fatal(err)
	}
	start := func(dir string, args ...string) screen.Options {
		t.Helper()
		t.Chdir(dir)
		opened = nil
		if err := cli.Run(bounded(t), args, cli.Streams{In: strings.NewReader(""), Out: io.Discard, Err: io.Discard}); err != nil || len(opened) != 1 {
			t.Fatalf("a start in %s: %v, opened %d", dir, err, len(opened))
		}
		return opened[0]
	}
	want := filepath.Join(h.real, "Biv")
	for _, dir := range []string{home, "/", filepath.Dir(home)} {
		opts := start(dir)
		if opts.Workspace != want || !opts.RedirectedFromHome {
			t.Fatalf("a bare start in %s opened %q (redirect=%v)", dir, opts.Workspace, opts.RedirectedFromHome)
		}
	}
	if info, err := os.Stat(want); err != nil || !info.IsDir() {
		t.Fatalf("the default workspace was not made: %v", err)
	}
	if opts := start(project); opts.Workspace != project || opts.RedirectedFromHome {
		t.Fatalf("a project folder opened %q (redirect=%v)", opts.Workspace, opts.RedirectedFromHome)
	}
	if opts := start(project, "--workspace", h.real); opts.Workspace != h.real || opts.RedirectedFromHome {
		t.Fatalf("an explicit --workspace opened %q (redirect=%v)", opts.Workspace, opts.RedirectedFromHome)
	}
}
