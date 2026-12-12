package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"time"

	"github.com/bivlabs/biv/core/internal/evidence"
	"github.com/bivlabs/biv/core/internal/store/goalfile"
)

func openGoalJournal(path string) (*goalJournal, error) {
	g := &goalJournal{controls: map[string]int{}, spends: map[string]int{}, changed: make(chan struct{})}
	file, err := goalfile.Open(path, maxGoalJournalBytes, func(line []byte) error {
		var event GoalEvent
		if err := json.Unmarshal(line, &event); err != nil {
			return fmt.Errorf("decode committed goal event: %w", err)
		}
		if err := g.apply(event); err != nil {
			return err
		}
		g.events = append(g.events, event)
		g.bytes += int64(len(line))
		return nil
	})
	if err != nil {
		if invalid, ok := err.(*goalfile.InvalidFile); ok {
			return nil, errors.Join(errors.Join(ErrInvalid, invalid.Stat), invalid.Close)
		}
		return nil, err
	}
	if g.goal.ID != "" && filepath.Base(path) != g.goal.ID+".jsonl" {
		return nil, errors.Join(fmt.Errorf("%w: goal ID differs from its journal", ErrInvalid), file.Close())
	}
	g.file = file
	return g, nil
}

func (g *goalJournal) apply(event GoalEvent) error {
	if event.Version != 1 || event.Sequence != uint64(len(g.events)+1) ||
		!safeID.MatchString(event.GoalID) || event.Time.IsZero() ||
		g.goal.ID != "" && event.GoalID != g.goal.ID {
		return fmt.Errorf("%w: invalid goal event identity or sequence", ErrInvalid)
	}
	if err := g.validateRecoveryEvent(event); err != nil {
		return err
	}
	if event.Goal != nil {
		next := *event.Goal
		if next.ID != event.GoalID || next.Sequence != event.Sequence || next.ControlRevision < 1 ||
			next.CreatedAt.IsZero() || next.UpdatedAt.IsZero() || !validGoalState(next.State) ||
			next.Limits.Validate() != nil || next.Policy.Validate() != nil {
			return fmt.Errorf("%w: invalid goal projection", ErrInvalid)
		}
		if g.goal.ID == "" && next.ControlRevision != 1 {
			return fmt.Errorf("%w: first goal control revision must be one", ErrInvalid)
		}
		if g.goal.ID == "" {
			if _, err := normalizeGoalSpec(next.Spec); err != nil {
				return err
			}
		}
		if g.goal.ID != "" {
			expected := g.goal.ControlRevision
			if event.Change != nil {
				if event.Change.ExpectedControl != expected || event.Actor != "local_api" ||
					event.Human != "unverified" {
					return fmt.Errorf("%w: invalid goal control provenance or revision", ErrConflict)
				}
				expected++
			}
			if next.ControlRevision != expected {
				return fmt.Errorf("%w: goal progress changed its control revision", ErrInvalid)
			}
		}
		if g.goal.ID != "" && (!reflect.DeepEqual(next.Spec, g.goal.Spec) ||
			next.ControlRevision < g.goal.ControlRevision || !next.CreatedAt.Equal(g.goal.CreatedAt) ||
			next.Usage.Runs < g.goal.Usage.Runs || next.Usage.ModelCalls < g.goal.Usage.ModelCalls ||
			next.Usage.Repairs < g.goal.Usage.Repairs || next.Usage.Decisions < g.goal.Usage.Decisions) {
			return fmt.Errorf("%w: goal admission or spent budget changed", ErrInvalid)
		}
		if g.goal.ID != "" && next.State != g.goal.State {
			if g.goal.State == GoalComplete {
				return fmt.Errorf("%w: a completed goal cannot reopen", ErrInvalid)
			}
			if g.goal.State != GoalActive && event.Change == nil {
				return fmt.Errorf("%w: an inactive goal requires an operator control change", ErrInvalid)
			}
			if next.State == GoalActive && event.Change != nil && event.Change.Action != "resume" {
				return fmt.Errorf("%w: only explicit resume activates a held goal", ErrInvalid)
			}
		}
		g.goal = next
	} else if event.Spend != nil {
		if g.goal.ID == "" || !safeID.MatchString(event.Spend.RequestID) ||
			g.spends[event.Spend.RequestID] != 0 {
			return fmt.Errorf("%w: invalid or repeated goal reservation", ErrInvalid)
		}
		if g.goal.State != GoalActive && !(g.goal.State == GoalPaused && event.Spend.Resource == "model_call") {
			return fmt.Errorf("%w: goal is not admitting this resource reservation", ErrConflict)
		}
		if !event.Time.Before(g.goal.Limits.Deadline) {
			return ErrGoalBudget
		}
		switch event.Spend.Resource {
		case "run":
			g.goal.Usage.Runs++
		case "model_call":
			g.goal.Usage.ModelCalls++
		case "repair":
			g.goal.Usage.Repairs++
		case "decision":
			g.goal.Usage.Decisions++
		default:
			return fmt.Errorf("%w: unknown goal resource", ErrInvalid)
		}
	} else {
		return fmt.Errorf("%w: goal event has no projection or reservation", ErrInvalid)
	}
	if g.goal.Usage.Runs < 0 || g.goal.Usage.ModelCalls < 0 || g.goal.Usage.Repairs < 0 || g.goal.Usage.Decisions < 0 ||
		g.goal.Usage.Runs > g.goal.Limits.Runs || g.goal.Usage.ModelCalls > g.goal.Limits.ModelCalls ||
		g.goal.Usage.Repairs > g.goal.Limits.Repairs || g.goal.Usage.Decisions > g.goal.Limits.Decisions {
		return ErrGoalBudget
	}
	g.goal.Sequence, g.goal.UpdatedAt = event.Sequence, event.Time
	if event.Change != nil {
		id := event.Change.RequestID
		if !safeID.MatchString(id) || g.controls[id] != 0 {
			return fmt.Errorf("%w: repeated goal control request", ErrInvalid)
		}
		g.controls[id] = int(event.Sequence)
	}
	if event.Spend != nil {
		g.spends[event.Spend.RequestID] = int(event.Sequence)
	}
	g.indexRecoveryEvent(event)
	return nil
}

