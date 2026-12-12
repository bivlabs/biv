package cli

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"
)

func TestSetupUndoOffer(t *testing.T) {
	for _, tc := range []struct {
		name, answer, reason   string
		available, offer, fail bool
		calls                  int
		progress               setupLine
	}{
		{"decline", "n", "apple_tools_missing", false, true, false, 0, setupUndoOff},
		{"enter declines", "", "apple_tools_missing", false, true, false, 0, setupUndoOff},
		{"accept", "y", "apple_tools_installing", false, true, false, 1, setupUndoInstalling},
		{"installer error", "y", "apple_tools_missing", false, true, true, 1, setupUndoInstallFailed},
		{"already installed", "y", "", true, false, false, 0, setupGitReady},
		{"no platform installer", "y", "git_missing", false, false, false, 0, setupLine{}},
	} {
		for _, lang := range []string{"en", "ko"} {
			t.Run(tc.name+" "+lang, func(t *testing.T) {
				home := t.TempDir()
				t.Setenv("HOME", home)
				t.Setenv("XDG_CONFIG_HOME", home)
				var out bytes.Buffer
				talk := &setupTalk{out: &out, lang: lang}
				r := newSetupReceipt()
				calls := 0
				tools := setupUndoToolsOnMac{func(context.Context) (bool, bool) { return tc.available, tc.offer }, func(context.Context) error {
					calls++
					if tc.fail {
						return errors.New("fixture")
					}
					return nil
				}}
				setupUndo(t.Context(), &r, talk, true, bufio.NewReader(strings.NewReader(tc.answer+"\n")), tools)
				row := r.Components["undo"]
				if (row.State == "ready") != tc.available || !tc.available && (row.State != "missing" || row.Repair != "biv setup --repair") || row.Reason != tc.reason || r.Next != "" {
					t.Fatalf("undo row %+v, next %q", row, r.Next)
				}
				prompt := strings.Count(out.String(), setupSay(lang, setupUndoTools))
				if prompt > 1 || (prompt == 1) != tc.offer || calls != tc.calls || !strings.Contains(out.String(), setupSay(lang, tc.progress)) {
					t.Fatalf("offers %d, installer calls %d, output %q", prompt, calls, out.String())
				}
				out.Reset()
				if err := (command{io: Streams{Out: &out}}).finishSetup(t.Context(), talk, r, false, nil); err != nil {
					t.Fatal(err)
				}
				next := "biv"
				if !tc.available {
					next = row.Repair
				}
				summary := setupUndoOff
				if tc.reason == "apple_tools_installing" {
					summary = setupUndoInstalling
				}
				if tc.offer && !strings.Contains(out.String(), setupSay(lang, summary)) || !strings.HasSuffix(out.String(), next+"\n") {
					t.Fatalf("summary %q", out.String())
				}
			})
		}
	}
}

func SetupWithUndo(ctx context.Context, args []string, in io.Reader, out io.Writer, available bool, install func(context.Context) error) error {
	paths, err := defaultPaths()
	if err != nil {
		return err
	}
	c := command{io: Streams{In: in, Out: out, Err: io.Discard}, mac: setupTestPlace("", "ok"),
		undo: &setupUndoToolsOnMac{func(context.Context) (bool, bool) { return available, !available }, install}}
	return c.setup(ctx, args, paths)
}

func SetupUndoOfferCount(lang, out string) int {
	return strings.Count(out, setupSay(lang, setupUndoTools))
}
