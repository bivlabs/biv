package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/bivlabs/biv/core/internal/ext/extport"
	"github.com/bivlabs/biv/core/internal/processes"
	p "github.com/bivlabs/biv/core/protocol"
)

const QuitReason = "owner quit"

type Quit struct {
	RequestID string `json:"request_id"`
	Workspace string `json:"workspace"`
	ClientID  string `json:"-"`
}

type QuitSession struct {
	SessionID SessionID       `json:"session_id"`
	RunID     RunID           `json:"run_id"`
	Stopped   bool            `json:"stopped"`
	Inputs    []RecalledInput `json:"inputs"`
}

type QuitReceipt struct {
	RequestID    string        `json:"request_id"`
	Workspace    string        `json:"workspace"`
	ClientID     string        `json:"client_id,omitempty"`
	Sessions     []QuitSession `json:"sessions"`
	PausedQueues []SessionID   `json:"paused_queues"`
	PausedGoals  []string      `json:"paused_goals"`
}

func quitChangeID(input Quit, kind, target string) string {
	requestID := input.RequestID
	if input.ClientID != "" {
		requestID = input.ClientID + "\x00" + requestID
	}
	sum := sha256.Sum256([]byte(requestID + "\x00" + kind + "\x00" + target))
	return "quit-" + hex.EncodeToString(sum[:12])
}

func (e *Engine) Quit(ctx context.Context, input Quit) (QuitReceipt, error) {
	if err := ctx.Err(); err != nil {
		return QuitReceipt{}, err
	}
	w := input.Workspace
	if !safeID.MatchString(input.RequestID) || !filepath.IsAbs(w) || filepath.Clean(w) != w || len(w) > 4096 ||
		!utf8.ValidString(w) || strings.ContainsRune(w, 0) {
		return QuitReceipt{}, fmt.Errorf("%w: a quit needs an ID and a canonical absolute workspace", ErrInvalid)
	}
	ctx = context.WithoutCancel(ctx)
	e.mu.Lock()
	sessions, queues, goals, err := e.quitTargetsLocked(input)
	observeEnd := e.config.ExtHooks != nil && !e.closed && err == nil
	if observeEnd {
		e.workers.Add(1)
		defer e.workers.Done()
	}
	e.mu.Unlock()
	if err != nil {
		return QuitReceipt{}, err
	}
	receipt := QuitReceipt{RequestID: input.RequestID, Workspace: w, ClientID: input.ClientID,
		Sessions: []QuitSession{}, PausedQueues: []SessionID{}, PausedGoals: []string{}}
	if receipt.PausedGoals, err = e.pauseQuitGoals(input, goals); err != nil {
		return QuitReceipt{}, err
	}
	for _, session := range sessions {
		recalled, err := e.Recall(ctx, Recall{RequestID: quitChangeID(input, "session", string(session)),
			Workspace: w, SessionID: session}, true)
		if err != nil {
			return QuitReceipt{}, err
		}
		receipt.Sessions = append(receipt.Sessions, QuitSession{SessionID: session, RunID: recalled.RunID,
			Stopped: recalled.Stopped, Inputs: recalled.Inputs})
	}
	if receipt.PausedQueues, err = e.pauseQuitQueues(ctx, input, queues); err != nil {
		return QuitReceipt{}, err
	}
	if !observeEnd {
		return receipt, nil
	}
	e.mu.Lock()
	var heads []*extport.RunHooks
	for _, session := range receipt.Sessions {
		if active := e.runs[session.RunID]; active != nil {
			heads = append(heads, boundHeadHooks(active))
		}
	}
	e.mu.Unlock()
	extport.EndSessions(ctx, heads, "quit")
	return receipt, nil
}

func boundHeadHooks(active *activeRun) *extport.RunHooks {
	j := active.journal
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.hooks
}

func sessionHeadsLocked(runs map[RunID]*activeRun, workspace string) map[QueueKey]*activeRun {
	heads := map[QueueKey]*activeRun{}
	indexes := map[QueueKey]int{}
	for _, active := range runs {
		run, _ := active.journal.state()
		if run.ParentRunID != "" || workspace != "" && run.Request.Workspace != workspace {
			continue
		}
		key := QueueKey{Workspace: run.Request.Workspace, SessionID: run.SessionID}
		if index, seen := indexes[key]; !seen || run.SessionIndex > index {
			heads[key], indexes[key] = active, run.SessionIndex
		}
	}
	return heads
}

