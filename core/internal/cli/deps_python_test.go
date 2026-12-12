package cli

import (
	"bytes"
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/bivlabs/biv/core/internal/ext/runtimes"
)

func TestPythonReportFetchesOnlyWhenThisComputerHasNone(t *testing.T) {
	pin, ok := runtimes.PinnedPython()
	if !ok {
		t.Skip("no Python is pinned for this computer")
	}
	fault := errors.New("fixture")
	pinned := map[string]string{"version": pin.Version, "megabytes": strconv.FormatInt(pin.Size/1_000_000, 10)}
	with := func(extra map[string]string) map[string]string {
		m := maps.Clone(pinned)
		maps.Copy(m, extra)
		return m
	}
	for _, tc := range []struct {
		name       string
		own, fetch bool
		repairErr  error
		want       map[string]string
		calls      int
		failed     bool
	}{
		{name: "a Python of its own", own: true, fetch: true, want: with(map[string]string{"python": "ready", "source": "system"})},
		{name: "none, check only", want: with(map[string]string{"python": "missing"})},
		{name: "none, fetched", fetch: true, calls: 1, want: with(map[string]string{"python": "ready", "source": "biv", "downloaded": "fixture"})},
		{name: "none, fetch failed", fetch: true, repairErr: fault, calls: 1, failed: true, want: with(map[string]string{"python": "unavailable"})},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			lookup := runtimes.PythonLookup{Folders: []string{root}, StandIn: filepath.Join(root, "absent", "python3"),
				Select: filepath.Join(root, "select"), Default: filepath.Join(root, "default")}
			if tc.own {
				if err := os.WriteFile(filepath.Join(root, "python3"), []byte("#!/bin/sh\nexit 1\n"), 0700); err != nil {
					t.Fatal(err)
				}
			}
			calls := 0
			repair := func(_ context.Context, name string) (string, *runtimes.Download, error) {
				calls++
				if name != "python" || tc.repairErr != nil {
					return "", nil, tc.repairErr
				}
				return "python3", &runtimes.Download{Name: name, Version: "fixture"}, nil
			}
			report, err := pythonReport(t.Context(), lookup, t.TempDir(), tc.fetch, repair)
			if !maps.Equal(report, tc.want) || calls != tc.calls || (err != nil) != tc.failed {
				t.Fatalf("report %v, %d calls, error %v", report, calls, err)
			}
		})
	}
}

func TestDepsPythonTakesOnlyItsTwoForms(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	for _, args := range [][]string{{"python"}, {"python", "--fetch"}, {"python", "--json", "--fetch", "extra"}, {"python", "--fetch", "--json"}} {
		dir := t.TempDir()
		var out bytes.Buffer
		err := Run(t.Context(), append([]string{"--data-dir", dir, "deps"}, args...), Streams{Out: &out, Err: &out})
		if !errors.Is(err, errUsage) {
			t.Fatalf("%v: %v", args, err)
		}
		if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
			t.Fatalf("%v wrote %v, %v", args, entries, err)
		}
	}
}
