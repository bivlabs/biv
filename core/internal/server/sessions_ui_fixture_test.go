//go:build ui_live

package server_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/server"
	"github.com/bivlabs/biv/core/internal/testdata/activefixture"
)

type sessionsUIBackend struct{ approvalBackend }

func (*sessionsUIBackend) Complete(_ context.Context, input provider.Input, _ func(string) error) (provider.Turn, error) {
	prompt := ""
	for _, message := range input.Messages {
		if message.Role == provider.User {
			prompt = message.Content
		}
	}
	return provider.Turn{Text: "Local fixture response: " + prompt + ". No files were changed."}, nil
}

func TestSessionNavigationUIFixture(t *testing.T) {
	root, err := os.MkdirTemp("/tmp", "biv-core-sessions-ui-")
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
	sentinel := filepath.Join(workspace, "keep.txt")
	if err := os.WriteFile(sentinel, []byte("unchanged workspace\n"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, deadline := context.WithTimeout(t.Context(), 20*time.Minute)
	defer deadline()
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
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: &sessionsUIBackend{}}})
	if err != nil {
		_ = listener.Close()
		t.Fatal(err)
	}
	defer func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	}()
	request := core.Request{Provider: provider.OpenAI, Auth: provider.APIKey, Model: "sessions-fixture",
		Workspace: workspace, Mode: "plan", MaxTurns: 1, MaxTokens: 1000, Timeout: 30}
	submit := func(input core.Request) core.Run {
		t.Helper()
		input, err := core.ParseRequest(input)
		if err != nil {
			t.Fatal(err)
		}
		run, err := engine.Submit(ctx, input)
		if err != nil {
			t.Fatal(err)
		}
		waitCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		for {
			current, _, changed, err := engine.Snapshot(run.ID, 0)
			if err != nil {
				t.Fatal(err)
			}
			if current.State != core.Running {
				if current.State != core.Completed {
					t.Fatalf("seed run failed: %+v", current)
				}
				return current
			}
			select {
			case <-changed:
			case <-waitCtx.Done():
				t.Fatal(waitCtx.Err())
			}
		}
	}
	request.RequestID, request.Prompt = "original", "Original design with an early decision"
	original := submit(request)
	request.RequestID, request.Prompt, request.SessionID = "continue", "Continue the original design", original.SessionID
	continuation := submit(request)
	request.RequestID, request.Prompt, request.SessionID = "alternative", "Try another design", ""
	request.Fork = &core.ForkReference{RunID: original.ID, Sequence: original.Sequence}
	branch := submit(request)
	request.RequestID, request.Prompt, request.Fork = "independent", "Unrelated documentation task", nil
	independent := submit(request)
	for _, seed := range []struct {
		run  core.Run
		name string
	}{{original, "Original plan"}, {branch, "Alternate path"}, {independent, "Documentation"}} {
		if _, err := engine.ChangeSessionLabel(ctx, core.SessionLabelChange{Workspace: workspace,
			SessionID: seed.run.SessionID, RequestID: "label-" + string(seed.run.ID), Label: seed.name}); err != nil {
			t.Fatal(err)
		}
	}
	service := server.Server{Engine: engine, Stop: stop}
	host := &http.Server{Handler: service.Handler(), ReadHeaderTimeout: 5 * time.Second}
	done := make(chan error, 1)
	go func() { done <- host.Serve(listener) }()
	ready, err := json.Marshal(struct{ Socket, Workspace, Original, Continuation, Branch, Independent string }{
		server.Socket(profile), workspace, string(original.ID), string(continuation.ID), string(branch.ID), string(independent.ID)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fmt.Printf("SESSIONS_UI_READY %s\n", ready); err != nil {
		t.Fatal(err)
	}
	<-coreCtx.Done()
	closeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := host.Shutdown(closeCtx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != http.ErrServerClosed {
		t.Fatal(err)
	}
	if ctx.Err() != nil {
		t.Fatal("manual controller did not finish", ctx.Err())
	}
	labels, err := engine.SessionLabels(workspace)
	if err != nil {
		t.Fatal(err)
	}
	renamed := false
	for _, label := range labels {
		if label.SessionID == branch.SessionID && label.Label == "Reviewed branch" {
			renamed = true
		}
	}
	forked := false
	for _, run := range engine.List() {
		if run.Request.Prompt == "Fork from the early event" && run.Request.Fork != nil &&
			run.Request.Fork.RunID == original.ID && run.Request.Fork.Sequence == 1 && run.State == core.Completed {
			forked = true
		}
	}
	data, err := os.ReadFile(sentinel)
	if err != nil || string(data) != "unchanged workspace\n" || !renamed || !forked {
		t.Fatalf("session gate: renamed=%v forked=%v workspace=%q err=%v", renamed, forked, data, err)
	}
	fmt.Println("SESSIONS_UI_OK label_saved=true exact_event_fork=true workspace_unchanged=true")
}
