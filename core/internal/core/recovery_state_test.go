package core

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/drafts"
	"github.com/bivlabs/biv/core/internal/processes"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/store/recordlog"
)

func quarantineEngine(t *testing.T) *Engine {
	t.Helper()
	return &Engine{ctx: t.Context(), config: Config{Directory: t.TempDir()},
		runs: make(map[RunID]*activeRun), requests: make(map[string]RunID),
		graphs: make(map[string]*graphRun), queues: make(map[string]*followQueue),
		goals: make(map[string]*goalJournal)}
}

func quarantineRun(t *testing.T, e *Engine, id RunID, workspace string) Run {
	t.Helper()
	request := Request{RequestID: string(id) + "-request", Workspace: workspace,
		Provider: provider.OpenAI, Auth: provider.OAuth, Model: "fixture",
		Mode: "work", Prompt: "recorded only", MaxTurns: 1, MaxTokens: 16, Timeout: 10}
	run := Run{ID: id, SessionID: SessionID(id), SessionIndex: 1, State: Completed, Request: request}
	j, err := openJournal(filepath.Join(e.config.Directory, string(id)+".jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := j.close(); err != nil {
			t.Error(err)
		}
	})
	if err := j.append(Event{Kind: "state", Run: &run}); err != nil {
		t.Fatal(err)
	}
	e.runs[id] = &activeRun{journal: j, ctx: t.Context()}
	e.requests[request.RequestID] = id
	run, _ = j.state()
	return run
}

func quarantineReleases(t *testing.T, e *Engine) {
	t.Helper()
	registry, err := openReleases(e.config.Directory)
	if err != nil {
		t.Fatal(err)
	}
	e.recovery.registry = registry
	t.Cleanup(func() {
		if err := registry.close(); err != nil {
			t.Error(err)
		}
	})
}

