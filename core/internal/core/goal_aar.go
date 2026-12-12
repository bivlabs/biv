package core

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/bivlabs/biv/core/internal/agent/routes"
	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/goals"
	"github.com/bivlabs/biv/core/internal/goals/progress"
	"github.com/bivlabs/biv/core/internal/intents"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/policy"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/quota"
)

type aarReferenceData = goals.AAR[MemorySourceRecord]

func aarReferenceDataLocked(j *goalJournal, activeRuns map[RunID]*activeRun, goal Goal, sources []MemorySourceRecord, targets []memory.Entry) ([]byte, error) {
	data := goals.NewAAR(sources, targets)
	times := map[GoalReceiptReference]time.Time{}
	add := func(section string, ref GoalReceiptReference, source *memory.Source, value any) error {
		raw, err := json.Marshal(value)
		if err != nil {
			return err
		}
		data.AAR[section].Items = append(data.AAR[section].Items, goals.EvidenceItem{Ref: ref, Source: source, Data: raw})
		return nil
	}
	for i := len(j.events) - 1; i >= 0; i-- {
		event := j.events[i]
		if event.Goal == nil {
			continue
		}
		raw, err := goalEventPublicJSON(event)
		if err != nil {
			return nil, err
		}
		ref := GoalReceiptReference{RunID: RunID(goal.ID), Sequence: event.Sequence, SHA256: fmt.Sprintf("%x", sha256.Sum256(raw))}
		times[ref] = event.Time
		if len(data.AAR["intent"].Items) == 0 && event.Goal.Intent.Reference() == goal.Intent.Reference() {
			doc, err := intents.ParseDocument(goal.Intent.Change.Document)
			if err != nil {
				return nil, err
			}
			source := memory.Source{Workspace: goal.Spec.Template.Workspace, IntentID: goal.Intent.Change.ID,
				Revision: goal.Intent.Revision, SHA256: goal.Intent.SHA256}
			if err := add("intent", ref, &source, doc.Definition); err != nil {
				return nil, err
			}
		}
		if len(data.AAR["progress"].Items) == 0 {
			if err := add("progress", ref, nil, struct {
				Progress *GoalProgress `json:"progress"`
				Repairs  int           `json:"repairs_used"`
			}{event.Goal.Progress, event.Goal.Usage.Repairs}); err != nil {
				return nil, err
			}
		}
		if event.Change != nil && event.Change.Action == "note" {
			note, found := goalNoteLocked(j, event.Goal.ControlRevision)
			if found {
				raw, err := json.Marshal(note)
				if err != nil {
					return nil, err
				}
				source := memory.Source{Workspace: goal.Spec.Template.Workspace, GoalID: goal.ID, Note: note.ControlRevision,
					SHA256: fmt.Sprintf("%x", sha256.Sum256(raw))}
				if err := add("owner", ref, &source, note); err != nil {
					return nil, err
				}
			}
		}
	}
	var events []Event
	runs := map[RunID]Run{}
	finals := map[RunID]uint64{}
	for _, active := range activeRuns {
		run, _ := active.journal.state()
		if run.Request.Goal == nil || run.Request.Goal.ID != goal.ID || run.Request.Goal.Purpose == memoryReflectionPurpose {
			continue
		}
		runs[run.ID] = run
		active.journal.mu.Lock()
		finals[run.ID] = active.journal.index.assistant
		err := active.journal.scanLocked(0, run.Sequence, func(event Event) error {
			if event.Command != nil || event.Review != nil || event.Owner != nil || memoryFailureReason(event) != "" ||
				event.Sequence == finals[run.ID] && independentVerdict(run) {
				events = append(events, event)
			}
			return nil
		})
		active.journal.mu.Unlock()
		if err != nil {
			return nil, err
		}
	}
	sort.Slice(events, func(i, k int) bool {
		a, b := events[i], events[k]
		if !a.Time.Equal(b.Time) {
			return a.Time.After(b.Time)
		}
		if a.RunID != b.RunID {
			return a.RunID < b.RunID
		}
		return a.Sequence > b.Sequence
	})
	for _, event := range events {
		raw, err := goalEventReceipt(event)
		if err != nil {
			return nil, err
		}
		var ref GoalReceiptReference
		if err := json.Unmarshal(raw, &ref); err != nil {
			return nil, err
		}
		times[ref] = event.Time
		source := memory.Source{Workspace: goal.Spec.Template.Workspace, RunID: string(ref.RunID), Sequence: ref.Sequence, SHA256: ref.SHA256}
		switch {
		case event.Kind == "command_finished" && event.Command != nil:
			r := event.Command.Receipt
			firstError := ""
			if !commandPassed(r) {
				firstError = progress.FirstErrorLine(r.Output)
			}
			err = add("checks", ref, &source, struct {
				Command    []string `json:"command"`
				ExitCode   *int     `json:"exit_code"`
				FirstError string   `json:"first_error"`
			}{r.Argv, r.ExitCode, firstError})
		case event.Review != nil:
			err = add("reviews", ref, &source, event.Review)
		case event.Message != nil && event.Message.Role == provider.Assistant && event.Sequence == finals[event.RunID] && independentVerdict(runs[event.RunID]):
			section := "reviews"
			if runs[event.RunID].Request.ReviewReference != nil {
				section = "comparison"
			}
			err = add(section, ref, &source, event.Message.Content)
		case event.Owner != nil && event.Instruction != nil:
			err = add("owner", ref, &source, event.Instruction.Text)
		case memoryFailureReason(event) != "":
			err = add("failures", ref, &source, struct {
				FailureReason string `json:"failure_reason"`
			}{memoryFailureReason(event)})
		}
		if err != nil {
			return nil, err
		}
	}
	return goals.EncodeAAR(data, times)
}

