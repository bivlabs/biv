//go:build client_live

package core_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/intents"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/server"
)

func TestIntentThroughIndependentBivCLI(t *testing.T) {
	binary := os.Getenv("BIV_TEST_BINARY")
	if binary == "" {
		t.Fatal("set BIV_TEST_BINARY to an independently built Biv executable")
	}
	directory, err := os.MkdirTemp("/private/tmp", "intent-cli-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(directory); err != nil {
			t.Error(err)
		}
	})
	workspace := filepath.Join(directory, "workspace")
	if err := os.Mkdir(workspace, 0700); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	var directCalls atomic.Int32
	observed := make(chan string, 1)
	adapter := backend{func(_ context.Context, input provider.Input) (provider.Turn, error) {
		if input.Messages[0].Content == "ordinary-document" {
			switch directCalls.Add(1) {
			case 1:
				return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "read-direct", Name: "read_file",
					Arguments: json.RawMessage(`{"path":"direct.md","offset_bytes":0,"limit_bytes":64}`)}}}, nil
			case 2:
				last := input.Messages[len(input.Messages)-1]
				var page struct {
					SHA256   string `json:"source_sha256"`
					Sequence uint64 `json:"result_sequence"`
				}
				if last.IsError || json.Unmarshal([]byte(last.Content), &page) != nil || page.Sequence == 0 {
					return provider.Turn{}, fmt.Errorf("native ranged read lost its receipt: %s", last.Content)
				}
				args, err := json.Marshal(map[string]any{"path": "direct.md", "content": "\nPHONE_INTENT\n", "expected_sha256": page.SHA256})
				return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "append-direct", Name: "append_file", Arguments: args}}}, err
			default:
				if input.Messages[len(input.Messages)-1].IsError {
					return provider.Turn{}, fmt.Errorf("direct write failed")
				}
				return provider.Turn{Text: "The requested paragraph was appended."}, nil
			}
		}
		calls.Add(1)
		observed <- input.System
		return provider.Turn{Text: "Inspected the requested scope.\n```biv-proposals\n" +
			`{"version":1,"items":[{"id":"later","title":"Optional interface","detail":"Consider it in a separate task.","rationale":"An interface is outside this request."}]}` +
			"\n```"}, nil
	}}
	profile := filepath.Join(directory, "core")
	authorityPath := filepath.Join(directory, "control")
	if err := control.Initialize(authorityPath); err != nil {
		t.Fatal(err)
	}
	authority, err := control.Open(authorityPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = authority.Close() })
	operatorToken, err := control.ReadOperatorToken(authorityPath)
	if err != nil {
		t.Fatal(err)
	}
	operator, err := authority.Authenticate(operatorToken)
	if err != nil {
		t.Fatal(err)
	}
	issued, err := authority.Register(operator, control.Registration{RequestID: "fixture-client",
		ClientName: "Biv fixture", Workspaces: []string{"/"},
		Grants: []string{"read", "submit", "control", "write", "exec", "memory.workspace.read", "memory.workspace.write",
			"memory.user.read", "memory.user.write", "billing.api-key"}, ExpiresAt: time.Now().Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	delivery, err := json.Marshal(map[string]any{"version": 1, "socket": server.Socket(profile), "token": issued.Token})
	if err != nil {
		t.Fatal(err)
	}
	capabilityPath := filepath.Join(directory, "client.json")
	if err := os.WriteFile(capabilityPath, delivery, 0600); err != nil {
		t.Fatal(err)
	}
	engine, err := newTestEngine(t, t.Context(), core.Config{Directory: profile, Control: authority, Credentials: credentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: adapter}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	listener, release, err := server.Listen(profile)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	ready, done := make(chan struct{}), make(chan error, 1)
	go func() {
		done <- (&server.Server{Engine: engine, Control: authority}).Serve(ctx, listener, func() error { close(ready); return nil })
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(5 * time.Second):
			t.Error("fixture server did not stop")
		}
		if err := release(); err != nil {
			t.Error(err)
		}
	})
	select {
	case <-ready:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	runCLI := func(args ...string) []byte {
		t.Helper()
		command := exec.CommandContext(ctx, binary, append([]string{"--core-socket", server.Socket(profile), "--capability-file", capabilityPath}, args...)...)
		data, err := command.CombinedOutput()
		if err != nil {
			t.Fatalf("Biv %v: %v\n%s", args, err, data)
		}
		return data
	}
	var inspection core.WorkspaceInspection
	if err := json.Unmarshal(runCLI("intent", "inspect", "--workspace", workspace), &inspection); err != nil {
		t.Fatal(err)
	}
	if inspection.Kind != "empty" || inspection.Entries != 0 || !inspection.Complete {
		t.Fatalf("CLI did not inspect the core workspace: %+v", inspection)
	}
	change := intents.Change{ID: "intent", Workspace: workspace, RequestID: "intake",
		Document: json.RawMessage(`{"version":1,"original":{"text":"Original CLI objective"},"caller":{"kind":"human"},"native":9007199254740993}`)}
	body, err := json.Marshal(change)
	if err != nil {
		t.Fatal(err)
	}
	admitted := runCLI("intent", "change", "--json", string(body))
	var receipt intents.Record
	if err := json.Unmarshal(admitted, &receipt); err != nil {
		t.Fatal(err)
	}
	replayed := runCLI("intent", "get", "--workspace", workspace, "--revision", "1", "intent")
	if !bytes.Equal(admitted, replayed) || calls.Load() != 0 || len(engine.List()) != 0 {
		t.Fatal("intent roundtrip changed the receipt or started execution")
	}
	runCLI("draft", "save", "--workspace", workspace, "--request-id", "draft",
		"--text", "Inspect only", "--intent", "intent", "--intent-revision", "1", "--intent-sha256", receipt.SHA256)
	change.RequestID, change.ExpectedRevision = "define", 1
	change.Document = json.RawMessage(`{"version":1,"original":{"text":"Original CLI objective"},"caller":{"kind":"human"},"native":9007199254740993,"definition":{"objective":"A newer definition","criteria":[{"id":"check","text":"Check the result"}]}}`)
	body, err = json.Marshal(change)
	if err != nil {
		t.Fatal(err)
	}
	runCLI("intent", "change", "--json", string(body))
	var draft struct {
		Text   string             `json:"text"`
		Intent *intents.Reference `json:"intent"`
	}
	if err := json.Unmarshal(runCLI("draft", "get", "--workspace", workspace), &draft); err != nil {
		t.Fatal(err)
	}
	if draft.Text != "Inspect only" || draft.Intent == nil || *draft.Intent != receipt.Reference() {
		t.Fatal("a new CLI process restored the newest intent instead of the saved selection")
	}
	args := []string{"plan", "--provider", "openai", "--auth", "api-key", "--model", "fixture",
		"--workspace", workspace, "--prompt", "Inspect only", "--request-id", "pinned-once",
		"--intent", "intent", "--intent-revision", "1", "--intent-sha256", receipt.SHA256, "--detach"}
	var run core.Run
	if err := json.Unmarshal(runCLI(args...), &run); err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, run.ID); final.State != core.Completed ||
		final.Request.Intent == nil || *final.Request.Intent != receipt.Reference() {
		t.Fatalf("CLI intent reference was not used: %+v", final)
	}
	system := <-observed
	if !strings.Contains(system, "Original CLI objective") || !strings.Contains(system, "9007199254740993") ||
		strings.Contains(system, "A newer definition") {
		t.Fatal("model boundary lost the original intent or native value")
	}
	var repeated core.Run
	if err := json.Unmarshal(runCLI(args...), &repeated); err != nil {
		t.Fatal(err)
	}
	if repeated.ID != run.ID || calls.Load() != 1 {
		t.Fatal("identical CLI retransmission started a second run")
	}
	var collection struct {
		Found  bool        `json:"found"`
		Report *core.Event `json:"report"`
	}
	if err := json.Unmarshal(runCLI("proposals", "collect", string(run.ID)), &collection); err != nil {
		t.Fatal(err)
	}
	if !collection.Found || collection.Report == nil || collection.Report.Proposal == nil ||
		collection.Report.Proposal.Intent != receipt.Reference() {
		t.Fatalf("separate proposal was not bound to the original intent: %+v", collection)
	}
	runCLI("proposals", "collect", string(run.ID))
	var reports []core.Event
	if err := json.Unmarshal(runCLI("proposals", "list", string(run.ID)), &reports); err != nil {
		t.Fatal(err)
	}
	queue, _, _, err := engine.Queue(core.QueueKey{Workspace: workspace, SessionID: run.SessionID}, 0)
	if err != nil || len(reports) != 1 || len(engine.List()) != 1 || calls.Load() != 1 ||
		queue.Revision != 0 || len(queue.Items) != 0 {
		t.Fatalf("proposal duplicated or started work: reports=%d queue=%+v err=%v", len(reports), queue, err)
	}
	t.Log("INTENT_CLI_OK original_preserved=true exact_reference=true draft_pin_restored=true workspace_observed=true proposals_separate=true duplicate_runs=0")

	original := append(bytes.Repeat([]byte("unchanged history\r\n"), 700), []byte("last line")...)
	if err := os.WriteFile(filepath.Join(workspace, "direct.md"), original, 0600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"cache-a", "cache-b"} {
		file, err := os.Create(filepath.Join(workspace, name))
		if err != nil {
			t.Fatal(err)
		}
		if err := file.Truncate(40 << 20); err != nil {
			t.Fatal(err)
		}
		if err := file.Close(); err != nil {
			t.Fatal(err)
		}
	}
	var direct core.Run
	directArgs := []string{"run", "--provider", "openai", "--auth", "api-key", "--model", "fixture",
		"--workspace", workspace, "--prompt", "ordinary-document", "--request-id", "direct-once",
		"--allow-write", "--max-turns", "4", "--detach"}
	if err := json.Unmarshal(runCLI(directArgs...), &direct); err != nil {
		t.Fatal(err)
	}
	final := completed(t, engine, direct.ID)
	if final.State != core.Completed || final.Request.Mode != "work" || final.Request.Goal != nil ||
		final.Request.Evidence != nil || final.Request.Intent != nil || directCalls.Load() != 3 {
		t.Fatalf("ordinary client path changed the execution contract: %+v calls=%d", final, directCalls.Load())
	}
	got, err := os.ReadFile(filepath.Join(workspace, "direct.md"))
	want := append(bytes.Clone(original), []byte("\nPHONE_INTENT\n")...)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("direct CLI lost exact original bytes: %v", err)
	}
	_, events, _, err := engine.Snapshot(direct.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	finished := 0
	for _, event := range events {
		if event.Kind == "workspace_baseline" || event.Kind == "task_spawned" || event.Kind == "graph_submitted" {
			t.Fatalf("ordinary work used a mandatory pipeline: %s", event.Kind)
		}
		if event.Kind == "file_write_finished" {
			finished++
			if event.File == nil || event.File.Outcome != "applied" || event.File.Before == nil ||
				event.File.Before.SHA256 != fmt.Sprintf("%x", sha256.Sum256(original)) {
				t.Fatalf("ordinary client lost effect evidence: %+v", event)
			}
		}
	}
	if finished != 1 {
		t.Fatalf("ordinary effect count: %d", finished)
	}
	t.Log("UNIFIED_CLI_OK direct_root=true copied_intent=false root_snapshot=false exact_prefix=true native_effects=1")
}
