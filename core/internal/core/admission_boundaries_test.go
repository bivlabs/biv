package core

import (
	"errors"
	"os"
	"testing"
	"time"
)

func TestAdmissionProgressUnreadableHistoryDoesNotRecordAnotherRejection(t *testing.T) {
	e := quarantineEngine(t)
	first := quarantineRun(t, e, "prior", t.TempDir())
	j := e.runs[first.ID].journal
	first.State, first.Request.MaxTasks = Running, 1
	if err := j.append(Event{Kind: "state", Run: &first}); err != nil {
		t.Fatal(err)
	}
	task := TaskRequest{RequestID: "denied", Prompt: "no grant", AllowExec: true, MaxTurns: 1, Timeout: 1}
	if _, err := e.Delegate(t.Context(), first.ID, task); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	first.State = Completed
	if err := j.append(Event{Kind: "state", Run: &first}); err != nil {
		t.Fatal(err)
	}
	second := quarantineRun(t, e, "next", first.Request.Workspace)
	second.State, second.SessionID, second.SessionIndex, second.Request.MaxTasks = Running, first.SessionID, 2, 1
	current := e.runs[second.ID].journal
	if err := current.append(Event{Kind: "state", Run: &second}); err != nil {
		t.Fatal(err)
	}
	before, _ := current.state()
	if err := os.Truncate(j.file.Name(), 0); err != nil {
		t.Fatal(err)
	}
	_, err := e.Delegate(t.Context(), second.ID, task)
	after, _ := current.state()
	if err == nil || errors.Is(err, errAdmissionNoProgress) || after.Sequence != before.Sequence {
		t.Fatalf("history read failure became progress: %d -> %d: %v", before.Sequence, after.Sequence, err)
	}
}

func TestAdmissionProgressOnlyOwnedAppliedDirectionResets(t *testing.T) {
	for _, sender := range []string{"child", "unmarked", "user"} {
		t.Run(sender, func(t *testing.T) {
			e := quarantineEngine(t)
			run := quarantineRun(t, e, "parent", t.TempDir())
			j := e.runs[run.ID].journal
			run.State, run.Request.MaxTasks = Running, 1
			if err := j.append(Event{Kind: "state", Run: &run}); err != nil {
				t.Fatal(err)
			}
			reject := func(id string) error {
				_, err := e.Delegate(t.Context(), run.ID, TaskRequest{RequestID: id, Prompt: id, AllowExec: true, MaxTurns: 1, Timeout: 1})
				return err
			}
			for _, id := range []string{"one", "two"} {
				if err := reject(id); !errors.Is(err, ErrInvalid) || errors.Is(err, errAdmissionNoProgress) {
					t.Fatalf("lost correction allowance: %v", err)
				}
			}
			ins := Instruction{RequestID: "correction", Text: "Try the same call again."}
			var message *TaskMessage
			switch sender {
			case "child":
				message = &TaskMessage{From: "child", To: run.ID, Text: ins.Text}
			case "user":
				ins.OwnerInput = &OwnerInput{}
			}
			if _, err := j.enqueueInstruction(ins, message); err != nil {
				t.Fatal(err)
			}
			if _, err := j.applyInstructions(t.Context()); err != nil {
				t.Fatal(err)
			}
			if err := reject("three"); !errors.Is(err, ErrInvalid) || errors.Is(err, errAdmissionNoProgress) != (sender != "user") {
				t.Fatalf("incorrect reset for %s: %v", sender, err)
			}
		})
	}
}

func TestDeniedGoalAdmissionCannotAppendProgress(t *testing.T) {
	e := quarantineEngine(t)
	run := quarantineRun(t, e, "parent", t.TempDir())
	j := e.runs[run.ID].journal
	run.State, run.Request.Goal = Running, &GoalReference{ID: "held"}
	e.goals["held"] = &goalJournal{goal: Goal{ID: "held", State: GoalPaused, Limits: GoalLimits{Deadline: time.Now().Add(time.Hour)}}}
	if err := j.append(Event{Kind: "state", Run: &run}); err != nil {
		t.Fatal(err)
	}
	before, _ := j.state()
	task := TaskRequest{RequestID: "new", Prompt: "new"}
	_, taskErr := e.Delegate(t.Context(), run.ID, task)
	_, teamErr := e.DelegateTeam(t.Context(), run.ID, TeamRequest{RequestID: "new", Tasks: []TaskRequest{task}})
	_, graphErr := e.SubmitGraph(t.Context(), run.ID, GraphRequest{RequestID: "new"})
	after, _ := j.state()
	if !errors.Is(taskErr, ErrConflict) || !errors.Is(teamErr, ErrConflict) || !errors.Is(graphErr, ErrConflict) ||
		after.Sequence != before.Sequence || len(e.runs) != 1 {
		t.Fatalf("held goal changed protected history: %d -> %d; %v %v %v", before.Sequence, after.Sequence, taskErr, teamErr, graphErr)
	}
}
