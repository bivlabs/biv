package cli_test

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/bivlabs/biv/core/internal/cli"
	"github.com/bivlabs/biv/core/internal/client"
	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/server"
)

func TestAServedRuntimeHandsTheClaudeCodeRouteToItsEngine(t *testing.T) {
	cli.ServeEnvKeep(t)
	t.Setenv("PATH", t.TempDir())
	directory, err := os.MkdirTemp("/tmp", "ppserve")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(directory); err != nil {
			t.Error(err)
		}
	})
	quiet := cli.Streams{In: eofReader{}, Out: io.Discard, Err: io.Discard}
	if err := cli.Run(t.Context(), []string{"--data-dir", directory, "init"}, quiet); err != nil {
		t.Fatal(err)
	}
	ready, readyOut := io.Pipe()
	served := make(chan error, 1)
	ctx, stop := context.WithCancel(t.Context())
	go func() {
		served <- cli.Run(ctx, []string{"--data-dir", directory, "serve"}, cli.Streams{In: eofReader{}, Out: readyOut, Err: io.Discard})
		readyOut.Close()
	}()
	if _, err := bufio.NewReader(ready).ReadString('\n'); err != nil {
		t.Fatalf("the runtime did not become ready: %v", err)
	}
	t.Cleanup(func() {
		stop()
		if err := <-served; err != nil {
			t.Error(err)
		}
	})
	operator := client.NewWithCapability(server.Socket(directory), func() (string, error) {
		return control.ReadOperatorToken(filepath.Join(directory, "control"))
	})
	catalog := "/v1/models/catalog?provider=anthropic&auth=oauth"
	var refused *client.HTTPError
	if err := operator.Call(t.Context(), http.MethodGet, catalog, nil, nil); !errors.As(err, &refused) || refused.Code != "claude_code_route_off" {
		t.Fatalf("the Claude subscription was served with the route off: %v", err)
	}
	if _, _, err := claudeCodeCommand(t, directory, "enable", "--accept-terms", fakeClaudeCode(t)); err != nil {
		t.Fatal(err)
	}
	var listed provider.ModelCatalog
	if err := operator.Call(t.Context(), http.MethodGet, catalog, nil, &listed); err != nil || listed.Source != "roster" {
		t.Fatalf("the route turned on did not reach the engine: %+v %v", listed, err)
	}
}

type eofReader struct{}

func (eofReader) Read([]byte) (int, error) { return 0, io.EOF }
