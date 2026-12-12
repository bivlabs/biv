package decisions

import (
	"errors"
	"testing"
)

func holdTerminalCases(t *testing.T) {
	for _, tc := range []struct {
		action   string
		kind     HoldKind
		outcome  HoldOutcome
		terminal HoldTerminal
	}{
		{"expire on late answer", RequiredQuestion, HoldExpired, HoldTerminal{TerminalLimit, QuestionExpired}},
		{"expire on reopen", ApprovalHold, HoldExpired, HoldTerminal{TerminalDenied, ApprovalExpired}},
		{"refuse", ApprovalHold, HoldDenied, HoldTerminal{TerminalDenied, Refused}},
		{"cancel", RequiredQuestion, HoldDenied, HoldTerminal{TerminalCancelled, Cancelled}},
	} {
		t.Run(tc.action, func(t *testing.T) {
			f := openFixture(t, tc.kind)
			switch tc.action {
			case "expire on late answer":
				f.now = f.h.Deadline
				d := HoldDecision{f.h.HoldRef, "late", HoldAnswered, "a"}
				if _, err := f.r.Decide(t.Context(), d, f.check); !errors.Is(err, ErrHoldConflict) {
					t.Fatal(err)
				}
				f.now = f.now.Add(-1)
			case "expire on reopen":
				f.now = f.h.Deadline
			case "refuse":
				d := HoldDecision{f.h.HoldRef, "deny", HoldDenied, ""}
				if _, err := f.r.Decide(t.Context(), d, f.check); err != nil {
					t.Fatal(err)
				}
			case "cancel":
				if err := f.r.Cancel(t.Context(), f.h.HoldRef); err != nil {
					t.Fatal(err)
				}
			}
			got := f.recover(t, nil)
			if got.Kind != RecoveryTerminal || got.Record.Terminal != tc.terminal || got.Record.Decision.Outcome != tc.outcome {
				t.Fatalf("%+v", got)
			}
			f.noLease(t)
		})
	}
}

func holdCrashCuts(t *testing.T) {
	for _, cut := range []string{"before decision", "intent committed reply lost", "after intent", "cancel after intent", "after effect", "after result"} {
		t.Run(cut, func(t *testing.T) {
			f := openFixture(t, ApprovalHold)
			checkpoint := f.recover(t, nil)
			if checkpoint.Kind != RecoveryPending || checkpoint.Record.Hold != f.h {
				t.Fatalf("lost checkpoint: %+v", checkpoint)
			}
			if cut == "before decision" {
				f.noLease(t)
				return
			}
			d := HoldDecision{f.h.HoldRef, "key", HoldApproved, ""}
			if _, err := f.r.Decide(t.Context(), d, f.check); err != nil {
				t.Fatal(err)
			}
			if _, err := f.r.Begin(t.Context(), f.h.HoldRef, authenticatedAs("other")); !errors.Is(err, ErrHoldConflict) {
				t.Fatalf("unpaired lease: %v", err)
			}
			if cut == "intent committed reply lost" {
				f.store.afterCommit = errors.New("lost acknowledgement")
			}
			intent, err := f.r.Begin(t.Context(), f.h.HoldRef, f.check)
			if cut == "intent committed reply lost" {
				if !errors.Is(err, f.store.afterCommit) || intent != (HoldIntent{}) {
					t.Fatalf("ambiguous dispatch: %+v, %v", intent, err)
				}
				f.store.afterCommit = nil
			} else if err != nil {
				t.Fatal(err)
			}
			var effect *HoldEffectReceipt
			if cut == "after effect" || cut == "after result" {
				effect = &HoldEffectReceipt{intent, "effect-1"}
				if cut == "after result" {
					f.recover(t, effect)
				}
			}
			if cut == "cancel after intent" {
				if err := f.r.Cancel(t.Context(), f.h.HoldRef); err != nil {
					t.Fatal(err)
				}
			}
			got := f.recover(t, nil)
			if cut == "cancel after intent" && (got.Record.Terminal.Kind != TerminalCancelled || got.Record.Decision != d) {
				t.Fatalf("lost cancellation or changed decision: %+v", got)
			}
			if cut != "after result" && (got.Kind != RecoveryUnknown || got.Record.Hold != f.h || got.Record.Result.ID != "") {
				t.Fatalf("unproven effect: %+v", got)
			}
			if effect != nil {
				foreign := *effect
				foreign.Intent.Sequence++
				if _, err := f.r.Recover(t.Context(), f.h.ID, &foreign); !errors.Is(err, ErrHoldConflict) {
					t.Fatalf("foreign receipt: %v", err)
				}
				if cut == "after effect" {
					got = f.recover(t, effect)
				}
				if got.Kind != RecoveryRecorded || got.Record.Result != *effect {
					t.Fatalf("lost effect: %+v", got)
				}
				other := *effect
				other.ID = "effect-2"
				if _, err := f.r.Recover(t.Context(), f.h.ID, &other); !errors.Is(err, ErrHoldConflict) {
					t.Fatalf("replaced result: %v", err)
				}
			}
			if err := f.r.Open(t.Context(), f.h); !errors.Is(err, ErrHoldConflict) {
				t.Fatalf("rewound hold: %v", err)
			}
			f.noLease(t)
		})
	}
}
