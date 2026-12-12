package cli_test

import (
	"bytes"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/cli"
)

type preparationReceipt struct {
	Version int  `json:"version"`
	Started bool `json:"started"`
	Runtime struct {
		Product    string   `json:"product"`
		Version    int      `json:"version"`
		InstanceID string   `json:"instance_id"`
		PID        int      `json:"pid"`
		Socket     string   `json:"socket"`
		Directory  string   `json:"data_dir"`
		Features   []string `json:"features"`
	} `json:"runtime"`
}

func TestPrepareReusesTheServingInstanceWithoutProviderCalls(t *testing.T) {
	h := newHarness(t, func(http.ResponseWriter, *http.Request) {
		t.Error("preparation contacted a provider")
	})
	invoke := func(input string) ([]byte, error) {
		var out, diagnostics bytes.Buffer
		err := cli.Run(t.Context(), []string{"--data-dir", h.directory, "prepare", "--request-stdin"},
			cli.Streams{In: strings.NewReader(input), Out: &out, Err: &diagnostics})
		return out.Bytes(), err
	}
	request := `{"version":1,"required_features":["runtime.prepare.v1"]}`
	var instance string
	for range 2 {
		data, err := invoke(request)
		if err != nil {
			t.Fatalf("prepare could not reuse the serving runtime: %v", err)
		}
		var receipt preparationReceipt
		if err := json.Unmarshal(data, &receipt); err != nil {
			t.Fatal(err)
		}
		if receipt.Version != 1 || receipt.Started || receipt.Runtime.Product != "biv-core" ||
			receipt.Runtime.Version != 1 || receipt.Runtime.InstanceID == "" ||
			receipt.Runtime.PID != os.Getpid() || receipt.Runtime.Directory != h.directory ||
			receipt.Runtime.Socket != filepath.Join(h.directory, "core.sock") {
			t.Fatalf("preparation did not identify the serving instance: %+v", receipt)
		}
		if instance != "" && receipt.Runtime.InstanceID != instance {
			t.Fatal("preparation replaced the existing instance")
		}
		instance = receipt.Runtime.InstanceID
	}
	if len(h.engine.List()) != 0 {
		t.Fatal("preparation submitted work")
	}
}

func TestPrepareRejectsUnsupportedRequestsWithoutChangingTheRuntime(t *testing.T) {
	h := newHarness(t, func(http.ResponseWriter, *http.Request) {
		t.Error("invalid preparation contacted a provider")
	})
	for _, input := range []string{
		`null`,
		`{}`,
		`{"version":2}`,
		`{"version":1,"required_features":["not-installed.v9"]}`,
		`{"version":1,"unknown":true}`,
		`{"version":1} {"version":1}`,
	} {
		t.Run(input, func(t *testing.T) {
			var out, diagnostics bytes.Buffer
			err := cli.Run(t.Context(), []string{"--data-dir", h.directory, "prepare", "--request-stdin"},
				cli.Streams{In: strings.NewReader(input), Out: &out, Err: &diagnostics})
			if err == nil || out.Len() != 0 {
				t.Fatalf("unsupported preparation returned a success receipt: %s, %v", out.Bytes(), err)
			}
			if _, err := h.run(t.Context(), "health"); err != nil {
				t.Fatalf("preparation disrupted the existing instance: %v", err)
			}
		})
	}
	if len(h.engine.List()) != 0 {
		t.Fatal("invalid preparation submitted work")
	}
}

func TestPrepareLeavesARespondingLegacyInstanceUntouched(t *testing.T) {
	directory := preparationDirectory(t)
	listener, err := net.Listen("unix", filepath.Join(directory, "core.sock"))
	if err != nil {
		t.Fatal(err)
	}
	host := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/health" {
			t.Errorf("preparation called a non-readiness path: %s", r.URL.Path)
		}
		if err := json.NewEncoder(w).Encode(map[string]any{"product": "biv-core", "version": 1, "pid": os.Getpid()}); err != nil {
			t.Error(err)
		}
	}))
	if err := host.Listener.Close(); err != nil {
		t.Fatal(err)
	}
	host.Listener = listener
	host.Start()
	t.Cleanup(host.Close)
	var out, diagnostic bytes.Buffer
	err = cli.Run(t.Context(), []string{"--data-dir", directory, "prepare", "--request-stdin"},
		cli.Streams{In: strings.NewReader(`{"version":1,"required_features":["runtime.clients.v1"]}`), Out: &out, Err: &diagnostic})
	if err == nil || !strings.Contains(err.Error(), "incompatible") || out.Len() != 0 {
		t.Fatalf("legacy instance was accepted as a prepared service: %v", err)
	}
	if err := cli.Run(t.Context(), []string{"--data-dir", directory, "health"},
		cli.Streams{In: strings.NewReader(""), Out: &out, Err: &diagnostic}); err != nil {
		t.Fatalf("incompatible instance was stopped or replaced: %v", err)
	}
	for _, name := range []string{"core.lock", "core.log", "prepare.lock"} {
		if _, err := os.Stat(filepath.Join(directory, name)); !os.IsNotExist(err) {
			t.Fatalf("preparation attempted to replace a responding legacy instance: %s %v", name, err)
		}
	}
}
