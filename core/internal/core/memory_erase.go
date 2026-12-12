package core

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/memory/rules"
	"github.com/bivlabs/biv/core/internal/store/redactfile"
)

const EraseTokenLifetime = 10 * time.Minute

const (
	copyRunes  = 6
	localRunes = 2
)

type EventRedaction struct {
	SHA256   string          `json:"sha256"`
	Erasures []string        `json:"erasures"`
	Fields   []RedactedField `json:"fields,omitempty"`
	Resealed []string        `json:"resealed,omitempty"`
}

type RedactedField struct {
	Path   string `json:"path"`
	Start  int    `json:"start"`
	End    int    `json:"end"`
	SHA256 string `json:"sha256"`
}

type EraseRequest struct {
	Records    []memory.Key `json:"records"`
	Token      string       `json:"token,omitempty"`
	RequestID  string       `json:"request_id,omitempty"`
	OwnerInput *OwnerInput  `json:"owner_input,omitempty"`
}

type EraseScope struct {
	Records   []ErasedRecord `json:"records"`
	Events    []ErasedEvent  `json:"events"`
	Affected  []memory.Key   `json:"affected,omitempty"`
	Left      []ErasureLeft  `json:"left,omitempty"`
	BlockedBy []RunID        `json:"blocked_by,omitempty"`
	SHA256    string         `json:"sha256"`
	Token     string         `json:"token,omitempty"`
	ExpiresAt *time.Time     `json:"expires_at,omitempty"`
}

type ErasedRecord struct {
	memory.Key
	Type      string   `json:"type"`
	Revisions []uint64 `json:"revisions"`
}

type ErasedEvent struct {
	RunID    RunID         `json:"run_id"`
	Sequence uint64        `json:"sequence"`
	Kind     string        `json:"kind"`
	SHA256   string        `json:"sha256"`
	Source   bool          `json:"source,omitempty"`
	Fields   []ErasedRange `json:"fields"`
}

type ErasedRange struct {
	Path  string `json:"path"`
	Start int    `json:"start"`
	End   int    `json:"end"`
}

type ErasureLeft struct {
	Source memory.Source `json:"source"`
	Reason string        `json:"reason"`
}

type EraseReceipt struct {
	Erasure  string         `json:"erasure"`
	SHA256   string         `json:"sha256,omitempty"`
	Records  []memory.Entry `json:"records"`
	Events   int            `json:"events"`
	Resealed int            `json:"resealed"`
	Affected []memory.Key   `json:"-"`
}

type erasePlan struct {
	keys   []memory.Key
	scope  EraseScope
	copies []string
	texts  map[eventRef]string
}

func (e *Engine) EraseScope(ctx context.Context, input EraseRequest) (EraseScope, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return EraseScope{}, ErrClosed
	}
	plan, err := e.erasePlanLocked(ctx, input.Records)
	if err != nil {
		return EraseScope{}, err
	}
	scope := plan.scope
	expires := e.now().Add(EraseTokenLifetime).UTC().Truncate(time.Second)
	scope.Token, scope.ExpiresAt = eraseTokenLocked(&e.eraseKey, scope.SHA256, expires), &expires
	return scope, nil
}

func (e *Engine) Erase(ctx context.Context, input EraseRequest) (EraseReceipt, error) {
	if !safeID.MatchString(input.RequestID) || len(input.RequestID) > 72 || input.Token == "" || input.OwnerInput == nil {
		return EraseReceipt{}, fmt.Errorf("%w: a confirmation carries the token, a request ID and the owner's input", ErrInvalid)
	}
	if err := ctx.Err(); err != nil {
		return EraseReceipt{}, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return EraseReceipt{}, ErrClosed
	}
	origin := memory.Origin{Kind: "owner"}
	if _, found, err := e.Memory.Committed(origin, input.RequestID+"-0"); err != nil {
		return EraseReceipt{}, err
	} else if found {
		entries, err := e.Memory.Erase(ctx, memory.EraseRequest{Keys: input.Records, RequestID: input.RequestID, Origin: origin})
		return EraseReceipt{Erasure: input.RequestID, Records: entries}, err
	}
	plan, err := e.erasePlanLocked(ctx, input.Records)
	if err != nil {
		return EraseReceipt{}, err
	}
	if !eraseTokenValidLocked(e.eraseKey, e.now, input.Token, plan.scope.SHA256) {
		return EraseReceipt{}, fmt.Errorf("%w: the erasure scope changed or its confirmation expired; show the scope again", ErrConflict)
	}
	if len(plan.scope.BlockedBy) > 0 {
		return EraseReceipt{}, fmt.Errorf("%w: runs %v hold the text and are still running", ErrConflict, plan.scope.BlockedBy)
	}
	if err := redactEventsLocked(e.runs, input.RequestID, plan.scope.Events); err != nil {
		return EraseReceipt{}, fmt.Errorf("erase run journals (confirm again to finish): %w", err)
	}
	resealed, err := resealCheckpointsLocked(e.runs, e.recovery.historyLookup(e.runs), input.RequestID, plan.scope.Events)
	if err != nil {
		return EraseReceipt{}, fmt.Errorf("reseal checkpoints (confirm again to finish): %w", err)
	}
	entries, err := e.Memory.Erase(ctx, memory.EraseRequest{Keys: plan.keys, RequestID: input.RequestID, Origin: origin,
		Requote: plan.requote, Sessions: presumptionSessionsLocked(ctx, e)})
	if err != nil {
		return EraseReceipt{}, err
	}
	return EraseReceipt{Erasure: input.RequestID, SHA256: plan.scope.SHA256, Records: entries,
		Events: len(plan.scope.Events), Resealed: resealed, Affected: plan.scope.Affected}, nil
}

