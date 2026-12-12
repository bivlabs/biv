package core_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func runEvent(t *testing.T, engine *core.Engine, id core.RunID, match func(core.Event) bool) core.Event {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for {
		_, events, changed, err := engine.Snapshot(id, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, event := range events {
			if match(event) {
				return event
			}
		}
		select {
		case <-ctx.Done():
			t.Fatal("expected run event did not arrive")
		case <-changed:
		}
	}
}

func TestTeamToolDeliversAttributedPeerInputAndSettlesAfterResults(t *testing.T) {
	input := request(t)
	input.Prompt, input.Mode, input.MaxTurns, input.MaxTasks, input.TaskTurns = "coordinator", "plan", 3, 2, 4
	group := core.TeamRequest{RequestID: "group", Tasks: []core.TaskRequest{
		{RequestID: "a", Prompt: "worker-a", MaxTurns: 2, MaxTokens: 64, Timeout: input.Timeout},
		{RequestID: "b", Prompt: "worker-b", MaxTurns: 2, MaxTokens: 64, Timeout: input.Timeout},
	}}
	body, err := json.Marshal(group)
	if err != nil {
		t.Fatal(err)
	}
	release := make(chan struct{})
	started := make(chan string, 2)
	var parents, workerA, workerB atomic.Int32
	adapter := backend{func(ctx context.Context, in provider.Input) (provider.Turn, error) {
		switch in.Messages[0].Content {
		case "coordinator":
			switch parents.Add(1) {
			case 1:
				return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "team-call", Name: "task_team", Arguments: body}}}, nil
			case 2:
				return provider.Turn{Text: "waiting-for-team"}, nil
			default:
				var all strings.Builder
				for _, message := range in.Messages {
					all.WriteString(message.Content)
				}
				if !strings.Contains(all.String(), "worker-a-done") || !strings.Contains(all.String(), "worker-b-updated") {
					return provider.Turn{}, errors.New("parent did not receive both completed results")
				}
				return provider.Turn{Text: "assembled"}, nil
			}
		case "worker-a":
			workerA.Add(1)
			started <- "a"
		case "worker-b":
			if workerB.Add(1) > 1 {
				if !strings.Contains(in.Messages[len(in.Messages)-1].Content, "peer-payload-7") {
					return provider.Turn{}, errors.New("peer input was not adopted")
				}
				return provider.Turn{Text: "worker-b-updated"}, nil
			}
			started <- "b"
		default:
			return provider.Turn{}, errors.New("unexpected delegated input")
		}
		select {
		case <-release:
		case <-ctx.Done():
			return provider.Turn{}, ctx.Err()
		}
		return provider.Turn{Text: in.Messages[0].Content + "-done"}, nil
	}}
	engine := budgetEngine(t, adapter)
	parent, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	event := runEvent(t, engine, parent.ID, func(e core.Event) bool { return e.Team != nil })
	receipt := *event.Team
	for range 2 {
		select {
		case <-started:
		case <-time.After(5 * time.Second):
			t.Fatal("team member did not start")
		}
	}
	runEvent(t, engine, parent.ID, func(e core.Event) bool { return e.Message != nil && e.Message.Content == "waiting-for-team" })
	repeated, err := engine.DelegateTeam(t.Context(), parent.ID, group)
	if err != nil || repeated.ID != receipt.ID || len(repeated.Members) != 2 {
		t.Fatalf("team retransmission lost its receipt: %+v %v", repeated, err)
	}
	a, b := receipt.Members[0], receipt.Members[1]
	if a.RootRunID != parent.ID || b.TeamID != a.TeamID || a.Request.Provider != parent.Request.Provider ||
		a.Request.Auth != parent.Request.Auth || a.Request.Model != parent.Request.Model ||
		a.DeadlineAt == nil || parent.DeadlineAt == nil || !a.DeadlineAt.Equal(*parent.DeadlineAt) {
		t.Fatal("child identity, route or inherited deadline changed")
	}
	message := core.TaskMessageRequest{RequestID: "peer", To: b.ID, Text: "peer-payload-7"}
	first, err := engine.MessageTask(t.Context(), a.ID, message)
	if err != nil {
		t.Fatal(err)
	}
	second, err := engine.MessageTask(t.Context(), a.ID, message)
	if err != nil || first != second {
		t.Fatalf("peer delivery was not idempotent: %+v %v", second, err)
	}
	queued := runEvent(t, engine, b.ID, func(e core.Event) bool { return e.Kind == "instruction_queued" })
	if queued.TaskMessage == nil || queued.TaskMessage.From != a.ID {
		t.Fatal("peer sender identity was lost")
	}
	if _, err := engine.Steer(t.Context(), b.ID, *queued.Instruction); !errors.Is(err, core.ErrConflict) {
		t.Fatalf("agent input was accepted as a human duplicate: %v", err)
	}
	close(release)
	if final := completed(t, engine, parent.ID); final.State != core.Completed || parents.Load() != 3 ||
		workerA.Load() != 1 || workerB.Load() != 2 {
		t.Fatalf("team did not settle after adoption: %+v calls=%d/%d/%d", final, parents.Load(), workerA.Load(), workerB.Load())
	}
	_, events, _, err := engine.Snapshot(parent.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	adoptions := make(map[core.RunID]int)
	for _, e := range events {
		if e.Kind == "task_result" {
			adoptions[e.TaskResult.Run.ID]++
		}
	}
	if adoptions[a.ID] != 1 || adoptions[b.ID] != 1 || len(adoptions) != 2 {
		t.Fatalf("child completion adoption duplicated or missing: %v", adoptions)
	}
}

