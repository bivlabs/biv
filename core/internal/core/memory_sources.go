package core

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/bivlabs/biv/core/internal/documents"
	"github.com/bivlabs/biv/core/internal/intents"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/memory/rules"
	"github.com/bivlabs/biv/core/internal/provider"
)

type MemorySourceRecord struct {
	Source    memory.Source   `json:"source"`
	Intent    *intents.Record `json:"intent,omitempty"`
	Event     *Event          `json:"event,omitempty"`
	Note      *GoalNote       `json:"note,omitempty"`
	GoalEvent *GoalEvent      `json:"goal_event,omitempty"`
	Speaker   string          `json:"speaker,omitempty"`
}

type sourceFacts struct {
	record    MemorySourceRecord
	workspace string
	sha256    string
	text      string
	time      time.Time
	speaker   string
	evidence  string
	owner     *OwnerMark
	copiesWeb bool
}

var webTools = map[string]bool{"read_source": true, "search_web": true, "read_page": true, "browser_open": true,
	"web_search": true, "WebSearch": true, "WebFetch": true,
	"browser_snapshot": true, "browser_find": true, "browser_text": true, "browser_screenshot": true, "browser_wait": true,
	"browser_act": true, "browser_console": true, "browser_baseline": true, "browser_layout": true, "browser_contrast": true,
	"browser_motion": true, "browser_style": true}

var confirmNoSource = fmt.Errorf("%w: an answer to the brief confirmation is not a memory source", memory.ErrInvalid)

func (e *Engine) sourceFactsLocked(ctx context.Context, source memory.Source) (sourceFacts, error) {
	facts := sourceFacts{record: MemorySourceRecord{Source: source}, speaker: "user"}
	switch {
	case source.IntentID != "":
		record, err := e.Intents.Get(ctx, source.Workspace, source.IntentID, source.Revision)
		if err != nil {
			return facts, err
		}
		document, err := intents.ParseDocument(record.Change.Document)
		if err != nil {
			return facts, err
		}
		facts.workspace, facts.sha256, facts.time = source.Workspace, record.SHA256, record.Time
		facts.text, facts.record.Intent = document.Original.Text, &record
	case source.GoalID != "":
		journal := e.goals[source.GoalID]
		if journal == nil {
			return facts, ErrGoalNotFound
		}
		note, found := goalNoteLocked(journal, source.Note)
		if !found {
			return facts, ErrNotFound
		}
		data, err := json.Marshal(note)
		if err != nil {
			return facts, err
		}
		facts.workspace, facts.sha256 = journal.goal.Spec.Template.Workspace, fmt.Sprintf("%x", sha256.Sum256(data))
		facts.text, facts.time, facts.record.Note, facts.owner = note.Text, note.Time, &note, note.Owner
	default:
		active := e.runs[RunID(source.RunID)]
		if active == nil {
			if goal := e.goals[source.RunID]; goal != nil {
				return goalSourceFacts(goal, source)
			}
			if _, removed := e.removed[RunID(source.RunID)]; removed {
				return facts, errSourceRemoved
			}
			if e.quarantinedRunLocked(RunID(source.RunID)) {
				return facts, ErrQuarantined
			}
			return facts, ErrNotFound
		}
		j := active.journal
		j.mu.Lock()
		defer j.mu.Unlock()
		if source.Sequence > j.run.Sequence {
			return facts, fmt.Errorf("%w: memory event source cursor differs", memory.ErrConflict)
		}
		event, err := j.eventLocked(source.Sequence)
		if err != nil {
			return facts, err
		}
		data, err := json.Marshal(event)
		if err != nil {
			return facts, err
		}
		facts.workspace, facts.sha256, facts.time = j.run.Request.Workspace, fmt.Sprintf("%x", sha256.Sum256(data)), event.Time
		if event.Redaction != nil {
			facts.sha256 = event.Redaction.SHA256
		}
		facts.owner, facts.record.Event = event.Owner, &event
		switch {
		case event.Kind == "command_finished" && event.Command != nil:
			facts.evidence = "receipt"
		case memoryFailureReason(event) != "":
			facts.evidence = "failure"
		case event.Message != nil && event.Message.Role == provider.Assistant && source.Sequence == j.index.assistant &&
			independentVerdict(j.run):
			facts.evidence = "verdict"
		}
		switch {
		case j.run.Request.Loop.Version == 1 && event.SourceRead != nil && event.SourceRead.Error == "":
			facts.text, facts.speaker = event.SourceRead.Result.Text, "external"
		case j.run.Request.Loop.Version == 1 && event.BrowserRead != nil && event.BrowserRead.Error == "" && (event.BrowserRead.Operation == "read" || event.BrowserRead.Operation == "search"):
			facts.text, facts.speaker = event.BrowserRead.Result.Text, "external"
		case event.Kind == "memory_gate":
			return facts, fmt.Errorf("%w: a memory restatement is not a source", memory.ErrInvalid)
		case event.Kind == "input_sources":
			return facts, fmt.Errorf("%w: an input projection is not an original source", memory.ErrInvalid)
		case event.Message != nil:
			facts.text = event.Message.Content
			switch event.Message.Role {
			case provider.Assistant:
				facts.speaker = "agent"
				quote := facts.text
				if source.End > 0 {
					quote, _ = rules.SpanText(facts.text, source.Start, source.End)
				}
				facts.copiesWeb = j.copiesWebLocked(source.Sequence, quote)
			case provider.ToolRole:
				facts.speaker = "tool"
				if webTools[j.toolNameLocked(source.Sequence, event.Message.ToolCallID)] {
					facts.speaker = "external"
				}
			case provider.User:
			default:
				return facts, fmt.Errorf("%w: unsupported memory message source", memory.ErrInvalid)
			}
		case event.Instruction != nil:
			facts.text = event.Instruction.Text
		case event.Command != nil:
			facts.text, facts.speaker = string(event.Command.Receipt.Output), "tool"
		case event.Answer != nil:
			confirm, err := confirmAnswer(j, event.Answer.QuestionID)
			if err != nil {
				return facts, err
			}
			if confirm {
				return facts, confirmNoSource
			}
			_, facts.text = answerSourceText(event)
		case memoryFailureReason(event) != "":
			facts.text = memoryFailureReason(event)
		}
	}
	if facts.owner != nil {
		facts.speaker = "owner"
	}
	facts.record.Speaker = facts.speaker
	return facts, nil
}

