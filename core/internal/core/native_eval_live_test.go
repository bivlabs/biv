//go:build gpt_live

package core_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/browser"
	"github.com/bivlabs/biv/core/internal/core"
	credentialstore "github.com/bivlabs/biv/core/internal/credentials"
	"github.com/bivlabs/biv/core/internal/evidence"
	"github.com/bivlabs/biv/core/internal/intents"
	"github.com/bivlabs/biv/core/internal/policy"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/provider/openai"
	"github.com/bivlabs/biv/core/internal/server"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
)

type nativeEvalOAuth struct{ vault *credentialstore.Vault }

func (a nativeEvalOAuth) Get(ctx context.Context, name provider.Name, mode provider.AuthMode) (provider.Credential, error) {
	if name != provider.OpenAI || mode != provider.OAuth {
		return provider.Credential{}, provider.ErrCredentials
	}
	value, err := a.vault.Load(ctx, name, mode)
	if err != nil {
		return provider.Credential{}, err
	}
	if value.Mode != provider.OAuth || !value.ExpiresAt.IsZero() && time.Until(value.ExpiresAt) < 8*time.Minute {
		return provider.Credential{}, fmt.Errorf("%w: explicitly refresh the selected profile before evaluation", provider.ErrAuthentication)
	}
	return value, nil
}

type nativeEvalGPT struct {
	*openai.Client
	calls atomic.Int64
}

func (p *nativeEvalGPT) Complete(ctx context.Context, input provider.Input, emit func(string) error) (provider.Turn, error) {
	if input.Credential.Mode != provider.OAuth {
		return provider.Turn{}, provider.ErrCredentials
	}
	p.calls.Add(1)
	return p.Client.Complete(ctx, input, emit)
}

