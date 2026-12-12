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

func TestCapabilityFileRejectsMismatchedOrPublicDelivery(t *testing.T) {
	for _, kind := range []string{"socket", "mode", "symlink", "hardlink", "trailing", "unknown", "control"} {
		t.Run(kind, func(t *testing.T) {
			directory := t.TempDir()
			path := filepath.Join(directory, "client.json")
			data := `{"version":1,"socket":"/selected/core.sock","token":"private-fixture-token"}`
			mode := os.FileMode(0600)
			switch kind {
			case "socket":
				data = strings.Replace(data, "/selected/", "/other/", 1)
			case "mode":
				mode = 0644
			case "trailing":
				data += ` {}`
			case "unknown":
				data = strings.Replace(data, `"version":1`, `"version":1,"admin":true`, 1)
			case "control":
				data = strings.Replace(data, "private-fixture-token", `private\nfixture`, 1)
			}
			if err := os.WriteFile(path, []byte(data), mode); err != nil {
				t.Fatal(err)
			}
			if kind == "symlink" || kind == "hardlink" {
				alias := filepath.Join(directory, "alias")
				var err error
				if kind == "symlink" {
					err = os.Symlink(path, alias)
					path = alias
				} else {
					err = os.Link(path, alias)
				}
				if err != nil {
					t.Fatal(err)
				}
			}
			token, err := activation.ReadCapability(path, "/selected/core.sock")
			if token != "" || !errors.Is(err, activation.ErrCapability) || strings.Contains(err.Error(), "private") {
				t.Fatalf("invalid private delivery was accepted or echoed: %v", err)
			}
		})
	}
}

func TestRegistrationCannotSendCapabilityToAnotherSocketOrStartHelper(t *testing.T) {
	f := runtimeBoundary(t, false)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	f.writeRegistration(t, filepath.Join(home, ".biv", "settings", "runtime.json"))
	data, err := json.Marshal(struct {
		Version int    `json:"version"`
		Socket  string `json:"socket"`
		Token   string `json:"token"`
	}{1, filepath.Join(f.directory, "different.sock"), "private-fixture-token"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.registration.CapabilityFile, data, 0600); err != nil {
		t.Fatal(err)
	}
	err = cli.Run(t.Context(), []string{"status"}, cli.Streams{In: strings.NewReader(""), Out: io.Discard, Err: io.Discard})
	if !errors.Is(err, activation.ErrCapability) || f.health.Load() != 0 || f.runs.Load() != 0 {
		t.Fatalf("mismatched capability reached helper or application: %v", err)
	}
	if _, err := os.Stat(filepath.Join(f.directory, "preparation-calls")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("mismatched delivery launched the helper: %v", err)
	}
}