func (f sourceFacts) speakerOf(start, end int) string {
	if f.speaker == "owner" && f.owner.pasted(start, end) {
		return "pasted"
	}
	return f.speaker
}

func goalNoteLocked(journal *goalJournal, revision uint64) (GoalNote, bool) {
	for _, note := range journal.goal.Notes {
		if note.ControlRevision == revision {
			return note, true
		}
	}
	for i := len(journal.events) - 1; i >= 0; i-- {
		if goal := journal.events[i].Goal; goal != nil {
			for _, note := range goal.Notes {
				if note.ControlRevision == revision {
					return note, true
				}
			}
		}
	}
	return GoalNote{}, false
}

func (j *journal) toolNameLocked(before uint64, id string) string {
	return j.toolCallLocked(before, id).Name
}

func (j *journal) toolCallLocked(before uint64, id string) provider.ToolCall {
	for sequence := before; sequence > 1; sequence-- {
		event, err := j.eventLocked(sequence - 1)
		if err != nil || event.Message == nil {
			continue
		}
		for _, call := range event.Message.ToolCalls {
			if call.ID == id {
				return call
			}
		}
	}
	return provider.ToolCall{}
}

const minWebQuote = 20

func (j *journal) copiesWebLocked(before uint64, quote string) bool {
	quote = collapseSpace(quote)
	if utf8.RuneCountInString(quote) < minWebQuote {
		return false
	}
	web := map[string]bool{}
	for sequence := uint64(1); sequence < before; sequence++ {
		event, err := j.eventLocked(sequence)
		if err != nil || event.Message == nil {
			continue
		}
		for _, call := range event.Message.ToolCalls {
			web[call.ID] = webTools[call.Name]
		}
		if event.Message.Role != provider.ToolRole || !web[event.Message.ToolCallID] {
			continue
		}
		for _, text := range webTexts(event.Message.Content) {
			if strings.Contains(collapseSpace(text), quote) {
				return true
			}
		}
	}
	return false
}