func TestNativeGPTSubscriptionEvaluation(t *testing.T) {
	if os.Getenv("BIV_GPT_LIVE") != "1" {
		t.Fatal("explicit BIV_GPT_LIVE=1 is required; this test makes real subscription calls")
	}
	binary, authDir := os.Getenv("BIV_TEST_BINARY"), os.Getenv("BIV_CORE_GPT_CREDENTIALS_DIR")
	output, model := os.Getenv("BIV_GPT_OUTPUT"), os.Getenv("BIV_GPT_MODEL")
	phase, caseID := os.Getenv("BIV_GPT_PHASE"), os.Getenv("BIV_GPT_CASE")
	if !filepath.IsAbs(binary) || !filepath.IsAbs(authDir) || !filepath.IsAbs(output) ||
		model == "" || phase != "baseline" && phase != "after" {
		t.Fatal("explicit binary, credentials directory, new output directory, model and baseline/after phase are required")
	}
	var selected *nativeEvalCase
	for _, value := range nativeEvalCases(t) {
		if value.ID == caseID {
			copy := value
			selected = &copy
		}
	}
	if selected == nil {
		t.Fatal("BIV_GPT_CASE must select one fixed evaluation case")
	}
	vault := credentialstore.New(authDir)
	configured, err := vault.Configured(provider.OpenAI, provider.OAuth)
	if err != nil || !configured {
		t.Fatalf("selected profile has no usable GPT OAuth registration: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(output), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(output, 0700); err != nil {
		t.Fatal("output must be a new directory:", err)
	}
	report := nativeEvalReport{Version: 1, Case: caseID, Phase: phase, Model: model,
		Reasoning: provider.Reasoning{Effort: "medium"}, StartedAt: time.Now().UTC(), Outcome: "setup_incomplete"}
	directory, err := os.MkdirTemp("/tmp", "biv-gpt-")
	if err != nil {
		t.Fatal(err)
	}
	keepCore := os.Getenv("BIV_GPT_KEEP_CORE") == "1"
	if keepCore {
		report.CoreDirectory = filepath.Join(directory, "core")
	}
	workspace := filepath.Join(directory, "work")
	root := filepath.Join("testdata/native-eval-v1", caseID)
	if err := nativeEvalCopy(t.Context(), filepath.Join(root, "seed"), workspace); err != nil {
		t.Fatal(err)
	}
	report.DatasetSHA256, err = nativeEvalHashes(root)
	if err != nil {
		t.Fatal(err)
	}
	before, err := nativeEvalHashes(workspace)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 7*time.Minute)
	defer cancel()
	httpClient := provider.NewHTTPClient()
	defer httpClient.CloseIdleConnections()
	adapter := &nativeEvalGPT{Client: openai.New(httpClient)}
	engine, err := newTestEngine(t, ctx, core.Config{Directory: filepath.Join(directory, "core"),
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: adapter}, Credentials: nativeEvalOAuth{vault}})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		report.ActualModelCalls, report.FinishedAt = adapter.calls.Load(), time.Now().UTC()
		report.Usage, report.Replies = nativeEvalObservations(t, engine)
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
		if err := nativeEvalCopy(t.Context(), workspace, filepath.Join(output, "workspace")); err != nil {
			t.Error(err)
		}
		for _, name := range []string{"runs", "goals"} {
			if err := nativeEvalCopy(t.Context(), filepath.Join(directory, "core", name), filepath.Join(output, name)); err != nil {
				t.Error(err)
			}
		}
		storagecheck.OK(t, storagecheck.ProfileDB(t, filepath.Join(directory, "core")).Checkpoint(t.Context()))
		for _, name := range []string{"intents.jsonl", "state.sqlite"} {
			data, err := os.ReadFile(filepath.Join(directory, "core", name))
			if err != nil {
				t.Error(err)
			} else if err := os.WriteFile(filepath.Join(output, name), data, 0600); err != nil {
				t.Error(err)
			}
		}
		if err := nativeEvalJSON(filepath.Join(output, "result.json"), report); err != nil {
			t.Error(err)
		}
		t.Logf("NATIVE_EVAL_RESULT case=%s outcome=%s model_calls=%d output=%s", caseID, report.Outcome, report.ActualModelCalls, output)
		if !keepCore {
			if err := os.RemoveAll(directory); err != nil {
				t.Error(err)
			}
		}
	}()
	if executable := os.Getenv("BIV_CORE_TEST_CHROMIUM"); executable != "" {
		if err := engine.Browser.Configure(browser.Config{Executable: executable}); err != nil {
			t.Fatal(err)
		}
		report.BrowserExecutable = executable
	}
	listener, release, err := server.Listen(filepath.Join(directory, "core"))
	if err != nil {
		t.Fatal(err)
	}
	serverCtx, stop := context.WithCancel(ctx)
	ready, done := make(chan struct{}), make(chan error, 1)
	go func() {
		done <- (&server.Server{Engine: engine}).Serve(serverCtx, listener, func() error { close(ready); return nil })
	}()
	defer func() {
		stop()
		if err := <-done; err != nil {
			t.Error(err)
		}
		if err := release(); err != nil {
			t.Error(err)
		}
	}()
	select {
	case <-ready:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if selected.HistorySeed != "" {
		seed, err := engine.Submit(ctx, core.Request{RequestID: "prior-decision", Provider: provider.OpenAI,
			Auth: provider.OAuth, Model: model, Reasoning: report.Reasoning, Workspace: workspace,
			Mode: "plan", Prompt: selected.HistorySeed, MaxTurns: 1, MaxTokens: 512, Timeout: 45})
		if err != nil {
			t.Fatal(err)
		}
		report.SeedRun = seed.ID
		if run := nativeEvalWaitRun(t, ctx, engine, seed.ID); run.State != core.Completed {
			t.Fatalf("history setup did not complete: %s %s", run.State, run.Error)
		}
		report.SeedModelCalls = adapter.calls.Load()
	}
	document, err := json.Marshal(map[string]any{"version": 1,
		"original": map[string]string{"text": selected.Prompt}, "caller": map[string]string{"kind": "human"}})
	if err != nil {
		t.Fatal(err)
	}
	intent, err := engine.Intents.Apply(ctx, intents.Change{ID: "evaluation-intent", RequestID: "original", Workspace: workspace, Document: document})
	if err != nil {
		t.Fatal(err)
	}
	artifact, err := engine.Policies.Install(binary)
	if err != nil {
		t.Fatal(err)
	}
	report.PolicySHA256 = artifact.SHA256
	pin := intent.Reference()
	spec := core.GoalSpec{RequestID: "evaluation-goal", Template: core.Request{
		RequestID: "template", Provider: provider.OpenAI, Auth: provider.OAuth, Model: model, Reasoning: report.Reasoning,
		Workspace: workspace, Mode: "work", Prompt: selected.Prompt, Intent: &pin, AllowWrite: true, AllowExec: true,
		MaxTurns: 6, MaxTokens: 4096, Timeout: 120, MaxTasks: 4, TaskTurns: 12,
		MemoryScope: selected.MemoryScope, Evidence: &evidence.Scope{Paths: []string{"."}}},
		Policy:   policy.Selection{SHA256: artifact.SHA256, Args: []string{"goal-step"}},
		Grants:   core.GoalGrants{Write: true, Exec: true},
		Limits:   core.GoalLimits{Runs: 6, ModelCalls: 14, Repairs: 1, Decisions: 16, Deadline: time.Now().UTC().Add(6 * time.Minute)},
		Commands: []core.GoalCommandGrant{{Argv: selected.Command, Cwd: workspace}}}
	socket := server.Socket(filepath.Join(directory, "core"))
	body, err := json.Marshal(spec)
	if err != nil {
		t.Fatal(err)
	}
	var admitted core.GoalEvent
	nativeEvalCLI(t, ctx, binary, socket, &admitted, "goal", "create", "--json", string(body))
	change, err := json.Marshal(core.GoalChange{RequestID: "evaluation-resume", ExpectedControl: admitted.Goal.ControlRevision, Action: "resume"})
	if err != nil {
		t.Fatal(err)
	}
	nativeEvalCLI(t, ctx, binary, socket, new(json.RawMessage), "goal", "change", "--json", string(change), admitted.GoalID)
	report.Activity, report.Outcome = nativeEvalWaitGoal(t, ctx, engine, admitted.GoalID)
	report.Grade = nativeEvalGrade(t, *selected, workspace, output, before)
}

func nativeEvalCLI(t *testing.T, ctx context.Context, binary, socket string, result any, args ...string) {
	t.Helper()
	command := exec.CommandContext(ctx, binary, append([]string{"--core-socket", socket}, args...)...)
	data, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("Biv evaluation command failed: %v\n%s", err, data)
	}
	if err := json.Unmarshal(data, result); err != nil {
		t.Fatalf("Biv evaluation receipt: %v\n%s", err, data)
	}
}