func eraseTokenLocked(key *[]byte, digest string, expires time.Time) string {
	if *key == nil {
		*key = make([]byte, 32)
		_, _ = rand.Read(*key)
	}
	unix := strconv.FormatInt(expires.Unix(), 10)
	mac := hmac.New(sha256.New, *key)
	mac.Write([]byte(digest + "\n" + unix))
	return unix + "." + hex.EncodeToString(mac.Sum(nil))
}

func eraseTokenValidLocked(key []byte, now func() time.Time, token, digest string) bool {
	unix, _, found := strings.Cut(token, ".")
	seconds, err := strconv.ParseInt(unix, 10, 64)
	if !found || err != nil || key == nil || !now().Before(time.Unix(seconds, 0)) {
		return false
	}
	return hmac.Equal([]byte(token), []byte(eraseTokenLocked(&key, digest, time.Unix(seconds, 0))))
}

func (e *Engine) erasePlanLocked(ctx context.Context, keys []memory.Key) (erasePlan, error) {
	if len(keys) == 0 || len(keys) > 16 {
		return erasePlan{}, fmt.Errorf("%w: an erasure names one to 16 records", ErrInvalid)
	}
	plan := erasePlan{scope: EraseScope{Records: []ErasedRecord{}, Events: []ErasedEvent{}}, texts: map[eventRef]string{}}
	erased := map[memory.Key]bool{}
	exact := map[eventRef][]memory.Source{}
	local := map[RunID][]string{}
	copies := map[string]bool{}
	addCopy := func(text string) {
		if utf8.RuneCountInString(text) < copyRunes {
			return
		}
		copies[text] = true
		if encoded, err := json.Marshal(text); err == nil && string(encoded[1:len(encoded)-1]) != text {
			copies[string(encoded[1:len(encoded)-1])] = true
		}
	}
	for _, key := range keys {
		entry, err := e.Memory.Get(key)
		switch {
		case err != nil:
			return erasePlan{}, err
		case erased[key]:
			return erasePlan{}, fmt.Errorf("%w: an erasure names each record once", ErrInvalid)
		case !entry.Metadata.Typed():
			return erasePlan{}, fmt.Errorf("%w: only typed records and forget marks are erased", ErrInvalid)
		case entry.Erased:
			return erasePlan{}, fmt.Errorf("%w: %s is already erased", ErrConflict, key.ID)
		}
		erased[key] = true
		plan.keys = append(plan.keys, key)
		history, err := e.Memory.History(key)
		if err != nil {
			return erasePlan{}, err
		}
		record := ErasedRecord{Key: key, Type: entry.Metadata.Type}
		for _, revision := range history {
			record.Revisions = append(record.Revisions, revision.Revision)
			addCopy(revision.Change.Content)
			meta := revision.Change.Metadata
			if meta == nil {
				continue
			}
			addCopy(meta.Detail)
			for _, source := range meta.Sources {
				addCopy(source.Quote)
				switch {
				case source.RunID != "" && !removedSourceLocked(e, source):
					ref := eventRef{RunID(source.RunID), source.Sequence}
					if !slices.Contains(exact[ref], source) {
						exact[ref] = append(exact[ref], source)
					}
					if utf8.RuneCountInString(source.Quote) >= localRunes {
						local[ref.run] = append(local[ref.run], source.Quote)
					}
				case source.IntentID != "":
					plan.leave(source, "intent documents are kept; revise the intent instead")
				default:
					plan.leave(source, eraseLeftReasonLocked(e, source))
				}
			}
		}
		plan.scope.Records = append(plan.scope.Records, record)
	}
	for text := range copies {
		plan.copies = append(plan.copies, text)
	}
	sort.Strings(plan.copies)
	ids := make([]RunID, 0, len(e.runs))
	for id := range e.runs {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	var erasedRuns map[RunID]bool
	scan := func(requoted [][2]string) error {
		erasedRuns, plan.scope.Events, plan.scope.BlockedBy = map[RunID]bool{}, []ErasedEvent{}, nil
		for _, id := range ids {
			if err := ctx.Err(); err != nil {
				return err
			}
			events, left, err := runErasureLocked(e.runs[id].journal, erased, exact, local[id], plan.copies, requoted, plan.texts)
			if err != nil {
				return err
			}
			for _, item := range left {
				plan.leave(item.Source, item.Reason)
			}
			if len(events) > 0 {
				erasedRuns[id] = true
				plan.scope.Events = append(plan.scope.Events, events...)
				if run, _ := e.runs[id].journal.state(); holdsLiveWords(e.runs[id], run) {
					plan.scope.BlockedBy = append(plan.scope.BlockedBy, id)
				}
			}
		}
		return nil
	}
	if err := scan(nil); err != nil {
		return erasePlan{}, err
	}
	records, err := e.Memory.Records()
	if err != nil {
		return erasePlan{}, err
	}
	affected := map[memory.Key]bool{}
	var requoted [][2]string
	for _, record := range records {
		if erased[record.Change.Key] || record.Change.Metadata == nil {
			continue
		}
		for _, source := range record.Change.Metadata.Sources {
			quote, changed := plan.requote(source)
			if !changed {
				continue
			}
			if !slices.Contains(requoted, [2]string{source.Quote, quote}) {
				requoted = append(requoted, [2]string{source.Quote, quote})
			}
			if !affected[record.Change.Key] {
				affected[record.Change.Key] = true
				plan.scope.Affected = append(plan.scope.Affected, record.Change.Key)
			}
		}
	}
	if len(requoted) > 0 {
		if err := scan(requoted); err != nil {
			return erasePlan{}, err
		}
	}
	for _, id := range ids {
		run, _ := e.runs[id].journal.state()
		if !holdsLiveWords(e.runs[id], run) || erasedRuns[id] {
			continue
		}
		if history, err := historyEventsLocked(e.runs, &e.recovery, run); err == nil &&
			slices.ContainsFunc(history, func(h historyRun) bool { return erasedRuns[h.run.ID] }) {
			plan.scope.BlockedBy = append(plan.scope.BlockedBy, id)
		}
	}
	digest, err := json.Marshal(plan.scope)
	if err != nil {
		return erasePlan{}, err
	}
	plan.scope.SHA256 = fmt.Sprintf("%x", sha256.Sum256(digest))
	return plan, nil
}

func (p *erasePlan) leave(source memory.Source, reason string) {
	if !slices.Contains(p.scope.Left, ErasureLeft{source, reason}) {
		p.scope.Left = append(p.scope.Left, ErasureLeft{source, reason})
	}
}

func (p erasePlan) requote(source memory.Source) (string, bool) {
	text, found := p.texts[eventRef{RunID(source.RunID), source.Sequence}]
	if source.Quote == "" || source.RunID == "" || !found {
		return "", false
	}
	quote := source.Quote
	if source.End > 0 {
		var ok bool
		if quote, ok = rules.SpanText(text, source.Start, source.End); !ok {
			return "", false
		}
	} else {
		for _, copy := range p.copies {
			for _, r := range rules.Occurrences(quote, copy) {
				quote = memory.MaskRange(quote, r[0], r[1])
			}
		}
	}
	return quote, quote != source.Quote
}

func runErasureLocked(j *journal, erased map[memory.Key]bool, exact map[eventRef][]memory.Source,
	local, copies []string, requoted [][2]string, texts map[eventRef]string) ([]ErasedEvent, []ErasureLeft, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	var events []ErasedEvent
	var left []ErasureLeft
	err := j.scanLocked(0, j.run.Sequence, func(event Event) error {
		ref := eventRef{j.run.ID, event.Sequence}
		cited := exact[ref]
		primary, text := primaryText(event)
		if len(cited) > 0 && primary == "" {
			for _, source := range cited {
				left = append(left, ErasureLeft{source, "command output is kept; erase it from the workspace"})
			}
			cited = nil
		}
		projected := map[int]bool{}
		if event.Memory != nil {
			for i, entry := range event.Memory.Entries {
				projected[i] = erased[entry.Key]
			}
		}
		var doc any
		decoder := json.NewDecoder(bytes.NewReader(event.raw))
		decoder.UseNumber()
		if err := decoder.Decode(&doc); err != nil {
			return err
		}
		ranges := map[string][][2]int{}
		rules.WalkStrings(doc, "", func(path, value string) {
			if rules.Kept(path) {
				return
			}
			var found [][2]int
			if value == text {
				for _, source := range cited {
					if source.End == 0 {
						found = append(found, [2]int{0, utf8.RuneCountInString(value)})
					} else {
						found = append(found, [2]int{source.Start, source.End})
					}
				}
			}
			if rules.ProjectedText(path, projected) {
				found = append(found, [2]int{0, utf8.RuneCountInString(value)})
			}
			for _, needle := range slices.Concat(local, copies) {
				found = append(found, rules.Occurrences(value, needle)...)
			}
			for _, pair := range requoted {
				before, after := []rune(pair[0]), []rune(pair[1])
				for _, at := range rules.Occurrences(value, pair[0]) {
					for k := range after {
						if after[k] == memory.MaskRune && before[k] != memory.MaskRune {
							found = append(found, [2]int{at[0] + k, at[0] + k + 1})
						}
					}
				}
			}
			if found = rules.Unmasked(value, rules.MergeRanges(found), memory.MaskRune); len(found) > 0 {
				ranges[path] = found
			}
		})
		if len(ranges) == 0 {
			return nil
		}
		erasedEvent := ErasedEvent{RunID: j.run.ID, Sequence: event.Sequence, Kind: event.Kind,
			SHA256: fmt.Sprintf("%x", sha256.Sum256(event.raw)), Source: len(cited) > 0, Fields: []ErasedRange{}}
		paths := make([]string, 0, len(ranges))
		for path := range ranges {
			paths = append(paths, path)
		}
		sort.Strings(paths)
		for _, path := range paths {
			for _, r := range ranges[path] {
				erasedEvent.Fields = append(erasedEvent.Fields, ErasedRange{Path: path, Start: r[0], End: r[1]})
			}
		}
		if primary != "" {
			masked := text
			for _, r := range ranges[primary] {
				masked = memory.MaskRange(masked, r[0], r[1])
			}
			texts[ref] = masked
		}
		events = append(events, erasedEvent)
		return nil
	})
	return events, left, err
}

func primaryText(event Event) (string, string) {
	switch {
	case event.Message != nil:
		return "/message/content", event.Message.Content
	case event.Instruction != nil:
		return "/instruction/text", event.Instruction.Text
	case event.Answer != nil:
		return answerSourceText(event)
	}
	return "", ""
}

func redactEventsLocked(runs map[RunID]*activeRun, erasure string, events []ErasedEvent) error {
	byRun := map[RunID][]ErasedEvent{}
	var order []RunID
	for _, event := range events {
		if _, seen := byRun[event.RunID]; !seen {
			order = append(order, event.RunID)
		}
		byRun[event.RunID] = append(byRun[event.RunID], event)
	}
	for _, id := range order {
		active := runs[id]
		if active == nil {
			return fmt.Errorf("%w: run %s", ErrNotFound, id)
		}
		if err := active.journal.redact(erasure, byRun[id]); err != nil {
			return err
		}
	}
	return nil
}

func (j *journal) redact(erasure string, events []ErasedEvent) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	edits := map[uint64][]byte{}
	for _, erased := range events {
		event, err := j.eventLocked(erased.Sequence)
		if err != nil {
			return err
		}
		if event.Prefix != nil {
			if err := event.Prefix.Memory.validate(event.Prefix.System); err != nil {
				return err
			}
		}
		data, err := editEvent(event, erasure, func(doc map[string]any, redaction *EventRedaction) error {
			for _, field := range erased.Fields {
				var original string
				if !rules.UpdatePointer(doc, field.Path, func(value string) string {
					runes := []rune(value)
					original = string(runes[min(field.Start, len(runes)):min(field.End, len(runes))])
					return memory.MaskRange(value, field.Start, field.End)
				}) {
					return fmt.Errorf("%w: erased field %s is gone", ErrConflict, field.Path)
				}
				redaction.Fields = append(redaction.Fields, RedactedField{Path: field.Path, Start: field.Start, End: field.End,
					SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(original)))})
			}
			resealMemoryPrefix(doc, event.Prefix, redaction)
			return nil
		})
		if err != nil {
			return err
		}
		edits[erased.Sequence] = data
	}
	return j.rewriteLocked(edits)
}

