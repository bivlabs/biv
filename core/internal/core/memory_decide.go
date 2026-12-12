package core

import (
	"context"
	"crypto/rand"
	"encoding/base32"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/memory/rules"
	"github.com/bivlabs/biv/core/internal/provider"
)

type MemoryDecisionRequest struct {
	RunID                   RunID  `json:"run_id"`
	IdentityBaseline        string `json:"identity_baseline,omitempty"`
	identityBaselinePresent bool
	NotifyRunID             RunID `json:"notify_run_id,omitempty"`
}

func (r *MemoryDecisionRequest) UnmarshalJSON(data []byte) error {
	type fields MemoryDecisionRequest
	var value fields
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&value); err != nil {
		return err
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(data, &keys); err != nil {
		return err
	}
	*r = MemoryDecisionRequest(value)
	_, r.identityBaselinePresent = keys["identity_baseline"]
	return nil
}

type MemoryDecision struct {
	RunID  RunID                `json:"run_id"`
	Items  []MemoryDecisionItem `json:"items"`
	Counts MemoryDecisionCounts `json:"counts"`
	Notice *MemoryNotice        `json:"notice,omitempty"`
}

type MemoryDecisionItem struct {
	Index     int                 `json:"index"`
	Op        string              `json:"op,omitempty"`
	Key       *memory.Key         `json:"key,omitempty"`
	Status    string              `json:"status"`
	Reason    string              `json:"reason,omitempty"`
	Rule      string              `json:"rule,omitempty"`
	Detail    string              `json:"detail,omitempty"`
	Entry     *memory.Entry       `json:"entry,omitempty"`
	Retracted []memory.Key        `json:"retracted,omitempty"`
	Presumed  *MemoryPresumption  `json:"presumed,omitempty"`
	Self      *MemorySelfDecision `json:"self,omitempty"`
}

type MemoryAccess struct {
	Key    func(memory.Key) bool
	Source func(memory.Source) bool
	Owner  bool
}

type memoryGrants struct {
	keys    map[memory.Key]bool
	sources map[memory.Source]bool
	owner   bool
}

func newMemoryGrants() memoryGrants {
	return memoryGrants{keys: map[memory.Key]bool{}, sources: map[memory.Source]bool{}}
}

func (g memoryGrants) empty() bool {
	return len(g.keys) == 0 && len(g.sources) == 0
}

const memoryGrantRounds = 4

type memoryDecider struct {
	workspace          string
	extraction         RunID
	origin             memory.Origin
	requestID          func(index, part int) string
	key                func(memory.Key) error
	source             func(memory.Source) error
	frozen             map[memory.Key]uint64
	now                time.Time
	location           *time.Location
	loopSource         uint64
	uncertain          bool
	background         bool
	identityAllowed    bool
	identityBaseline   string
	copies             memoryCopies
	forgotten          []memory.Source
	loaded             bool
	contradicted       []memory.Source
	contradictedLoaded bool
}

type memoryRejection struct {
	reason, rule, detail string
}

type typedPlan struct {
	change memory.Change
	retire []memory.Entry
}

var errMemoryScope = errors.New("memory scope is not granted to this caller")

func (e *Engine) DecideMemory(ctx context.Context, input MemoryDecisionRequest, access MemoryAccess) (MemoryDecision, error) {
	if input.IdentityBaseline != "" || input.identityBaselinePresent {
		if err := memory.ValidateIdentity(input.IdentityBaseline); err != nil {
			return MemoryDecision{}, err
		}
	}
	warmMemoryProject(e, input.RunID)
	granted := newMemoryGrants()
	granted.owner = access.Owner
	for range memoryGrantRounds {
		decision, needed, err := e.decideMemoryGranted(ctx, input, granted)
		if err != nil || needed.empty() {
			return decision, err
		}
		for key := range needed.keys {
			granted.keys[key] = access.Key == nil || access.Key(key)
		}
		for source := range needed.sources {
			granted.sources[source] = access.Source == nil || access.Source(source)
		}
	}
	return MemoryDecision{}, fmt.Errorf("%w: the cited memory kept changing while it was authorized", ErrConflict)
}

