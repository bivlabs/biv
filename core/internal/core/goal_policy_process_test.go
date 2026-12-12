package core_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestGoalPolicyProcess(t *testing.T) {
	if !slices.Contains(os.Args, "goal-policy-fixture") {
		return
	}
	fd, err := strconv.Atoi(os.Getenv("BIV_CORE_POLICY_CAPABILITY_FD"))
	if err != nil || fd < 3 {
		t.Fatal("missing private fixture capability")
	}
	private := os.NewFile(uintptr(fd), "policy-capability")
	if private == nil {
		t.Fatal("invalid private fixture descriptor")
	}
	tokenBytes, readErr := io.ReadAll(io.LimitReader(private, 257))
	closeErr := private.Close()
	if readErr != nil || closeErr != nil || len(tokenBytes) == 0 || len(tokenBytes) > 256 {
		t.Fatal("invalid fixture capability delivery")
	}
	token := string(tokenBytes)
	var input core.GoalPolicyInput
	if err := json.NewDecoder(os.Stdin).Decode(&input); err != nil {
		t.Fatal(err)
	}
	goal := input.Goal
	var checkpoint struct {
		Phase       int        `json:"phase"`
		Build       core.RunID `json:"build"`
		Review      uint64     `json:"review"`
		Comparison  core.RunID `json:"comparison"`
		Advice      string     `json:"advice"`
		FirstAdvice core.RunID `json:"first_advice"`
	}
	if len(goal.Checkpoint) != 0 {
		if err := json.Unmarshal(goal.Checkpoint, &checkpoint); err != nil {
			t.Fatal(err)
		}
	}
	decision := core.GoalDecision{Sequence: goal.Sequence, PolicySHA: goal.Policy.SHA256}
	var payload any
	switch {
	case goal.Spec.Template.Prompt == "c1-learning-skip" && checkpoint.Phase == 0:
		request := goal.Spec.Template
		request.Prompt = "work before optional reflection"
		decision.Kind, payload, checkpoint.Phase = "submit", request, 1
	case goal.Spec.Template.Prompt == "c1-learning-skip" && checkpoint.Phase == 1:
		request := goal.Spec.Template
		request.Mode, request.Prompt = "plan", "unused reflection"
		request.AllowWrite, request.AllowExec, request.AllowMemoryWrite = false, false, false
		decision.Kind, payload, checkpoint.Phase = "reflect", core.GoalReflectOperation{Request: request, AAR: true}, 2
	case goal.Spec.Template.Prompt == "c1-learning-skip" && checkpoint.Phase == 2:
		if goal.Memory == nil || goal.Memory.State != "skipped" || goal.LastResult == nil ||
			goal.LastResult.Kind != "reflect" || goal.LastResult.Outcome != "skipped" {
			t.Fatal("the policy cannot consume the skipped optional reflection")
		}
		request := goal.Spec.Template
		request.Prompt = "work after optional reflection"
		decision.Kind, payload, checkpoint.Phase = "submit", request, 3
	case goal.Spec.Template.Prompt == "c1-learning-skip":
		decision.Kind, payload = "hold", core.GoalHoldOperation{Reason: "main work continued after memory skip"}
	case strings.HasPrefix(goal.Spec.Template.Prompt, "aar-active") && checkpoint.Phase == 1:
		request := goal.Spec.Template
		request.Mode, request.Prompt = "plan", "aar-fixture"
		request.AllowWrite, request.AllowExec, request.AllowMemoryWrite = false, false, false
		slot := "review"
		if strings.HasSuffix(goal.Spec.Template.Prompt, "unknown") {
			slot = "unknown"
		}
		request.ModelSlot = slot
		request.Provider, request.Auth, request.Model, request.AuthBindingID = "", "", "", ""
		request.Reasoning = provider.Reasoning{}
		request.MaxTokens, request.Timeout = 1, 1
		request.SourceRunID, request.SourceSequence = "ignored-policy-source", 999
		decision.Kind, payload, checkpoint.Phase = "reflect", core.GoalReflectOperation{
			Request: request, AAR: true, Sources: []memory.Source{}, Targets: []core.GoalMemoryTarget{}}, 2
	case strings.HasPrefix(goal.Spec.Template.Prompt, "aar-active") && checkpoint.Phase == 2 && goal.Memory != nil && goal.Memory.State == "proposed":
		_, events := goalPolicyRun(t, input.CoreSocket, token, goal.Memory.ReflectionRunID)
		var reply core.Event
		for _, event := range events {
			if event.Message != nil && event.Message.Role == provider.Assistant {
				reply = event
			}
		}
		raw, err := json.Marshal(reply)
		if err != nil {
			t.Fatal(err)
		}
		decision.Kind, payload, checkpoint.Phase = "remember", core.GoalRememberOperation{ReflectionRunID: reply.RunID,
			Source: core.GoalReceiptReference{RunID: reply.RunID, Sequence: reply.Sequence, SHA256: fmt.Sprintf("%x", sha256.Sum256(raw))}}, 3
	case strings.HasPrefix(goal.Spec.Template.Prompt, "aar-active") && checkpoint.Phase >= 2:
		decision.Kind, payload = "hold", core.GoalHoldOperation{Reason: "AAR fixture finished"}
	case goal.Spec.Template.Prompt == "stop-advised-stale" && checkpoint.Phase == 1 && checkpoint.Advice == "":
		var submitted struct {
			RunID core.RunID `json:"run_id"`
		}
		if err := json.Unmarshal(goal.LastResult.Receipt, &submitted); err != nil {
			t.Fatal(err)
		}
		request := goal.Spec.Template
		request.Prompt, request.Evidence = "give-advice", nil
		request.Mode, request.AllowWrite, request.AllowExec = "plan", false, false
		decision.Kind, payload = "submit", request
		checkpoint.Build, checkpoint.Advice = submitted.RunID, "early"
	case strings.HasPrefix(goal.Spec.Template.Prompt, "stop-advised") && (checkpoint.Phase == 2 && checkpoint.Advice == "" ||
		goal.Spec.Template.Prompt == "stop-advised" && checkpoint.Phase == 3 && checkpoint.Advice == "cited") ||
		goal.Spec.Template.Prompt == "stop-stall-advised" && (checkpoint.Phase == 3 && checkpoint.Advice == "" ||
			checkpoint.Phase == 4 && checkpoint.Advice == "cited"):
		var submitted struct {
			RunID core.RunID `json:"run_id"`
		}
		if err := json.Unmarshal(goal.LastResult.Receipt, &submitted); err != nil {
			t.Fatal(err)
		}
		request := goal.Spec.Template
		request.Prompt, request.Evidence = "give-advice", nil
		request.Mode, request.AllowWrite, request.AllowExec = "plan", false, false
		if goal.Spec.Template.Prompt == "stop-advised-writer" {
			request.Mode, request.AllowExec, request.Evidence = goal.Spec.Template.Mode, true, goal.Spec.Template.Evidence
		}
		decision.Kind, payload = "submit", request
		checkpoint.Build, checkpoint.Advice = submitted.RunID, "asked"
	case checkpoint.Phase > 0 && strings.HasPrefix(goal.Spec.Template.Prompt, "stop-"):
		var submitted struct {
			RunID core.RunID `json:"run_id"`
		}
		if err := json.Unmarshal(goal.LastResult.Receipt, &submitted); err != nil {
			t.Fatal(err)
		}
		failed := submitted.RunID
		switch {
		case checkpoint.Advice == "asked":
			failed, decision.AdviceRuns, checkpoint.Advice = checkpoint.Build, []core.RunID{submitted.RunID}, "cited"
			if checkpoint.FirstAdvice == "" {
				checkpoint.FirstAdvice = submitted.RunID
			}
		case goal.Spec.Template.Prompt == "stop-advised-reuse" && checkpoint.Advice == "cited":
			decision.AdviceRuns = []core.RunID{checkpoint.FirstAdvice}
		case checkpoint.Advice == "early":
			failed, checkpoint.FirstAdvice, checkpoint.Advice = checkpoint.Build, submitted.RunID, "stale"
		case checkpoint.Advice == "stale":
			decision.AdviceRuns = []core.RunID{checkpoint.FirstAdvice}
		}
		_, events := goalPolicyRun(t, input.CoreSocket, token, failed)
		for _, event := range events {
			if event.Kind == "command_finished" && event.Command != nil &&
				(event.Command.Receipt.ExitCode == nil || *event.Command.Receipt.ExitCode != 0) {
				decision.FailedChecks = append(decision.FailedChecks, core.CheckRef{RunID: failed, Sequence: event.Sequence})
			}
		}
		decision.Kind, decision.Repair, payload = "submit", true, goal.Spec.Template
		checkpoint.Phase++
	case goal.Spec.Template.Prompt == "reroute-check":
		var last struct {
			RunID core.RunID `json:"run_id"`
		}
		if checkpoint.Phase > 0 {
			if err := json.Unmarshal(goal.LastResult.Receipt, &last); err != nil {
				t.Fatal(err)
			}
		}
		request := goal.Spec.Template
		request.ModelSlot = "lead"
		request.Provider, request.Auth, request.Model, request.AuthBindingID = "", "", "", ""
		request.Reasoning = provider.Reasoning{}
		switch checkpoint.Phase {
		case 0:
			decision.Kind, payload = "submit", request
		case 1:
			checkpoint.Build = last.RunID
			decision.Kind = "check"
			payload = core.GoalCheckOperation{RunID: last.RunID, Checks: []core.GoalCheckCommand{{Argv: []string{"/usr/bin/printf", "checked"}}}}
		case 2:
			request.Prompt, request.Mode, request.AllowWrite, request.AllowExec = "after-checks", "plan", false, false
			request.Evidence = nil
			decision.Kind, payload = "submit", request
		default:
			decision.Kind, payload = "hold", core.GoalHoldOperation{Reason: "lead " + string(last.RunID)}
		}
		checkpoint.Phase++
	case strings.HasPrefix(goal.Spec.Template.Prompt, "scoped-check-") && checkpoint.Phase == 0:
		request := goal.Spec.Template
		request.Evidence, request.Instructions = nil, "Lead the relay."
		decision.Kind, payload, checkpoint.Phase = "submit", request, 1
	case strings.HasPrefix(goal.Spec.Template.Prompt, "scoped-check-") && checkpoint.Phase == 1:
		var submitted struct {
			RunID core.RunID `json:"run_id"`
		}
		if err := json.Unmarshal(goal.LastResult.Receipt, &submitted); err != nil {
			t.Fatal(err)
		}
		_, events := goalPolicyRun(t, input.CoreSocket, token, submitted.RunID)
		for _, event := range events {
			if event.Kind == "graph_submitted" {
				checkpoint.Build = event.Graph.Nodes[0].RunID
			}
		}
		argv := []string{"/usr/bin/printf", "checked"}
		if goal.Spec.Template.Prompt == "scoped-check-change" {
			argv = []string{"/bin/sh", "-c", "echo changed > tree.txt"}
		}
		decision.Kind, checkpoint.Phase = "check", 2
		payload = core.GoalCheckOperation{RunID: checkpoint.Build, Checks: []core.GoalCheckCommand{{Argv: argv}}}
		if goal.Spec.Template.Prompt == "scoped-check-artifact" {
			payload = core.GoalCheckOperation{RunID: checkpoint.Build, Checks: []core.GoalCheckCommand{
				{Argv: []string{"/bin/sh", "-c", "mkdir -p pkg/.build && printf cache > pkg/.build/output"}},
				{Argv: []string{"/bin/sh", "-c", "test -s pkg/.build/output && test -s pkg/dependency"}},
			}}
		}
		if goal.Spec.Template.Prompt == "scoped-check-document" {
			payload = core.GoalCheckOperation{RunID: checkpoint.Build, Checks: []core.GoalCheckCommand{
				{Argv: []string{"/bin/sh", "-c", `test "$(cat a)" = reviewed && test -s pkg/dependency`}},
			}}
		}
	case strings.HasPrefix(goal.Spec.Template.Prompt, "scoped-check-"):
		decision.Kind, payload = "hold", core.GoalHoldOperation{Reason: "check " + goal.LastResult.Outcome}
	case checkpoint.Phase == 0 && strings.HasPrefix(goal.Spec.Template.Prompt, "slot-"):
		request := goal.Spec.Template
		request.ModelSlot = strings.TrimPrefix(request.Prompt, "slot-")
		request.Provider, request.Auth, request.Model, request.AuthBindingID = "", "", "", ""
		request.Reasoning = provider.Reasoning{}
		decision.Kind, payload, checkpoint.Phase = "submit", request, 1
	case strings.HasPrefix(goal.Spec.Template.Prompt, "slot-"):
		decision.Kind, payload = "hold", core.GoalHoldOperation{Reason: "fixture reached its held outcome"}
	case goal.Spec.Template.Prompt == "seed-echo":
		decision.Kind, payload = "hold", core.GoalHoldOperation{Reason: fmt.Sprintf("seeded phase %d", checkpoint.Phase)}
	case goal.Spec.Template.Prompt == "lead-hold" && checkpoint.Phase == 0:
		request := goal.Spec.Template
		request.Evidence, request.Instructions = nil, "Lead the relay."
		decision.Kind, payload, checkpoint.Phase = "submit", request, 1
	case goal.Spec.Template.Prompt == "lead-hold":
		decision.Kind, payload = "hold", core.GoalHoldOperation{Reason: "fixture reached its held outcome"}
	case goal.Spec.Template.Prompt == "relay-all-memory" && checkpoint.Phase == 0:
		goalPolicyRun(t, input.CoreSocket, token, goal.Spec.SourceRuns[0])
		request := goal.Spec.Template
		request.Instructions = "Lead the relay."
		decision.Kind, payload, checkpoint.Phase = "submit", request, 1
	case goal.Spec.Template.Prompt == "relay-all-memory":
		var submitted struct {
			RunID core.RunID `json:"run_id"`
		}
		if err := json.Unmarshal(goal.LastResult.Receipt, &submitted); err != nil {
			t.Fatal(err)
		}
		_, events := goalPolicyRun(t, input.CoreSocket, token, submitted.RunID)
		for _, event := range events {
			if event.Kind == "graph_submitted" {
				checkpoint.Build = event.Graph.Nodes[0].RunID
			}
		}
		child, _ := goalPolicyRun(t, input.CoreSocket, token, checkpoint.Build)
		decision.Kind, payload = "hold", core.GoalHoldOperation{Reason: "read " + string(child.ID)}
	case goal.Spec.Template.Prompt == "source-plan" && checkpoint.Phase == 0:
		source, _ := goalPolicyRun(t, input.CoreSocket, token, goal.Spec.SourceRuns[0])
		request := goal.Spec.Template
		request.SourceRunID, request.SourceSequence = source.ID, source.Sequence
		decision.Kind, payload, checkpoint.Phase = "submit", request, 1
	case goal.Spec.Template.Prompt == "source-plan":
		var submitted struct {
			RunID core.RunID `json:"run_id"`
		}
		if err := json.Unmarshal(goal.LastResult.Receipt, &submitted); err != nil {
			t.Fatal(err)
		}
		decision.Kind, payload = "hold", core.GoalHoldOperation{Reason: "continued " + string(submitted.RunID)}
	case strings.HasPrefix(goal.Spec.Template.Instructions, "gate ") && checkpoint.Phase == 0:
		request := goal.Spec.Template
		request.MemoryGate = &core.RunMemoryGate{Point: strings.TrimPrefix(request.Instructions, "gate ")}
		decision.Kind, payload, checkpoint.Phase = "submit", request, 1
	case strings.HasPrefix(goal.Spec.Template.Instructions, "gate "):
		var submitted struct {
			RunID core.RunID `json:"run_id"`
		}
		if err := json.Unmarshal(goal.LastResult.Receipt, &submitted); err != nil {
			t.Fatal(err)
		}
		decision.Kind, payload = "hold", core.GoalHoldOperation{Reason: "gated " + string(submitted.RunID)}
	case goal.Spec.Template.Prompt == "audit-relay" && checkpoint.Phase == 0:
		request := goal.Spec.Template
		request.Evidence, request.Instructions = nil, "Lead the relay."
		decision.Kind, payload, checkpoint.Phase = "submit", request, 1
	case goal.Spec.Template.Prompt == "audit-relay" && checkpoint.Phase == 1:
		var submitted struct {
			RunID core.RunID `json:"run_id"`
		}
		if err := json.Unmarshal(goal.LastResult.Receipt, &submitted); err != nil {
			t.Fatal(err)
		}
		_, events := goalPolicyRun(t, input.CoreSocket, token, submitted.RunID)
		for _, event := range events {
			var child core.Run
			if checkpoint.Build == "" && event.Message != nil && event.Message.Role == provider.ToolRole &&
				json.Unmarshal([]byte(event.Message.Content), &child) == nil && child.ID != "" {
				checkpoint.Build = child.ID
			}
		}
		decision.Kind, checkpoint.Phase = "check", 10
		payload = core.GoalCheckOperation{RunID: checkpoint.Build, Checks: []core.GoalCheckCommand{{Argv: []string{"/usr/bin/printf", "checked"}}}}
	case goal.Spec.Template.Prompt == "audit-relay" && checkpoint.Phase == 10:
		var checked struct {
			RunID core.RunID `json:"run_id"`
		}
		if err := json.Unmarshal(goal.LastResult.Receipt, &checked); err != nil {
			t.Fatal(err)
		}
		_, events := goalPolicyRun(t, input.CoreSocket, token, checked.RunID)
		var refs []core.CheckRef
		for _, event := range events {
			if event.Kind == "command_finished" {
				refs = append(refs, core.CheckRef{RunID: checked.RunID, Sequence: event.Sequence})
			}
		}
		decision.Kind, payload, checkpoint.Phase = "review", core.GoalReviewOperation{RunID: checkpoint.Build, Checks: refs}, 2
	case checkpoint.Phase == 0:
		decision.Kind, payload = "submit", goal.Spec.Template
		checkpoint.Phase = 1
	case goal.Spec.Template.Prompt == "hold-after-submit":
		decision.Kind, payload = "hold", core.GoalHoldOperation{Reason: "fixture reached its held outcome"}
	case strings.HasPrefix(goal.Spec.Template.Prompt, "hold-code-"):
		decision.Kind, payload = "hold", core.GoalHoldOperation{Reason: "fixture needs the owner",
			Code: strings.TrimPrefix(goal.Spec.Template.Prompt, "hold-code-")}
	case strings.HasPrefix(goal.Spec.Template.Prompt, "check-") && checkpoint.Phase == 1:
		var submitted struct {
			RunID core.RunID `json:"run_id"`
		}
		if err := json.Unmarshal(goal.LastResult.Receipt, &submitted); err != nil {
			t.Fatal(err)
		}
		checkpoint.Build, checkpoint.Phase = submitted.RunID, 2
		checks := []core.GoalCheckCommand{{Argv: []string{"/usr/bin/printf", "checked"}},
			{Argv: []string{"/bin/sh", "-c", "echo 'task.txt:1: want changed'; exit 1"}, TimeoutSeconds: 5}}
		if goal.Spec.Template.Prompt == "check-empty" {
			checks = nil
		}
		decision.Kind, payload = "check", core.GoalCheckOperation{RunID: submitted.RunID, Checks: checks}
	case strings.HasPrefix(goal.Spec.Template.Prompt, "check-") && checkpoint.Phase == 2:
		var checked struct {
			RunID core.RunID `json:"run_id"`
		}
		if err := json.Unmarshal(goal.LastResult.Receipt, &checked); err != nil {
			t.Fatal(err)
		}
		_, events := goalPolicyRun(t, input.CoreSocket, token, checked.RunID)
		var refs []core.CheckRef
		for _, event := range events {
			if event.Kind == "command_finished" {
				refs = append(refs, core.CheckRef{RunID: checked.RunID, Sequence: event.Sequence})
			}
		}
		checkpoint.Phase = 3
		decision.Kind, payload = "review", core.GoalReviewOperation{RunID: checkpoint.Build, Checks: refs}
	case strings.HasPrefix(goal.Spec.Template.Prompt, "check-"):
		decision.Kind, payload = "hold", core.GoalHoldOperation{Reason: "fixture reviewed the engine checks"}
	case checkpoint.Phase == 1:
		var submitted struct {
			RunID core.RunID `json:"run_id"`
		}
		if err := json.Unmarshal(goal.LastResult.Receipt, &submitted); err != nil {
			t.Fatal(err)
		}
		checkpoint.Build = submitted.RunID
		_, events := goalPolicyRun(t, input.CoreSocket, token, submitted.RunID)
		checks := []core.CheckRef{}
		for _, event := range events {
			if event.Kind == "command_finished" {
				checks = append(checks, core.CheckRef{RunID: submitted.RunID, Sequence: event.Sequence})
			}
		}
		decision.Kind = "review"
		payload = core.GoalReviewOperation{RunID: submitted.RunID, Checks: checks}
		checkpoint.Phase = 2
	case checkpoint.Phase == 2:
		var reviewed core.GoalReceiptReference
		if err := json.Unmarshal(goal.LastResult.Receipt, &reviewed); err != nil {
			t.Fatal(err)
		}
		_, events := goalPolicyRun(t, input.CoreSocket, token, checkpoint.Build)
		review := events[reviewed.Sequence-1].Review
		if review == nil {
			t.Fatal("missing original review")
		}
		checkpoint.Review = reviewed.Sequence
		request := goal.Spec.Template
		request.Mode, request.Prompt = "plan", "closing-fixture"
		request.AllowWrite, request.AllowExec, request.AllowMemoryWrite = false, false, false
		request.Evidence = nil
		request.SourceRunID, request.SourceSequence = checkpoint.Build, reviewed.Sequence
		request.ReviewReference = &core.ReviewReference{RunID: checkpoint.Build, Sequence: reviewed.Sequence,
			TargetSHA256: review.Target.SHA256}
		decision.Kind, payload, checkpoint.Phase = "submit", request, 3
	case checkpoint.Phase == 3:
		var submitted struct {
			RunID core.RunID `json:"run_id"`
		}
		if err := json.Unmarshal(goal.LastResult.Receipt, &submitted); err != nil {
			t.Fatal(err)
		}
		checkpoint.Comparison = submitted.RunID
		decision.Kind, payload, checkpoint.Phase = "accept", core.GoalAcceptOperation{
			RunID: checkpoint.Build, ReviewSequence: checkpoint.Review, ComparisonRunID: submitted.RunID,
			ContinueToFinish: strings.HasSuffix(goal.Spec.Template.Prompt, "after-accept")}, 4
	case checkpoint.Phase == 4 && goal.LastResult != nil && len(goal.LastResult.Audit) != 0:
		if goal.Spec.Template.Prompt == "audit-relay" {
			decision.Kind, payload = "hold", core.GoalHoldOperation{Reason: "the audit refused the relay"}
			break
		}
		request := goal.Spec.Template
		request.Prompt = "audit-repair"
		decision.Kind, payload, checkpoint.Phase = "submit", request, 1
	case checkpoint.Phase == 4:
		if goal.Spec.Template.Prompt == "fail-after-accept" {
			os.Exit(7)
		}
		if strings.HasPrefix(goal.Spec.Template.Prompt, "memory-") {
			request := goal.Spec.Template
			request.Mode, request.Prompt = "plan", "memory-reflection-fixture"
			request.AllowWrite, request.AllowExec, request.AllowMemoryWrite = false, false, false
			pin := goal.Intent.Reference()
			targets := []core.GoalMemoryTarget{}
			if strings.HasPrefix(goal.Spec.Template.Prompt, "memory-partial") {
				targets = goalPolicyMemoryTargets(t, input.CoreSocket, token, request.Workspace)
			}
			slot := ""
			if strings.HasPrefix(goal.Spec.Template.Prompt, "memory-aar") {
				slot = "review"
			}
			if slot != "" {
				request.ModelSlot = slot
				request.Provider, request.Auth, request.Model, request.AuthBindingID = "", "", "", ""
				request.Reasoning = provider.Reasoning{}
			}
			decision.Kind, payload, checkpoint.Phase = "reflect", core.GoalReflectOperation{
				Request: request, Targets: targets,
				AAR:     strings.HasPrefix(goal.Spec.Template.Prompt, "memory-aar"),
				Sources: []memory.Source{{Workspace: request.Workspace, IntentID: pin.ID, Revision: pin.Revision, SHA256: pin.SHA256}},
			}, 5
			break
		}
		var acceptance core.GoalReceiptReference
		if err := json.Unmarshal(goal.LastResult.Receipt, &acceptance); err != nil {
			t.Fatal(err)
		}
		decision.Kind, payload, checkpoint.Phase = "finish", core.GoalFinishOperation{
			RunID: checkpoint.Build, AcceptanceSequence: acceptance.Sequence, ComparisonRunID: checkpoint.Comparison}, 5
	case checkpoint.Phase == 5 && goal.Memory != nil:
		if strings.HasPrefix(goal.Spec.Template.Prompt, "memory-skip") {
			decision.Kind, payload, checkpoint.Phase = "finish", goal.Completion.Finish, 7
			break
		}
		var submitted struct {
			RunID core.RunID `json:"run_id"`
		}
		if err := json.Unmarshal(goal.LastResult.Receipt, &submitted); err != nil {
			t.Fatal(err)
		}
		_, events := goalPolicyRun(t, input.CoreSocket, token, submitted.RunID)
		var source core.Event
		for _, event := range events {
			if event.Kind == "message" && event.Message != nil && event.Message.Role == "assistant" {
				source = event
			}
		}
		if source.Message == nil {
			t.Fatal("missing reflection reply")
		}
		proposal := memory.Proposal{}
		if !strings.HasPrefix(goal.Spec.Template.Prompt, "memory-typed") && !strings.HasPrefix(goal.Spec.Template.Prompt, "memory-aar") {
			proposal, err = memory.ParseProposal([]byte(source.Message.Content))
			if err != nil {
				t.Fatal(err)
			}
		}
		raw, err := json.Marshal(source)
		if err != nil {
			t.Fatal(err)
		}
		decision.Kind, payload, checkpoint.Phase = "remember", core.GoalRememberOperation{
			ReflectionRunID: submitted.RunID, Source: core.GoalReceiptReference{RunID: source.RunID, Sequence: source.Sequence,
				SHA256: fmt.Sprintf("%x", sha256.Sum256(raw))}, Changes: proposal.Changes}, 6
	case checkpoint.Phase == 6 && goal.Completion != nil:
		if strings.HasPrefix(goal.Spec.Template.Prompt, "memory-bad-policy") {
			if _, err := fmt.Fprint(os.Stdout, "{"); err != nil {
				t.Fatal(err)
			}
			os.Exit(0)
		}
		finish := goal.Completion.Finish
		if strings.HasPrefix(goal.Spec.Template.Prompt, "memory-bad-finish") {
			finish.AcceptanceSequence++
		}
		decision.Kind, payload, checkpoint.Phase = "finish", finish, 7
	default:
		t.Fatal("unexpected checkpoint")
	}
	decision.Payload, err = json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	decision.Checkpoint, err = json.Marshal(checkpoint)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.NewEncoder(os.Stdout).Encode(decision); err != nil {
		t.Fatal(err)
	}
	os.Exit(0)
}

