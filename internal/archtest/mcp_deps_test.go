package archtest

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestBuilderDoesNotImportMCPSDK(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "go", "list", "-mod=readonly", "-deps", "-test", "./...")
	cmd.Dir = "../.."
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOPROXY=off")
	data, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go list: %v: %s", err, data)
	}
	for path := range strings.Lines(string(data)) {
		if inTree(strings.TrimSpace(path), "github.com/modelcontextprotocol/go-sdk") {
			t.Errorf("builder depends on %s", strings.TrimSpace(path))
		}
	}
}