func webTexts(content string) []string {
	texts := []string{content}
	var value any
	if json.NewDecoder(strings.NewReader(content)).Decode(&value) != nil {
		return texts
	}
	var walk func(any)
	walk = func(value any) {
		switch value := value.(type) {
		case string:
			texts = append(texts, value)
		case []any:
			for _, item := range value {
				walk(item)
			}
		case map[string]any:
			for _, item := range value {
				walk(item)
			}
		}
	}
	walk(value)
	return texts
}

func collapseSpace(text string) string {
	return strings.Join(strings.Fields(text), " ")
}

func memorySourceLocked(resolve memorySourceLookup, ctx context.Context, source memory.Source) (MemorySourceRecord, error) {
	if err := source.Validate(); err != nil {
		return MemorySourceRecord{}, err
	}
	facts, err := resolve(ctx, source)
	if err != nil {
		return facts.record, err
	}
	if facts.workspace != source.Workspace {
		return facts.record, fmt.Errorf("%w: memory source scope differs", memory.ErrConflict)
	}
	if facts.sha256 != source.SHA256 {
		return facts.record, fmt.Errorf("%w: memory source digest changed", memory.ErrConflict)
	}
	if source.End > 0 {
		if quote, ok := rules.SpanText(facts.text, source.Start, source.End); !ok || quote != source.Quote {
			return facts.record, fmt.Errorf("%w: quote is not the pointed span of its original source", memory.ErrInvalid)
		}
	} else if source.Quote != "" && !strings.Contains(facts.text, source.Quote) {
		return facts.record, fmt.Errorf("%w: quote is not present in the original memory source", memory.ErrInvalid)
	}
	if source.Speaker != "" && source.Speaker != facts.speakerOf(source.Start, source.End) {
		return facts.record, fmt.Errorf("%w: memory source speaker differs from its original input", memory.ErrInvalid)
	}
	if source.Evidence != "" {
		evidence := facts.evidence
		if facts.speakerOf(source.Start, source.End) == "owner" && source.End > 0 {
			evidence = "owner"
		}
		if evidence != source.Evidence {
			return facts.record, fmt.Errorf("%w: memory source evidence differs", memory.ErrInvalid)
		}
	}
	return facts.record, nil
}

func (e *Engine) MemorySource(ctx context.Context, key memory.Key, revision uint64, index int) (MemorySourceRecord, error) {
	if err := ctx.Err(); err != nil {
		return MemorySourceRecord{}, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return MemorySourceRecord{}, ErrClosed
	}
	entry, err := e.Memory.Get(key)
	if err != nil {
		return MemorySourceRecord{}, err
	}
	if revision != 0 && revision != entry.Revision {
		history, err := e.Memory.History(key)
		if err != nil {
			return MemorySourceRecord{}, err
		}
		found := false
		for _, record := range history {
			if record.Revision == revision {
				entry.Metadata, found = record.Change.Metadata, true
				break
			}
		}
		if !found {
			return MemorySourceRecord{}, memory.ErrNotFound
		}
	}
	if entry.Metadata == nil || index < 0 || index >= len(entry.Metadata.Sources) {
		return MemorySourceRecord{}, memory.ErrNotFound
	}
	return memorySourceLocked(e.sourceFactsLocked, ctx, entry.Metadata.Sources[index])
}

type memorySourceLookup func(context.Context, memory.Source) (sourceFacts, error)

