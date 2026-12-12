package decisions

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

type memoryHolds struct {
	mu          sync.Mutex
	rows        map[string]HoldRecord
	writes      int
	afterCommit error
}

func (s *memoryHolds) Transact(_ context.Context, id string, fn func(HoldRecord) (*HoldRecord, error)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next, err := fn(s.rows[id])
	if err == nil && next != nil {
		s.rows[id] = *next
		s.writes++
		return s.afterCommit
	}
	return err
}

func authenticatedAs(id string) CheckPairing {
	return func(context.Context, Hold) (string, error) { return id, nil }
}

type holdFixture struct {
	h     Hold
	r     HoldReducer
	store *memoryHolds
	now   time.Time
	check CheckPairing
}

func openFixture(t *testing.T, kind HoldKind) *holdFixture {
	t.Helper()
	f := &holdFixture{now: time.Unix(1000, 0).UTC(), store: &memoryHolds{rows: make(map[string]HoldRecord)}}
	f.h = Hold{
		HoldRef: HoldRef{"req-1", 41, fmt.Sprintf("%x", sha256.Sum256([]byte(`{"choice":2}`)))},
		Kind:    kind, Root: "root", Thread: "thread-2", CallID: "call-3",
		Deadline: f.now.Add(time.Minute), Pairing: "pair-7", Cursor: 39,
	}
	f.check = authenticatedAs(f.h.Pairing)
	f.r = HoldReducer{f.store, func() time.Time { return f.now }}
	if err := f.r.Open(t.Context(), f.h); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *holdFixture) recover(t *testing.T, evidence *HoldEffectReceipt) HoldRecovery {
	t.Helper()
	reopened := HoldReducer{f.store, func() time.Time { return f.now }}
	got, err := reopened.Recover(t.Context(), f.h.ID, evidence)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func (f *holdFixture) noLease(t *testing.T) {
	t.Helper()
	got, err := f.r.Begin(t.Context(), f.h.HoldRef, f.check)
	if got != (HoldIntent{}) || !errors.Is(err, ErrHoldConflict) {
		t.Fatalf("unexpected continuation: %+v, %v", got, err)
	}
}

func raceHold(t *testing.T, act func(context.Context, int) error) int {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	type result struct {
		index int
		err   error
	}
	start := make(chan struct{})
	results := make(chan result, 2)
	for i := range 2 {
		go func() {
			<-start
			results <- result{i, act(ctx, i)}
		}()
	}
	close(start)
	winner := -1
	for range 2 {
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case res := <-results:
			switch {
			case res.err == nil && winner == -1:
				winner = res.index
			case errors.Is(res.err, ErrHoldConflict):
			default:
				t.Fatalf("second winner or unexpected error: %d, %v", res.index, res.err)
			}
		}
	}
	if winner == -1 {
		t.Fatal("neither client won")
	}
	return winner
}

func TestHoldReducerOneOutcomeOneContinuation(t *testing.T) {
	t.Run("concurrent answers and resumes", func(t *testing.T) {
		f := openFixture(t, RequiredQuestion)
		answers := []HoldDecision{{f.h.HoldRef, "key-a", HoldAnswered, "a"}, {f.h.HoldRef, "key-b", HoldAnswered, "b"}}
		winner := raceHold(t, func(ctx context.Context, i int) error {
			_, err := f.r.Decide(ctx, answers[i], f.check)
			return err
		})
		got := f.recover(t, nil)
		if got.Kind != RecoveryDecided || got.Record.Decision != answers[winner] {
			t.Fatalf("winner %d: %+v", winner, got)
		}
		raceHold(t, func(ctx context.Context, _ int) error {
			_, err := f.r.Begin(ctx, f.h.HoldRef, f.check)
			return err
		})
		if intent := f.recover(t, nil).Record.Intent; intent != (HoldIntent{f.h.HoldRef, answers[winner].Key}) {
			t.Fatalf("lease for wrong decision: %+v", intent)
		}
	})
	t.Run("authenticated historic receipt", func(t *testing.T) {
		f := openFixture(t, RequiredQuestion)
		d := HoldDecision{f.h.HoldRef, "key-a", HoldAnswered, "a"}
		first, err := f.r.Decide(t.Context(), d, f.check)
		if err != nil || first.Replay || first.Receipt != d {
			t.Fatalf("first: %+v, %v", first, err)
		}
		if _, err := f.r.Begin(t.Context(), d.HoldRef, f.check); err != nil {
			t.Fatal(err)
		}
		f.now = f.h.Deadline
		writes := f.store.writes
		for _, change := range []string{"same", "content", "key", "outcome", "sequence", "digest", "pairing", "unbound"} {
			input, check := d, f.check
			switch change {
			case "content":
				input.Content = "b"
			case "key":
				input.Key = "key-b"
			case "outcome":
				input.Outcome = HoldApproved
			case "sequence":
				input.Sequence++
			case "digest":
				input.SHA256 = fmt.Sprintf("%x", sha256.Sum256(nil))
			case "pairing":
				check = authenticatedAs("pair-8")
			case "unbound":
				check = nil
			}
			read, err := f.r.Decide(t.Context(), input, check)
			if change == "same" {
				if err != nil || !read.Replay || read.Receipt != first.Receipt {
					t.Fatalf("replay: %+v, %v", read, err)
				}
			} else if !errors.Is(err, ErrHoldConflict) || read != (DecisionRead{}) {
				t.Errorf("%s: %+v, %v", change, read, err)
			}
		}
		f.noLease(t)
		if f.store.writes != writes {
			t.Errorf("replay/conflicts wrote %d records", f.store.writes-writes)
		}
	})
	t.Run("terminal outcomes", holdTerminalCases)
	t.Run("crash cuts", holdCrashCuts)
}
