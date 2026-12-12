package cli_test

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bivlabs/biv/internal/activation"
	"github.com/bivlabs/biv/internal/cli"
)

func TestConfigReportsEffectivePublicSettingsWithoutPreparingOrReadingCapabilities(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("BIV_SCREEN", "full")
	t.Setenv("NO_COLOR", "private-environment-value")
	path := filepath.Join(home, ".biv", "settings", "runtime.json")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	registration := activation.Registration{Version: 1, Executable: filepath.Join(home, "missing-executable"),
		SHA256: strings.Repeat("0", 64), Directory: filepath.Join(home, "registered"),
		CapabilityFile: filepath.Join(home, "task-key"), ManagementCapabilityFile: filepath.Join(home, "management-key")}
	for _, file := range []string{registration.CapabilityFile, registration.ManagementCapabilityFile} {
		if err := os.WriteFile(file, []byte("private-invalid-capability"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	data, err := json.Marshal(registration)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	for _, explicit := range []bool{false, true} {
		t.Run(map[bool]string{false: "registration", true: "explicit"}[explicit], func(t *testing.T) {
			args := []string{"--workspace", filepath.Join(home, "workspace"), "--session", "session_1"}
			wantSocket, wantSource := filepath.Join(registration.Directory, "core.sock"), "registration"
			if explicit {
				args = append(args, "--core-socket", filepath.Join(home, "selected.sock"), "--capability-file", registration.CapabilityFile)
				wantSocket, wantSource = filepath.Join(home, "selected.sock"), "flag"
				if err := os.WriteFile(path, []byte(`{"unknown":"private-registration-value"}`), 0600); err != nil {
					t.Fatal(err)
				}
			}
			var output bytes.Buffer
			err := cli.Run(bounded(t), append(args, "config", "show"), cli.Streams{In: strings.NewReader(""), Out: &output, Err: io.Discard})
			if err != nil {
				t.Fatal(err)
			}
			var got struct {
				Endpoint struct {
					Socket, Source string
					ConnectOnly    bool `json:"connect_only"`
				}
				Registration       struct{ Present, Ignored bool }
				Workspace, Session string
				WorkspaceSource    string `json:"workspace_source"`
				Display            struct {
					FullScreen bool `json:"full_screen"`
					NoColor    bool `json:"no_color"`
				}
			}
			if err := json.Unmarshal(output.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			if got.Endpoint.Socket != wantSocket || got.Endpoint.Source != wantSource || got.Endpoint.ConnectOnly != explicit ||
				got.Registration.Present == explicit || got.Registration.Ignored != explicit ||
				got.Workspace != filepath.Join(home, "workspace") || got.Session != "session_1" ||
				got.WorkspaceSource != "flag" ||
				!got.Display.FullScreen || !got.Display.NoColor {
				t.Fatalf("effective configuration mismatch: %s", output.Bytes())
			}
			if strings.Contains(output.String(), "private-") {
				t.Fatalf("configuration exposed private values: %s", output.Bytes())
			}
			if _, err := os.Stat(registration.Directory); !os.IsNotExist(err) {
				t.Fatalf("configuration inspection prepared a profile: %v", err)
			}
		})
	}
}

func TestOfflineDiscoveryIgnoresUnavailableRegistrationAndPrivateDelivery(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	for _, args := range [][]string{{"--version"}, {"help"}, {"help", "skills"}, {"completion", "bash"}} {
		var output bytes.Buffer
		input := append([]string{"--core-socket", filepath.Join(home, "missing.sock"),
			"--capability-file", filepath.Join(home, "unreadable-key")}, args...)
		err := cli.Run(bounded(t), input, cli.Streams{In: strings.NewReader(""), Out: &output, Err: io.Discard})
		if err != nil || output.Len() == 0 {
			t.Fatalf("%v: output=%q err=%v", args, output.String(), err)
		}
	}
	files, err := os.ReadDir(home)
	if err != nil || len(files) != 0 {
		t.Fatalf("offline discovery created configuration: %v %v", files, err)
	}
}
