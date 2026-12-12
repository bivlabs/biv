//go:build ui_live

package server_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/server"
	"github.com/bivlabs/biv/core/internal/testdata/activefixture"
)

type queueUIBackend struct {
	approvalBackend
	mu    sync.Mutex
	seed  int
	order []string
}

func (b *queueUIBackend) Complete(_ context.Context, input provider.Input, _ func(string) error) (provider.Turn, error) {
	prompt := ""
	for i := len(input.Messages) - 1; i >= 0; i-- {
		if input.Messages[i].Role == provider.User {
			prompt = input.Messages[i].Content
			break
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if prompt == "Queue fixture seed" {
		b.seed++
		if b.seed == 1 {
			return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "release-seed", Name: "ask_user",
				Arguments: json.RawMessage(`{"title":"Release the current task","prompt":"Keep this question waiting while editing the follow-up queue. Answer when the queued inputs are ready.","options":[],"multi_select":false,"required":true}`)}}}, nil
		}
		return provider.Turn{Text: "The seed finished normally."}, nil
	}
	b.order = append(b.order, prompt)
	switch prompt {
	case "B revised":
		return provider.Turn{}, errors.New("intentional queued fixture failure; later work must pause")
	case "C", "E":
		return provider.Turn{Text: "Completed queued input " + prompt + ". No external model was called."}, nil
	}
	return provider.Turn{}, fmt.Errorf("unexpected queued fixture input")
}

func TestFollowUpQueueUIFixture(t *testing.T) {
	root, err := os.MkdirTemp("/tmp", "biv-core-queue-ui-")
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
	ctx, deadline := context.WithTimeout(t.Context(), 15*time.Minute)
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
	backend := &queueUIBackend{}
	engine, err := activefixture.New(t, coreCtx, core.Config{Directory: profile, Credentials: approvalCredentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: backend}})
	if err != nil {
		if err := listener.Close(); err != nil {
			t.Error(err)
		}
		t.Fatal(err)
	}
	defer func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	}()
	request, err := core.ParseRequest(core.Request{RequestID: "queue-ui", Provider: provider.OpenAI,
		Auth: provider.APIKey, Model: "queue-fixture", Prompt: "Queue fixture seed", Workspace: workspace,
		Mode: "work", MaxTurns: 2, MaxTokens: 4096, Timeout: 850})
	if err != nil {
		t.Fatal(err)
	}
	run, err := engine.Submit(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	service := server.Server{Engine: engine, Stop: stop}
	host := &http.Server{Handler: service.Handler(), ReadHeaderTimeout: 5 * time.Second}
	done := make(chan error, 1)
	go func() { done <- host.Serve(listener) }()
	ready, err := json.Marshal(struct{ Socket, Workspace, Run, Session string }{
		server.Socket(profile), workspace, string(run.ID), string(run.SessionID)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fmt.Printf("QUEUE_UI_READY %s\n", ready); err != nil {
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
	view, events, _, err := engine.Queue(core.QueueKey{Workspace: workspace, SessionID: run.SessionID}, 0)
	if err != nil {
		t.Fatal(err)
	}
	backend.mu.Lock()
	order := strings.Join(backend.order, ",")
	backend.mu.Unlock()
	if order != "C,B revised,E" {
		t.Fatalf("execution order = %q", order)
	}
	counts := map[string]int{}
	for _, item := range view.Items {
		counts[item.State]++
	}
	if counts["completed"] != 2 || counts["failed"] != 1 || counts["withdrawn"] != 1 || len(view.Items) != 4 {
		t.Fatalf("queue outcomes = %v", counts)
	}
	actions := map[string]int{}
	for _, event := range events {
		if event.Change != nil {
			actions[event.Change.Action]++
		}
	}
	if actions["add"] != 4 || actions["edit"] != 1 || actions["move"] < 1 || actions["withdraw"] != 1 || actions["resume"] != 1 {
		t.Fatalf("queue controls = %v", actions)
	}
	if _, err := fmt.Println("QUEUE_UI_OK order=C,B-revised,E completed=2 failed=1 withdrawn=1 resumed=1"); err != nil {
		t.Fatal(err)
	}
}
