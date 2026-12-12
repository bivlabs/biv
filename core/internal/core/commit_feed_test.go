package core_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func commitEngine(t *testing.T, feed *core.CommitFeed, adapter provider.Backend) *core.Engine {
	t.Helper()
	engine, err := newTestEngine(t, t.Context(), core.Config{Directory: t.TempDir(), Credentials: credentials{}, Commits: []*core.CommitFeed{feed},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: adapter}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	return engine
}

func TestCommitFeedRejectsNilEntry(t *testing.T) {
	e, err := newTestEngine(t, t.Context(), core.Config{Directory: t.TempDir(), Commits: []*core.CommitFeed{new(core.CommitFeed), nil}})
	if e != nil {
		t.Cleanup(func() { e.Close() })
	}
	if !errors.Is(err, core.ErrInvalid) {
		t.Fatalf("nil commit feed: got %v, want ErrInvalid", err)
	}
}

func TestCommitFeedStagesAdmissionUntilRegistered(t *testing.T) {
	var feed core.CommitFeed
	_, wake := feed.Drain()
	engine := commitEngine(t, &feed, backend{func(context.Context, provider.Input) (provider.Turn, error) {
		return provider.Turn{Text: "done"}, nil
	}})
	input := request(t)
	input.WorkDisposition = core.WorkDispositionRequest{Version: 1}
	denied := errors.New("denied at admission")
	if _, err := engine.SubmitWithWorkAccess(t.Context(), input, core.WorkAccess{
		Commit: func(context.Context, func() error) error { return denied },
	}); !errors.Is(err, denied) {
		t.Fatalf("failed admission: %v", err)
	}
	guarded := false
	run, err := engine.SubmitWithWorkAccess(t.Context(), input, core.WorkAccess{
		Commit: func(_ context.Context, write func() error) error {
			if err := write(); err != nil {
				return err
			}
			guarded = true
			select {
			case <-wake:
				return errors.New("unregistered journal was published")
			default:
				return nil
			}
		},
	})
	if err != nil || !guarded {
		t.Fatalf("guarded admission: %v, %v", guarded, err)
	}
	marks, _ := feed.Drain()
	if len(marks) != 1 || marks[run.ID].Through < 1 || marks[run.ID].Invalidated {
		t.Fatalf("registration did not make the initial record readable: %v", marks)
	}
	_, event, err := engine.Event(run.ID, 1)
	if err != nil || event.Run == nil || event.Run.Request.Workspace != input.Workspace {
		t.Fatalf("missing registered access facts: %+v, %v", event, err)
	}
}

func TestCommitFeedImportAndLaterMetadata(t *testing.T) {
	var feed core.CommitFeed
	engine := commitEngine(t, &feed, nil)
	input := core.SessionImportRequest{RequestID: "import", Workspace: request(t).Workspace, File: "session.jsonl", Data: []byte(carriedExport)}
	run, err := engine.ImportSession(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	marks, _ := feed.Drain()
	if len(marks) != 1 || marks[run.ID] != (core.CommitMark{Through: 4}) {
		t.Fatalf("imported prefix: %v", marks)
	}
	_, events, _, err := engine.EventBatch(run.ID, 0)
	if err != nil || len(events) != 4 || events[3].Run == nil || events[3].Run.State != core.Completed {
		t.Fatalf("imported records: %+v, %v", events, err)
	}
	if _, err := engine.ImportSession(t.Context(), input); err != nil {
		t.Fatal(err)
	}
	if marks, _ := feed.Drain(); len(marks) != 0 {
		t.Fatalf("idempotent import republished: %v", marks)
	}
	if _, err := engine.ChangeSessionLabel(t.Context(), core.SessionLabelChange{Workspace: input.Workspace,
		SessionID: run.SessionID, RequestID: "label", Label: "Imported"}); err != nil {
		t.Fatal(err)
	}
	if marks, _ := feed.Drain(); len(marks) != 1 || marks[run.ID] != (core.CommitMark{Through: 5}) {
		t.Fatalf("post-terminal metadata: %v", marks)
	}
}

func TestCommitFeedConcurrentRunsHaveReadableOrderedPrefixes(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var feed core.CommitFeed
	started, release := make(chan struct{}, 2), make(chan struct{})
	adapter := streamingBackend{backend{func(ctx context.Context, _ provider.Input) (provider.Turn, error) {
		started <- struct{}{}
		select {
		case <-release:
			return provider.Turn{Text: "streamed"}, nil
		case <-ctx.Done():
			return provider.Turn{}, ctx.Err()
		}
	}}}
	engine := commitEngine(t, &feed, adapter)
	seen := map[core.RunID]uint64{}
	for i := range 2 {
		input := request(t)
		input.RequestID = fmt.Sprintf("concurrent-%d", i)
		run, err := engine.Submit(ctx, input)
		if err != nil {
			t.Fatal(err)
		}
		seen[run.ID] = 0
		select {
		case <-started:
		case <-ctx.Done():
			t.Fatal("model did not start", ctx.Err())
		}
	}
	first, wake := feed.Drain()
	if len(first) != 2 {
		t.Fatalf("busy consumer lost a run: %v", first)
	}
	close(release)
	ended := map[core.RunID]bool{}
	deltas := map[core.RunID]int{}
	for marks := first; ; marks, wake = feed.Drain() {
		for id, mark := range marks {
			last, known := seen[id]
			if !known || mark.Invalidated || mark.Through <= last {
				t.Fatalf("out-of-order prefix %s: %d -> %+v", id, last, mark)
			}
			for seq := last + 1; seq <= mark.Through; seq++ {
				_, event, err := engine.Event(id, seq)
				if err != nil || event.Sequence != seq || event.RunID != id {
					t.Fatalf("gap at %s/%d: %+v, %v", id, seq, event, err)
				}
				if event.Kind == "text_delta" && event.Text == "streamed" {
					deltas[id]++
				}
				if event.Run != nil && event.Run.State == core.Completed {
					ended[id] = true
				}
			}
			seen[id] = mark.Through
		}
		if len(ended) == len(seen) {
			break
		}
		select {
		case <-wake:
		case <-ctx.Done():
			t.Fatalf("missing commit: last prefixes %v; %v", seen, ctx.Err())
		}
	}
	for id, through := range seen {
		run, _, err := engine.Status(id)
		if err != nil || through != run.Sequence || deltas[id] != 1 {
			t.Fatalf("incomplete run %s: through %d, journal %d, deltas %d, %v", id, through, run.Sequence, deltas[id], err)
		}
	}
}
