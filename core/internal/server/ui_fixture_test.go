//go:build ui_live

package server_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/processes"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/server"
	"github.com/bivlabs/biv/core/internal/testdata/activefixture"
)

type uiFixtureBackend struct {
	approvalBackend
	turns atomic.Int32
}

func (b *uiFixtureBackend) Complete(context.Context, provider.Input, func(string) error) (provider.Turn, error) {
	if b.turns.Add(1) == 1 {
		return provider.Turn{ToolCalls: []provider.ToolCall{
			{ID: "fixture-write", Name: "write_file", Arguments: []byte(`{"path":"approved.txt","content":"UI approved 한글\n"}`)},
			{ID: "fixture-denied", Name: "run_command", Arguments: []byte(`{"argv":["/bin/sh","-c","printf should-not-run > denied.txt"],"timeout_seconds":10}`)},
			{ID: "fixture-pty", Name: "process_start", Arguments: []byte(`{"request_id":"fixture-terminal","argv":["/bin/sh","-c","test -t 0 && test -t 1 || exit 11; printf 'PTY_READY\\n'; IFS= read -r text; printf 'PTY_ACCEPTED:%s\\n' \"$text\""],"timeout_seconds":600,"pty":true,"cols":80,"rows":24}`)},
		}}, nil
	}
	return provider.Turn{Text: "Local UI fixture finished its model/tool loop. Inspect the actual approval and process records."}, nil
}

func TestActionTerminalUIFixture(t *testing.T) {
	directory, err := os.MkdirTemp("/tmp", "biv-core-ui-")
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
	ctx, deadline := context.WithTimeout(t.Context(), 12*time.Minute)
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
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: &uiFixtureBackend{}}})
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
	request, err := core.ParseRequest(core.Request{RequestID: "ui-fixture", Provider: provider.OpenAI,
		Auth: provider.APIKey, Model: "local-fixture", Prompt: "Controlled local approval and PTY validation",
		Workspace: workspace, Mode: "work", AllowWrite: true, AllowExec: true, ApprovalPolicy: "ask",
		MaxTurns: 2, MaxTokens: 1024, Timeout: 600})
	if err != nil {
		t.Fatal(err)
	}
	run, err := engine.Submit(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	service := server.Server{Engine: engine, Stop: stop}
	if err := service.Serve(coreCtx, listener, func() error {
		data, err := json.Marshal(struct {
			Socket, Profile, Workspace string
			RunID                      core.RunID
		}{server.Socket(profile), profile, workspace, run.ID})
		if err != nil {
			return err
		}
		_, err = fmt.Printf("UI_FIXTURE_READY %s\n", data)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if ctx.Err() != nil {
		t.Fatal("manual controller did not complete the gate", ctx.Err())
	}
	final, _, _, err := engine.Snapshot(run.ID, 0)
	if err != nil || final.State != core.Completed {
		t.Fatalf("fixture model/tool loop: %+v %v", final, err)
	}
	decisions, err := engine.Approvals(run.ID)
	if err != nil || len(decisions) != 3 {
		t.Fatalf("fixture decisions: %+v %v", decisions, err)
	}
	for i, want := range []string{"approved", "denied", "approved"} {
		if decisions[i].State != want {
			t.Fatalf("decision %d: %s want %s", i, decisions[i].State, want)
		}
	}
	content, err := os.ReadFile(filepath.Join(workspace, "approved.txt"))
	if err != nil || string(content) != "UI approved 한글\n" {
		t.Fatalf("approved file effect: %q %v", content, err)
	}
	if _, err := os.Stat(filepath.Join(workspace, "denied.txt")); !os.IsNotExist(err) {
		t.Fatal("denied command executed", err)
	}
	list := engine.Processes.List()
	if len(list) != 1 || !list[0].Request.PTY || list[0].State != processes.Completed ||
		list[0].ExitCode == nil || *list[0].ExitCode != 0 {
		t.Fatalf("terminal did not finish cleanly before shutdown: %+v", list)
	}
	view, _, err := engine.Processes.Snapshot(list[0].ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	var output strings.Builder
	for _, event := range view.Events {
		output.Write(event.Data)
	}
	if !strings.Contains(output.String(), "PTY_ACCEPTED:fixture-input") {
		t.Fatalf("actual terminal input missing: %q", output.String())
	}
	if _, err := fmt.Printf("UI_FIXTURE_OK run=%s process=%s approvals=approved,denied,approved exit=0\n", run.ID, list[0].ID); err != nil {
		t.Fatal(err)
	}
}