func (e *Engine) decideMemoryGranted(ctx context.Context, input MemoryDecisionRequest, granted memoryGrants) (MemoryDecision, memoryGrants, error) {
	if err := ctx.Err(); err != nil {
		return MemoryDecision{}, memoryGrants{}, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return MemoryDecision{}, memoryGrants{}, ErrClosed
	}
	run, reply, err := extractionReplyLocked(e.runs[input.RunID])
	if err != nil {
		return MemoryDecision{}, memoryGrants{}, err
	}
	if run.Request.Goal != nil {
		return MemoryDecision{}, memoryGrants{}, fmt.Errorf("%w: a goal's reflection is decided by its remember operation", ErrInvalid)
	}
	items, err := memory.ParseExtraction([]byte(reply))
	if err != nil {
		return MemoryDecision{}, memoryGrants{}, err
	}
	d := &memoryDecider{workspace: run.Request.Workspace, extraction: run.ID, copies: memoryCopiesOf(e, run.Request.Workspace),
		identityAllowed: granted.owner && !run.Request.AgentClient, identityBaseline: input.IdentityBaseline,
		origin: memory.Origin{Kind: "memory_policy", RunID: string(run.ID)}, background: MemoryExtractionRun(run) || strings.HasPrefix(run.Request.RequestID, "memory-extract-"),
		requestID: func(index, part int) string {
			if part == 0 {
				return fmt.Sprintf("extract-%d", index)
			}
			return fmt.Sprintf("extract-%d-merged-%d", index, part)
		},
		key: func(key memory.Key) error {
			if !granted.keys[key] {
				return errMemoryScope
			}
			return nil
		},
		source: func(source memory.Source) error {
			if !granted.sources[memory.GrantSource(source)] {
				return errMemoryScope
			}
			return nil
		},
		now: time.Now().UTC(), location: time.Local}
	if needed := memoryGrantsNeededLocked(e.Memory, e.sourceFactsLocked, ctx, d, items, granted); !needed.empty() {
		return MemoryDecision{}, needed, nil
	}
	decision := MemoryDecision{RunID: run.ID, Items: e.decideMemoryLocked(ctx, d, items)}
	decision.Counts = countDecisionItems(decision.Items)
	if input.NotifyRunID != "" {
		decision.Notice = memoryNoticeLocked(e.runs[input.NotifyRunID], input.NotifyRunID, decisionNotice(decision.Items))
	}
	return decision, memoryGrants{}, nil
}

func memoryGrantsNeededLocked(ledger interface {
	memoryGetter
	Committed(memory.Origin, string) (memory.Entry, bool, error)
}, resolve memorySourceLookup, ctx context.Context, d *memoryDecider, items []memory.ExtractionItem, granted memoryGrants) memoryGrants {
	needed := newMemoryGrants()
	addSource := func(source memory.Source) {
		source = memory.GrantSource(source)
		if _, answered := granted.sources[source]; !answered {
			needed.sources[source] = true
		}
	}
	addKey := func(key memory.Key) {
		if _, answered := granted.keys[key]; !answered {
			needed.keys[key] = true
		}
		if entry, err := ledger.Get(key); err == nil && entry.Metadata != nil {
			for _, source := range entry.Metadata.Sources {
				addSource(source)
			}
		}
	}
	for index, item := range items {
		key, ok := d.proposedKey(item.Change)
		if item.Reason != "" || !ok {
			continue
		}
		prior, committed, err := ledger.Committed(d.origin, d.requestID(index, 0))
		if err != nil {
			continue
		}
		if committed {
			key = prior.Key
		}
		addKey(key)
		for _, target := range item.Change.Merge {
			addKey(d.copies.key(memory.Key{Scope: key.Scope, Workspace: key.Workspace, ID: target.Name}))
		}
		for _, pointed := range item.Change.Sources {
			if source, _, err := citedSourceLocked(resolve, ctx, pointed, d.workspace); err == nil {
				addSource(source)
			}
		}
	}
	return needed
}

func decisionNotice(items []MemoryDecisionItem) []noticeLine {
	var lines []noticeLine
	for _, item := range items {
		if item.Status != "adopted" || item.Entry == nil || item.Op == "add" || !hasOwnerSource(item.Entry.Metadata.Sources) {
			continue
		}
		if item.Op == "retract" {
			lines = append(lines, entryNotice("retracted", *item.Entry))
			continue
		}
		lines = append(lines, entryNotice("corrected", *item.Entry))
		for _, key := range item.Retracted {
			lines = append(lines, noticeLine{Change: "merged", Scope: key.Scope, Name: key.ID, Into: item.Entry.ID})
		}
	}
	return lines
}