func (g *goalJournal) append(event GoalEvent) (GoalEvent, error) {
	if g.problem != "" {
		return GoalEvent{}, fmt.Errorf("goal journal unavailable: %s", g.problem)
	}
	event.Version, event.Sequence, event.Time, event.raw = 1, uint64(len(g.events)+1), time.Now().UTC(), nil
	if event.Goal != nil {
		event.GoalID = event.Goal.ID
		event.Goal.Sequence, event.Goal.UpdatedAt = event.Sequence, event.Time
	} else {
		event.GoalID = g.goal.ID
	}
	data, err := json.Marshal(event)
	if err != nil {
		return GoalEvent{}, err
	}
	var committed GoalEvent
	if err := json.Unmarshal(data, &committed); err != nil {
		return GoalEvent{}, err
	}
	preview := *g
	preview.controls, preview.spends = maps.Clone(g.controls), maps.Clone(g.spends)
	preview.reviews = maps.Clone(g.reviews)
	if err := preview.apply(committed); err != nil {
		return GoalEvent{}, err
	}
	if len(data) > 4<<20 || g.bytes+int64(len(data)+1) > maxGoalJournalBytes {
		return GoalEvent{}, fmt.Errorf("%w: goal journal capacity reached", ErrGoalBudget)
	}
	if err := goalfile.Append(g.file, append(data, '\n'), len(g.events) == 0); err != nil {
		g.fail("goal journal write failed")
		return GoalEvent{}, fmt.Errorf("persist goal event: %w", err)
	}
	g.goal, g.controls, g.spends = preview.goal, preview.controls, preview.spends
	g.reviews = preview.reviews
	g.events = append(g.events, committed)
	g.bytes += int64(len(data) + 1)
	close(g.changed)
	g.changed = make(chan struct{})
	var receipt GoalEvent
	err = json.Unmarshal(data, &receipt)
	return receipt, err
}

func (g *goalJournal) fail(reason string) {
	g.problem = reason
	close(g.changed)
	g.changed = make(chan struct{})
}

func (g *goalJournal) snapshot() (Goal, error) {
	data, err := json.Marshal(g.goal)
	if err != nil {
		return Goal{}, err
	}
	var result Goal
	err = json.Unmarshal(data, &result)
	return result, err
}

func validGoalState(state GoalState) bool {
	switch state {
	case GoalActive, GoalHeld, GoalPaused, GoalComplete, GoalStopped, GoalIncomplete:
		return true
	default:
		return false
	}
}

type goalJournal struct {
	file           *os.File
	goal           Goal
	events         []GoalEvent
	controls       map[string]int
	spends         map[string]int
	reviews        map[string]goalRecoveryState
	recoveryRoot   evidence.RootIdentity
	recoveryRootID string
	bytes          int64
	problem        string
	changed        chan struct{}
	worker         bool
	cancelDecision context.CancelFunc
}

const maxGoalJournalBytes = 64 << 20

func (e *Engine) loadGoals() error {
	directory := filepath.Join(e.config.Directory, "goals")
	if err := os.MkdirAll(directory, 0700); err != nil {
		return err
	}
	entries, err := os.ReadDir(directory)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if filepath.Ext(entry.Name()) != ".jsonl" {
			continue
		}
		if !entry.Type().IsRegular() || !safeID.MatchString(strings.TrimSuffix(entry.Name(), ".jsonl")) {
			return fmt.Errorf("%w: invalid goal journal path", ErrInvalid)
		}
		journal, err := openGoalJournal(filepath.Join(directory, entry.Name()))
		if err != nil {
			return fmt.Errorf("open goal orchestration metadata %s: %w", entry.Name(), err)
		}
		if journal.goal.ID == "" {
			if err := errors.Join(journal.file.Close(), os.Remove(journal.file.Name())); err != nil {
				return err
			}
			continue
		}
		e.goals[journal.goal.ID] = journal
		if len(e.goals) > 1024 {
			return fmt.Errorf("%w: goal journal count limit exceeded", ErrInvalid)
		}
		if e.checkWorkspaceAvailableLocked(journal.goal.Spec.Template.Workspace) != nil {
			continue
		}
		if err := recoverGoalCompletionLocked(e.recovery.goalRuns(e.runs), e.quarantinedRunLocked, journal); err != nil {
			return err
		}
		if err := e.recoverGoalMemory(journal); err != nil {
			return err
		}
	}
	return nil
}
