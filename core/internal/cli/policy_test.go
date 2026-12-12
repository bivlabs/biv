package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/bivlabs/biv/core/internal/cli"
	"github.com/bivlabs/biv/core/internal/policy"
)

func TestPolicyCLIRegistersAnImmutableArtifactWithoutLaunchingIt(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	directory := filepath.Join(t.TempDir(), "core")
	run := func(args ...string) []byte {
		t.Helper()
		var out, diagnostics bytes.Buffer
		err := cli.Run(context.Background(), append([]string{"--data-dir", directory}, args...), cli.Streams{
			In: bytes.NewReader(nil), Out: &out, Err: &diagnostics})
		if err != nil {
			t.Fatalf("policy command: %v %s", err, diagnostics.String())
		}
		return out.Bytes()
	}
	var installed policy.Artifact
	if err := json.Unmarshal(run("policy", "install", executable), &installed); err != nil {
		t.Fatal(err)
	}
	var artifacts []policy.Artifact
	if err := json.Unmarshal(run("policy", "list"), &artifacts); err != nil {
		t.Fatal(err)
	}
	if len(artifacts) != 1 || artifacts[0] != installed || installed.Bytes == 0 {
		t.Fatalf("installed bytes were not registered by digest: %+v %+v", installed, artifacts)
	}
	info, err := os.Lstat(filepath.Join(directory, "policies", installed.SHA256))
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0500 || info.Size() != installed.Bytes {
		t.Fatalf("policy CLI did not create the immutable executable: %v %v", info, err)
	}
}
