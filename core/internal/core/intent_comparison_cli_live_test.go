//go:build client_live

package core_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/intents"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/server"
)

func TestIntentComparisonThroughIndependentBivCLI(t *testing.T) {
	binary := os.Getenv("BIV_TEST_BINARY")
	if binary == "" {
		t.Fatal("BIV_TEST_BINARY must select an independently built client")
	}
	directory, err := os.MkdirTemp("/tmp", "comparison-cli-")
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
	const finalText = "The requested verification command completed."
	var calls atomic.Int32
	adapter := backend{func(_ context.Context, input provider.Input) (provider.Turn, error) {
		calls.Add(1)
		prompt := input.Messages[len(input.Messages)-1].Content
		if strings.HasPrefix(prompt, "Compare this immutable subject prefix") {
			var data struct {
				Intent       intents.Reference `json:"intent"`
				Subject      json.RawMessage   `json:"subject"`
				Document     json.RawMessage   `json:"original_document"`
				Observations []struct {
					Sequence   uint64 `json:"sequence"`
					Successful bool   `json:"successful"`
					Excerpt    string `json:"excerpt"`
				} `json:"observations"`
				FinalReport struct {
					Sequence uint64           `json:"sequence"`
					RunID    string           `json:"run_id"`
					Message  provider.Message `json:"message"`
				} `json:"final_report"`
			}
			if err := json.Unmarshal([]byte(strings.SplitN(prompt, "\n", 2)[1]), &data); err != nil {
				return provider.Turn{}, err
			}
			if !strings.Contains(string(data.Document), "Original verification task") ||
				!strings.Contains(string(data.Document), "9007199254740993") ||
				len(data.Observations) != 2 || !data.Observations[0].Successful ||
				data.Observations[1].Successful || data.FinalReport.Sequence != data.Observations[1].Sequence ||
				data.FinalReport.Message.Role != provider.Assistant || data.FinalReport.Message.Content != finalText {
				return provider.Turn{}, fmt.Errorf("comparison context lost the original task or actual result: %s", prompt)
			}
			var observed struct {
				Message provider.Message `json:"message"`
			}
			var command struct {
				ExitCode  *int   `json:"exit_code"`
				Output    string `json:"output"`
				Truncated *bool  `json:"truncated"`
			}
			if json.Unmarshal([]byte(data.Observations[0].Excerpt), &observed) != nil ||
				observed.Message.Role != provider.ToolRole || observed.Message.ToolCallID != "verify" ||
				json.Unmarshal([]byte(observed.Message.Content), &command) != nil ||
				command.ExitCode == nil || *command.ExitCode != 0 || command.Output != "verified\n" ||
				command.Truncated == nil || *command.Truncated {
				return provider.Turn{}, fmt.Errorf("successful evidence is not the actual complete command result")
			}
			var subject struct {
				RunID string `json:"run_id"`
			}
			if err := json.Unmarshal(data.Subject, &subject); err != nil {
				return provider.Turn{}, err
			}
			if data.FinalReport.RunID != subject.RunID {
				return provider.Turn{}, fmt.Errorf("final report belongs to another subject")
			}
			report, err := json.Marshal(map[string]any{
				"version": 1, "intent": data.Intent, "subject": data.Subject,
				"criteria": []map[string]any{{"id": "check", "verdict": "met",
					"reason":   "The requested command printed the verification marker and exited successfully.",
					"evidence": []map[string]any{{"run_id": subject.RunID, "sequence": data.Observations[0].Sequence}}}},
			})
			if err != nil {
				return provider.Turn{}, err
			}
			return provider.Turn{Text: "Compared against the original task.\n```biv-comparison\n" + string(report) + "\n```"}, nil
		}
		if len(input.Messages) == 1 {
			return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "verify", Name: "run_command",
				Arguments: json.RawMessage(`{"argv":["/usr/bin/printf","verified\n"],"timeout_seconds":5}`)}}}, nil
		}
		return provider.Turn{Text: finalText}, nil
	}}
	profile := filepath.Join(directory, "core")
	engine, err := newTestEngine(t, t.Context(), core.Config{Directory: profile, Credentials: credentials{},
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
		done <- (&server.Server{Engine: engine}).Serve(ctx, listener, func() error { close(ready); return nil })
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(5 * time.Second):
			t.Error("comparison fixture did not stop")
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
		data, err := exec.CommandContext(ctx, binary, append([]string{"--core-socket", server.Socket(profile)}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("Biv %v: %v\n%s", args, err, data)
		}
		return data
	}
	change := intents.Change{ID: "intent", RequestID: "intake", Workspace: workspace,
		Document: json.RawMessage(`{"version":1,"original":{"text":"Original verification task"},"caller":{"kind":"human"},"definition":{"objective":"Observe the scoped verification command","criteria":[{"id":"check","text":"The command prints verified and exits zero"}]},"native":9007199254740993}`)}
	payload, err := json.Marshal(change)
	if err != nil {
		t.Fatal(err)
	}
	var intent intents.Record
	if err := json.Unmarshal(runCLI("intent", "change", "--json", string(payload)), &intent); err != nil {
		t.Fatal(err)
	}
	var subject core.Run
	if err := json.Unmarshal(runCLI("run", "--provider", "openai", "--auth", "api-key", "--model", "fixture",
		"--workspace", workspace, "--prompt", "Perform the scoped verification command", "--allow-exec",
		"--intent", "intent", "--intent-revision", "1", "--intent-sha256", intent.SHA256, "--detach"), &subject); err != nil {
		t.Fatal(err)
	}
	subject = completed(t, engine, subject.ID)
	if subject.State != core.Completed {
		t.Fatalf("subject did not complete: %+v", subject)
	}
	args := []string{"plan", "--provider", "openai", "--auth", "api-key", "--model", "fixture",
		"--workspace", workspace, "--compare-run", string(subject.ID), "--compare-through", fmt.Sprint(subject.Sequence),
		"--request-id", "closing-plan", "--detach"}
	var assessment core.Run
	if err := json.Unmarshal(runCLI(args...), &assessment); err != nil {
		t.Fatal(err)
	}
	assessment = completed(t, engine, assessment.ID)
	if assessment.State != core.Completed || assessment.Request.AllowExec || assessment.Request.AllowWrite ||
		assessment.Request.Intent == nil || *assessment.Request.Intent != intent.Reference() {
		t.Fatalf("closing Plan changed the intent or grants: %+v", assessment)
	}
	data := runCLI("intent", "compare", string(assessment.ID))
	var result struct {
		AllMet   bool         `json:"all_met"`
		Evidence []core.Event `json:"evidence"`
	}
	if err := json.Unmarshal(data, &result); err != nil || !result.AllMet || len(result.Evidence) != 1 ||
		result.Evidence[0].Message == nil || !strings.Contains(result.Evidence[0].Message.Content, "verified") ||
		!strings.Contains(string(data), "9007199254740993") {
		t.Fatalf("comparison lost actual proof or original input: %s %v", data, err)
	}
	var repeated core.Run
	if err := json.Unmarshal(runCLI(args...), &repeated); err != nil || repeated.ID != assessment.ID ||
		calls.Load() != 3 || len(engine.List()) != 2 {
		t.Fatalf("comparison retry repeated work: %+v %v calls=%d", repeated, err, calls.Load())
	}
	for _, id := range []core.RunID{subject.ID, assessment.ID} {
		_, events, _, err := engine.Snapshot(id, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, event := range events {
			if event.Kind == "acceptance_recorded" || event.Kind == "approval_decided" {
				t.Fatal("assessment silently became approval or acceptance")
			}
		}
	}
	t.Log("INTENT_COMPARISON_CLI_OK actual_command=true original_criteria=true repeated_runs=0 implicit_acceptance=false")
}
