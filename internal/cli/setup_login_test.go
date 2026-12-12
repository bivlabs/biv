package cli_test

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bivlabs/biv/internal/cli"
)

func loginStartRunSetup(t *testing.T, h setupHome, fake *cli.LoginStartFake, args ...string) setupResult {
	t.Helper()
	var out, errs bytes.Buffer
	err := cli.SetupWithLoginStart(bounded(t), append([]string{"--biv-core", h.bivCore, "--no-input", "--json"}, args...),
		cli.Streams{In: strings.NewReader(""), Out: &out, Err: &errs}, h.data, fake)
	if err != nil {
		t.Fatalf("setup: %v\n%s", err, errs.String())
	}
	return readSetupResult(t, out.String())
}

func TestSetupStartsAtLoginOnceAndKeepsTheOffChoice(t *testing.T) {
	h := newSetupHome(t)
	serveSetupEngine(t, filepath.Join(h.data, "core.sock"), "missing")
	fake := &cli.LoginStartFake{State: "off"}
	for range 2 {
		if r := loginStartRunSetup(t, h, fake); r.Details["login_start"] != "on" || r.Components["biv-core"].State != "ready" {
			t.Fatal(r)
		}
	}
	if fake.Enables != 1 || fake.Disables != 0 || fake.Statuses != 2 {
		t.Fatalf("twice: %+v", fake)
	}
	if r := loginStartRunSetup(t, h, fake, "--login-start", "off"); r.Details["login_start"] != "off" || fake.Disables != 1 {
		t.Fatal(r, fake)
	}
	marker := filepath.Join(h.realConfig(t), "login-start")
	if info, err := os.Stat(marker); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatal("off choice not kept", err)
	}
	if r := loginStartRunSetup(t, h, fake); r.Details["login_start"] != "off" || fake.Enables != 1 || fake.Statuses != 2 {
		t.Fatal("setup turned it back on", r, fake)
	}
	if r := loginStartRunSetup(t, h, fake, "--login-start", "on"); r.Details["login_start"] != "on" || fake.Enables != 2 {
		t.Fatal(r, fake)
	}
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("off choice left behind", err)
	}
	for _, dir := range fake.Directories {
		if dir != h.data {
			t.Fatal(fake.Directories)
		}
	}
}

func TestSetupLeavesLoginStartAloneForAnotherDataFolder(t *testing.T) {
	h := newSetupHome(t)
	serveSetupEngine(t, filepath.Join(h.data, "core.sock"), "missing")
	fake := &cli.LoginStartFake{State: "off"}
	var out, errs bytes.Buffer
	err := cli.SetupWithLoginStart(bounded(t), []string{"--biv-core", h.bivCore, "--data-dir", h.data, "--no-input", "--json", "--login-start", "on"},
		cli.Streams{In: strings.NewReader(""), Out: &out, Err: &errs}, filepath.Join(h.dir, "default-data"), fake)
	if err != nil {
		t.Fatalf("setup: %v\n%s", err, errs.String())
	}
	if r := readSetupResult(t, out.String()); r.Details["login_start"] != "" || fake.Statuses+fake.Enables+fake.Disables != 0 {
		t.Fatal(r, fake)
	}
}

func TestSetupGoesOnWhenLoginStartIsUnavailable(t *testing.T) {
	h := newSetupHome(t)
	serveSetupEngine(t, filepath.Join(h.data, "core.sock"), "missing")
	fake := &cli.LoginStartFake{}
	r := loginStartRunSetup(t, h, fake)
	if r.Details["login_start"] != "unavailable" || r.Details["login_start_error"] == "" || r.Next != "biv setup --sign-in" || fake.Enables != 0 {
		t.Fatal(r, fake)
	}
}

func TestSetupRefusesAnUnknownLoginStartChoice(t *testing.T) {
	h := newSetupHome(t)
	t.Setenv("PATH", t.TempDir())
	var out, errs bytes.Buffer
	err := cli.RunSetup(bounded(t), []string{"setup", "--data-dir", h.data, "--login-start", "maybe"}, cli.Streams{In: strings.NewReader(""), Out: &out, Err: &errs})
	if cli.ExitCode(err) != cli.ExitUsage {
		t.Fatal(err)
	}
}