func TestQuarantineRecoveryReservationsAndWorkspaceOverlap(t *testing.T) {
	e := quarantineEngine(t)
	workspace, unrelated := t.TempDir(), t.TempDir()
	e.noteProblem(recordlog.Problem{Kind: "run", ID: "run", RequestID: "run-request",
		File: "runs/run.jsonl", Code: "invalid_json", Sequence: 2,
		Attributed: true, Workspace: workspace})
	e.noteProblem(recordlog.Problem{Kind: "process", ID: "process", RequestID: "process-request",
		OwnerRunID: "owner", Attributed: true, Workspace: workspace})
	if !e.quarantinedRunLocked("run") || !e.quarantinedRequestLocked("run-request") ||
		e.quarantinedRunLocked("owner") || e.quarantinedRequestLocked("process-request") {
		t.Fatal("quarantine lost run reservations or mixed process and run namespaces")
	}
	nested := filepath.Join(workspace, "nested")
	if err := os.Mkdir(nested, 0700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(workspace, alias); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{workspace, nested, alias} {
		if err := e.checkWorkspaceAvailableLocked(path); !errors.Is(err, ErrQuarantined) {
			t.Fatalf("overlapping workspace bypassed its hold: %s: %v", path, err)
		}
	}
	if err := e.checkWorkspaceAvailableLocked(unrelated); err != nil {
		t.Fatalf("unrelated workspace held: %v", err)
	}
	report := e.Recovery()
	if len(report) != 2 || report[0].Kind != "process" || report[1].Kind != "run" {
		t.Fatalf("diagnostics are not stably sorted: %+v", report)
	}
	report[0].Workspace = "changed by caller"
	if e.Recovery()[0].Workspace != workspace {
		t.Fatal("diagnostic slice aliases recovery state")
	}
	e.noteProblem(recordlog.Problem{Kind: "run", ID: "opaque", Code: "admission_missing"})
	if err := e.checkWorkspaceAvailableLocked(unrelated); !errors.Is(err, ErrQuarantined) {
		t.Fatalf("opaque admission was treated as unrelated: %v", err)
	}
	quarantineReleases(t, e)
	original := []byte("{\"sequence\":1}\n{\"broken\":\n")
	if err := os.MkdirAll(filepath.Join(e.config.Directory, "runs"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.config.Directory, "runs", "run.jsonl"), original, 0600); err != nil {
		t.Fatal(err)
	}
	holds := e.WorkspaceHolds(workspace)
	kinds := map[string]bool{}
	for _, hold := range holds.Holds {
		kinds[hold.Kind+":"+hold.ID] = true
	}
	if !holds.Held || !holds.ServiceWide || len(holds.Holds) != 2 || !kinds["run:run"] || !kinds["process:process"] {
		t.Fatalf("holds hid an attributed record or named the unattributed one: %+v", holds)
	}
	owner := &OwnerInput{}
	release := RecoveryReleaseRequest{RequestID: "release", Workspace: workspace, Kind: "run", ID: "run", OwnerInput: owner}
	var refusal *RecoveryReleaseError
	for code, bad := range map[string]RecoveryReleaseRequest{
		"recovery_operator_only": {RequestID: "opaque", Workspace: unrelated, Kind: "run", ID: "opaque", OwnerInput: owner},
		"not_found":              {RequestID: "unknown", Workspace: workspace, Kind: "run", ID: "unknown", OwnerInput: owner},
	} {
		if _, err := e.ReleaseRecovery(bad, "owner"); !errors.As(err, &refusal) || refusal.Code != code {
			t.Fatalf("%s release was not refused with %s: %v", bad.ID, code, err)
		}
	}
	for _, bad := range []RecoveryReleaseRequest{
		{RequestID: "elsewhere", Workspace: unrelated, Kind: "run", ID: "run", OwnerInput: owner},
		{RequestID: "unmarked", Workspace: workspace, Kind: "run", ID: "run"},
	} {
		if _, err := e.ReleaseRecovery(bad, "owner"); !errors.Is(err, ErrInvalid) {
			t.Fatalf("%s release was accepted: %v", bad.RequestID, err)
		}
	}
	result, err := e.ReleaseRecovery(release, "owner")
	sum := sha256.Sum256(original)
	if err != nil || !result.Held || result.Release.File != "runs/run.jsonl" || result.Release.SHA256 != hex.EncodeToString(sum[:]) ||
		result.Release.Bytes != int64(len(original)) || result.Release.RunRequestID != "run-request" {
		t.Fatalf("release receipt is wrong or claimed the workspace free: %+v %v", result, err)
	}
	moved, err := os.ReadFile(filepath.Join(e.config.Directory, result.Release.Preserved))
	if err != nil || !bytes.Equal(moved, original) {
		t.Fatalf("released record was not preserved byte for byte: %v", err)
	}
	if _, err := os.Stat(filepath.Join(e.config.Directory, "runs", "run.jsonl")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("released record stayed where loaders read it: %v", err)
	}
	if !e.quarantinedRunLocked("run") || !e.quarantinedRequestLocked("run-request") {
		t.Fatal("release freed the damaged run's identities")
	}
	if err := e.checkWorkspaceAvailableLocked(nested); !errors.Is(err, ErrQuarantined) {
		t.Fatalf("release lifted the overlapping process hold: %v", err)
	}
	if holds := e.WorkspaceHolds(workspace); len(holds.Holds) != 1 || holds.Holds[0].Kind != "process" || holds.Released != 1 {
		t.Fatalf("holds kept the released record or lost the other: %+v", holds)
	}
	if again, err := e.ReleaseRecovery(release, "owner"); err != nil || again.Release != result.Release {
		t.Fatalf("repeated release request was not answered with its receipt: %v", err)
	}
	second := release
	second.RequestID = "second"
	if _, err := e.ReleaseRecovery(second, "owner"); !errors.As(err, &refusal) || refusal.Code != "already_released" ||
		refusal.Release == nil || *refusal.Release != result.Release {
		t.Fatalf("second release of one record was not refused with its receipt: %v", err)
	}
	conflict := release
	conflict.Kind, conflict.ID = "process", "process"
	if _, err := e.ReleaseRecovery(conflict, "owner"); !errors.As(err, &refusal) || refusal.Code != "request_conflict" {
		t.Fatalf("reused release request ID was accepted for another record: %v", err)
	}
	if records := e.Releases(); len(records) != 1 || records[0].RecoveryRelease != result.Release {
		t.Fatalf("release registry lost or repeated the record: %+v", records)
	}
}

func TestReleaseJournalsBeforeItMovesTheFile(t *testing.T) {
	e := quarantineEngine(t)
	quarantineReleases(t, e)
	workspace := t.TempDir()
	e.noteProblem(recordlog.Problem{Kind: "run", ID: "run", File: "runs/run.jsonl", Attributed: true, Workspace: workspace})
	original := []byte("{\"broken\":\n")
	path := filepath.Join(e.config.Directory, "runs", "run.jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, original, 0600); err != nil {
		t.Fatal(err)
	}
	blocker := filepath.Join(e.config.Directory, "recovery", "preserved", "runs")
	if err := os.MkdirAll(filepath.Dir(blocker), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(blocker, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := e.ReleaseRecovery(RecoveryReleaseRequest{RequestID: "release", Workspace: workspace, Kind: "run", ID: "run",
		OwnerInput: &OwnerInput{}}, "owner"); err == nil {
		t.Fatal("a failed move was reported as a release")
	}
	if records := e.Releases(); len(records) != 1 {
		t.Fatalf("the release was not journaled before its move: %+v", records)
	}
	if err := os.Remove(blocker); err != nil {
		t.Fatal(err)
	}
	registry, err := openReleases(e.config.Directory)
	if err != nil {
		t.Fatalf("startup could not finish the interrupted move: %v", err)
	}
	t.Cleanup(func() {
		if err := registry.close(); err != nil {
			t.Error(err)
		}
	})
	moved, err := os.ReadFile(filepath.Join(e.config.Directory, "recovery", "preserved", "runs", "run.jsonl"))
	if _, statErr := os.Stat(path); err != nil || !bytes.Equal(moved, original) || !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("startup did not finish the journaled move: %v %v", err, statErr)
	}
}

func TestQuarantineAdmissionsKeepIntactRetriesWithoutStartingWork(t *testing.T) {
	for _, opaque := range []bool{false, true} {
		t.Run(map[bool]string{false: "attributed", true: "opaque"}[opaque], func(t *testing.T) {
			e := quarantineEngine(t)
			workspace := t.TempDir()
			run := quarantineRun(t, e, "intact", workspace)
			e.noteProblem(recordlog.Problem{Kind: "run", ID: "broken", RequestID: "reserved",
				Attributed: !opaque, Workspace: workspace})
			if retry, err := e.Submit(t.Context(), run.Request); err != nil || retry.ID != run.ID {
				t.Fatalf("proven intact retry became new execution or unavailable: %+v %v", retry, err)
			}
			input := run.Request
			input.RequestID = "new"
			if opaque {
				input.Workspace = t.TempDir()
			}
			task := TaskRequest{RequestID: "child", Prompt: "must not execute"}
			checks := []struct {
				name string
				call func() error
			}{
				{"submit", func() error { _, err := e.Submit(t.Context(), input); return err }},
				{"task", func() error { _, err := e.Delegate(t.Context(), run.ID, task); return err }},
				{"team", func() error {
					_, err := e.DelegateTeam(t.Context(), run.ID, TeamRequest{RequestID: "team", Tasks: []TaskRequest{task}})
					return err
				}},
				{"graph", func() error {
					_, err := e.SubmitGraph(t.Context(), run.ID, GraphRequest{RequestID: "graph", Nodes: []GraphNode{{Task: task}}})
					return err
				}},
				{"invalid graph", func() error {
					_, err := e.SubmitGraph(t.Context(), run.ID, GraphRequest{RequestID: "invalid-graph"})
					return err
				}},
				{"process", func() error {
					_, err := e.StartProcess(t.Context(), run.ID, processes.Start{RequestID: "process", Argv: []string{"must-not-execute"}, Timeout: 1})
					return err
				}},
				{"editor", func() error {
					_, err := e.StartEditor(t.Context(), EditorRequest{Key: drafts.Key{Workspace: workspace},
						RequestID: "editor", Argv: []string{"must-not-execute"}, Cols: 80, Rows: 24, Timeout: 1})
					return err
				}},
				{"review", func() error {
					_, err := e.Review(t.Context(), run.ID, ReviewRequest{RequestID: "review"})
					return err
				}},
				{"accept", func() error {
					_, err := e.Accept(t.Context(), run.ID, AcceptanceRequest{RequestID: "accept", ReviewSequence: 1})
					return err
				}},
				{"effect", func() error { return e.checkEffectLocked(run) }},
				{"history", func() error { _, err := historyEventsLocked(e.runs, &e.recovery, run); return err }},
				{"tasks view", func() error { _, err := e.Tasks(run.ID); return err }},
				{"task result", func() error { _, err := e.TaskStatus(t.Context(), run.ID, run.ID, false); return err }},
				{"graphs view", func() error { _, err := e.Graphs(run.ID); return err }},
			}
			for _, check := range checks {
				t.Run(check.name, func(t *testing.T) {
					if err := check.call(); !errors.Is(err, ErrQuarantined) {
						t.Fatalf("held operation returned %v", err)
					}
				})
			}
			if len(e.runs) != 1 {
				t.Fatal("held admission created a usable run")
			}
			_, events, _, err := e.Snapshot(run.ID, 0)
			if err != nil || len(events) != 1 {
				t.Fatalf("held admission changed original evidence: %d %v", len(events), err)
			}
			entries, err := os.ReadDir(e.config.Directory)
			if err != nil || len(entries) != 1 {
				t.Fatalf("held admission created files: %+v %v", entries, err)
			}
		})
	}
}

func TestQuarantineReservedRequestAndSourceCannotMoveWorkspaces(t *testing.T) {
	e := quarantineEngine(t)
	healthy := quarantineRun(t, e, "healthy", t.TempDir())
	e.noteProblem(recordlog.Problem{Kind: "run", ID: "broken", RequestID: "reserved",
		Attributed: true, Workspace: t.TempDir()})
	input := healthy.Request
	input.RequestID = "reserved"
	if _, err := e.Submit(t.Context(), input); !errors.Is(err, ErrQuarantined) {
		t.Fatalf("reserved request ID became fresh admission: %v", err)
	}
	input.RequestID = "source"
	input.SourceRunID, input.SourceSequence = "broken", 1
	if _, err := e.Submit(t.Context(), input); !errors.Is(err, ErrQuarantined) {
		t.Fatalf("quarantined source became absent or fresh: %v", err)
	}
}

func TestQuarantineIntactSourceAndReviewRetriesUseOriginalReceipts(t *testing.T) {
	e := quarantineEngine(t)
	base := quarantineRun(t, e, "base", t.TempDir())
	run := base
	run.ID, run.SessionID, run.Request.RequestID = "reader", "reader", "reader-request"
	run.Request.SourceRunID, run.Request.SourceSequence = "broken", 1
	j, err := openJournal(filepath.Join(e.config.Directory, "reader.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := j.close(); err != nil {
			t.Error(err)
		}
	})
	if err := j.append(Event{Kind: "state", Run: &run}); err != nil {
		t.Fatal(err)
	}
	e.runs[run.ID], e.requests[run.Request.RequestID] = &activeRun{journal: j}, run.ID
	if err := j.append(Event{Kind: "review_created", Review: &ReviewRecord{RequestID: "review"}}); err != nil {
		t.Fatal(err)
	}
	if err := j.append(Event{Kind: "acceptance_recorded", Acceptance: &AcceptanceRecord{
		RequestID: "accept", ReviewSequence: 2, Source: "local_api", HumanIdentity: "unverified",
	}}); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(j.file.Name())
	if err != nil {
		t.Fatal(err)
	}
	e.noteProblem(recordlog.Problem{Kind: "run", ID: "broken", Attributed: true, Workspace: run.Request.Workspace})
	if retry, err := e.Submit(t.Context(), run.Request); err != nil || retry.ID != run.ID {
		t.Fatalf("proven source retry rechecked unavailable execution history: %+v %v", retry, err)
	}
	if receipt, err := e.Review(t.Context(), run.ID, ReviewRequest{RequestID: "review"}); err != nil || receipt.Sequence != 2 {
		t.Fatalf("review retry did not return original receipt: %+v %v", receipt, err)
	}
	if receipt, err := e.Accept(t.Context(), run.ID, AcceptanceRequest{RequestID: "accept", ReviewSequence: 2}); err != nil || receipt.Sequence != 3 {
		t.Fatalf("acceptance retry did not return original receipt: %+v %v", receipt, err)
	}
	after, err := os.ReadFile(j.file.Name())
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("receipt retries wrote new work: %v", err)
	}
}