func extractionReplyLocked(active *activeRun) (Run, string, error) {
	if active == nil {
		return Run{}, "", ErrNotFound
	}
	j := active.journal
	j.mu.Lock()
	defer j.mu.Unlock()
	run, request := j.run, j.run.Request
	if run.State != Completed || run.ParentRunID != "" || request.Mode != "plan" || request.MaxTurns != 1 ||
		request.AllowWrite || request.AllowExec || request.AllowMemoryWrite || request.MemoryScope != "" ||
		request.Browser != nil || request.Research || len(request.Skills) != 0 || request.AutoSkills != nil ||
		j.index.assistant == 0 {
		return Run{}, "", fmt.Errorf("%w: memory proposals come from a completed tool-less extraction run", ErrInvalid)
	}
	var reply string
	for sequence := uint64(1); sequence <= run.Sequence; sequence++ {
		event, err := j.eventLocked(sequence)
		if err != nil {
			return Run{}, "", err
		}
		if message := event.Message; message != nil && (len(message.ToolCalls) != 0 || message.Role == provider.ToolRole) {
			return Run{}, "", fmt.Errorf("%w: the extraction run used a tool", ErrInvalid)
		}
		if sequence == j.index.assistant {
			reply = event.Message.Content
		}
	}
	return run, reply, nil
}

func (e *Engine) decideMemoryLocked(ctx context.Context, d *memoryDecider, items []memory.ExtractionItem) []MemoryDecisionItem {
	decided := make([]MemoryDecisionItem, 0, len(items))
	for index, item := range items {
		if d.uncertain {
			decided = append(decided, MemoryDecisionItem{Index: index, Op: item.Change.Op, Status: "rejected", Reason: "not_attempted",
				Detail: "an earlier write outcome is unconfirmed"})
			continue
		}
		decided = append(decided, e.decideMemoryItemLocked(ctx, d, index, item))
	}
	return decided
}

func decisionStatus(entry memory.Entry) string {
	if entry.Metadata != nil && entry.Metadata.State != "active" {
		return entry.Metadata.State
	}
	return "adopted"
}

func (e *Engine) decideMemoryItemLocked(ctx context.Context, d *memoryDecider, index int, item memory.ExtractionItem) MemoryDecisionItem {
	out := MemoryDecisionItem{Index: index, Op: item.Change.Op}
	reject := func(r *memoryRejection) MemoryDecisionItem {
		out.Status, out.Reason, out.Rule, out.Detail = "rejected", r.reason, r.rule, r.detail
		return out
	}
	if item.Reason != "" {
		return reject(rejectMemory(item.Reason, item.Rule, item.Detail))
	}
	c := item.Change
	if c.Type == "identity" && (!d.identityAllowed || c.Kind != "explicit" || c.Op == "merge" || c.Scope != "user") {
		return reject(rejectMemory("identity_source", "I1", "identity changes require owner spans and the owner's proposal client"))
	}
	if (c.Subject != "" || c.Side != "") && (c.Type != "lesson" || c.Subject != "self" || c.Side != "sustain" && c.Side != "improve") {
		return reject(rejectMemory("self_fields", "S1", "self lessons require subject self and side sustain or improve"))
	}
	key, ok := d.proposedKey(c)
	if !ok {
		return reject(rejectMemory("invalid", "", "scope is user or workspace"))
	}
	entry, committed, err := e.Memory.Committed(d.origin, d.requestID(index, 0))
	if err != nil {
		return reject(rejectMemory("store_unavailable", "", err.Error()))
	}
	if committed {
		key = entry.Key
	}
	out.Key = &key
	if !memory.ValidTypedName(c.Type, c.Name) {
		return reject(rejectMemory("invalid_name", "C2", "a typed record is named <type>-<topic> in lowercase ASCII"))
	}
	if err := d.key(key); err != nil {
		return reject(rejectMemory("scope_not_granted", "", err.Error()))
	}
	if committed {
		out.Key, out.Status, out.Entry = &entry.Key, decisionStatus(entry), &entry
		out.Presumed = e.confirmationLocked(ctx, entry)
		out.Self = selfDecision(entry)
		return out
	}
	if err := e.extractionLearningLocked(ctx, d.extraction); err != nil {
		reason := "source_excluded"
		if errors.Is(err, ErrMemoryLearningDisabled) {
			reason = "memory_learning_disabled"
		}
		return reject(rejectMemory(reason, "", err.Error()))
	}
	if key.Scope == "user" && c.Type != "identity" && c.Op != "add" && c.Op != "retract" {
		return reject(rejectMemory(ErrGlobalMemoryApplication.Error(), "", "Shared memory changes need explicit applicability confirmation."))
	}
	plan, rejection := e.planTypedLocked(ctx, d, key, c)
	if rejection != nil {
		return reject(rejection)
	}
	plan.change.RequestID = d.requestID(index, 0)
	out.Key = &plan.change.Key
	entry, err = e.Memory.Apply(ctx, plan.change, d.origin)
	if err != nil {
		return reject(applyRejection(d, err))
	}
	out.Status, out.Entry = decisionStatus(entry), &entry
	out.Presumed = e.confirmationLocked(ctx, entry)
	out.Self = selfDecision(entry)
	for part, member := range plan.retire {
		retire := memory.Change{Key: member.Key, RequestID: d.requestID(index, part+1), ExpectedRevision: member.Revision,
			Retract: true, Metadata: member.Metadata}
		retire.Metadata.Reason = "Merged into " + entry.Metadata.UID
		if _, err := e.Memory.Apply(ctx, retire, d.origin); err != nil {
			out.Detail = "a merged record was not retracted: " + applyRejection(d, err).detail
			break
		}
		out.Retracted = append(out.Retracted, member.Key)
	}
	return out
}