func (e *Engine) quitTargetsLocked(input Quit) ([]SessionID, []SessionID, []string, error) {
	if e.closed {
		return nil, nil, nil, ErrClosed
	}
	if err := e.checkWorkspaceAvailableLocked(input.Workspace); err != nil {
		return nil, nil, nil, err
	}
	stopped, owned := map[SessionID]bool{}, map[SessionID]bool{}
	var sessions []SessionID
	for key, active := range sessionHeadsLocked(e.runs, input.Workspace) {
		session := key.SessionID
		run, _ := active.journal.state()
		owned[session] = input.ClientID == "" || run.Request.ClientID == input.ClientID
		_, recorded, err := active.journal.recordedWithdrawal(quitChangeID(input, "session", string(session)), true)
		if run.State == Running && owned[session] || recorded || err != nil {
			sessions = append(sessions, session)
			stopped[session] = true
		}
	}
	var queues []SessionID
	for _, q := range e.queues {
		if q.key.Workspace != input.Workspace {
			continue
		}
		_, recorded := q.receipts[quitChangeID(input, "queue", string(q.key.SessionID))]
		if recorded || owned[q.key.SessionID] && (!q.policy.Paused || stopped[q.key.SessionID]) {
			queues = append(queues, q.key.SessionID)
		}
	}
	var goals []string
	for id, j := range e.goals {
		if j.goal.Spec.Template.Workspace != input.Workspace || j.problem != "" {
			continue
		}
		mine := input.ClientID == "" || j.goal.Spec.Template.ClientID == input.ClientID
		if j.controls[quitChangeID(input, "goal", id)] != 0 || j.goal.State == GoalActive && mine {
			goals = append(goals, id)
		}
	}
	slices.Sort(sessions)
	slices.Sort(queues)
	slices.Sort(goals)
	return sessions, queues, goals, nil
}

func (e *Engine) pauseQuitGoals(input Quit, ids []string) ([]string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	paused := []string{}
	for _, id := range ids {
		j := e.goals[id]
		change := GoalChange{RequestID: quitChangeID(input, "goal", id), Action: "pause", Reason: QuitReason}
		if j.controls[change.RequestID] == 0 {
			if j.goal.State != GoalActive {
				continue
			}
			change.ExpectedControl = j.goal.ControlRevision
			if _, err := e.changeGoalLocked(e.ctx, id, change, GoalRecoveryAccess{}); err != nil {
				return nil, err
			}
		}
		paused = append(paused, id)
	}
	return paused, nil
}

func (e *Engine) pauseQuitQueues(ctx context.Context, input Quit, sessions []SessionID) ([]SessionID, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	paused := []SessionID{}
	for _, session := range sessions {
		key := QueueKey{Workspace: input.Workspace, SessionID: session}
		q := e.queues[queueName(key)]
		id := quitChangeID(input, "queue", string(session))
		if _, recorded := q.receipts[id]; !recorded {
			change := QueueChange{QueueKey: key, RequestID: id, ExpectedRevision: uint64(len(q.events)),
				Action: "pause", Reason: QuitReason}
			if _, err := e.changeQueueLocked(ctx, change); err != nil {
				return nil, err
			}
		}
		paused = append(paused, session)
	}
	return paused, nil
}

type folderStopKey struct{ client, workspace string }

type TreeStopTargets struct {
	Turns     []RunID  `json:"turns"`
	Processes []string `json:"processes"`
}

func treeStopTargets(e *Engine, root Run) string {
	owners := map[RunID]bool{}
	var targets TreeStopTargets
	for _, a := range e.runs {
		r, _ := a.journal.state()
		if taskRoot(r) != root.ID {
			continue
		}
		owners[r.ID] = true
		if r.State == Running || r.State == NeedsAnswer || r.State == AnswerReady {
			targets.Turns = append(targets.Turns, r.ID)
		}
	}
	for _, proc := range e.Processes.List() {
		if proc.State == processes.Running && owners[RunID(proc.Owner.RunID)] {
			targets.Processes = append(targets.Processes, proc.ID)
		}
	}
	slices.Sort(targets.Turns)
	slices.Sort(targets.Processes)
	data, _ := json.Marshal(targets)
	return string(data)
}

func folderStopping(e *Engine, r Request, origin *taskOrigin) bool {
	if len(e.stopping) == 0 {
		return false
	}
	if origin != nil {
		root, _ := e.runs[taskRoot(origin.parent)].journal.state()
		r = root.Request
	}
	return e.stopping[folderStopKey{r.ClientID, r.Workspace}]
}

