//go:build ui_live && lsp_live

package server_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"go/format"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/lsp"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/server"
	"github.com/bivlabs/biv/core/internal/testdata/activefixture"
)

func TestLSPEditUIFixture(t *testing.T) {
	gopls, err := exec.LookPath("gopls")
	if err != nil {
		t.Fatal(err)
	}
	for key, value := range map[string]string{"GOPROXY": "off", "GOSUMDB": "off", "GOWORK": "off", "GOTOOLCHAIN": "local"} {
		t.Setenv(key, value)
	}
	root, err := os.MkdirTemp("/tmp", "biv-core-lsp-edits-ui-")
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
	for name, content := range map[string]string{
		"go.mod":      "module example.test/lsp-edit-ui\n\ngo 1.26.0\n",
		"main.go":     "package demo\n\nimport \"fmt\"\n\nvar OldName=1\n\nfunc Value() int{return OldName}\n",
		"other.go":    "package demo\n\nfunc Other() int { return OldName }\n",
		"complete.go": "package demo\n\nvar Completed = 0\n",
	} {
		if err := os.WriteFile(filepath.Join(workspace, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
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
	language, err := engine.LSP.Start(ctx, lsp.StartRequest{RequestID: "live-edit-ui", Workspace: workspace,
		LanguageID: "go", Argv: []string{gopls, "serve"}})
	if err != nil {
		t.Fatal(err)
	}
	request, err := core.ParseRequest(core.Request{RequestID: "lsp-edit-owner", Provider: provider.OpenAI, Auth: provider.APIKey,
		Model: "lsp-edit-fixture", Workspace: workspace, Mode: "work", AllowWrite: true, ApprovalPolicy: "ask",
		Prompt: "Review and explicitly select LSP changes in this temporary workspace.", MaxTurns: 1, MaxTokens: 1000, Timeout: 30})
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
				t.Fatalf("fixture owner failed: %+v", current)
			}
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
	ready, err := json.Marshal(struct{ Socket, Workspace, Run, Server string }{
		server.Socket(profile), workspace, string(run.ID), language.ID})
	if err != nil {
		t.Fatal(err)
	}
	fmt.Printf("LSP_EDIT_UI_READY %s\n", ready)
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
	main, err := os.ReadFile(filepath.Join(workspace, "main.go"))
	if err != nil {
		t.Fatal(err)
	}
	formatted, err := format.Source(main)
	if err != nil || !bytes.Equal(formatted, main) || bytes.Contains(main, []byte(`"fmt"`)) || !bytes.Contains(main, []byte("NewName")) {
		t.Fatalf("format/import/rename result: %q %v", main, err)
	}
	for _, name := range []string{"main.go", "other.go", "complete.go"} {
		data, err := os.ReadFile(filepath.Join(workspace, name))
		if err != nil || !bytes.Contains(data, []byte("NewName")) || bytes.Contains(data, []byte("OldName")) {
			t.Fatalf("selected edits for %s: %q %v", name, data, err)
		}
	}
	_, events, _, err := engine.Snapshot(run.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	counts := map[string]int{}
	methods := map[string]bool{}
	for _, event := range events {
		if review := event.LSPEditReview; review != nil {
			methods[review.Request.Query.Method] = true
		}
		if receipt := event.LSPEditReceipt; receipt != nil && event.Kind == "lsp_edit_finished" {
			counts[receipt.State]++
		}
	}
	for _, method := range strings.Fields("rename code_action formatting completion") {
		if !methods[method] {
			t.Fatal("missing actual language-server query", method)
		}
	}
	if counts["applied"] != 4 || counts["denied"] != 1 || counts["partial"] != 0 || counts["unverified"] != 0 {
		t.Fatalf("unexpected action receipts: %v", counts)
	}
	fmt.Println("LSP_EDIT_UI_OK applied=4 denied=1 real_gopls=true exact_files=true")
}