func (d *memoryDecider) proposedKey(c memory.ExtractionChange) (memory.Key, bool) {
	key := memory.Key{Scope: c.Scope, ID: c.Name}
	switch c.Scope {
	case "workspace":
		key.Workspace = d.workspace
	case "user":
		if c.Op == "add" && c.Type != "identity" && c.Type != "handoff" {
			key.Scope, key.Workspace = "workspace", d.workspace
		}
	default:
		return key, false
	}
	return d.copies.key(key), true
}

func applyRejection(d *memoryDecider, err error) *memoryRejection {
	switch {
	case errors.Is(err, memory.ErrUncertain):
		d.uncertain = true
		return rejectMemory("write_unconfirmed", "", err.Error())
	case errors.Is(err, memory.ErrConflict):
		return rejectMemory("revision_conflict", "", err.Error())
	default:
		return rejectMemory("invalid", "", err.Error())
	}
}

func (e *Engine) planTypedLocked(ctx context.Context, d *memoryDecider, key memory.Key, c memory.ExtractionChange) (typedPlan, *memoryRejection) {
	current, exists, rejection := typedTargetLocked(e.Memory, d, key, c.Type, c.ExpectedRevision)
	switch c.Op {
	case "add":
		if exists && rejection != nil && (rejection.rule == "C6" || rejection.rule == "B2") {
			return typedPlan{}, rejection
		}
		if exists {
			return typedPlan{}, rejectMemory("name_exists", "C2", "a record with this name already exists; revise it")
		}
		if c.ExpectedRevision != 0 {
			return typedPlan{}, rejectMemory("revision_conflict", "", "a new record expects revision 0")
		}
		rejection = nil
	case "revise", "retract", "merge":
	default:
		return typedPlan{}, rejectMemory("invalid", "", "op is add, revise, retract or merge")
	}
	if rejection != nil {
		return typedPlan{}, rejection
	}
	if c.Type == "identity" && c.Op != "retract" {
		baseline := d.identityBaseline
		if exists {
			baseline = current.Metadata.Detail
		}
		if baseline == "" {
			return typedPlan{}, rejectMemory("identity_baseline_required", "I2", "the first identity needs the client's draft")
		}
		if memory.IdentityChanges(baseline, c.Detail) > 2 {
			return typedPlan{}, rejectMemory("identity_rewrite", "I2", "change at most two sentences of the identity at a time")
		}
	}
	if (c.Op == "merge") != (len(c.Merge) != 0) || len(c.Merge) > 7 {
		return typedPlan{}, rejectMemory("invalid", "C15", "a merge names one to seven other records")
	}
	members := []memory.Entry{}
	if c.Op == "merge" {
		members = append(members, current)
		for _, target := range c.Merge {
			other := d.copies.key(memory.Key{Scope: key.Scope, Workspace: key.Workspace, ID: target.Name})
			if slices.ContainsFunc(members, func(m memory.Entry) bool { return m.Key == other }) {
				return typedPlan{}, rejectMemory("invalid", "C15", "a merge names each record once")
			}
			if err := d.key(other); err != nil {
				return typedPlan{}, rejectMemory("scope_not_granted", "", err.Error())
			}
			entry, _, rejection := typedTargetLocked(e.Memory, d, other, c.Type, target.ExpectedRevision)
			if rejection != nil {
				return typedPlan{}, rejection
			}
			members = append(members, entry)
		}
	}
	if rejection := memory.CheckTypedText(key, c); rejection != nil {
		return typedPlan{}, rejectMemory(rejection.Reason, rejection.Rule, rejection.Detail)
	}
	sources, times, copiesWeb, rejection := e.typedSourcesLocked(ctx, d, key, c)
	if rejection != nil {
		return typedPlan{}, rejection
	}
	if d.background && !memory.ProtectListedNote(&c, current, members, sources) {
		return typedPlan{}, rejectMemory("background_note_change", "D-M7", "background learning cannot remove, merge or hide a listed note")
	}
	if c.Kind == "inferred" || c.Subject == "self" {
		contradicted, err := d.contradictedSources(e.Memory)
		if err != nil {
			return typedPlan{}, rejectMemory("store_unavailable", "", err.Error())
		}
		if slices.ContainsFunc(sources, func(source memory.Source) bool { return memory.OverlapsAny(contradicted, source) }) {
			return typedPlan{}, rejectMemory("contradicted_evidence", "C11", "the owner retracted a presumption drawn from this evidence")
		}
	}
	owner, ownerFound := (&memory.Metadata{Sources: sources}).OwnerQuote()
	if c.Kind == "explicit" && !ownerFound {
		if slices.ContainsFunc(sources, func(s memory.Source) bool { return s.Speaker == "pasted" }) {
			return typedPlan{}, rejectMemory("pasted_quote", "C4", "pasted text is never a direct utterance")
		}
		return typedPlan{}, rejectMemory("not_direct_utterance", "B3", "an explicit record quotes owner-marked input")
	}
	if (c.Type == "boundary" || c.OwnerWords()) && c.Op != "retract" && c.Content != owner.Quote {
		return typedPlan{}, rejectMemory("boundary_not_verbatim", "C3", "a boundary's text equals its quote")
	}
	expires, unknown, rejection := d.expiry(c, sources, times)
	if rejection != nil {
		return typedPlan{}, rejection
	}
	external := copiesWeb || slices.ContainsFunc(c.Sources, func(s memory.ExtractionSource) bool { return s.External }) ||
		slices.ContainsFunc(sources, func(s memory.Source) bool { return s.Speaker == "external" })
	state := "active"
	switch {
	case c.Unresolved:
		state = "unresolved"
	case c.Kind == "inferred":
		state = "held"
	case c.Type == "fact" && external:
		state = "held"
	case unknown && c.Type != "boundary" && c.Type != "agreement":
		state = "held"
	}
	if state == "active" && (c.Op == "revise" || c.Op == "merge") && hasOwnerSource(current.Metadata.Sources) && !ownerFound {
		state = "unresolved"
	}
	presumptive := c.Kind == "inferred" && c.Subject == "" && c.Op != "retract" && slices.Contains(memory.PresumptionTypes, c.Type)
	accumulate := exists && current.RecallReason(d.now) != "expired" &&
		(presumptive && current.Metadata.Kind == "inferred" || c.Subject == "self" && current.Metadata.SelfLesson())
	if accumulate && c.Op == "revise" {
		for _, source := range current.Metadata.Sources {
			if err := d.source(source); err != nil {
				return typedPlan{}, rejectMemory("source_not_granted", "", err.Error())
			}
		}
		sources = append(sources, current.Metadata.Sources...)
	}
	target, retire := current, []memory.Entry(nil)
	if c.Op == "merge" {
		target, retire = oldestLocked(e.Memory, members)
		for _, member := range members {
			sources = append(sources, member.Metadata.Sources...)
		}
	}
	sources = orderSourcesLocked(e.sourceFactsLocked, ctx, sources, times)
	var presumption *memory.Presumption
	if presumptive {
		var prior *memory.Presumption
		if accumulate {
			prior = current.Metadata.Presumption
		}
		presumption = presumptionLocked(e.goals, e.runs, sources, times, prior)
		if state == "held" && presumption.ConfirmedIn != "" && !unknown {
			state = "active"
		}
		if state != "active" {
			presumption.ConfirmedIn = ""
		}
		if state == "held" {
			deadline := d.now.Add(memory.PresumptionLifetime)
			if accumulate && current.Metadata.State == "held" && current.Metadata.ExpiresAt != nil {
				deadline = *current.Metadata.ExpiresAt
			}
			if expires == nil || deadline.Before(*expires) {
				expires = &deadline
			}
		}
	}
	meta := &memory.Metadata{V: memory.TypedVersion, Type: c.Type, Kind: c.Kind, State: state, Reason: c.Reason,
		Sources: sources, Detail: c.Detail, ExpiresAt: expires, ExpiryUnknown: unknown, Presumption: presumption}
	if c.Subject == "self" {
		meta.Subject, meta.Side = c.Subject, c.Side
		meta.Self = selfUnitsLocked(e.goals, e.runs, sources, times)
		if !c.Unresolved {
			meta.State = "held"
			if len(meta.Self.Units) >= 2 && !unknown {
				meta.State = "active"
			}
		}
		if meta.State == "held" {
			deadline := d.now.Add(memory.SelfLifetime)
			if accumulate && current.Metadata.State == "held" && current.Metadata.ExpiresAt != nil {
				deadline = *current.Metadata.ExpiresAt
			}
			if expires == nil || deadline.Before(*expires) {
				meta.ExpiresAt = &deadline
			}
		}
	}
	if exists {
		meta.UID, meta.Project = target.Metadata.UID, target.Metadata.Project
		meta.Supersedes = slices.Clone(target.Metadata.Supersedes)
	} else {
		meta.UID = randomMemoryID("m-", 20)
		if key.Scope == "workspace" {
			project, err := d.copies.projectFor(e.Memory, key.Workspace)
			if err != nil {
				return typedPlan{}, rejectMemory("store_unavailable", "", err.Error())
			}
			if project == "" {
				project = randomMemoryID("p-", 16)
			}
			meta.Project = project
		}
	}
	for _, member := range retire {
		for _, uid := range append([]string{member.Metadata.UID}, member.Metadata.Supersedes...) {
			if uid != meta.UID && !slices.Contains(meta.Supersedes, uid) && len(meta.Supersedes) < memory.MaxTypedSupersedes {
				meta.Supersedes = append(meta.Supersedes, uid)
			}
		}
	}
	if len(meta.Supersedes) == 0 {
		meta.Supersedes = nil
	}
	if c.Type == "fact" && c.Op != "retract" {
		due := d.now.Add(memory.FactReviewInterval)
		meta.ReviewDueAt = &due
	}
	if c.Type == "agreement" {
		meta.Count = agreementCountLocked(e.Memory, append(retire, target), exists, sources, times)
	}
	change := memory.Change{Key: key, ExpectedRevision: target.Revision, Content: c.Content, Retract: c.Op == "retract", Metadata: meta}
	if exists {
		change.Key = target.Key
	}
	return typedPlan{change: change, retire: retire}, nil
}

