package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/server"
)

func TestExtensionDecisionAndStorageVerification(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Chdir(t.TempDir())
	dir := t.TempDir()
	storageOK(t, os.Chmod(dir, 0700))
	release, err := server.LockInstance(dir)
	storageOK(t, err)
	func() {
		defer func() { storageOK(t, release()) }()
		path, err := resolveRuntimeStorage(t.Context(), dir)
		storageOK(t, err)
		s, err := openRuntimeState(t.Context(), dir, path, backends(nil))
		storageOK(t, err)
		defer func() { storageOK(t, s.close()) }()
		storageOK(t, os.Mkdir(filepath.Join(dir, "ext"), 0700))
		config := filepath.Join(dir, "ext", "mcp.json")
		define := func(arg string) {
			storageOK(t, os.WriteFile(config, []byte(`{"servers":{"clock":{"command":"/bin/date","args":["`+arg+`"]}}}`), 0600))
		}
		call := func(args ...string) string {
			t.Helper()
			var out bytes.Buffer
			storageOK(t, Run(t.Context(), append([]string{"--data-dir", dir, "ext"}, args...), Streams{Out: &out, Err: &out}))
			return out.String()
		}
		state := func(want string) {
			t.Helper()
			if got := call("list"); got != want+"\tuser\tmcp_server\t\"user/clock\"\n" {
				t.Fatalf("ext list: %q", got)
			}
		}
		define("-u")
		state("undecided")
		if got := call("enable", "user/clock"); !strings.HasPrefix(got, "Starts \"clock\": [\"/bin/date\" \"-u\"]\nEnabled ") {
			t.Fatal(got)
		}
		state("on")
		define("-R")
		state("undecided")
		call("disable", "user/clock")
		state("off")
	}()
	out, err := callStorage(t, dir, "verify")
	storageOK(t, err)
	if !strings.Contains(out, `"integrity":"ok"`) {
		t.Fatal(out)
	}
}