func TestQuarantineGraphRecoverySkipsOnlyHeldWorkspace(t *testing.T) {
	for _, mode := range []string{"unexplained", "quarantined", "released"} {
		t.Run(mode, func(t *testing.T) {
			held := mode == "quarantined"
			e := quarantineEngine(t)
			run := quarantineRun(t, e, "parent", t.TempDir())
			j := e.runs[run.ID].journal
			graph := GraphView{ID: "graph", ParentRunID: run.ID, RootRunID: run.ID,
				Nodes: []GraphNodeView{{ID: "child", RunID: "missing", TaskRequestID: "task"}}}
			if err := j.append(Event{Kind: "graph_submitted", Graph: &graph}); err != nil {
				t.Fatal(err)
			}
			before, err := os.ReadFile(j.file.Name())
			if err != nil {
				t.Fatal(err)
			}
			problem := recordlog.Problem{Kind: "run", ID: "missing", Attributed: true, Workspace: run.Request.Workspace}
			if held {
				e.noteProblem(problem)
			}
			if mode == "released" {
				e.reserveReleased(problem)
			}
			err = e.recoverGraphsLocked()
			if mode == "released" {
				if err != nil || len(e.graphs) != 0 {
					t.Fatalf("a released node stopped recovery or loaded its graph: %v", err)
				}
			} else if held {
				if err != nil || len(e.graphs) != 0 {
					t.Fatalf("held graph reconstructed missing children: %v", err)
				}
				if _, err := e.Graph(t.Context(), run.ID, graph.ID); !errors.Is(err, ErrQuarantined) {
					t.Fatalf("held graph appeared absent or complete: %v", err)
				}
			} else if !errors.Is(err, ErrInvalid) {
				t.Fatalf("unexplained missing child stopped failing closed: %v", err)
			}
			after, err := os.ReadFile(j.file.Name())
			if err != nil || !bytes.Equal(before, after) {
				t.Fatalf("recovery synthesized progress: %v", err)
			}
		})
	}
}