func typedTargetLocked(ledger memoryGetter, d *memoryDecider, key memory.Key, kind string, expected uint64) (memory.Entry, bool, *memoryRejection) {
	entry, err := ledger.Get(key)
	switch {
	case errors.Is(err, memory.ErrNotFound):
		return memory.Entry{}, false, rejectMemory("not_found", "", "no record has this name")
	case err != nil:
		return memory.Entry{}, false, rejectMemory("store_unavailable", "", err.Error())
	case !entry.Metadata.Typed():
		return entry, true, rejectMemory("untyped_record", "C2", "an untyped note already has this name")
	case entry.Erased:
		return entry, true, rejectMemory("erased", "B2", "the owner erased this record; it is final")
	case entry.Retracted && entry.Metadata.Forgotten:
		return entry, true, rejectMemory("forgotten", "C6", "the owner asked to forget this record; extraction never re-adds it")
	case entry.Metadata.Type != kind:
		return entry, true, rejectMemory("type_mismatch", "C2", "the record has another type")
	case entry.Retracted:
		return entry, true, rejectMemory("retracted", "", "restoring a retracted record is not a proposal change")
	case entry.Revision != expected:
		return entry, true, rejectMemory("revision_conflict", "", fmt.Sprintf("current revision is %d", entry.Revision))
	case d.frozen != nil && d.frozen[key] != expected:
		return entry, true, rejectMemory("revision_conflict", "", "the record is outside the admitted snapshot")
	}
	return entry, true, nil
}