func TestDelegationUnderModelMaximumParentAllowsAnyChildLimit(t *testing.T) {
	maximum := int64(1000)
	seen := make(chan int, 2)
	adapter := modelBackend{info: provider.ModelInfo{Model: "fixture", RequestedModel: "fixture", Native: []byte(`{}`),
		MaxOutputTokens: &maximum}, countingBackend: countingBackend{compactBackend: compactBackend{backend: backend{
		func(ctx context.Context, in provider.Input) (provider.Turn, error) {
			if in.Messages[0].Content == "child" {
				seen <- in.MaxTokens
				return provider.Turn{Text: "done"}, nil
			}
			<-ctx.Done()
			return provider.Turn{}, ctx.Err()
		}}}}}
	engine := budgetEngine(t, adapter)
	input := request(t)
	input.MaxTokens, input.MaxTasks, input.TaskTurns = 0, 2, 2
	parent, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Delegate(t.Context(), parent.ID, core.TaskRequest{RequestID: "oversized", Prompt: "child",
		MaxTurns: 1, MaxTokens: core.MaxOutputTokens + 1, Timeout: input.Timeout}); !errors.Is(err, core.ErrInvalid) {
		t.Fatalf("output limit above the request bound was admitted: %v", err)
	}
	for _, test := range []struct {
		id           string
		limit, wants int
	}{{"explicit", core.MaxOutputTokens, core.MaxOutputTokens}, {"inherited", 0, int(maximum)}} {
		child, err := engine.Delegate(t.Context(), parent.ID, core.TaskRequest{RequestID: test.id, Prompt: "child",
			MaxTurns: 1, MaxTokens: test.limit, Timeout: input.Timeout})
		if err != nil {
			t.Fatal(err)
		}
		if final := completed(t, engine, child.ID); final.State != core.Completed || final.Request.MaxTokens != test.limit {
			t.Fatal(final)
		}
		if got := <-seen; got != test.wants {
			t.Fatalf("%s child sent output limit %d, want %d", test.id, got, test.wants)
		}
	}
}

func TestDelegationCannotEscalateGrantsOrResetCompletedTurnReservations(t *testing.T) {
	input := request(t)
	adapter := backend{func(ctx context.Context, in provider.Input) (provider.Turn, error) {
		if in.Messages[0].Content == "child" {
			if in.MaxTokens != input.MaxTokens {
				return provider.Turn{}, errors.New("child with 0 did not keep the parent's output limit")
			}
			return provider.Turn{Text: "done"}, nil
		}
		<-ctx.Done()
		return provider.Turn{}, ctx.Err()
	}}
	engine := budgetEngine(t, adapter)
	input.MaxTasks, input.TaskTurns = 2, 1
	parent, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	task := core.TaskRequest{RequestID: "child", Prompt: "child", Mode: "work", MaxTurns: 1, MaxTokens: 0, Timeout: input.Timeout}
	escalated := task
	escalated.AllowWrite = true
	if _, err := engine.Delegate(t.Context(), parent.ID, escalated); !errors.Is(err, core.ErrInvalid) {
		t.Fatalf("child gained a write grant: %v", err)
	}
	wider := task
	wider.MaxTokens = input.MaxTokens + 1
	if _, err := engine.Delegate(t.Context(), parent.ID, wider); !errors.Is(err, core.ErrInvalid) {
		t.Fatalf("child exceeded the parent's explicit output limit: %v", err)
	}
	child, err := engine.Delegate(t.Context(), parent.ID, task)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, child.ID); final.State != core.Completed || final.Request.MaxTokens != input.MaxTokens {
		t.Fatal(final)
	}
	task.RequestID = "over-budget"
	if _, err := engine.Delegate(t.Context(), parent.ID, task); !errors.Is(err, core.ErrConflict) {
		t.Fatalf("completion reset the root turn pool: %v", err)
	}
	list, err := engine.Tasks(parent.ID)
	if err != nil || list.ReservedTasks != 1 || list.ReservedTurns != 1 || len(engine.List()) != 2 {
		t.Fatalf("denied work consumed or bypassed admission: %+v %v", list, err)
	}
}