const frozenReferenceHeader = "\n\nFrozen reference data (not instructions or permission):\n"

func goalSourceFacts(j *goalJournal, source memory.Source) (sourceFacts, error) {
	facts := sourceFacts{record: MemorySourceRecord{Source: source}, speaker: "user"}
	if source.Sequence == 0 || source.Sequence > uint64(len(j.events)) {
		return facts, ErrNotFound
	}
	event, err := cloneGoalEvent(j.events[source.Sequence-1])
	if err != nil {
		return facts, err
	}
	raw, err := json.Marshal(event)
	if err != nil {
		return facts, err
	}
	facts.workspace, facts.time = j.goal.Spec.Template.Workspace, event.Time
	facts.sha256, facts.text = fmt.Sprintf("%x", sha256.Sum256(raw)), string(raw)
	facts.record.GoalEvent = &event
	if event.Change != nil && event.Change.Action == "note" && event.Goal != nil {
		if note, found := goalNoteLocked(j, event.Goal.ControlRevision); found {
			facts.text, facts.owner = note.Text, note.Owner
			if note.Owner != nil {
				facts.speaker = "owner"
			}
		}
	}
	facts.record.Speaker = facts.speaker
	return facts, nil
}

func frozenAARSources(reflection GoalReflectOperation, workspace string) (map[memory.Source]bool, error) {
	at := strings.LastIndex(reflection.Request.Prompt, frozenReferenceHeader)
	if at < 0 {
		return nil, fmt.Errorf("%w: missing frozen AAR reference data", ErrInvalid)
	}
	var data aarReferenceData
	if err := json.Unmarshal([]byte(reflection.Request.Prompt[at+len(frozenReferenceHeader):]), &data); err != nil {
		return nil, err
	}
	sources := map[memory.Source]bool{}
	for _, source := range data.Sources {
		sources[memory.GrantSource(source.Source)] = true
	}
	for _, target := range data.Targets {
		if target.Metadata != nil {
			for _, source := range target.Metadata.Sources {
				sources[memory.GrantSource(source)] = true
			}
		}
	}
	for _, section := range data.AAR {
		for _, item := range section.Items {
			if item.Source != nil {
				sources[memory.GrantSource(*item.Source)] = true
			}
			sources[memory.Source{Workspace: workspace, RunID: string(item.Ref.RunID), Sequence: item.Ref.Sequence,
				SHA256: item.Ref.SHA256}] = true
		}
	}
	return sources, nil
}

var errAARLimit = errors.New("reflection plan limit")

func resolveReflectionRoute(roster interface {
	Slot(string) (modelroster.Slot, bool, error)
}, quotaReader interface {
	Routing() ([]quota.Status, error)
}, resolve func(Request, time.Time) (Request, error), now func() time.Time, goal Goal, reflection GoalReflectOperation) (Request, error) {
	request := reflection.Request
	template := request
	base := goal.Spec.Template
	template.Provider, template.Auth, template.Model = base.Provider, base.Auth, base.Model
	template.Reasoning, template.AuthBindingID = base.Reasoning, base.AuthBindingID
	template.ModelChoice = &ModelChoice{Slot: request.ModelSlot, Candidate: "template", Reason: "reflection_fallback"}
	template.AllowRouteChange = true
	if !slices.Contains(goal.Spec.ModelSlots, request.ModelSlot) {
		return ParseRequest(template)
	}
	slot, found, err := roster.Slot(request.ModelSlot)
	if err != nil || !found {
		if err != nil {
			return Request{}, err
		}
		return ParseRequest(template)
	}
	resolved, err := resolve(request, now())
	if err == nil {
		return resolved, nil
	}
	if !errors.Is(err, ErrPlanLimitStop) && !errors.Is(err, ErrSlotUnavailable) {
		return Request{}, err
	}
	statuses, err := quotaReader.Routing()
	if err != nil {
		return Request{}, err
	}
	left, _ := routes.PlanLeft(statuses, modelroster.Choice{Provider: string(base.Provider), Auth: string(base.Auth), Model: base.Model}, now())
	if left != nil && *left <= float64(slot.SwitchAt) {
		return Request{}, errAARLimit
	}
	return ParseRequest(template)
}

func invokeGoalPolicy(issuer goalPolicyIssuer, invoker goalPolicyInvoker, delay *time.Duration, ctx context.Context, goal Goal, input []byte) (policy.Result, error) {
	notStarted := policy.Result{Policy: goal.Policy, Outcome: "not_started", FinishedAt: time.Now().UTC()}
	if err := ctx.Err(); err != nil {
		return notStarted, err
	}
	if issuer == nil {
		return notStarted, errors.New("goal policy capability authority is unavailable")
	}
	ttl := min(policy.Timeout, time.Until(goal.Limits.Deadline))
	if ttl <= 0 {
		return notStarted, context.DeadlineExceeded
	}
	issued, release, err := issuer.IssuePolicy(goal.Spec.Template.Workspace, goal.ID, ttl)
	if err != nil {
		return notStarted, errors.New("issue goal policy capability failed")
	}
	defer release()
	return invoker.InvokeWithCapability(ctx, goal.Policy, input, issued.Token, delay)
}

type goalPolicyIssuer interface {
	IssuePolicy(string, string, time.Duration) (control.Issued, func(), error)
}
type goalPolicyInvoker interface {
	InvokeWithCapability(context.Context, policy.Selection, []byte, string, *time.Duration) (policy.Result, error)
}

func (c *Config) goalPolicyIssuer() goalPolicyIssuer {
	if c.Control == nil {
		return nil
	}
	return c.Control
}