func (e *Engine) typedSourcesLocked(ctx context.Context, d *memoryDecider, key memory.Key, c memory.ExtractionChange) ([]memory.Source, map[memory.Source]time.Time, bool, *memoryRejection) {
	if len(c.Sources) == 0 || len(c.Sources) > 8 {
		return nil, nil, false, rejectMemory("invalid", "C15", "a change cites one to eight sources")
	}
	sources, times, copiesWeb := []memory.Source{}, map[memory.Source]time.Time{}, false
	walk := e.memoryLineageLocked().walk(ctx, e.Memory)
	for _, pointed := range c.Sources {
		if pointed.RunID != "" && RunID(pointed.RunID) == d.extraction && (d.loopSource == 0 || pointed.Sequence != d.loopSource) {
			return nil, nil, false, rejectMemory("self_source", "C14", "an extraction cannot cite its own run")
		}
		source, facts, err := citedSourceLocked(e.sourceFactsLocked, ctx, pointed, d.workspace)
		if err != nil {
			return nil, nil, false, rejectMemory("source_unavailable", "", err.Error())
		}
		if key.Scope == "workspace" && facts.workspace != d.workspace {
			return nil, nil, false, rejectMemory("source_workspace", "C1", "a project record cites its own workspace")
		}
		if err := d.source(source); err != nil {
			return nil, nil, false, rejectMemory("source_not_granted", "", err.Error())
		}
		if !extractionSourceLocked(e.runs[d.extraction], source) {
			return nil, nil, false, rejectMemory("source_not_granted", "", "source is outside the admitted extraction manifest")
		}
		status, reason, err := walk.memorySourcePolicyLocked(source, facts)
		if err != nil {
			return nil, nil, false, rejectMemory("source_unavailable", "", err.Error())
		}
		if status != "eligible" {
			return nil, nil, false, rejectMemory("source_"+status, "", reason)
		}
		if pointed.Start != 0 || pointed.End != 0 {
			quote, ok := rules.SpanText(facts.text, pointed.Start, pointed.End)
			if !ok {
				return nil, nil, false, rejectMemory("span_outside_source", "C3", "the pointed span is outside its source text")
			}
			source.Quote, source.Start, source.End = quote, pointed.Start, pointed.End
		}
		source.Speaker, source.Project = facts.speakerOf(source.Start, source.End), d.copies.sourceProject(key, facts.workspace)
		if c.Type == "identity" && (source.Speaker != "owner" || source.End == 0 || pointed.External) {
			return nil, nil, false, rejectMemory("identity_source", "I1", "every identity source is an owner-speaker span")
		}
		if c.Subject == "self" {
			source.Evidence = facts.evidence
			if source.Speaker == "owner" && source.End > 0 {
				source.Evidence = "owner"
			}
			if pointed.External || source.Speaker == "pasted" || source.Evidence == "" {
				return nil, nil, false, rejectMemory("self_source", "S2", "self lessons cite owner spans or engine receipts, failures and independent verdicts")
			}
		}
		copiesWeb = copiesWeb || facts.copiesWeb
		if forgotten, err := d.forgottenSources(e.Memory); err != nil {
			return nil, nil, false, rejectMemory("store_unavailable", "", err.Error())
		} else if memory.OverlapsAny(forgotten, source) {
			return nil, nil, false, rejectMemory("forgotten_source", "C6", "the owner asked to forget this text; extraction never turns it into a record")
		}
		if source.Quote != "" {
			switch {
			case memory.HasInvisible(source.Quote):
				return nil, nil, false, rejectMemory("invisible_characters", "C4", "the quote contains hidden format characters")
			case memory.SecretShaped(source.Quote) || slices.ContainsFunc(memory.SecretValues(facts.text),
				func(value string) bool { return strings.Contains(source.Quote, value) }):
				return nil, nil, false, rejectMemory("secret_in_quote", "C5", "point at a span without the secret value")
			case source.Speaker != "owner" && memory.InstructionShaped(source.Quote):
				return nil, nil, false, rejectMemory("instruction_source", "C4", "instruction-shaped text from a non-owner source")
			}
		}
		if err := source.Validate(); err != nil {
			return nil, nil, false, rejectMemory("invalid", "", err.Error())
		}
		if _, seen := times[source]; !seen {
			sources, times[source] = append(sources, source), facts.time
		}
	}
	return sources, times, copiesWeb, nil
}

