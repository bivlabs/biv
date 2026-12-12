package core_test

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestWorkResumeDoesNotAcquireNewAncestorAttemptsAfterAdmission(t *testing.T) {
	paused, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	var arm atomic.Bool
	contextSeen := make(chan string, 1)
	config := core.Config{Directory: t.TempDir(), Credentials: credentials{}, Clock: func() time.Time {
		if arm.CompareAndSwap(true, false) {
			close(paused)
			<-release
		}
		return time.Now()
	}, Backends: map[provider.Name]provider.Backend{provider.OpenAI: backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		prompt := in.Messages[len(in.Messages)-1].Content
		if prompt == "resume branch" {
			contextSeen <- in.System
			candidate := workCandidate("completed", "The branch is complete.")
			candidate.ResolvesQuote = "The branch is complete."
			return provider.Turn{Text: "The branch is complete.", WorkDisposition: candidate}, nil
		}
		turn := pendingCandidate()
		if prompt == "private ancestor attempt" {
			turn.Text = strings.Replace(turn.Text, "The title is updated.", "PRIVATE-UNADMITTED-SOURCE", 1)
			turn.WorkDisposition.SummaryQuote = "PRIVATE-UNADMITTED-SOURCE"
		}
		return turn, nil
	}}}}
	engine, err := newTestEngine(t, t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	input := request(t)
	input.WorkDisposition = core.WorkDispositionRequest{Version: 1}
	original, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	workResult(t, engine, original.ID)
	first := pendingItem(t, engine, input.Workspace)
	input.RequestID, input.Prompt, input.WorkDisposition.Resume = "branch", "branch", &first.Ref
	branch, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	workResult(t, engine, branch.ID)
	view, err := engine.PendingWork(t.Context(), input.Workspace, 50, "", core.WorkAccess{})
	if err != nil {
		t.Fatal(err)
	}
	var branchRef core.WorkPendingRef
	for _, item := range view.Items {
		if item.Ref.RunID == branch.ID {
			branchRef = item.Ref
		}
	}
	if branchRef.RunID == "" {
		t.Fatal("branch has no actual remaining item")
	}
	input.RequestID, input.Prompt, input.WorkDisposition.Resume = "resume-branch", "resume branch", &branchRef
	arm.Store(true)
	current, err := engine.SubmitWithWorkAccess(t.Context(), input, core.WorkAccess{
		Run: func(id core.RunID) bool { return id == original.ID || id == branch.ID }})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-paused:
	case <-time.After(5 * time.Second):
		t.Fatal("run did not pause before building its reference context")
	}
	private := input
	private.RequestID, private.Prompt, private.WorkDisposition.Resume = "private", "private ancestor attempt", &first.Ref
	unreadable, err := engine.Submit(t.Context(), private)
	if err != nil {
		t.Fatal(err)
	}
	workResult(t, engine, unreadable.ID)

	unblock()

	_, _, result, _ := workResult(t, engine, current.ID)
	system := <-contextSeen
	encoded, err := json.Marshal(result)
	if err != nil || result == nil || result.Resolution == nil || result.Resolution.State != "pending" ||
		strings.Contains(system, "PRIVATE-UNADMITTED-SOURCE") || strings.Contains(system, string(unreadable.ID)) ||
		bytes.Contains(encoded, []byte(unreadable.ID)) {
		t.Fatalf("unadmitted source entered the model or result: result=%s context=%s error=%v", encoded, system, err)
	}
}