func resealCheckpointsLocked(runsByID map[RunID]*activeRun, historyFor func(Run) ([]historyRun, error), erasure string, events []ErasedEvent) (int, error) {
	erasedRuns := map[RunID]bool{}
	for _, event := range events {
		erasedRuns[event.RunID] = true
	}
	var runs []historyRun
	for _, active := range runsByID {
		run, _ := active.journal.state()
		if run.State != Running {
			runs = append(runs, historyRun{run: run, journal: active.journal, through: run.Sequence})
		}
	}
	sort.Slice(runs, func(a, b int) bool {
		if !runs[a].run.CreatedAt.Equal(runs[b].run.CreatedAt) {
			return runs[a].run.CreatedAt.Before(runs[b].run.CreatedAt)
		}
		return runs[a].run.ID < runs[b].run.ID
	})
	resealed := 0
	for _, current := range runs {
		if !current.journal.hasCheckpoint() {
			continue
		}
		history, err := historyFor(current.run)
		if err != nil && !erasedRuns[current.run.ID] {
			continue
		}
		if err != nil {
			return resealed, fmt.Errorf("replay %s: %w", current.run.ID, err)
		}
		history = append(history, current)
		if !slices.ContainsFunc(history, func(h historyRun) bool { return erasedRuns[h.run.ID] }) {
			continue
		}
		seals := map[RunID]map[uint64]string{}
		if _, err := replaySealing(history, false, func(run RunID, sequence uint64, digest string) {
			if seals[run] == nil {
				seals[run] = map[uint64]string{}
			}
			seals[run][sequence] = digest
		}); err != nil {
			return resealed, fmt.Errorf("replay %s: %w", current.run.ID, err)
		}
		for id, sequences := range seals {
			if err := runsByID[id].journal.reseal(erasure, sequences); err != nil {
				return resealed, err
			}
			resealed += len(sequences)
		}
	}
	return resealed, nil
}

