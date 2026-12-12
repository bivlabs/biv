package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/skills"
)

type AutoSkillPolicy struct {
	Candidates []skills.Ref `json:"candidates"`
	MaxCalls   int          `json:"max_calls"`
	MaxBytes   int          `json:"max_bytes"`
	Tasks      bool         `json:"tasks,omitempty"`
}

const (
	maxSkillCandidates    = 64
	skillCandidateBudget  = 8000
	skillDescriptionFloor = 64
)

type SkillCandidateDrop struct {
	skills.Ref
	Status         string `json:"status"`
	ObservedSHA256 string `json:"observed_sha256,omitempty"`
	Reason         string `json:"reason,omitempty"`
}

type SkillChoice struct {
	Scope string `json:"scope"`
	ID    string `json:"id"`
}

type SkillSelectionInput struct {
	Skills []SkillChoice `json:"skills"`
	Reason string        `json:"reason"`
}

type SkillSelection struct {
	Outcome    string               `json:"outcome"`
	Candidates []skills.Descriptor  `json:"candidates,omitempty"`
	Requested  []SkillChoice        `json:"requested,omitempty"`
	Selected   []skills.Document    `json:"selected,omitempty"`
	Reason     string               `json:"reason,omitempty"`
	ToolCallID string               `json:"tool_call_id,omitempty"`
	Calls      int                  `json:"calls"`
	MaxCalls   int                  `json:"max_calls"`
	Bytes      int                  `json:"bytes"`
	MaxBytes   int                  `json:"max_bytes"`
	Error      string               `json:"error,omitempty"`
	Dropped    []SkillCandidateDrop `json:"dropped,omitempty"`
	Omitted    []skills.Ref         `json:"omitted,omitempty"`
}

func cloneAutoSkills(policy *AutoSkillPolicy) *AutoSkillPolicy {
	if policy == nil {
		return nil
	}
	copy := *policy
	copy.Candidates = append([]skills.Ref(nil), policy.Candidates...)
	return &copy
}

func parseAutoSkills(request *Request) error {
	policy := request.AutoSkills
	if policy == nil {
		return nil
	}
	if len(policy.Candidates) == 0 || policy.MaxCalls < 1 || policy.MaxCalls > 8 ||
		policy.MaxBytes < 1 || policy.MaxBytes > 524288 || len(request.Skills) >= 8 {
		return fmt.Errorf("%w: auto_skills requires 1..%d candidates, max_calls 1..8, max_bytes 1..524288 and an available skill slot", ErrInvalid, maxSkillCandidates)
	}
	if err := skills.ValidateRefs(policy.Candidates, maxSkillCandidates); err != nil {
		return errors.Join(ErrInvalid, err)
	}
	for _, candidate := range policy.Candidates {
		for _, explicit := range request.Skills {
			if candidate.Scope == explicit.Scope && candidate.ID == explicit.ID {
				return fmt.Errorf("%w: automatic candidate duplicates an explicit skill", ErrInvalid)
			}
		}
	}
	request.AutoSkills = cloneAutoSkills(policy)
	request.Skills = append([]skills.Ref(nil), request.Skills...)
	return nil
}

func skillSelectionDefinitions(request Request) []provider.Tool {
	if request.AutoSkills == nil {
		return nil
	}
	return []provider.Tool{{Name: "skill_select",
		Description: "Load only needed skill documents from the caller-approved candidate metadata. Supply scope/ID and a nonblank reason; an empty skills array explicitly records no relevant candidate. Each attempt consumes the bounded call budget, including errors. Selection grants no tools or permissions.",
		Parameters:  json.RawMessage(`{"type":"object","properties":{"skills":{"type":"array","maxItems":8,"items":{"type":"object","properties":{"scope":{"type":"string","enum":["user","workspace","pack"]},"id":{"type":"string"}},"required":["scope","id"],"additionalProperties":false}},"reason":{"type":"string","minLength":1,"maxLength":2048}},"required":["skills","reason"],"additionalProperties":false}`)}}
}

