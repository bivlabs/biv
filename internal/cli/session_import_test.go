package cli_test

import (
	"bytes"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bivlabs/biv/internal/cli"
	"github.com/bivlabs/biv/internal/protocol"
)

func TestImportPrintsTheNewSessionForOtherAgents(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "old.jsonl")
	content := []byte(`{"sequence":1,"run_id":"R1","kind":"state"}` + "\n")
	if err := os.WriteFile(file, content, 0o600); err != nil {
		t.Fatal(err)
	}
	root := `{"id":"RIMP0000000000000000000001","session_id":"SIMP0000000000000000000001","session_index":1,"state":"completed",` +
		`"request":{"mode":"import","workspace":"/core/work","import":{"file":"old.jsonl","sha256":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","messages":3,"dropped_provider_state":0,"omitted_images":1}}}`
	for _, tc := range []struct {
		name, reply       string
		status            int
		args              []string
		out, stderr, fail string
	}{
		{"file first", root, 201, []string{"import", file, "--workspace", "/core/work"}, "SIMP0000000000000000000001\n", "imported old.jsonl · 3 messages · 1 image not imported\n", ""},
		{"file last", root, 201, []string{"import", "--workspace", "/core/work", file}, "SIMP0000000000000000000001\n", "imported old.jsonl · 3 messages · 1 image not imported\n", ""},
		{"a bad line", `{"error":"line 10: not a JSON object"}`, 400, []string{"import", file, "--workspace", "/core/work"}, "", "", "line 10: not a JSON object"},
		{"another file", strings.Replace(root, `"file":"old.jsonl"`, `"file":"other.jsonl"`, 1), 201, []string{"import", file, "--workspace", "/core/work"}, "", "", "not an import root"},
		{"no session", strings.Replace(root, `"session_id":"SIMP0000000000000000000001",`, "", 1), 201, []string{"import", file, "--workspace", "/core/work"}, "", "", "not an import root"},
		{"not an import root", strings.Replace(root, `"mode":"import"`, `"mode":"work"`, 1), 201, []string{"import", file, "--workspace", "/core/work"}, "", "", "not an import root"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			posted := 0
			h := newFeatureHarness(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.Method + " " + r.URL.Path {
				case "POST /v1/sessions/import":
					posted++
					body, _ := io.ReadAll(r.Body)
					q := r.URL.Query()
					if r.Header.Get("Content-Type") != "application/x-ndjson" || q.Get("file") != "old.jsonl" || q.Get("workspace") != "/core/work" ||
						q.Get("request_id") == "" || !bytes.Equal(body, content) {
						t.Errorf("import request: %q %v %q", r.Header.Get("Content-Type"), q, body)
					}
					w.WriteHeader(tc.status)
					sendJSON(t, w, tc.reply)
				default:
					t.Errorf("unexpected %s %s", r.Method, r.URL)
					w.WriteHeader(404)
				}
			})
			var out, errs bytes.Buffer
			err := cli.Run(bounded(t), append([]string{"--core-socket", h.socket}, tc.args...), cli.Streams{In: strings.NewReader(""), Out: &out, Err: &errs})
			if tc.fail != "" {
				if err == nil || !strings.Contains(err.Error(), tc.fail) {
					t.Fatalf("error %v, want %q", err, tc.fail)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			if out.String() != tc.out || errs.String() != tc.stderr || posted != 1 {
				t.Fatalf("out %q, stderr %q, %d posts", out.String(), errs.String(), posted)
			}
		})
	}
}

func TestHelpListsImport(t *testing.T) {
	var out bytes.Buffer
	if err := cli.Run(bounded(t), []string{"help"}, cli.Streams{In: strings.NewReader(""), Out: &out, Err: io.Discard}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "import FILE [--workspace DIR]") {
		t.Fatalf("help does not list biv import:\n%s", out.String())
	}
}

func TestReadImportTakesOnlyAFileTheEngineWouldTake(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct {
		name string
		size int
		want string
	}{
		{"empty.jsonl", 0, "the file is empty"},
		{"big.jsonl", protocol.MaxSessionImportBytes + 1, "the file is larger than 16 MiB"},
	} {
		path := filepath.Join(dir, tc.name)
		if err := os.WriteFile(path, make([]byte, tc.size), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, _, err := cli.ReadImport(path); err == nil || err.Error() != tc.want {
			t.Errorf("%s: %v, want %q", tc.name, err, tc.want)
		}
	}
	if _, _, err := cli.ReadImport(filepath.Join(dir, "missing.jsonl")); err == nil || !strings.HasPrefix(err.Error(), "the file could not be read: ") {
		t.Errorf("a missing file: %v", err)
	}
	path := filepath.Join(dir, "fits.jsonl")
	if err := os.WriteFile(path, make([]byte, protocol.MaxSessionImportBytes), 0o600); err != nil {
		t.Fatal(err)
	}
	if name, data, err := cli.ReadImport(path); err != nil || name != "fits.jsonl" || len(data) != protocol.MaxSessionImportBytes {
		t.Errorf("a 16 MiB file: %q %d %v", name, len(data), err)
	}
}