func (walk *memoryLearningWalk) memorySourcePolicyLocked(source memory.Source, facts sourceFacts) (string, string, error) {
	active := walk.lineage.runs[RunID(source.RunID)]
	if active == nil {
		if source.GoalID != "" || walk.lineage.goals[source.RunID] != nil {
			id := source.GoalID
			if id == "" {
				id = source.RunID
			}
			if note := facts.record.Note; note != nil {
				return memoryNotePolicyLocked(walk.lineage.goals, walk.lineage.runs, walk.controls, id, *note)
			}
			if event := facts.record.GoalEvent; event != nil && event.Change != nil &&
				event.Change.Action == "note" && event.Goal != nil {
				if note, found := goalNoteLocked(walk.lineage.goals[id], event.Goal.ControlRevision); found {
					return memoryNotePolicyLocked(walk.lineage.goals, walk.lineage.runs, walk.controls, id, note)
				}
			}
			restricted, err := walk.goal(id)
			if err != nil {
				return "", "", err
			}
			if restricted {
				return "unknown", "derived_source", nil
			}
		}
		return "eligible", "", nil
	}
	run, _ := active.journal.state()
	key, err := memoryControlKeyLocked(walk.lineage.runs, run)
	if err != nil {
		return "", "", err
	}
	control, err := walk.controls.Control(key)
	if err != nil {
		return "", "", err
	}
	if control.Receipt.Mode != memory.MemoryOn {
		return "excluded", "control_disabled", nil
	}
	status, reason := "eligible", ""
	for _, cutoff := range control.Cutoffs {
		if cutoff.RunID == source.RunID && source.Sequence <= cutoff.Through {
			if !cutoff.Unknown {
				return "excluded", "control_disabled", nil
			}
			status, reason = "unknown", "import_unverified"
		}
	}
	event := facts.record.Event
	if event != nil && event.Kind == "message" && event.Message != nil && event.Message.Role == provider.User &&
		run.Request.Import == nil && slices.Contains(control.Inputs, excludedMemoryInput(run.Request)) {
		first, err := active.journal.firstMemoryPrompt()
		if err != nil {
			return "", "", err
		}
		if first == source.Sequence {
			return "excluded", "control_disabled", nil
		}
	}
	if status != "eligible" {
		return status, reason, nil
	}
	if run.Request.Import != nil {
		return "unknown", "import_unverified", nil
	}
	if event != nil && event.Owner != nil {
		switch {
		case event.Kind == "instruction_queued" && event.TaskMessage == nil:
			return "eligible", "", nil
		case event.Answer != nil:
			return "eligible", "", nil
		case event.Kind == "message" && event.Message != nil && event.Message.Role == provider.User &&
			run.ParentRunID == "" && run.Request.Goal == nil && run.Request.Import == nil:
			return "eligible", "", nil
		}
	}
	restricted, err := walk.run(run, source.Sequence)
	if err != nil {
		return "", "", err
	}
	if restricted {
		return "unknown", "derived_source", nil
	}
	return "eligible", "", nil
}

func fileQuotesLocked(runs map[RunID]*activeRun, meta *memory.Metadata) []fileQuote {
	var files []fileQuote
	for _, source := range meta.Sources {
		if source.Speaker != "tool" || source.RunID == "" || source.Quote == "" {
			continue
		}
		if path, pages, ok := readFileSourceLocked(runs[RunID(source.RunID)], source); ok {
			files = append(files, fileQuote{workspace: source.Workspace, path: path, pages: pages, quote: source.Quote})
		}
	}
	return files
}

type quotedFile struct {
	workspace, path, pages string
}

type quotedRead struct {
	text     string
	modified time.Time
	ok, gone bool
}

func (f quotedFile) read(ctx context.Context) quotedRead {
	root, err := os.OpenRoot(f.workspace)
	if err != nil {
		return quotedRead{gone: errors.Is(err, fs.ErrNotExist)}
	}
	defer root.Close()
	file, err := root.Open(f.path)
	if err != nil {
		return quotedRead{gone: errors.Is(err, fs.ErrNotExist)}
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return quotedRead{}
	}
	if !info.Mode().IsRegular() || info.Size() > documents.MaxBytes {
		return quotedRead{modified: info.ModTime()}
	}
	data, err := io.ReadAll(io.LimitReader(file, documents.MaxBytes+1))
	if err != nil {
		return quotedRead{modified: info.ModTime()}
	}
	read, err := documents.Read(ctx, data, documents.Request{Name: f.path, Pages: f.pages})
	return quotedRead{text: read.Text, modified: info.ModTime(), ok: err == nil}
}

func (j *journal) firstMemoryPrompt() (uint64, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	for sequence := uint64(1); sequence <= j.run.Sequence; sequence++ {
		event, err := j.eventLocked(sequence)
		if err != nil {
			return 0, err
		}
		if event.Kind == "message" && event.Message != nil && event.Message.Role == provider.User {
			return sequence, nil
		}
	}
	return 0, nil
}