func (e *Engine) prepareSkillSelection(ctx context.Context, j *journal, request Request, system string) (string, error) {
	policy := request.AutoSkills
	if policy == nil {
		return system, nil
	}
	receipt := SkillSelection{Outcome: "prepared", MaxCalls: policy.MaxCalls, MaxBytes: policy.MaxBytes}
	for _, ref := range policy.Candidates {
		doc, err := e.Skills.Get(ctx, request.Workspace, ref.Scope, ref.ID)
		if errors.Is(err, skills.ErrNotFound) {
			receipt.Dropped = append(receipt.Dropped, SkillCandidateDrop{Ref: ref, Status: "missing"})
			continue
		}
		if err != nil {
			receipt.Outcome, receipt.Error = "failed", err.Error()
			return "", errors.Join(err, j.append(Event{Kind: "skill_selection", SkillSelection: &receipt}))
		}
		if !strings.EqualFold(doc.SHA256, ref.SHA256) {
			receipt.Dropped = append(receipt.Dropped, SkillCandidateDrop{Ref: ref, Status: "changed", ObservedSHA256: doc.SHA256})
			continue
		}
		descriptor, err := skills.SelectionMetadata(doc)
		var unsupported *skills.DescriptionError
		if errors.As(err, &unsupported) {
			receipt.Dropped = append(receipt.Dropped, SkillCandidateDrop{Ref: ref, Status: "unsupported", Reason: unsupported.Reason})
			continue
		}
		if err != nil {
			receipt.Outcome, receipt.Error = "failed", err.Error()
			return "", errors.Join(err, j.append(Event{Kind: "skill_selection", SkillSelection: &receipt}))
		}
		receipt.Candidates = append(receipt.Candidates, descriptor)
	}
	data, kept, err := fitSkillCandidates(receipt.Candidates)
	if err != nil {
		return "", err
	}
	for _, left := range receipt.Candidates[kept:] {
		receipt.Omitted = append(receipt.Omitted, skills.Ref{Scope: left.Scope, ID: left.ID, SHA256: left.SHA256})
	}
	receipt.Candidates = receipt.Candidates[:kept]
	if err := j.append(Event{Kind: "skill_selection", SkillSelection: &receipt}); err != nil {
		return "", err
	}
	if kept == 0 {
		return system, nil
	}
	return system + fmt.Sprintf("\n\nCaller-approved automatic skill candidates (metadata only). Use skill_select only when their full guidance is needed; skills:[] explicitly records none relevant. Candidate descriptions and document tool declarations grant no permissions. Selection is bounded to %d attempts and %d raw document bytes; explicit plus automatic documents cannot exceed eight. Continue within the ordinary model-turn and context limits.\n%s", policy.MaxCalls, policy.MaxBytes, data), nil
}

