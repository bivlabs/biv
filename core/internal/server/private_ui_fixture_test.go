//go:build ui_live

package server_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/processes"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/server"
	"github.com/bivlabs/biv/core/internal/testdata/activefixture"
)

type privateUIBackend struct {
	approvalBackend
	turn atomic.Int32
}

func (b *privateUIBackend) Complete(context.Context, provider.Input, func(string) error) (provider.Turn, error) {
	if b.turn.Add(1) == 1 {
		return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "private-terminal", Name: "process_start",
			Arguments: json.RawMessage(`{"request_id":"private-helper","argv":["/bin/sh","-c","stty -echo; printf 'Password: '; IFS= read -r private; stty echo; test -n \"$private\" || exit 17; unset private; printf '\\nPRIVATE_OK\\n'"],"timeout_seconds":600,"pty":true,"cols":80,"rows":24}`)}}}, nil
	}
	return provider.Turn{Text: "The synthetic private-input helper is running. Use the process panel's private control. No external model was called."}, nil
}

func TestPrivateInputUIFixture(t *testing.T) {
	root, err := os.MkdirTemp("/tmp", "biv-core-private-ui-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(root); err != nil {
			t.Error(err)
		}
	})
	profile, workspace := filepath.Join(root, "data"), filepath.Join(root, "workspace")
	if err := os.MkdirAll(workspace, 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Minute)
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
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: &privateUIBackend{}}})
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
	request, err := core.ParseRequest(core.Request{RequestID: "private-ui", Provider: provider.OpenAI,
		Auth: provider.APIKey, Model: "private-fixture", Prompt: "Start a synthetic private input helper",
		Workspace: workspace, Mode: "work", MaxTurns: 2, MaxTokens: 4096, Timeout: 600, AllowExec: true})
	if err != nil {
		t.Fatal(err)
	}
	run, err := engine.Submit(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	for {
		current, _, changed, err := engine.Snapshot(run.ID, 0)
		if err != nil {
			t.Fatal(err)
		}
		if current.State != core.Running {
			if current.State != core.Completed {
				t.Fatal(current)
			}
			break
		}
		select {
		case <-changed:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	list := engine.Processes.List()
	if len(list) != 1 {
		t.Fatalf("fixture did not create one process: %d", len(list))
	}
	process := list[0]
	for {
		view, changed, err := engine.Processes.Snapshot(process.ID, 0)
		if err != nil {
			t.Fatal(err)
		}
		var output []byte
		for _, event := range view.Events {
			output = append(output, event.Data...)
		}
		if bytes.HasSuffix(output, []byte("Password: ")) {
			break
		}
		select {
		case <-changed:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	service := server.Server{Engine: engine, Stop: stop}
	host := &http.Server{Handler: service.Handler(), ReadHeaderTimeout: 5 * time.Second}
	done := make(chan error, 1)
	go func() { done <- host.Serve(listener) }()
	ready, err := json.Marshal(struct{ Socket, Workspace, Run, Process string }{
		server.Socket(profile), workspace, string(run.ID), process.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fmt.Printf("PRIVATE_UI_READY %s\n", ready); err != nil {
		t.Fatal(err)
	}
	<-coreCtx.Done()
	closeCtx, closeCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer closeCancel()
	if err := host.Shutdown(closeCtx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != http.ErrServerClosed {
		t.Fatal(err)
	}
	if ctx.Err() != nil {
		t.Fatal("manual controller did not finish", ctx.Err())
	}
	view, _, err := engine.Processes.Snapshot(process.ID, 0)
	if err != nil || view.Process.State != processes.Completed || view.Process.ExitCode == nil || *view.Process.ExitCode != 0 {
		t.Fatalf("private helper did not complete: %+v %v", view.Process, err)
	}
	written := 0
	for _, event := range view.Events {
		if event.Input != nil {
			t.Fatal("private value entered the ordinary input queue")
		}
		if event.Secret != nil && event.Secret.State == "written" {
			written++
		}
	}
	if written != 1 {
		t.Fatalf("private delivery count: %d", written)
	}
	value := []byte("synthetic-private-ui-한글")
	encoded := []byte(base64.StdEncoding.EncodeToString(value))
	if err := filepath.WalkDir(profile, func(path string, entry os.DirEntry, err error) error {
		if err != nil || !entry.Type().IsRegular() {
			return err
		}
		data, err := os.ReadFile(path)
		if err == nil && (bytes.Contains(data, value) || bytes.Contains(data, encoded)) {
			return fmt.Errorf("synthetic private value leaked into %s", path)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := fmt.Println("PRIVATE_UI_OK written=1 process_completed=true ordinary_input=0 journal_value_absent=true"); err != nil {
		t.Fatal(err)
	}
}
