//go:build ui_live

package server_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/server"
	"github.com/bivlabs/biv/core/internal/testdata/activefixture"
)

func TestRemoteTransportUIFixture(t *testing.T) {
	directory, err := os.MkdirTemp("/tmp", "pp-remote-ui-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(directory); err != nil {
			t.Error(err)
		}
	})
	profile, workspace := filepath.Join(directory, "data"), filepath.Join(directory, "workspace")
	if err := os.MkdirAll(workspace, 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Minute)
	defer cancel()
	coreCtx, stop := context.WithCancel(ctx)
	defer stop()
	listener, release, err := server.Listen(profile)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := release(); err != nil {
			t.Error(err)
		}
	}()
	engine, err := activefixture.New(t, coreCtx, core.Config{Directory: profile, Credentials: approvalCredentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: &graphHTTPBackend{}}})
	if err != nil {
		if closeErr := listener.Close(); closeErr != nil {
			t.Error(closeErr)
		}
		t.Fatal(err)
	}
	defer func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	}()
	s := server.Server{Engine: engine, Stop: stop}
	if err := s.Serve(coreCtx, listener, func() error {
		data, err := json.Marshal(struct{ Socket, Workspace string }{server.Socket(profile), workspace})
		if err != nil {
			return err
		}
		_, err = fmt.Printf("REMOTE_UI_READY %s\n", data)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	runs := engine.List()
	if ctx.Err() != nil || len(runs) != 2 || runs[0].State != core.Completed || runs[1].State != core.Cancelled {
		t.Fatalf("remote fixture outcomes: %+v, %v", runs, ctx.Err())
	}
	if _, err := fmt.Println("REMOTE_UI_OK completed=1 explicitly-cancelled=1"); err != nil {
		t.Fatal(err)
	}
}
