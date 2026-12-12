package client

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/bivlabs/biv/internal/protocol"
)

func RelayLimits(now time.Time) protocol.GoalLimits {
	return protocol.GoalLimits{Runs: 100, ModelCalls: 1000, Repairs: 10, Decisions: 256, Deadline: now.Add(24 * time.Hour)}
}

type RelaySpec struct {
	Template  protocol.Request
	PlanRunID string
	Original  protocol.IntentInput
	PolicySHA string
	Limits    protocol.GoalLimits
}

func (c *Client) StartRelay(ctx context.Context, spec RelaySpec) (protocol.GoalEvent, error) {
	t := spec.Template
	if err := t.Validate(); err != nil {
		return protocol.GoalEvent{}, err
	}
	if t.Mode != "work" || t.SourceRunID != "" || t.Goal != nil || t.Fork != nil || t.ReviewReference != nil || t.MemoryGate != nil ||
		!protocol.GoalDigest(spec.PolicySHA) || strings.TrimSpace(spec.Original.Text) == "" && len(spec.Original.Images) == 0 {
		return protocol.GoalEvent{}, fmt.Errorf("%w: a relay starts from a plain Work request, the original words and an installed policy", protocol.ErrInvalid)
	}
	slots, err := c.relaySlots(ctx)
	if err != nil {
		return protocol.GoalEvent{}, err
	}
	if t.ModelSlot != "" && t.Model == "" {
		if t, err = c.slotRoute(ctx, t); err != nil {
			return protocol.GoalEvent{}, err
		}
	}
	t.Workspace = filepath.Clean(t.Workspace)
	t.OwnerInput = nil
	plan, text, err := c.relayPlan(ctx, spec.PlanRunID, t.Workspace)
	if err != nil {
		return protocol.GoalEvent{}, err
	}
	checks, err := protocol.ParseGoalChecks(text, plan.Plan, t.Workspace)
	if err != nil {
		return protocol.GoalEvent{}, err
	}
	t.Evidence, err = planEvidence(text, t.Evidence)
	if err != nil {
		return protocol.GoalEvent{}, err
	}
	if t.Evidence == nil {
		t.Evidence = &protocol.EvidenceScope{Paths: []string{"."}}
	}
	if t.Evidence.GraphPlan != nil && t.AllowExec {
		scope, plan := *t.Evidence, *t.Evidence.GraphPlan
		plan.AnchorCeiling = true
		scope.GraphPlan = &plan
		t.Evidence = &scope
	}
	intent, err := c.relayIntent(ctx, t, spec.Original, text)
	if err != nil {
		return protocol.GoalEvent{}, err
	}
	pin := intent.Reference()
	t.Intent = &pin
	t.Instructions = protocol.ApplicationInstructions("work") + protocol.RelayWorkChildInstructions() + protocol.GoalCommandInstructions()
	if t.Browser == nil {
		t.Browser = protocol.DefaultBrowser("work", t.AllowExec)
	}
	t.Instructions += protocol.BrowserInstructions("work", t.AllowExec, t.Browser)
	if t.CodeMap {
		t.Instructions += protocol.CodeMapInstructions()
	}
	if t.MaxTasks == 0 {
		t.MaxTasks = 16
	}
	if t.AutoSkills != nil {
		policy := *t.AutoSkills
		policy.Tasks = true
		t.AutoSkills = &policy
	}
	limits := spec.Limits
	if slices.Contains(slots, "consult") {
		limits.SlotTasks = map[string]int{"consult": 2}
	}
	var commands []protocol.GoalCommandGrant
	if t.AllowExec {
		for _, command := range goalCheckCommands(checks) {
			commands = append(commands, protocol.GoalCommandGrant{Argv: command.Argv, Cwd: t.Workspace})
		}
	}
	planRef := goalEventRef(plan.Source)
	seed := protocol.GoalCheckpoint{Version: 1, Stage: "agreed", Intent: pin, Plan: &planRef, Checks: checks, Work: plan.Plan.Work}
	if t.MemoryScope != "" {
		t.MemoryGate = &protocol.RunMemoryGate{Point: protocol.GatePlanAgreement}
	}
	admitted, err := c.CreateGoal(ctx, protocol.GoalSpec{RequestID: rand.Text(), Template: t,
		Policy: protocol.GoalPolicy{SHA256: spec.PolicySHA, Args: []string{"goal-step"}}, Limits: limits,
		Grants: protocol.GoalGrants{Write: t.AllowWrite, Exec: t.AllowExec,
			MemoryWrite: t.AllowMemoryWrite || t.MemoryScope != ""},
		Commands: commands, ModelSlots: slots, Checkpoint: goalRaw(seed), SourceRuns: []string{planRef.RunID}})
	if err != nil {
		return protocol.GoalEvent{}, err
	}
	return c.ChangeGoal(ctx, admitted.GoalID, protocol.GoalChange{RequestID: rand.Text(),
		ExpectedControl: admitted.Goal.ControlRevision, Action: "resume"})
}

