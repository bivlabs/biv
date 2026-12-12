package processes

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

func TestIndexedInputUsesFirstQueuedPayloadAndIgnoresOtherKinds(t *testing.T) {
	first := Input{RequestID: "input", Data: []byte("first")}
	later := Input{RequestID: "input", Data: []byte("later")}
	unqueued := Input{RequestID: "unqueued", Data: []byte("not-accepted")}
	m, p := indexedProcess(t,
		Event{Kind: "input_written", Input: &later},
		Event{Kind: "input_queued", Input: &first},
		Event{Kind: "input_queued", Input: &later},
		Event{Kind: "future", Input: &unqueued})
	receipt, err := m.Write(t.Context(), p.record.ID, first)
	if err != nil || receipt.Sequence != 3 {
		t.Fatalf("first queued receipt changed: %+v %v", receipt, err)
	}
	if _, err := m.Write(t.Context(), p.record.ID, later); !errors.Is(err, ErrConflict) {
		t.Fatalf("later duplicate changed the original comparison: %v", err)
	}
	if receipt, err := m.Write(t.Context(), p.record.ID, unqueued); !errors.Is(err, ErrConflict) || receipt.Sequence != 0 {
		t.Fatalf("nonqueued payload became an accepted input: %+v %v", receipt, err)
	}
}

func TestIndexedResizePreservesPayloadComparisonsAndFirstOutcome(t *testing.T) {
	request := Resize{RequestID: "resize", Cols: 100, Rows: 30}
	conflict := request
	conflict.Cols++
	for _, test := range []struct {
		name      string
		events    []Event
		sequence  uint64
		conflict  bool
		errorText string
	}{
		{"queued-only", []Event{{Kind: "resize_queued", Resize: &request}}, 2, true, "outcome is unknown"},
		{"latest-queued", []Event{{Kind: "resize_queued", Resize: &request}, {Kind: "resize_queued", Resize: &request}, {Kind: "resized", Resize: &request}}, 3, false, ""},
		{"outcome-without-queue", []Event{{Kind: "resized", Resize: &request}}, 0, false, ""},
		{"unknown-kind-conflict", []Event{{Kind: "future", Resize: &conflict}, {Kind: "resize_queued", Resize: &request}, {Kind: "resized", Resize: &request}}, 0, true, ""},
		{"first-failure", []Event{{Kind: "resize_queued", Resize: &request}, {Kind: "resize_failed", Resize: &request, Error: "kernel refused"}, {Kind: "resized", Resize: &request}}, 2, true, "kernel refused"},
		{"ignore-after-outcome", []Event{{Kind: "resize_queued", Resize: &request}, {Kind: "resized", Resize: &request}, {Kind: "future", Resize: &conflict}}, 2, false, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			m, p := indexedProcess(t, test.events...)
			receipt, err := m.Resize(t.Context(), p.record.ID, request)
			if receipt.Sequence != test.sequence || errors.Is(err, ErrConflict) != test.conflict ||
				!test.conflict && err != nil || test.errorText != "" && (err == nil || !strings.Contains(err.Error(), test.errorText)) {
				t.Fatalf("resize receipt selection changed: %+v %v", receipt, err)
			}
			after, _, err := m.Status(p.record.ID)
			if err != nil || after.Sequence != uint64(len(test.events)+1) {
				t.Fatalf("recorded resize was replayed: %+v %v", after, err)
			}
		})
	}
}

func TestIndexedSecretsUsePayloadPresenceAndNeverReplayAttemptedReceipts(t *testing.T) {
	for _, outcome := range []string{"attempted", "written", "failed"} {
		t.Run(outcome, func(t *testing.T) {
			secret := SecretReceipt{RequestID: "secret", PromptID: "prompt", Sequence: 1,
				SHA256: strings.Repeat("a", 64), State: "attempted"}
			input := Input{RequestID: "ordinary", Data: []byte("ordinary")}
			resize := Resize{RequestID: "size", Cols: 90, Rows: 30}
			events := []Event{{Kind: "input_queued", Input: &input, Resize: &resize, Secret: &secret}}
			if outcome != "attempted" {
				final := secret
				final.State = outcome
				events = append(events, Event{Kind: "future", Secret: &final})
			}
			m, p := indexedProcess(t, events...)
			receipt, err := m.SecretReceipt(p.record.ID, secret.RequestID)
			if err != nil || receipt.Sequence != uint64(len(events)+1) || receipt.Secret == nil || receipt.Secret.State != outcome {
				t.Fatalf("latest presence-based secret receipt changed: %+v %v", receipt, err)
			}
			if receipt, err := m.Write(t.Context(), p.record.ID, input); err != nil || receipt.Sequence != 2 {
				t.Fatalf("one event lost its second projection: %+v %v", receipt, err)
			}
			different := resize
			different.Cols++
			if _, err := m.Resize(t.Context(), p.record.ID, different); !errors.Is(err, ErrConflict) {
				t.Fatalf("one event lost its resize comparison: %v", err)
			}
			transfer := SecretInput{RequestID: secret.RequestID, PromptID: secret.PromptID, Sequence: secret.Sequence,
				SHA256: secret.SHA256, Data: []byte("not-replayed")}
			if _, err := m.SendSecret(t.Context(), p.record.ID, transfer); !errors.Is(err, ErrConflict) {
				t.Fatalf("private receipt permitted resending: %v", err)
			}
			if !bytes.Equal(transfer.Data, make([]byte, len(transfer.Data))) {
				t.Fatal("private retry kept transfer bytes")
			}
		})
	}
}
