package cli_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/activation"
	"github.com/bivlabs/biv/internal/cli"
	"github.com/bivlabs/biv/internal/protocol"
)

func TestLocalActivationCapturesOnlyNegotiatedExecutionPath(t *testing.T) {
	for _, tc := range []struct {
		name, path              string
		explicit, exec, tooLong bool
	}{
		{"local", "/caller/bin:/tools/bin", false, true, false},
		{"empty local path", "", false, true, false},
		{"connect only", "/caller/bin", true, true, false},
		{"no execution grant", "/caller/bin", false, false, false},
		{"longer than Biv Core takes", "/caller/bin:" + strings.Repeat("/x", p.MaxExecutionPath/2), false, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			local := newSetupHome(t)
			home := local.real
			t.Setenv("PATH", tc.path)
			t.Setenv("CLOUDFLARE_API_TOKEN", "do-not-forward-this-value")
			received := make(chan []byte, 1)
			h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.Method + " " + r.URL.Path {
				case "POST /v1/runs":
					body, err := io.ReadAll(r.Body)
					if err != nil {
						t.Error(err)
					}
					received <- body
					sendJSON(t, w, `{"id":"environment","session_id":"environment","state":"running","sequence":1}`)
				default:
					t.Errorf("unexpected operation: %s %s", r.Method, r.URL.Path)
					http.NotFound(w, r)
				}
			})
			registrationPath := filepath.Join(local.config, "runtime.json")
			if err := os.MkdirAll(filepath.Dir(registrationPath), 0700); err != nil {
				t.Fatal(err)
			}
			capabilityPath := filepath.Join(home, "client.json")
			capability, err := json.Marshal(map[string]any{"version": 1, "socket": h.socket, "token": "fixture-client"})
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(capabilityPath, capability, 0600); err != nil {
				t.Fatal(err)
			}
			registration, err := json.Marshal(activation.Registration{
				Version: 1, Executable: local.bivCore,
				SHA256: fileDigest(t, local.bivCore), Directory: filepath.Dir(h.socket), CapabilityFile: capabilityPath,
			})
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(registrationPath, registration, 0600); err != nil {
				t.Fatal(err)
			}
			args := []string{"run", "--model-slot", "work", "--prompt", "Inspect the project.",
				"--workspace", home, "--request-id", "environment", "--memory=off", "--research=false", "--detach"}
			if !tc.exec {
				args = append(args, "--allow-exec=false")
			}
			if tc.explicit {
				args = append([]string{"--core-socket", h.socket}, args...)
			}
			var output bytes.Buffer
			if err := cli.Run(bounded(t), args, cli.Streams{In: strings.NewReader(""), Out: &output, Err: io.Discard}); err != nil {
				t.Fatal(err)
			}
			body := <-received
			var request protocol.Request
			if err := json.Unmarshal(body, &request); err != nil {
				t.Fatal(err)
			}
			want := !tc.explicit && tc.exec && !tc.tooLong
			if (request.ExecutionPath != nil) != want || want && *request.ExecutionPath != tc.path {
				t.Fatalf("wrong path snapshot: %s", body)
			}
			if strings.Contains(string(body), "do-not-forward-this-value") {
				t.Fatal("caller credential entered the work request")
			}
		})
	}
}
