package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/bivlabs/biv/core/internal/browser"
	"github.com/bivlabs/biv/core/internal/cli"
)

func TestBrowserConfigurationDoesNotStartCoreOrOpenAProfile(t *testing.T) {
	directory := t.TempDir()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) error {
		t.Helper()
		return cli.Run(context.Background(), append([]string{"--data-dir", directory}, args...),
			cli.Streams{In: new(bytes.Buffer), Out: new(bytes.Buffer), Err: new(bytes.Buffer)})
	}
	if err := run("browser", "configure", "--executable", executable); err != nil {
		t.Fatal(err)
	}
	if err := run("browser", "profile", "create", "research", "--origin", "https://example.com"); err != nil {
		t.Fatal(err)
	}
	profilePath := filepath.Join(directory, "browser", "profiles", "research", "profile.json")
	data, err := os.ReadFile(profilePath)
	if err != nil {
		t.Fatal(err)
	}
	var profile browser.Profile
	if err := json.Unmarshal(data, &profile); err != nil || profile.Ready {
		t.Fatalf("new profile did not remain pending: %+v %v", profile, err)
	}
	if err := run("browser", "profile", "ready", "research"); err != nil {
		t.Fatal(err)
	}
	data, err = os.ReadFile(profilePath)
	if err != nil || json.Unmarshal(data, &profile) != nil || !profile.Ready {
		t.Fatalf("explicit readiness not retained: %+v %v", profile, err)
	}
	for _, absent := range []string{"core.sock", "credentials", "browser/profiles/research/data"} {
		if _, err := os.Stat(filepath.Join(directory, absent)); !os.IsNotExist(err) {
			t.Fatalf("configuration created an execution/authentication side effect: %s %v", absent, err)
		}
	}
}