func (c *Client) slotRoute(ctx context.Context, r protocol.Request) (protocol.Request, error) {
	engine, err := c.ModelSlots(ctx)
	if err != nil {
		return protocol.Request{}, err
	}
	i := slices.IndexFunc(engine, func(s protocol.ModelSlot) bool { return s.Name == r.ModelSlot })
	if i < 0 {
		return protocol.Request{}, fmt.Errorf("%w: model slot %q is not set", protocol.ErrInvalid, r.ModelSlot)
	}
	primary := engine[i].Primary
	r.Provider, r.Auth, r.Model = primary.Provider, primary.Auth, primary.Model
	r.Reasoning = protocol.Reasoning{Effort: primary.Effort}
	r.ModelSlot, r.ModelChoice = "", nil
	return r, nil
}

func (c *Client) relaySlots(ctx context.Context) ([]string, error) {
	slots := []string{"plan", "work"}
	engine, err := c.ModelSlots(ctx)
	if err != nil {
		return nil, err
	}
	roles := []string{"review", "light", "consult"}
	for _, work := range protocol.LeadSlots {
		if !slices.Contains(roles, work.Name) {
			roles = append(roles, work.Name)
		}
	}
	for _, role := range roles {
		if slices.ContainsFunc(engine, func(slot protocol.ModelSlot) bool { return slot.Name == role }) {
			slots = append(slots, role)
		}
	}
	return slots, nil
}

func (c *Client) relayPlan(ctx context.Context, runID, workspace string) (protocol.PlanReceipt, string, error) {
	plan, err := c.Plan(ctx, runID)
	if err != nil {
		return plan, "", err
	}
	if ready := plan.Plan.Readiness; ready == nil || !ready.Ready {
		return plan, "", fmt.Errorf("%w: the plan is not ready to start", protocol.ErrPlan)
	}
	var header struct {
		Request struct {
			Workspace string `json:"workspace"`
		} `json:"request"`
	}
	if json.Unmarshal(goalRaw(plan.Run), &header) != nil || filepath.Clean(header.Request.Workspace) != workspace {
		return plan, "", fmt.Errorf("%w: the plan belongs to another workspace", protocol.ErrInvalid)
	}
	events, err := c.intentSubjectPrefix(ctx, protocol.IntentEvidenceRef{RunID: runID, Sequence: plan.Source.Sequence})
	if err != nil {
		return plan, "", err
	}
	source, text, err := goalFinalReply(events)
	if err != nil || source.Sequence != plan.Source.Sequence {
		return plan, "", fmt.Errorf("%w: the plan's reply is not its final answer", protocol.ErrPlan)
	}
	return plan, text, nil
}

func (c *Client) relayIntent(ctx context.Context, t protocol.Request, original protocol.IntentInput, text string) (protocol.IntentRecord, error) {
	var record protocol.IntentRecord
	if t.Intent != nil {
		latest, err := c.Intent(ctx, t.Workspace, t.Intent.ID, 0)
		if err != nil {
			return record, err
		}
		if latest.Reference() != *t.Intent {
			return record, fmt.Errorf("%w: the pinned intent changed after the plan; review it before starting", protocol.ErrInvalid)
		}
		record = latest
	} else {
		document, err := json.Marshal(protocol.IntentDocument{Version: 1, Original: original, Caller: protocol.IntentCaller{Kind: "human"}})
		if err != nil {
			return record, err
		}
		record, err = c.ChangeIntent(ctx, protocol.IntentChange{ID: "i-" + strings.ToLower(rand.Text()[:12]),
			Workspace: t.Workspace, RequestID: rand.Text(), Document: document})
		if err != nil {
			return record, err
		}
	}
	current, err := protocol.ParseIntentDocument(record.Change.Document)
	if err != nil || current.Definition != nil {
		return record, err
	}
	defined, err := protocol.ParseGoalDefinition(text, record)
	if err != nil {
		return record, err
	}
	return c.ChangeIntent(ctx, protocol.IntentChange{ID: record.Change.ID, Workspace: t.Workspace,
		RequestID: rand.Text(), ExpectedRevision: record.Revision, Document: defined})
}

func (c *Client) goalAgreed(ctx context.Context, g protocol.Goal, cp *protocol.GoalCheckpoint) (protocol.GoalDecision, error) {
	if g.LastResult != nil && g.LastResult.Kind != "hold" || cp.Intent != g.Intent.Reference() || cp.Plan == nil || len(cp.Checks) == 0 {
		return protocol.GoalDecision{}, fmt.Errorf("an agreed start needs the pinned intent, plan and checks and no pending result")
	}
	if doc, err := protocol.ParseIntentDocument(g.Intent.Change.Document); err != nil || doc.Definition == nil {
		return protocol.GoalDecision{}, fmt.Errorf("an agreed start needs a defined intent")
	}
	plan, text, err := c.relayPlan(ctx, cp.Plan.RunID, g.Spec.Template.Workspace)
	if err != nil {
		return protocol.GoalDecision{}, err
	}
	if goalEventRef(plan.Source) != *cp.Plan {
		return protocol.GoalDecision{}, fmt.Errorf("the agreed plan changed")
	}
	checks, err := protocol.ParseGoalChecks(text, plan.Plan, g.Spec.Template.Workspace)
	if err != nil || !reflect.DeepEqual(checks, cp.Checks) {
		return protocol.GoalDecision{}, fmt.Errorf("the pinned checks differ from the agreed plan")
	}
	cp.Work = plan.Plan.Work
	if g.Spec.Template.MaxTasks == 0 {
		return c.goalBuild(ctx, g, cp)
	}
	return goalLead(g, cp, "", false)
}