func citedSourceLocked(resolve memorySourceLookup, ctx context.Context, pointed memory.ExtractionSource, workspace string) (memory.Source, sourceFacts, error) {
	source := memory.Source{RunID: pointed.RunID, Sequence: pointed.Sequence, IntentID: pointed.IntentID,
		Revision: pointed.IntentRevision, GoalID: pointed.GoalID, Note: pointed.Note}
	if source.IntentID != "" {
		source.Workspace = workspace
	}
	spanned := source
	spanned.Start, spanned.End = pointed.Start, pointed.End
	facts, err := resolve(ctx, spanned)
	if err != nil {
		return source, facts, err
	}
	source.Workspace, source.SHA256 = facts.workspace, facts.sha256
	return source, facts, nil
}

func (d *memoryDecider) expiry(c memory.ExtractionChange, sources []memory.Source, times map[memory.Source]time.Time) (*time.Time, bool, *memoryRejection) {
	if c.Type == "handoff" {
		end := d.now.Add(memory.HandoffLifetime)
		return &end, false, nil
	}
	if c.ExpiresAt != nil {
		end := c.ExpiresAt.UTC()
		return &end, false, nil
	}
	if c.Until == "" {
		return nil, false, nil
	}
	ordered := slices.Clone(sources)
	slices.SortStableFunc(ordered, func(a, b memory.Source) int {
		return boolOrder(a.Speaker != "owner") - boolOrder(b.Speaker != "owner")
	})
	for _, source := range ordered {
		if source.Quote != "" && strings.Contains(source.Quote, c.Until) {
			if end, ok := memory.ResolveUntil(c.Until, times[source], d.location); ok {
				return &end, false, nil
			}
			return nil, true, nil
		}
	}
	return nil, false, rejectMemory("until_not_quoted", "C9", "a relative limit is quoted from its source")
}

