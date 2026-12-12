package cli_test

import (
	"bytes"
	"context"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/client"
	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/processes"
	"github.com/bivlabs/biv/core/internal/server"
)

func serveEnvShell(t *testing.T, directory, workspace, request string, start []string) []byte {
	t.Helper()
	observer := observePreparation(t, true)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	prepare := exec.CommandContext(ctx, executable, "--data-dir", directory, "prepare", "--request-stdin")
	prepare.Env = append(start, "BIV_CORE_TEST_CLI_PROCESS=1", "BIV_CORE_TEST_BOOTSTRAP_OBSERVER="+observer.address)
	prepare.Stdin = strings.NewReader(`{"version":1,"required_features":["runtime.prepare.v1"]}`)
	var diagnostic bytes.Buffer
	prepare.Stderr = &diagnostic
	if err := prepare.Run(); err != nil {
		t.Fatalf("prepare: %v; %s", err, diagnostic.String())
	}
	var peer *preparationPeer
	select {
	case peer = <-observer.entered:
	case <-ctx.Done():
		t.Fatal("the engine did not start")
	}
	defer peer.stop(t)
	token, err := control.ReadOperatorToken(filepath.Join(directory, "control"))
	if err != nil {
		t.Fatal(err)
	}
	engine := client.NewWithToken(server.Socket(directory), token)
	var record processes.Record
	if err := engine.Call(ctx, http.MethodPost, "/v1/shell",
		core.ShellRequest{RequestID: request, Workspace: workspace, Command: "/usr/bin/env"}, &record); err != nil {
		t.Fatal(err)
	}
	var output []byte
	if err := engine.ProcessEvents(ctx, record.ID, 0, func(event processes.Event) error {
		output = append(output, event.Data...)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := engine.Call(ctx, http.MethodGet, "/v1/processes/"+record.ID, nil, &record); err != nil ||
		record.State != processes.Completed {
		t.Fatalf("env did not complete: %+v %v", record, err)
	}
	return output
}

func TestServeRunsWithOneEnvironmentHoweverItWasStarted(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	workspace, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	directory := preparationDirectory(t)
	common := []string{"HOME=" + home, "USER=fixture", "LOGNAME=fixture", "SHELL=/bin/sh", "TMPDIR=" + os.TempDir(),
		"SSH_AUTH_SOCK=/private/tmp/serveenv-agent.sock", "__CF_USER_TEXT_ENCODING=0x1F5:0x0:0x0"}
	token := "ghp" + "_" + strings.Repeat("a", 36)
	dropped := []string{"BASH_ENV", "GH_TOKEN", "BIV_INSTALL_PIN", "TZ", "LANG", "HTTPS_PROXY",
		"BIV_CORE_TEST_CLI_PROCESS", "BIV_CORE_TEST_BOOTSTRAP_OBSERVER"}
	polluted := append(append([]string{}, common...), "PATH="+t.TempDir()+":/usr/bin:/bin",
		"BASH_ENV="+filepath.Join(home, "env.sh"), "GH_TOKEN="+token, "BIV_INSTALL_PIN=fixture-pin", "TZ=UTC",
		"LANG=ko_KR.UTF-8", "HTTPS_PROXY=http://127.0.0.1:9")
	bare := append(append([]string{}, common...), "PATH=/usr/bin:/bin:/usr/sbin:/sbin")
	fromSession := serveEnvShell(t, directory, workspace, "session", polluted)
	fromLogin := serveEnvShell(t, directory, workspace, "login", bare)
	if !bytes.Equal(fromSession, fromLogin) {
		t.Fatalf("the environment depends on the starter:\nsession:\n%s\nlogin item:\n%s", fromSession, fromLogin)
	}
	lines := strings.Split(string(fromSession), "\n")
	for _, name := range dropped {
		for _, line := range lines {
			if strings.HasPrefix(line, name+"=") {
				t.Errorf("%s reached the command", name)
			}
		}
	}
	for _, want := range []string{"HOME=" + home, "USER=fixture", "SHELL=/bin/sh", "LC_CTYPE=UTF-8",
		"SSH_AUTH_SOCK=/private/tmp/serveenv-agent.sock", "__CF_USER_TEXT_ENCODING=0x1F5:0x0:0x0"} {
		found := false
		for _, line := range lines {
			found = found || line == want
		}
		if !found {
			t.Errorf("%s did not reach the command", want)
		}
	}
}
