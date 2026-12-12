package cli_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bivlabs/biv/internal/activation"
	"github.com/bivlabs/biv/internal/cli"
	"github.com/bivlabs/biv/internal/screen"
)

func TestScreenReadsPackSkillsOnlyOnARegisteredStart(t *testing.T) {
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
	asked := packSkillsServe(t, headless)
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
	list := start("--workspace", project).Skills
	if list == nil {
		t.Fatal("a registered start has no skill list")
	}
	got, err := list(bounded(t), project)
	if err != nil || !slices.Equal(got, []screen.PackSkill{{ID: "office-make", Name: "office-make"}, {ID: "own-notes", Name: "Meeting notes"}}) {
		t.Fatalf("list %+v, %v", got, err)
	}
	token, err := activation.ReadCapability(reg.CapabilityFile, headless)
	if err != nil {
		t.Fatal(err)
	}
	if want := "GET /v1/skills scope=pack workspace=" + project + " Bearer " + token; !slices.Equal(asked(), []string{want}) {
		t.Fatalf("asked %q, want %q", asked(), want)
	}
	if err := os.WriteFile(reg.RPCCapabilityFile, fmt.Appendf(nil, `{"version":1,"socket":%q,"token":"fixture-task"}`, rpc), 0o600); err != nil {
		t.Fatal(err)
	}
	if explicit := start("--core-socket", rpc, "--capability-file", reg.RPCCapabilityFile, "--workspace", project).Skills; explicit != nil {
		t.Fatal("an explicit socket reads the skill list")
	}
}

func packSkillsServe(t *testing.T, socket string) func() []string {
	t.Helper()
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var asked []string
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		mu.Lock()
		asked = append(asked, r.Method+" "+r.URL.Path+" scope="+q.Get("scope")+" workspace="+q.Get("workspace")+" "+r.Header.Get("Authorization"))
		mu.Unlock()
		sum := strings.Repeat("a", 64)
		if _, err := fmt.Fprintf(w, `[{"scope":"pack","id":"office-make","name":"office-make","path":"/p/office-make/SKILL.md","sha256":%q,"available":true},`+
			`{"scope":"pack","id":"broken","name":"broken","path":"/p/broken/SKILL.md","available":false,"problem":"unreadable"},`+
			`{"scope":"pack","id":"own-notes","name":"Meeting notes","path":"/p/own-notes/SKILL.md","sha256":%q,"available":true}]`, sum, sum); err != nil {
			t.Error(err)
		}
	})}
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	t.Cleanup(func() {
		if err := server.Close(); err != nil {
			t.Error(err)
		}
		if err := <-done; !errors.Is(err, http.ErrServerClosed) {
			t.Error(err)
		}
	})
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(asked)
	}
}
