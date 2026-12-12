package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"time"

	"github.com/bivlabs/biv/core/internal/agent/runtools"
	"github.com/bivlabs/biv/core/internal/evidence"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
	"github.com/bivlabs/biv/core/internal/tools/gate"
	"github.com/bivlabs/biv/core/internal/vcs"
)

type turnSave struct {
	point    SavePoint
	settling bool
	audit    *CompletionAudit
	verdict  *Event
}

const turnSaveTimeout = 30 * time.Second

func bindLoopBatch(r runTools, ex tools.Executor, snap toolSnapshot) (boundRunTools, error) {
	if r.run.Request.Loop.Version != 1 || r.run.ParentRunID != "" {
		return r.bindSnapshot(ex, snap)
	}
	snap, apply, err := gate.BindBatch(snap, ex, r.engine.config.BatchTrash, r.run.Attendance)
	if err != nil {
		return boundRunTools{}, err
	}
	b, err := r.bindSnapshot(ex, snap)
	if err == nil && apply != nil {
		b.gate = apply(b.gate)
	}
	return b, err
}

func savesTurn(config Config, run Run) bool {
	return run.Request.Loop.Version == 1 && run.ParentRunID == "" && run.Request.Goal == nil &&
		config.TurnStart != nil && config.TurnEnd != nil
}

func admitTurnEffect(config Config, active *activeRun, run Run) error {
	if !savesTurn(config, run) {
		return nil
	}
	j := active.journal
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.saveClosing || len(j.index.selected["save_point"]) == 0 {
		return fmt.Errorf("%w: turn is taking a workspace save point", ErrConflict)
	}
	return nil
}