func goalPolicyMemoryTargets(t *testing.T, socket, token, workspace string) []core.GoalMemoryTarget {
	t.Helper()
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 5 * time.Second}
	response, err := goalPolicyGet(t, client, "http://core/v1/memory?scope=workspace&workspace="+url.QueryEscape(workspace), token)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := response.Body.Close(); err != nil {
			t.Error(err)
		}
	}()
	var snapshot memory.Snapshot
	if err := json.NewDecoder(response.Body).Decode(&snapshot); err != nil {
		t.Fatal(err)
	}
	targets := []core.GoalMemoryTarget{}
	for _, entry := range snapshot.Entries {
		raw, err := json.Marshal(entry)
		if err != nil {
			t.Fatal(err)
		}
		targets = append(targets, core.GoalMemoryTarget{Key: entry.Key, Revision: entry.Revision, SHA256: fmt.Sprintf("%x", sha256.Sum256(raw))})
	}
	return targets
}

func goalPolicyRun(t *testing.T, socket, token string, id core.RunID) (core.Run, []core.Event) {
	t.Helper()
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 5 * time.Second}
	response, err := goalPolicyGet(t, client, "http://core/v1/runs/"+string(id), token)
	if err != nil {
		t.Fatal(err)
	}
	var run core.Run
	decodeErr := json.NewDecoder(response.Body).Decode(&run)
	closeErr := response.Body.Close()
	if decodeErr != nil || closeErr != nil || response.StatusCode != http.StatusOK {
		t.Fatalf("run response: %s %v %v", response.Status, decodeErr, closeErr)
	}
	response, err = goalPolicyGet(t, client, fmt.Sprintf("http://core/v1/runs/%s/events?after=0", id), token)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := response.Body.Close(); err != nil {
			t.Error(err)
		}
	}()
	events := make([]core.Event, 0, run.Sequence)
	decoder := json.NewDecoder(response.Body)
	for uint64(len(events)) < run.Sequence {
		var event core.Event
		if err := decoder.Decode(&event); err != nil {
			t.Fatal(err)
		}
		events = append(events, event)
	}
	return run, events
}

func goalPolicyGet(t *testing.T, client *http.Client, path, token string) (*http.Response, error) {
	t.Helper()
	request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, path, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Authorization", "Bearer "+token)
	return client.Do(request)
}