func TestQuarantineQueueRecoveryNeverResetsUnknownAdmission(t *testing.T) {
	for _, mode := range []string{"attributed", "opaque", "released"} {
		t.Run(mode, func(t *testing.T) {
			e := quarantineEngine(t)
			key := QueueKey{Workspace: t.TempDir(), SessionID: "session"}
			request := Request{RequestID: "queued", SessionID: key.SessionID, Workspace: key.Workspace,
				Provider: provider.OpenAI, Auth: provider.OAuth, Model: "fixture",
				Mode: "plan", Prompt: "frozen", MaxTurns: 1, MaxTokens: 16, Timeout: 10}
			directory := filepath.Join(e.config.Directory, "queues")
			if err := os.Mkdir(directory, 0700); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(directory, queueName(key)+".jsonl")
			q, err := openQueue(path, key)
			if err != nil {
				t.Fatal(err)
			}
			change := QueueChange{QueueKey: key, RequestID: "enqueue", Action: "add", AfterRunID: "missing", Request: &request}
			if _, err := q.append(QueueEvent{Kind: "change", Change: &change, Policy: &QueuePolicy{AfterRunID: "missing"}}); err != nil {
				t.Fatal(err)
			}
			if _, err := q.append(QueueEvent{Kind: "progress", Progress: &QueueProgress{ItemID: request.RequestID, State: "submitting"}}); err != nil {
				t.Fatal(err)
			}
			if err := q.file.Close(); err != nil {
				t.Fatal(err)
			}
			before, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			problem := recordlog.Problem{Kind: "run", ID: "missing", RequestID: request.RequestID,
				SessionID: string(key.SessionID), Attributed: mode != "opaque", Workspace: key.Workspace}
			if mode == "released" {
				e.reserveReleased(problem)
			} else {
				e.noteProblem(problem)
			}
			if err := e.loadQueues(); err != nil {
				t.Fatal(err)
			}
			q = e.queues[queueName(key)]
			t.Cleanup(func() {
				if err := q.file.Close(); err != nil {
					t.Error(err)
				}
			})
			if mode == "released" && !strings.Contains(q.problem, "damaged run missing") {
				t.Fatalf("queue of a damaged session was not marked: %q", q.problem)
			}
			e.startQueueLocked(q)
			if q.worker {
				t.Fatal("held queue started a worker")
			}
			if _, changed, err := e.advanceQueueLocked(q); !errors.Is(err, ErrQuarantined) || changed {
				t.Fatalf("unknown admission reset or advanced: %v %v", changed, err)
			}
			if _, _, _, err := e.Queue(key, 0); mode != "released" && !errors.Is(err, ErrQuarantined) {
				t.Fatalf("held queue returned an invented session head: %v", err)
			}
			after, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(before, after) || q.items[request.RequestID].State != "submitting" {
				t.Fatalf("held queue rewrote its frozen admission: %v", err)
			}
		})
	}
}