func StopFolder(ctx context.Context, e *Engine, q Quit, commit func(func() error) error,
	canRead func(Run) bool, cleanup func(map[RunID]bool, []string, *p.FolderStopResult) error) (p.FolderStopResult, error) {
	result := p.FolderStopResult{Cancelled: []p.TurnID{}, Finished: []p.TurnID{}, PausedQueues: []p.ThreadID{},
		PausedItems: []string{}, PausedGoals: []string{}, Processes: []p.ProcessID{}, EndedProcesses: []p.ProcessID{}}
	key := folderStopKey{q.ClientID, q.Workspace}
	if q.ClientID == "" || !safeID.MatchString(q.RequestID) || !filepath.IsAbs(q.Workspace) || filepath.Clean(q.Workspace) != q.Workspace {
		return result, ErrInvalid
	}
	e.mu.Lock()
	if e.closed || e.stopping[key] {
		e.mu.Unlock()
		return result, ErrConflict
	}
	if err := e.checkWorkspaceAvailableLocked(q.Workspace); err != nil {
		e.mu.Unlock()
		return result, err
	}
	owners := map[RunID]bool{}
	live := map[RunID]*journal{}
	for id, a := range e.runs {
		run, _ := a.journal.state()
		if run.ParentRunID == "" && run.Request.Workspace == q.Workspace && run.Request.ClientID == q.ClientID && canRead(run) {
			owners[id] = true
		}
	}
	for id, a := range e.runs {
		run, _ := a.journal.state()
		if owners[taskRoot(run)] {
			owners[id] = true
			if run.State == Running {
				live[id] = a.journal
			}
		}
	}
	var programs []string
	for _, proc := range e.Processes.List() {
		if proc.State == processes.Running && proc.Owner.Workspace == q.Workspace && owners[RunID(proc.Owner.RunID)] {
			programs = append(programs, proc.ID)
		}
	}
	if e.stopping == nil {
		e.stopping = make(map[folderStopKey]bool)
	}
	e.stopping[key] = true
	err := commit(func() error {
		for id, g := range e.goals {
			spec := g.goal.Spec.Template
			if g.goal.State == GoalActive && spec.Workspace == q.Workspace && spec.ClientID == q.ClientID {
				change := GoalChange{Action: "pause", Reason: QuitReason, ExpectedControl: g.goal.ControlRevision,
					RequestID: quitChangeID(q, "folder-goal", id)}
				if _, err := e.changeGoalLocked(ctx, id, change, GoalRecoveryAccess{}); err != nil {
					return err
				}
				result.PausedGoals = append(result.PausedGoals, id)
			}
		}
		for _, queue := range e.queues {
			if queue.key.Workspace != q.Workspace {
				continue
			}
			head, ok := sessionHeadLocked(e.runs, queue.key)
			if !ok || !owners[head.ID] || !queue.unsettled() {
				continue
			}
			policy := queue.policy
			policy.Paused, policy.Reason = true, QuitReason
			if _, err := queue.setHold("paused: "+QuitReason, &policy); err != nil {
				return err
			}
			if queue.stopDispatch != nil {
				queue.stopDispatch()
			}
			result.PausedQueues = append(result.PausedQueues, p.ThreadID(queue.key.SessionID))
			for _, item := range queue.items {
				if item.State == "waiting" || item.State == "submitting" && e.requests[item.Request.RequestID] == "" {
					result.PausedItems = append(result.PausedItems, item.ID)
				}
			}
		}
		for id := range live {
			if cancel := e.runs[id].cancel; cancel != nil {
				cancel()
			}
			e.Processes.CancelRun(string(id))
		}
		return nil
	})
	if err != nil {
		delete(e.stopping, key)
		e.mu.Unlock()
		return result, err
	}
	e.workers.Add(1)
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		delete(e.stopping, key)
		close(e.runsChanged)
		e.runsChanged = make(chan struct{})
		e.mu.Unlock()
		e.workers.Done()
	}()
	for id, j := range live {
		for {
			run, changed := j.state()
			if run.State == Running {
				<-changed
				continue
			}
			if run.State == Cancelled {
				result.Cancelled = append(result.Cancelled, p.TurnID(id))
			} else {
				result.Finished = append(result.Finished, p.TurnID(id))
			}
			break
		}
	}
	if err := cleanup(owners, programs, &result); err != nil {
		return result, err
	}
	slices.Sort(result.Cancelled)
	slices.Sort(result.Finished)
	slices.Sort(result.PausedGoals)
	slices.Sort(result.PausedQueues)
	slices.Sort(result.PausedItems)
	result.StoppedCount = len(result.Cancelled) + len(result.Processes)
	result.FinishedCount = len(result.Finished) + len(result.EndedProcesses)
	result.PausedCount = len(result.PausedItems) + len(result.PausedGoals)
	return result, nil
}
