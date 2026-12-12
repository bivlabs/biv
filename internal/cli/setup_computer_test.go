package cli_test

import (
	"bytes"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bivlabs/biv/internal/cli"
)

func TestSetupReceiptHasTheComputerRowAndNoHelper(t *testing.T) {
	const beside, elsewhere = "beside the registered Biv Core", "beside another Biv Core"
	for _, tc := range []struct {
		name, program, placement, state, repair, next string
	}{
		{"ready", beside, "ok", "ready", "", "biv setup --sign-in"},
		{"missing", "", "ok", "missing", "rerun_original_installer", "rerun_original_installer"},
		{"multiplexer", beside, "multiplexer", "unsupported", "open_mac_terminal", "biv setup --sign-in"},
		{"no answer", beside, "", "unresponsive", "biv setup --repair", "biv setup --repair"},
		{"another folder's Biv Core", elsewhere, "ok", "mismatched", "data", "data"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newSetupHome(t)
			program := tc.program
			switch program {
			case "":
				program = filepath.Join(t.TempDir(), "biv-computer")
			case beside:
				program = filepath.Join(filepath.Dir(h.bivCore), "biv-computer")
				if err := os.WriteFile(program, nil, 0o755); err != nil {
					t.Fatal(err)
				}
			case elsewhere:
				folder := t.TempDir()
				program = filepath.Join(folder, "biv-computer")
				for _, file := range []string{program, filepath.Join(folder, "biv-core")} {
					if err := os.WriteFile(file, nil, 0o755); err != nil {
						t.Fatal(err)
					}
				}
			}
			if tc.repair == "data" {
				tc.repair = "biv setup --data-dir '" + h.data + "'"
				tc.next = tc.repair
			}
			serveSetupEngine(t, filepath.Join(h.data, "core.sock"), "missing")
			var out bytes.Buffer
			_ = cli.RunSetupWithComputer(bounded(t), []string{"setup", "--data-dir", h.data, "--no-input", "--json", "--biv-core", h.bivCore},
				cli.Streams{In: strings.NewReader(""), Out: &out, Err: &out}, program, tc.placement)
			r := readSetupResult(t, out.String())
			ids := slices.Sorted(maps.Keys(r.Components))
			if !slices.Equal(ids, []string{"biv", "biv-core", "browser", "bun", "code-checks", "computer", "python", "shell-hints", "sign-in", "undo", "uv"}) {
				t.Fatal(ids)
			}
			if c := r.Components["computer"]; c.State != tc.state || c.Repair != tc.repair || r.Next != tc.next {
				t.Fatal(r)
			}
		})
	}
}
