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
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/server"
	"github.com/bivlabs/biv/core/internal/testdata/activefixture"
)

type questionUIBackend struct {
	approvalBackend
	turn atomic.Int32
}

func (b *questionUIBackend) Complete(_ context.Context, input provider.Input, _ func(string) error) (provider.Turn, error) {
	switch b.turn.Add(1) {
	case 1:
		return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "format", Name: "ask_user", Arguments: json.RawMessage(
			`{"title":"Report format","prompt":"Choose the report format. This answer selects content; a file action will still require its own approval.","options":[{"id":"text","label":"Plain text","description":"Easy to edit and search, but it does not keep page layout."},{"id":"html","label":"HTML","description":"Keeps layout and supports linked references, but needs a browser to read."}],"multi_select":false,"required":true}`)}}}, nil
	case 2:
		var answer core.QuestionAnswer
		message := input.Messages[len(input.Messages)-1]
		if message.IsError || json.Unmarshal([]byte(message.Content), &answer) != nil ||
			len(answer.Choices) != 1 || answer.Choices[0] != "html" || answer.Text == "" || answer.Skipped {
			return provider.Turn{}, fmt.Errorf("fixture did not receive the selected option and free text")
		}
		return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "write", Name: "write_file",
			Arguments: json.RawMessage(`{"path":"must-not-exist.txt","content":"Question answers are not action grants.\n"}`)}}}, nil
	case 3:
		last := input.Messages[len(input.Messages)-1]
		if !last.IsError || !strings.Contains(last.Content, "operator denied action") {
			return provider.Turn{}, fmt.Errorf("fixture expected the separate action to be denied")
		}
		return provider.Turn{Text: "The question was answered. The separate file action was denied and did not run. No external model was called."}, nil
	}
	return provider.Turn{}, fmt.Errorf("unexpected fixture turn")
}

func TestQuestionUIFixture(t *testing.T) {
	root, err := os.MkdirTemp("/tmp", "biv-core-question-ui-")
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
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: &questionUIBackend{}}})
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
	request, err := core.ParseRequest(core.Request{RequestID: "question-ui", Provider: provider.OpenAI,
		Auth: provider.APIKey, Model: "question-fixture", Prompt: "Exercise the structured question and separate approval",
		Workspace: workspace, Mode: "work", MaxTurns: 3, MaxTokens: 4096, Timeout: 700,
		AllowWrite: true, ApprovalPolicy: "ask"})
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
	ready, err := json.Marshal(struct{ Socket, Workspace, Run string }{server.Socket(profile), workspace, string(run.ID)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fmt.Printf("QUESTION_UI_READY %s\n", ready); err != nil {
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
	final, events, _, err := engine.Snapshot(run.ID, 0)
	if err != nil || final.State != core.Completed {
		t.Fatalf("fixture did not complete: %+v %v", final, err)
	}
	answers, denials := 0, 0
	for _, event := range events {
		if event.Kind == "question_answered" && event.Answer != nil {
			answers++
		}
		if event.Kind == "approval_decided" && event.ApprovalDecision != nil && event.ApprovalDecision.Decision == "deny" {
			denials++
		}
	}
	if _, err := os.Stat(filepath.Join(workspace, "must-not-exist.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("question answer authorized a file action: %v", err)
	}
	if answers != 1 || denials != 1 {
		t.Fatalf("wrong question/approval count: %d/%d", answers, denials)
	}
	if _, err := fmt.Println("QUESTION_UI_OK answers=1 separate_denials=1 file_absent=true"); err != nil {
		t.Fatal(err)
	}
}