func TestQuarantineGoalRecoveryKeepsFrozenOperationAndBudget(t *testing.T) {
	original := goalJournalFixture(t)
	next, err := original.snapshot()
	if err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(GoalAcceptOperation{RunID: "missing", ContinueToFinish: true})
	if err != nil {
		t.Fatal(err)
	}
	next.Operation = &GoalOperation{ID: "frozen", RequestID: "accept", Kind: "accept", Payload: payload, RunID: "missing"}
	if _, err := original.append(GoalEvent{Kind: "decision", Goal: &next}); err != nil {
		t.Fatal(err)
	}
	e := quarantineEngine(t)
	directory := filepath.Join(e.config.Directory, "goals")
	if err := os.Mkdir(directory, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(directory, next.ID+".jsonl")
	before, err := os.ReadFile(original.file.Name())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, before, 0600); err != nil {
		t.Fatal(err)
	}
	e.noteProblem(recordlog.Problem{Kind: "run", ID: "missing", Attributed: true, Workspace: next.Spec.Template.Workspace})
	if err := e.loadGoals(); err != nil {
		t.Fatalf("held dependency failed global goal recovery: %v", err)
	}
	j := e.goals[next.ID]
	t.Cleanup(func() {
		if err := j.file.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := e.StartGoals(filepath.Join(e.config.Directory, "core.sock")); err != nil || j.worker {
		t.Fatalf("held goal dispatched: %v", err)
	}
	for _, kind := range []string{"submit", "reflect", "accept"} {
		frozen := next
		op := *next.Operation
		op.Kind = kind
		frozen.Operation = &op
		if _, _, err := e.performGoalOperation(frozen); !errors.Is(err, ErrQuarantined) {
			t.Fatalf("frozen %s operation bypassed hold: %v", kind, err)
		}
	}
	if _, err := e.Goal(t.Context(), next.ID); !errors.Is(err, ErrQuarantined) {
		t.Fatalf("held goal status claimed availability: %v", err)
	}
	if _, err := e.GoalActivity(t.Context(), next.ID); !errors.Is(err, ErrQuarantined) {
		t.Fatalf("held goal activity claimed completeness: %v", err)
	}
	if _, err := e.ChangeGoal(t.Context(), next.ID, GoalChange{RequestID: "resume", Action: "resume", ExpectedControl: next.ControlRevision}); !errors.Is(err, ErrQuarantined) {
		t.Fatalf("operator resume bypassed startup hold: %v", err)
	}
	healthySource := goalJournalFixture(t)
	healthy, err := healthySource.snapshot()
	if err != nil {
		t.Fatal(err)
	}
	healthy.ID = "healthy"
	healthyJournal, err := openGoalJournal(filepath.Join(e.config.Directory, "healthy.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := healthyJournal.file.Close(); err != nil {
			t.Error(err)
		}
	})
	if _, err := healthyJournal.append(GoalEvent{Kind: "admitted", Goal: &healthy, Actor: "local_api", Human: "unverified"}); err != nil {
		t.Fatal(err)
	}
	e.goals[healthy.ID] = healthyJournal
	if goals, err := e.Goals(t.Context(), ""); err != nil || len(goals) != 1 || goals[0].ID != healthy.ID {
		t.Fatalf("held goal broke collection opening: %+v %v", goals, err)
	}
	events, _, err := e.GoalEvents(t.Context(), next.ID, 0)
	if err != nil || len(events) != 2 || j.goal.Operation == nil || j.goal.Usage != next.Usage {
		t.Fatalf("held goal lost original operation or reservations: %v", err)
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("held goal recovery wrote a synthetic outcome: %v", err)
	}
	quarantineReleases(t, e)
	holds := e.WorkspaceHolds(next.Spec.Template.Workspace)
	if len(holds.Holds) != 1 || len(holds.Holds[0].BlockedBy) != 1 {
		t.Fatalf("held goal was not named as a dependent: %+v", holds)
	}
	dependent := holds.Holds[0].BlockedBy[0]
	if dependent.Kind != "goal" || dependent.ID != next.ID || dependent.Action != "stop" ||
		dependent.Revision != next.ControlRevision || dependent.Label != "Keep the original goal" {
		t.Fatalf("goal dependent lost its action, revision or label: %+v", dependent)
	}
	if _, err := e.GoalForControl(t.Context(), next.ID); err != nil {
		t.Fatalf("control authorization could not read the held goal: %v", err)
	}
	stopped, err := e.ChangeGoal(t.Context(), next.ID, GoalChange{RequestID: "stop", Action: "stop",
		ExpectedControl: dependent.Revision, Reason: "its run is a damaged record"})
	if err != nil || stopped.Goal == nil || stopped.Goal.State != GoalStopped {
		t.Fatalf("stop did not end the held goal: %v", err)
	}
	if holds := e.WorkspaceHolds(next.Spec.Template.Workspace); len(holds.Holds[0].BlockedBy) != 0 {
		t.Fatalf("stopped goal still blocks the release: %+v", holds)
	}
	if _, err := e.Goal(t.Context(), next.ID); !errors.Is(err, ErrQuarantined) {
		t.Fatalf("stop opened the held goal for reading: %v", err)
	}
}

func TestReleasedRecordKeepsGoalOperationsAsRecorded(t *testing.T) {
	for _, kind := range []string{"accept", "remember"} {
		t.Run(kind, func(t *testing.T) {
			original := goalJournalFixture(t)
			next, err := original.snapshot()
			if err != nil {
				t.Fatal(err)
			}
			var payload []byte
			if kind == "accept" {
				payload, err = json.Marshal(GoalAcceptOperation{RunID: "missing", ContinueToFinish: true})
			} else {
				payload, err = json.Marshal(GoalRememberOperation{ReflectionRunID: "missing"})
				next.Memory = &GoalMemoryReport{State: "reflecting", ReflectionRunID: "missing"}
			}
			if err != nil {
				t.Fatal(err)
			}
			next.Operation = &GoalOperation{ID: "frozen", RequestID: kind, Kind: kind, Payload: payload}
			if _, err := original.append(GoalEvent{Kind: "decision", Goal: &next}); err != nil {
				t.Fatal(err)
			}
			e := quarantineEngine(t)
			directory := filepath.Join(e.config.Directory, "goals")
			if err := os.Mkdir(directory, 0700); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(directory, next.ID+".jsonl")
			before, err := os.ReadFile(original.file.Name())
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, before, 0600); err != nil {
				t.Fatal(err)
			}
			e.reserveReleased(recordlog.Problem{Kind: "run", ID: "missing", Attributed: true, Workspace: next.Spec.Template.Workspace})
			if err := e.loadGoals(); err != nil {
				t.Fatalf("a released record stopped goal recovery: %v", err)
			}
			j := e.goals[next.ID]
			t.Cleanup(func() {
				if err := j.file.Close(); err != nil {
					t.Error(err)
				}
			})
			after, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(before, after) || j.goal.Operation == nil || j.goal.Operation.ID != "frozen" {
				t.Fatalf("goal recovery changed an operation on a released record: %v", err)
			}
		})
	}
}

