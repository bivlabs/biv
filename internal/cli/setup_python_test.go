package cli_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bivlabs/biv/internal/cli"
)

func fakePythonDeps(dir string, args []string) (code int, ok bool) {
	if len(args) < 2 || args[0] != "deps" || args[1] != "python" {
		return 0, false
	}
	file, err := os.OpenFile(filepath.Join(dir, "python-calls"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return 1, true
	}
	fmt.Fprintln(file, strings.Join(args[2:], " "))
	file.Close()
	mode := os.Getenv("BIV_TEST_PYTHON")
	if mode == "old" {
		fmt.Fprintln(os.Stderr, "biv-core: usage")
		return 2, true
	}
	installed := filepath.Join(dir, "python-installed")
	_, err = os.Stat(installed)
	report := map[string]string{"version": "3.13.18", "megabytes": "25"}
	code = 0
	switch {
	case mode == "":
		report["python"], report["source"] = "ready", "system"
	case err == nil:
		report["python"], report["source"] = "ready", "biv"
	case !slices.Equal(args[2:], []string{"--json", "--fetch"}):
		report["python"] = "missing"
	case mode == "fail":
		report["python"], code = "unavailable", 1
		fmt.Fprintln(os.Stderr, "biv-core: SHA-256 mismatch for the fixture")
	default:
		if os.WriteFile(installed, nil, 0o600) != nil {
			return 1, true
		}
		report["python"], report["source"], report["downloaded"] = "ready", "biv", "3.13.18"
	}
	if json.NewEncoder(os.Stdout).Encode(report) != nil {
		return 1, true
	}
	return code, true
}

type pythonLines struct {
	h       setupHome
	t       *testing.T
	out     bytes.Buffer
	said    int
	callsAt []string
}

func (w *pythonLines) Write(p []byte) (int, error) {
	w.out.Write(p)
	states := map[string]string{"version": "3.13.18", "megabytes": "25"}
	line := strings.TrimSuffix(string(p), "\n")
	if strings.HasSuffix(line, cli.PythonDownloadLine("en", states)) || strings.HasSuffix(line, cli.PythonDownloadLine("ko", states)) {
		w.said++
		w.callsAt = w.h.calls(w.t, "python-calls")
	}
	return len(p), nil
}

func TestSetupSaysOnceThenFetchesPythonAndNotAgain(t *testing.T) {
	t.Setenv("BIV_TEST_PYTHON", "missing")
	h := newSetupHome(t)
	serveSetupEngine(t, filepath.Join(h.data, "core.sock"), "missing")
	text := []string{"setup", "--data-dir", h.data, "--no-input", "--biv-core", h.bivCore}
	first := &pythonLines{h: h, t: t}
	_ = cli.RunSetup(bounded(t), text, cli.Streams{In: strings.NewReader(""), Out: first, Err: first})
	if first.said != 1 || !slices.Equal(first.callsAt, []string{"--json"}) {
		t.Fatalf("said %d times, with calls %v before it:\n%s", first.said, first.callsAt, first.out.String())
	}
	if calls := h.calls(t, "python-calls"); !slices.Equal(calls, []string{"--json", "--json --fetch"}) {
		t.Fatal(calls)
	}
	second := &pythonLines{h: h, t: t}
	_ = cli.RunSetup(bounded(t), text, cli.Streams{In: strings.NewReader(""), Out: second, Err: second})
	if second.said != 0 || !slices.Equal(h.calls(t, "python-calls"), []string{"--json", "--json --fetch", "--json"}) {
		t.Fatalf("second run said %d times, calls %v", second.said, h.calls(t, "python-calls"))
	}
}

func TestSetupReceiptPythonRow(t *testing.T) {
	for _, tc := range []struct {
		mode, state, repair, details string
		calls                        []string
		failed                       bool
	}{
		{mode: "", state: "ready", calls: []string{"--json"}},
		{mode: "missing", state: "ready", details: "downloaded 3.13.18", calls: []string{"--json", "--json --fetch"}},
		{mode: "fail", state: "unavailable", repair: "biv setup --repair", calls: []string{"--json", "--json --fetch"}, failed: true},
		{mode: "old", state: "unchecked", repair: "biv setup --repair", calls: []string{"--json"}, failed: true},
	} {
		t.Run("mode "+tc.mode, func(t *testing.T) {
			t.Setenv("BIV_TEST_PYTHON", tc.mode)
			h := newSetupHome(t)
			serveSetupEngine(t, filepath.Join(h.data, "core.sock"), "missing")
			var out bytes.Buffer
			err := cli.RunSetup(bounded(t), []string{"setup", "--data-dir", h.data, "--no-input", "--json", "--biv-core", h.bivCore},
				cli.Streams{In: strings.NewReader(""), Out: &out, Err: &out})
			r := readSetupResult(t, out.String())
			if c := r.Components["python"]; c.State != tc.state || c.Repair != tc.repair {
				t.Fatalf("python row %+v", c)
			}
			if tc.failed && (err == nil || r.Details["python"] == "") || !tc.failed && r.Details["python"] != tc.details {
				t.Fatalf("details %q, error %v", r.Details["python"], err)
			}
			for _, id := range []string{"browser", "bun", "uv", "computer"} {
				if r.Components[id].State != "ready" {
					t.Fatalf("%s changed: %+v", id, r.Components[id])
				}
			}
			if calls := h.calls(t, "python-calls"); !slices.Equal(calls, tc.calls) {
				t.Fatal(calls)
			}
		})
	}
}

func TestPythonDownloadLineSaysThePinnedVersionAndSize(t *testing.T) {
	for _, lang := range []string{"en", "ko"} {
		pinned := cli.PythonDownloadLine(lang, map[string]string{"version": "3.13.18", "megabytes": "25"})
		if pinned != cli.PythonDownloadLine(lang, map[string]string{"version": "3.13", "megabytes": "25"}) ||
			pinned == cli.PythonDownloadLine(lang, map[string]string{"version": "3.12.18", "megabytes": "25"}) ||
			pinned == cli.PythonDownloadLine(lang, map[string]string{"version": "3.13.18", "megabytes": "26"}) {
			t.Fatal(lang, pinned)
		}
	}
}