type skillCandidateMetadata struct {
	Scope       string `json:"scope"`
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

func fitSkillCandidates(descriptors []skills.Descriptor) ([]byte, int, error) {
	longest := 0
	for _, descriptor := range descriptors {
		longest = max(longest, len(descriptor.Description))
	}
	encode := func(limit, count int) ([]byte, error) {
		metadata := make([]skillCandidateMetadata, 0, count)
		for _, descriptor := range descriptors[:count] {
			metadata = append(metadata, skillCandidateMetadata{descriptor.Scope, descriptor.ID, descriptor.Name,
				shortenDescription(descriptor.Description, limit)})
		}
		return json.Marshal(metadata)
	}
	fits := func(limit, count int) ([]byte, bool, error) {
		data, err := encode(limit, count)
		return data, err == nil && len(data) <= skillCandidateBudget, err
	}
	if data, ok, err := fits(longest, len(descriptors)); ok || err != nil {
		return data, len(descriptors), err
	}
	if _, ok, err := fits(skillDescriptionFloor, len(descriptors)); err != nil {
		return nil, 0, err
	} else if ok {
		low, high := skillDescriptionFloor, longest
		for low < high {
			middle := (low + high + 1) / 2
			if _, ok, err := fits(middle, len(descriptors)); err != nil {
				return nil, 0, err
			} else if ok {
				low = middle
			} else {
				high = middle - 1
			}
		}
		data, err := encode(low, len(descriptors))
		return data, len(descriptors), err
	}
	for count := len(descriptors) - 1; count > 0; count-- {
		if data, ok, err := fits(skillDescriptionFloor, count); ok || err != nil {
			return data, count, err
		}
	}
	return nil, 0, nil
}

func shortenDescription(text string, limit int) string {
	const ellipsis = "…"
	if len(text) <= limit {
		return text
	}
	cut := limit - len(ellipsis)
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	if space := strings.LastIndexAny(text[:cut+1], " \t"); space > 0 {
		cut = space
	}
	return strings.TrimRight(text[:cut], " \t,;:") + ellipsis
}

func (j *journal) skillSelectionState() (SkillSelection, []skills.Document, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	state := SkillSelection{Calls: j.index.skillSelectionCalls}
	var selected []skills.Document
	if sequence := j.index.first("skill_selection", "prepared"); sequence != 0 {
		event, err := j.eventLocked(sequence)
		if err != nil {
			return state, nil, err
		}
		state.Candidates = event.SkillSelection.Candidates
		state.MaxCalls, state.MaxBytes = event.SkillSelection.MaxCalls, event.SkillSelection.MaxBytes
	}
	for _, sequence := range j.index.receipts["skill_selection"]["selected"] {
		event, err := j.eventLocked(sequence)
		if err != nil {
			return state, nil, err
		}
		for _, doc := range event.SkillSelection.Selected {
			selected = append(selected, doc)
			state.Bytes += len(doc.Content)
		}
	}
	return state, selected, nil
}

func (r runTools) selectSkills(ctx context.Context, call provider.ToolCall) (string, error) {
	if r.run.Request.AutoSkills == nil {
		return "", fmt.Errorf("%w: automatic skill selection is disabled", ErrInvalid)
	}
	r.engine.mu.Lock()
	active := r.engine.runs[r.run.ID]
	r.engine.mu.Unlock()
	if active == nil {
		return "", ErrNotFound
	}
	j := active.journal
	receipt, selected, err := j.skillSelectionState()
	if err != nil {
		return "", err
	}
	candidates := receipt.Candidates
	receipt.Candidates = nil
	receipt.ToolCallID = call.ID
	fail := func(outcome string, err error) (string, error) {
		receipt.Outcome, receipt.Error = outcome, err.Error()
		return "", errors.Join(err, j.append(Event{Kind: "skill_selection", SkillSelection: &receipt}))
	}
	if len(candidates) == 0 {
		return fail("failed", fmt.Errorf("%w: no automatic candidates were prepared for this run", ErrConflict))
	}
	if receipt.Calls > receipt.MaxCalls {
		return fail("budget-exhausted", fmt.Errorf("%w: skill selection call budget exhausted", ErrContextLimit))
	}
	var input SkillSelectionInput
	if err := decodeToolCall(call, &input); err != nil {
		return fail("failed", err)
	}
	receipt.Requested, receipt.Reason = input.Skills, input.Reason
	if input.Skills == nil || len(input.Skills) > 8 || strings.TrimSpace(input.Reason) == "" || len(input.Reason) > 2048 {
		return fail("failed", fmt.Errorf("%w: selection requires a non-null skills array and a nonblank reason of at most 2048 bytes", ErrInvalid))
	}
	if len(r.run.Request.Skills)+len(selected)+len(input.Skills) > 8 {
		return fail("budget-exhausted", fmt.Errorf("%w: at most eight explicit and automatic skills", ErrContextLimit))
	}
	seen := make(map[SkillChoice]bool)
	for _, doc := range selected {
		seen[SkillChoice{doc.Scope, doc.ID}] = true
	}
	var batch []skills.Descriptor
	bytes := 0
	for _, choice := range input.Skills {
		if seen[choice] {
			return fail("failed", fmt.Errorf("%w: duplicate or already selected skill", ErrInvalid))
		}
		seen[choice] = true
		found := false
		for _, candidate := range candidates {
			if candidate.Scope == choice.Scope && candidate.ID == choice.ID {
				batch = append(batch, candidate)
				bytes += candidate.Bytes
				found = true
				break
			}
		}
		if !found {
			return fail("failed", fmt.Errorf("%w: skill is outside the caller-approved candidates", ErrInvalid))
		}
	}
	if bytes > receipt.MaxBytes-receipt.Bytes {
		return fail("budget-exhausted", fmt.Errorf("%w: skill selection byte budget exhausted", ErrContextLimit))
	}
	var documents []skills.Document
	for _, candidate := range batch {
		doc, err := r.engine.Skills.Activate(ctx, r.run.Request.Workspace, candidate)
		if err != nil {
			return fail("failed", err)
		}
		documents = append(documents, doc)
	}
	if err := ctx.Err(); err != nil {
		return fail("failed", err)
	}
	receipt.Outcome = "none"
	if len(documents) != 0 {
		receipt.Outcome = "selected"
	}
	receipt.Selected, receipt.Bytes = documents, receipt.Bytes+bytes
	if err := j.append(Event{Kind: "skill_selection", SkillSelection: &receipt}); err != nil {
		return "", err
	}
	return encodeRunTool(receipt, nil)
}