func TestQuarantineDoesNotSuppressCorruptOrchestrationMetadata(t *testing.T) {
	for _, kind := range []string{"goal", "queue"} {
		t.Run(kind, func(t *testing.T) {
			e := quarantineEngine(t)
			e.noteProblem(recordlog.Problem{Kind: "run", ID: "opaque"})
			directory := filepath.Join(e.config.Directory, kind+"s")
			if err := os.Mkdir(directory, 0700); err != nil {
				t.Fatal(err)
			}
			id := "goal"
			if kind == "queue" {
				id = queueName(QueueKey{Workspace: t.TempDir(), SessionID: "session"})
			}
			path := filepath.Join(directory, id+".jsonl")
			before := []byte("{invalid}\n")
			if err := os.WriteFile(path, before, 0600); err != nil {
				t.Fatal(err)
			}
			var err error
			if kind == "goal" {
				err = e.loadGoals()
			} else {
				err = e.loadQueues()
			}
			if err == nil || !strings.Contains(err.Error(), kind+" orchestration metadata") {
				t.Fatalf("corrupt %s metadata did not fail contextually: %v", kind, err)
			}
			after, readErr := os.ReadFile(path)
			if readErr != nil || !bytes.Equal(before, after) {
				t.Fatalf("corrupt orchestration metadata changed: %v", readErr)
			}
		})
	}
}