func startTurnSave(ctx context.Context, config Config, j *journal, run Run) (*turnSave, error) {
	if !savesTurn(config, run) {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(ctx, turnSaveTimeout)
	defer cancel()
	point, err := config.TurnStart(ctx, run)
	if err != nil {
		point.Notice = boundedAdmissionText("Undo unavailable: " + err.Error())
		return nil, j.append(Event{Kind: "save_point", SavePoint: &point})
	}
	return &turnSave{point: point}, j.append(Event{Kind: "save_point", SavePoint: &point})
}

func (s *turnSave) finish(ctx context.Context, e *Engine, j *journal, run Run) error {
	e.mu.Lock()
	j.mu.Lock()
	j.saveClosing = true
	j.mu.Unlock()
	if !s.settling || ctx.Err() != nil {
		e.cancelChildrenLocked(run.ID)
	}
	journals := []*journal{j}
	for _, active := range e.runs {
		child, _ := active.journal.state()
		if child.RootRunID == run.ID {
			journals = append(journals, active.journal)
		}
	}
	e.mu.Unlock()
	ctx = context.WithoutCancel(ctx)
	wait, stop := context.WithTimeout(ctx, turnSaveTimeout)
	goal, paths, readErr := turnSaveInputs(wait, journals)
	stop()
	point := s.point
	kept, keepErr := savedEvent(j, "branch_kept", math.MaxUint64)
	if kept.SavePoint != nil {
		point.Keep = kept.SavePoint.Keep
	}
	end, cancel := context.WithTimeout(ctx, turnSaveTimeout)
	defer cancel()
	r, err := endTurnAndCopies(end, e, run, point, goal, paths, journals[1:])
	if err = errors.Join(readErr, keepErr, err); err != nil {
		r.Notice = boundedAdmissionText("Undo unavailable: " + err.Error())
	}
	return j.append(Event{Kind: "turn_range", TurnRange: &r})
}

func turnSaveInputs(ctx context.Context, journals []*journal) (string, vcs.Writes, error) {
	var goal string
	written := vcs.Writes{Files: map[string]vcs.Write{}}
	image := func(entry *evidence.Entry) vcs.Image {
		if entry == nil {
			return vcs.Image{}
		}
		return vcs.Image{SHA256: entry.SHA256, Executable: entry.Mode&0100 != 0}
	}
	for i, j := range journals {
		for i != 0 {
			child, changed := j.state()
			if child.State != Running {
				break
			}
			select {
			case <-ctx.Done():
				return "", vcs.Writes{}, ctx.Err()
			case <-changed:
			}
		}
		j.mu.Lock()
		err := j.scanLocked(0, j.run.Sequence, func(event Event) error {
			if i == 0 && event.Kind == "brief" && event.Brief != nil {
				goal = event.Brief.Goal
			}
			if event.Kind == "file_write_finished" && event.File != nil && event.File.Outcome == "applied" && !copiedRun(j.run) {
				file := event.File
				previous, exists := written.Files[file.Path]
				before := image(file.Before)
				if !exists {
					previous.Before = before
				} else if previous.After != before {
					previous.Mixed = true
				}
				previous.After = image(file.After)
				written.Files[file.Path] = previous
			}
			if (event.Kind == "turn_undo" || event.Kind == "work_combined") && event.TurnUndo != nil && event.TurnUndo.Commit != "" {
				written.Inverses = append(written.Inverses, event.TurnUndo.Commit)
			}
			return ctx.Err()
		})
		j.mu.Unlock()
		if err != nil {
			return "", vcs.Writes{}, err
		}
	}
	return goal, written, nil
}

func savedEvent(j *journal, kind string, through uint64) (Event, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	for _, seq := range slices.Backward(j.index.selected[kind]) {
		if seq <= through {
			return j.eventLocked(seq)
		}
	}
	return Event{}, nil
}

type listedChange struct {
	TurnID RunID     `json:"turn_id"`
	Time   time.Time `json:"time"`
	TurnRange
	CanUndo  bool      `json:"can_undo"`
	Diff     *vcs.Diff `json:"diff,omitempty"`
	Combined []string  `json:"combined,omitempty"`
}

func (r runTools) changeTool(ctx context.Context, call provider.ToolCall) (string, error) {
	var target, diff = RunID(""), false
	switch call.Name {
	case "list_changes":
		var args struct {
			Files bool `json:"files"`
			Diff  bool `json:"diff"`
			Names bool `json:"names"`
		}
		if err := decodeToolCall(call, &args); err != nil {
			return "", err
		}
		if args.Files {
			return fileInventoryList(ctx, r)
		}
		if args.Names {
			return savePointNames(r, nil)
		}
		diff = args.Diff
	case "undo_changes":
		var args struct {
			ID RunID `json:"turn_id"`
		}
		if err := decodeToolCall(call, &args); err != nil {
			return "", err
		}
		if !safeID.MatchString(string(args.ID)) {
			return "", fmt.Errorf("%w: undo_changes requires a turn_id from list_changes", ErrInvalid)
		}
		target = args.ID
	case "keep_on_branch", "combine_work", "pick_trial":
		return keptWork(ctx, r, call)
	case "name_save_point":
		var args runtools.SaveNameArgs
		err := decodeToolCall(call, &args)
		if err == nil {
			args, err = args.Kept()
		}
		if err != nil {
			return "", err
		}
		return savePointNames(r, &args)
	default:
		return "", tools.ErrArguments
	}
	j, err := r.activeJournal()
	if err != nil {
		return "", err
	}
	current, err := savedEvent(j, "save_point", math.MaxUint64)
	if err != nil {
		return "", err
	}
	r.engine.mu.Lock()
	prior, err := historyEventsLocked(r.engine.runs, &r.engine.recovery, r.run)
	r.engine.mu.Unlock()
	if err != nil {
		return "", err
	}
	combined, err := combinedBranches(ctx, prior, j)
	if err != nil {
		return "", err
	}
	list, budget := []listedChange{}, vcs.DiffTotalBytes
	for _, h := range slices.Backward(prior) {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if target != "" && target != h.run.ID || !ownTurn(r, h.run) {
			continue
		}
		end, err := savedEvent(h.journal, "turn_range", h.through)
		if err != nil {
			return "", err
		}
		span := end.TurnRange
		if span == nil || span.Commits == 0 && span.Notice == "" && len(span.LeftOut) == 0 && span.Branch == "" && len(span.Copies) == 0 {
			continue
		}
		start, err := savedEvent(h.journal, "save_point", h.through)
		if err != nil {
			return "", err
		}
		p, here := start.SavePoint, current.SavePoint
		sameBranch := p != nil && p.Notice == "" &&
			here != nil && here.Notice == "" && p.Root != "" && p.Root == here.Root && p.Branch == here.Branch
		canUndo := sameBranch && span.Attributed && span.Commits > 0 && span.End != "" && span.Notice == ""
		if target == "" {
			listed := listedChange{TurnID: h.run.ID, Time: end.Time, TurnRange: *span, CanUndo: canUndo, Combined: combined.of(*span)}
			if show := r.engine.config.TurnDiff; diff && show != nil && p != nil && p.Notice == "" {
				d, err := show(ctx, *p, *span, budget)
				if err != nil {
					d.Notice = boundedAdmissionText("Diff unavailable: " + err.Error())
				}
				budget, listed.Diff = budget-d.Bytes, &d
			}
			list = append(list, listed)
			continue
		}
		var result TurnUndo
		var undoErr error
		switch {
		case canUndo:
			bounded, cancel := context.WithTimeout(ctx, turnSaveTimeout)
			defer cancel()
			result, undoErr = r.engine.config.TurnUndo(bounded, target, *p, *span)
		case sameBranch && (span.Reason == vcs.Uncertain || span.Commits > 0 && !span.Attributed):
			result.Reason = vcs.Uncertain
			result.Notice = "Ownership of this save point could not be verified."
		default:
			return "", fmt.Errorf("%w: this turn has no undoable range on the current branch", ErrConflict)
		}
		result.Target = target
		if undoErr != nil {
			result.Notice = boundedAdmissionText("Undo could not finish: " + undoErr.Error())
		}
		recordErr := j.append(Event{Kind: "turn_undo", TurnUndo: &result})
		data, encodeErr := json.Marshal(result)
		return string(data), errors.Join(undoErr, recordErr, encodeErr)
	}
	if target != "" {
		return "", fmt.Errorf("%w: no saved changes for that earlier turn in this thread", ErrNotFound)
	}
	if diff {
		_, running, err := turnSaveInputs(ctx, []*journal{j})
		return encodeRunTool(struct {
			Changes []listedChange `json:"changes"`
			Running int            `json:"running_turn_files"`
		}{list, len(running.Files)}, err)
	}
	return encodeRunTool(list, nil)
}

func savePointNames(r runTools, naming *runtools.SaveNameArgs) (string, error) {
	j, err := r.activeJournal()
	if err != nil {
		return "", err
	}
	current, err := savedEvent(j, "save_point", math.MaxUint64)
	if err != nil {
		return "", err
	}
	r.engine.mu.Lock()
	turns, err := historyEventsLocked(r.engine.runs, &r.engine.recovery, r.run)
	r.engine.mu.Unlock()
	if err != nil {
		return "", err
	}
	here, names := current.SavePoint, []runtools.NamedSave{}
	for _, h := range append(turns, historyRun{run: r.run, journal: j, through: math.MaxUint64}) {
		if !ownTurn(r, h.run) {
			continue
		}
		end, endErr := savedEvent(h.journal, "turn_range", h.through)
		named, err := savedEvents(h.journal, "save_point_named", h.through)
		if err = errors.Join(endErr, err); err != nil {
			return "", err
		}
		for _, ev := range named {
			p, span := ev.SavePoint, end.TurnRange
			moved := p.At == runtools.SaveAfter && span != nil && (span.Notice != "" || span.Branch != "")
			names = append(names, runtools.NamedSave{Name: p.Name, TurnID: string(h.run.ID), Time: ev.Time, At: p.At,
				Here: here != nil && here.Notice == "" && p.Root == here.Root && p.Branch == here.Branch && !moved})
		}
	}
	switch {
	case naming == nil:
		slices.Reverse(names)
		return encodeRunTool(names, nil)
	case here == nil || here.Notice != "" || here.Root == "":
		return "", fmt.Errorf("%w: this turn has no save point to name", ErrConflict)
	}
	for _, n := range names {
		if runtools.SameSaveName(n.Name, naming.Name) {
			return "", fmt.Errorf("%w: %q already names a save point in this conversation", ErrConflict, n.Name)
		}
	}
	point := *here
	point.Name, point.At = naming.Name, naming.At
	return encodeRunTool(runtools.NamedSave{Name: naming.Name, TurnID: string(r.run.ID), At: naming.At, Here: true},
		j.append(Event{Kind: "save_point_named", SavePoint: &point}))
}

const fileInventoryLimit = 200

type fileInventory struct {
	Read         []string `json:"read"`
	Changed      []string `json:"changed"`
	ReadTotal    int      `json:"read_total"`
	ChangedTotal int      `json:"changed_total"`
}

type fileInventoryHit struct {
	at      time.Time
	path    string
	changed bool
}

func fileInventoryList(ctx context.Context, r runTools) (string, error) {
	j, err := r.activeJournal()
	if err != nil {
		return "", err
	}
	helpers, parents := map[RunID][]historyRun{}, map[RunID]RunID{}
	r.engine.mu.Lock()
	prior, err := historyEventsLocked(r.engine.runs, &r.engine.recovery, r.run)
	for _, active := range r.engine.runs {
		run, _ := active.journal.state()
		if root := taskRoot(run); root != run.ID {
			helpers[root] = append(helpers[root], historyRun{run: run, journal: active.journal, through: math.MaxUint64})
			parents[run.ID] = run.ParentRunID
		}
	}
	r.engine.mu.Unlock()
	if err != nil {
		return "", err
	}
	var turns []historyRun
	for _, h := range prior {
		if ownTurn(r, h.run) {
			turns = append(turns, h)
		}
	}
	turns = append(turns, historyRun{run: r.run, journal: j, through: math.MaxUint64})
	inventory := fileInventory{Read: []string{}, Changed: []string{}}
	seen := map[bool]map[string]bool{false: {}, true: {}}
	for _, turn := range turns {
		hits, adopted, err := fileInventoryHits(ctx, r.run.Request.Workspace, turn)
		if err != nil {
			return "", err
		}
		group := helpers[turn.run.ID]
		slices.SortFunc(group, func(a, b historyRun) int { return a.run.CreatedAt.Compare(b.run.CreatedAt) })
		for _, h := range group {
			top := h.run.ID
			for range len(parents) {
				if parents[top] == turn.run.ID || parents[top] == "" {
					break
				}
				top = parents[top]
			}
			if turn.forkCut && !adopted[top] {
				continue
			}
			found, _, err := fileInventoryHits(ctx, r.run.Request.Workspace, h)
			if err != nil {
				return "", err
			}
			hits = append(hits, found...)
		}
		slices.SortStableFunc(hits, func(a, b fileInventoryHit) int { return a.at.Compare(b.at) })
		for _, hit := range hits {
			if seen[hit.changed][hit.path] {
				continue
			}
			seen[hit.changed][hit.path] = true
			list, total := &inventory.Read, &inventory.ReadTotal
			if hit.changed {
				list, total = &inventory.Changed, &inventory.ChangedTotal
			}
			if *total++; len(*list) < fileInventoryLimit {
				*list = append(*list, hit.path)
			}
		}
	}
	return encodeRunTool(inventory, nil)
}

func fileInventoryHits(ctx context.Context, workspace string, h historyRun) ([]fileInventoryHit, map[RunID]bool, error) {
	base, err := filepath.Rel(workspace, h.run.Request.Workspace)
	if err != nil {
		base = "."
	}
	var hits []fileInventoryHit
	adopted := map[RunID]bool{}
	calls := map[string]provider.ToolCall{}
	saveRoot := ""
	err = h.scan(func(ev Event) error {
		hit := func(path string, changed bool) {
			hits = append(hits, fileInventoryHit{ev.Time, filepath.ToSlash(filepath.Join(base, path)), changed})
		}
		switch {
		case ev.Kind == "tool_started" && ev.ToolCall != nil:
			calls[ev.ToolCall.ID] = *ev.ToolCall
		case ev.Message != nil && ev.Message.Role == provider.ToolRole:
			call, found := calls[ev.Message.ToolCallID]
			delete(calls, ev.Message.ToolCallID)
			var read struct {
				Path string `json:"path"`
			}
			var batch struct {
				Committed []struct {
					Source      string `json:"source"`
					Destination string `json:"destination"`
				}
			}
			switch {
			case !found || ev.Message.IsError:
			case call.Name == "read_file" && json.Unmarshal(call.Arguments, &read) == nil && read.Path != "":
				hit(read.Path, false)
			case call.Name == "file_batch" && json.Unmarshal([]byte(ev.Message.Content), &batch) == nil:
				for _, moved := range batch.Committed {
					for _, path := range []string{moved.Source, moved.Destination} {
						if path != "" {
							hit(path, true)
						}
					}
				}
			}
		case ev.Kind == "file_write_finished" && ev.File != nil && ev.File.Outcome == "applied":
			hit(ev.File.Path, true)
		case ev.SavePoint != nil:
			saveRoot = ev.SavePoint.Root
		case ev.TurnUndo != nil && ev.TurnUndo.Commit != "":
			for _, file := range ev.TurnUndo.Files {
				hit(vcs.FolderPath(saveRoot, h.run.Request.Workspace, file), true)
			}
		case ev.Kind == "task_result" && ev.TaskResult != nil:
			adopted[ev.TaskResult.Run.ID] = true
		}
		return ctx.Err()
	})
	return hits, adopted, err
}