func (j *journal) hasCheckpoint() bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	found := false
	_ = j.scanLocked(0, j.run.Sequence, func(event Event) error {
		found = found || event.Checkpoint != nil
		return nil
	})
	return found
}

func (j *journal) reseal(erasure string, sequences map[uint64]string) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	edits := map[uint64][]byte{}
	for sequence, digest := range sequences {
		event, err := j.eventLocked(sequence)
		if err != nil {
			return err
		}
		data, err := editEvent(event, erasure, func(doc map[string]any, redaction *EventRedaction) error {
			checkpoint, _ := doc["checkpoint"].(map[string]any)
			if checkpoint == nil {
				return fmt.Errorf("%w: resealed event has no checkpoint", ErrConflict)
			}
			checkpoint["source_sha256"] = digest
			if !slices.Contains(redaction.Resealed, "/checkpoint/source_sha256") {
				redaction.Resealed = append(redaction.Resealed, "/checkpoint/source_sha256")
			}
			return nil
		})
		if err != nil {
			return err
		}
		edits[sequence] = data
	}
	return j.rewriteLocked(edits)
}

func editEvent(event Event, erasure string, edit func(map[string]any, *EventRedaction) error) ([]byte, error) {
	decoder := json.NewDecoder(bytes.NewReader(event.raw))
	decoder.UseNumber()
	var doc map[string]any
	if err := decoder.Decode(&doc); err != nil {
		return nil, err
	}
	redaction := EventRedaction{SHA256: fmt.Sprintf("%x", sha256.Sum256(event.raw))}
	if event.Redaction != nil {
		redaction = *event.Redaction
	}
	if !slices.Contains(redaction.Erasures, erasure) {
		redaction.Erasures = append(slices.Clone(redaction.Erasures), erasure)
	}
	if err := edit(doc, &redaction); err != nil {
		return nil, err
	}
	doc["redaction"] = redaction
	return json.Marshal(doc)
}

func (j *journal) rewriteLocked(edits map[uint64][]byte) error {
	if len(edits) == 0 {
		return nil
	}
	var fresh *journal
	return redactfile.Rewrite(j.path, func(file *os.File) error {
		return j.log.Scan(0, j.log.Count(), func(sequence uint64, raw []byte) error {
			if edited, ok := edits[sequence]; ok {
				raw = edited
			}
			_, err := file.Write(append(slices.Clone(raw), '\n'))
			return err
		})
	}, func(file *os.File) (func() error, error) {
		var err error
		fresh, err = loadJournal(file, j.path)
		if err != nil {
			return nil, err
		}
		return fresh.close, nil
	}, func() func() error {
		old := adoptRewritten(j, fresh)
		return func() error {
			defer j.markCommits(j.run.ID, j.log.Count(), true)
			return old.Close()
		}
	})
}