func (d *memoryDecider) forgottenSources(ledger interface {
	Forgotten() ([]memory.Source, error)
}) ([]memory.Source, error) {
	if !d.loaded {
		forgotten, err := ledger.Forgotten()
		if err != nil {
			return nil, err
		}
		d.forgotten, d.loaded = forgotten, true
	}
	return d.forgotten, nil
}

func (d *memoryDecider) contradictedSources(ledger interface {
	Contradicted() ([]memory.Source, error)
}) ([]memory.Source, error) {
	if !d.contradictedLoaded {
		contradicted, err := ledger.Contradicted()
		if err != nil {
			return nil, err
		}
		d.contradicted, d.contradictedLoaded = contradicted, true
	}
	return d.contradicted, nil
}

func boolOrder(value bool) int {
	if value {
		return 1
	}
	return 0
}

func hasOwnerSource(sources []memory.Source) bool {
	return slices.ContainsFunc(sources, func(s memory.Source) bool { return s.Speaker == "owner" })
}

func oldestLocked(ledger memoryHistory, members []memory.Entry) (memory.Entry, []memory.Entry) {
	first := func(entry memory.Entry) uint64 {
		history, err := ledger.History(entry.Key)
		if err != nil || len(history) == 0 {
			return entry.Revision
		}
		return history[0].Revision
	}
	oldest := 0
	for i := range members {
		if first(members[i]) < first(members[oldest]) {
			oldest = i
		}
	}
	rest := slices.Concat(members[:oldest], members[oldest+1:])
	return members[oldest], rest
}

func orderSourcesLocked(resolve memorySourceLookup, ctx context.Context, sources []memory.Source, times map[memory.Source]time.Time) []memory.Source {
	unique := []memory.Source{}
	for _, source := range sources {
		if slices.Contains(unique, source) {
			continue
		}
		if _, known := times[source]; !known {
			if facts, err := resolve(ctx, source); err == nil {
				times[source] = facts.time
			}
		}
		unique = append(unique, source)
	}
	memory.OrderSources(unique, times)
	return unique[:min(len(unique), 8)]
}

func agreementCountLocked(ledger memoryHistory, members []memory.Entry, exists bool, sources []memory.Source, times map[memory.Source]time.Time) *memory.AgreementCount {
	events := map[string]bool{}
	count := &memory.AgreementCount{}
	add := func(source memory.Source, at time.Time) {
		if source.Speaker != "owner" {
			return
		}
		events[source.SHA256] = true
		if at.After(count.Last) {
			count.Last = at
		}
	}
	for _, source := range sources {
		add(source, times[source])
	}
	if exists {
		for _, member := range members {
			if member.Metadata.Count != nil && member.Metadata.Count.Last.After(count.Last) {
				count.Last = member.Metadata.Count.Last
			}
			history, _ := ledger.History(member.Key)
			for _, record := range history {
				if record.Change.Metadata != nil {
					for _, source := range record.Change.Metadata.Sources {
						add(source, time.Time{})
					}
				}
			}
		}
	}
	count.N = len(events)
	return count
}

func randomMemoryID(prefix string, length int) string {
	data := make([]byte, (length*5+7)/8)
	_, _ = rand.Read(data)
	return prefix + strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(data))[:length]
}
