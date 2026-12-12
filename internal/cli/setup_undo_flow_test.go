package cli_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bivlabs/biv/internal/cli"
)

func TestSetupUndoRowAndRetry(t *testing.T) {
	for _, lang := range []string{"en", "ko"} {
		t.Run(lang, func(t *testing.T) {
			h := newSetupHome(t)
			t.Setenv("BIV_INSTALL_LANG", lang)
			t.Setenv("BIV_SETUP_FROM_INSTALLER", "")
			e := serveSetupEngine(t, filepath.Join(h.data, "core.sock"), "missing")
			e.mu.Lock()
			e.signedIn = true
			e.mu.Unlock()
			if err := os.MkdirAll(h.config, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(h.config, "undo-setup"), []byte("unavailable: declined\n"), 0600); err != nil {
				t.Fatal(err)
			}
			available := false
			run := func(answer string, offers, installs int, args ...string) string {
				t.Helper()
				var out bytes.Buffer
				calls := 0
				err := cli.SetupWithUndo(bounded(t), append([]string{"--biv-core", h.bivCore, "--data-dir", h.data}, args...), strings.NewReader(answer), &out, available, func(context.Context) error {
					calls++
					return errors.New("fixture installer failed")
				})
				if got := cli.SetupUndoOfferCount(lang, out.String()); got != offers || calls != installs || err != nil {
					t.Fatalf("args %v: offers %d want %d, installs %d want %d; error %v", args, got, offers, calls, installs, err)
				}
				return out.String()
			}
			row := func(state, reason, repair string) {
				t.Helper()
				r := readSetupResult(t, run("y\n", 0, 0, "--repair", "--json"))
				if got := r.Components["undo"]; got.State != state || got.Reason != reason || got.Repair != repair {
					t.Fatalf("undo row %+v", got)
				}
			}
			t.Logf("skip:\n%s", run("\nn\n", 1, 0))
			row("missing", "apple_tools_missing", "biv setup --repair")
			t.Logf("repair after skip:\n%s", run("y\n", 1, 1, "--repair"))
			row("missing", "apple_tools_missing", "biv setup --repair")
			run("\nn\n", 1, 0)
			run("y\n", 0, 0, "--repair", "--no-input")
			run("n\n", 0, 0, "--sign-in")
			t.Setenv("BIV_SETUP_FROM_INSTALLER", "1")
			run("n\n", 0, 0)
			t.Setenv("BIV_SETUP_FROM_INSTALLER", "")
			run("y\n", 0, 0, "--login-start", "off")
			available = true
			row("ready", "", "")
		})
	}
}
