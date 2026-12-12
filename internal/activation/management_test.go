package activation_test

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bivlabs/biv/internal/activation"
	"github.com/bivlabs/biv/internal/cli"
)

func TestManagementRegistrationIsOptionalLazyAndEndpointBound(t *testing.T) {
	for _, kind := range []string{"absent", "missing", "valid", "wrong socket", "relative"} {
		t.Run(kind, func(t *testing.T) {
			directory := t.TempDir()
			socket := filepath.Join(directory, "core.sock")
			registration := activation.Registration{Version: 1, Executable: filepath.Join(directory, "unused"),
				SHA256: strings.Repeat("a", 64), Directory: directory, CapabilityFile: filepath.Join(directory, "ordinary")}
			if kind != "absent" {
				registration.ManagementCapabilityFile = filepath.Join(directory, "management")
			}
			if kind == "relative" {
				registration.ManagementCapabilityFile = "relative"
			}
			if kind == "valid" || kind == "wrong socket" {
				deliverySocket := socket
				if kind == "wrong socket" {
					deliverySocket += ".other"
				}
				data, err := json.Marshal(struct {
					Version int    `json:"version"`
					Socket  string `json:"socket"`
					Token   string `json:"token"`
				}{1, deliverySocket, "management-fixture"})
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(registration.ManagementCapabilityFile, data, 0600); err != nil {
					t.Fatal(err)
				}
			}
			data, err := json.Marshal(registration)
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(directory, "runtime.json")
			if err := os.WriteFile(path, data, 0600); err != nil {
				t.Fatal(err)
			}
			connection := activation.New(path, "/unused")
			configured, err := connection.ManagementConfigured(t.Context())
			if kind == "relative" {
				if err == nil {
					t.Fatal("relative management path accepted")
				}
				return
			}
			if err != nil || configured != (kind != "absent") {
				t.Fatalf("public metadata read loaded private file: %t %v", configured, err)
			}
			token, err := connection.ManagementCapability(t.Context())
			if kind == "valid" {
				if err != nil || token != "management-fixture" {
					t.Fatalf("selected delivery unavailable: %v", err)
				}
			} else if token != "" || !errors.Is(err, activation.ErrCapability) {
				t.Fatalf("missing or invalid delivery fell back: %v", err)
			}
			if _, err := os.Stat(filepath.Join(directory, "preparation-calls")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("public or capability read launched prepare: %v", err)
			}
		})
	}
}

func TestMalformedAuthDoesNotPrepareRegisteredRuntime(t *testing.T) {
	f := runtimeBoundary(t, false)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	f.writeRegistration(t, filepath.Join(home, ".biv", "settings", "runtime.json"))
	err := cli.Run(t.Context(), []string{"auth", "set-key", "--provider", "openai", "--stdin"},
		cli.Streams{In: strings.NewReader("private-fixture"), Out: io.Discard, Err: io.Discard})
	if err == nil || f.health.Load() != 0 || f.runs.Load() != 0 {
		t.Fatalf("malformed auth reached runtime: %v", err)
	}
	if _, err := os.Stat(filepath.Join(f.directory, "preparation-calls")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("malformed auth launched helper: %v", err)
	}
}
