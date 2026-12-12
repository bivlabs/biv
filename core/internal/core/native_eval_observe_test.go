//go:build gpt_live

package core_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

type nativeEvalUsage struct {
	RunID    core.RunID     `json:"run_id"`
	Sequence uint64         `json:"sequence"`
	Usage    provider.Usage `json:"usage"`
}

type nativeEvalReply struct {
	RunID core.RunID `json:"run_id"`
	Text  string     `json:"text"`
}

type nativeEvalReport struct {
	Version           int                   `json:"version"`
	Case              string                `json:"case"`
	Phase             string                `json:"phase"`
	Model             string                `json:"model"`
	BrowserExecutable string                `json:"browser_executable,omitempty"`
	CoreDirectory     string                `json:"retained_core_directory,omitempty"`
	Reasoning         provider.Reasoning    `json:"reasoning"`
	PolicySHA256      string                `json:"policy_sha256"`
	DatasetSHA256     map[string]string     `json:"dataset_sha256"`
	StartedAt         time.Time             `json:"started_at"`
	FinishedAt        time.Time             `json:"finished_at"`
	Outcome           string                `json:"outcome"`
	ActualModelCalls  int64                 `json:"provider_complete_invocations"`
	SeedModelCalls    int64                 `json:"seed_complete_invocations"`
	SeedRun           core.RunID            `json:"seed_run,omitempty"`
	Activity          core.GoalActivity     `json:"observed_activity"`
	Usage             []nativeEvalUsage     `json:"reported_usage"`
	Replies           []nativeEvalReply     `json:"final_replies"`
	Grade             nativeEvalGradeReport `json:"external_checks"`
}

func nativeEvalWaitRun(t *testing.T, ctx context.Context, engine *core.Engine, id core.RunID) core.Run {
	t.Helper()
	for {
		run, _, changed, err := engine.Snapshot(id, 0)
		if err != nil {
			t.Fatal(err)
		}
		if run.State != core.Running {
			return run
		}
		select {
		case <-changed:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
}

func nativeEvalWaitGoal(t *testing.T, ctx context.Context, engine *core.Engine, id string) (core.GoalActivity, string) {
	t.Helper()
	var observed core.GoalActivity
	outcome := "evaluation_deadline"
	for ctx.Err() == nil {
		_, goalChanged, err := engine.GoalEvents(ctx, id, 0)
		if err != nil {
			t.Fatal(err)
		}
		waits := []reflect.SelectCase{
			{Dir: reflect.SelectRecv, Chan: reflect.ValueOf(ctx.Done())},
			{Dir: reflect.SelectRecv, Chan: reflect.ValueOf(goalChanged)},
		}
		for _, run := range engine.List() {
			if run.Request.Goal == nil || run.Request.Goal.ID != id || run.State != core.Running {
				continue
			}
			_, _, changed, err := engine.Snapshot(run.ID, 0)
			if err != nil {
				t.Fatal(err)
			}
			waits = append(waits, reflect.SelectCase{Dir: reflect.SelectRecv, Chan: reflect.ValueOf(changed)})
		}
		observed, err = engine.GoalActivity(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if observed.Goal.State != core.GoalActive {
			outcome = string(observed.Goal.State)
			break
		}
		if len(observed.PendingDecisions) != 0 {
			outcome = "waiting_" + observed.PendingDecisions[0].Kind
			break
		}
		reflect.Select(waits)
	}
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	if observed.Goal.State != core.GoalComplete {
		goal, err := engine.Goal(cleanup, id)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := engine.ChangeGoal(cleanup, id, core.GoalChange{RequestID: "evaluation-stop",
			ExpectedControl: goal.ControlRevision, Action: "stop", Reason: outcome}); err != nil {
			t.Fatal(err)
		}
	}
	for _, run := range engine.List() {
		if run.Request.Goal != nil && run.Request.Goal.ID == id {
			nativeEvalWaitRun(t, cleanup, engine, run.ID)
		}
	}
	return observed, outcome
}

func nativeEvalObservations(t *testing.T, engine *core.Engine) ([]nativeEvalUsage, []nativeEvalReply) {
	t.Helper()
	usage, replies := []nativeEvalUsage{}, []nativeEvalReply{}
	for _, run := range engine.List() {
		_, events, _, err := engine.Snapshot(run.ID, 0)
		if err != nil {
			t.Error(err)
			continue
		}
		reply := ""
		for _, event := range events {
			if event.Usage != nil {
				usage = append(usage, nativeEvalUsage{RunID: run.ID, Sequence: event.Sequence, Usage: *event.Usage})
			}
			if event.Message != nil && event.Message.Role == provider.Assistant && len(event.Message.ToolCalls) == 0 {
				reply = event.Message.Content
			}
		}
		if reply != "" {
			replies = append(replies, nativeEvalReply{RunID: run.ID, Text: reply})
		}
	}
	return usage, replies
}

func nativeEvalJSON(path string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, writeErr := file.Write(append(data, '\n'))
	return errors.Join(writeErr, file.Sync(), file.Close())
}
