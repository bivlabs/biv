package processes

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/store/recordlog"
)

func TestOpaqueProcessProblemsHoldNewStartsAndKeepIntactObservations(t *testing.T) {
	directory := t.TempDir()
	for _, id := range []string{"z-broken", "a-broken"} {
		if err := os.WriteFile(filepath.Join(directory, id+".jsonl"), []byte("{\"sequence\":1,\"kind\":\"future\"}\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	record := quarantineRecord("intact", t.TempDir())
	if err := os.WriteFile(filepath.Join(directory, record.ID+".jsonl"),
		processLine(t, Event{Sequence: 1, Kind: "state", Process: &record}), 0600); err != nil {
		t.Fatal(err)
	}
	m, err := New(t.Context(), directory)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := m.Close(); err != nil {
			t.Error(err)
		}
	})
	problems := m.Problems()
	if len(problems) != 2 || problems[0].ID != "a-broken" || problems[1].ID != "z-broken" ||
		problems[0].Attributed || problems[1].Attributed {
		t.Fatalf("opaque problems are not sorted: %+v", problems)
	}
	problems[0].Code, problems[0].Workspace = "caller-mutation", "/caller"
	if again := m.Problems(); again[0].Code != problemAdmissionMissing || again[0].Workspace != "" {
		t.Fatalf("caller changed manager recovery metadata: %+v", again)
	}
	if got := m.List(); len(got) != 1 || got[0].ID != record.ID {
		t.Fatalf("opaque journal manufactured a usable process: %+v", got)
	}
	if got, err := m.Start(t.Context(), record.Owner, record.Request); err != nil || got.ID != record.ID {
		t.Fatalf("opaque hold hid a proven accepted receipt: %+v %v", got, err)
	}
	if view, _, err := m.Snapshot(record.ID, 0); err != nil || len(view.Events) != 1 {
		t.Fatalf("opaque hold hid intact history: %+v %v", view, err)
	}
	called := false
	if _, err := m.StartGuarded(t.Context(), Owner{RunID: "new", Workspace: t.TempDir()}, record.Request,
		func() (func(), error) {
			called = true
			return func() {}, nil
		}); !errors.Is(err, ErrQuarantined) || called {
		t.Fatalf("opaque admission reached execution guard: called=%v error=%v", called, err)
	}
	accesses := []struct {
		name string
		call func() error
	}{
		{"status", func() error { _, _, err := m.Status("a-broken"); return err }},
		{"snapshot", func() error { _, _, err := m.Snapshot("a-broken", 0); return err }},
		{"batch", func() error { _, _, err := m.EventBatch("a-broken", 0); return err }},
		{"cancel", func() error { return m.Cancel("a-broken") }},
		{"input", func() error {
			_, err := m.Write(t.Context(), "a-broken", Input{RequestID: "input", Data: []byte("value")})
			return err
		}},
		{"resize", func() error {
			_, err := m.Resize(t.Context(), "a-broken", Resize{RequestID: "size", Cols: 80, Rows: 24})
			return err
		}},
		{"secret-prompt", func() error { _, err := m.SecretPrompt(t.Context(), "a-broken"); return err }},
		{"secret-receipt", func() error { _, err := m.SecretReceipt("a-broken", "secret"); return err }},
		{"secret-input", func() error {
			_, err := m.SendSecret(t.Context(), "a-broken", SecretInput{RequestID: "secret", PromptID: "prompt",
				Sequence: 1, SHA256: strings.Repeat("a", 64), Data: []byte("cleared")})
			return err
		}},
	}
	for _, access := range accesses {
		t.Run(access.name, func(t *testing.T) {
			if err := access.call(); !errors.Is(err, recordlog.ErrQuarantined) || errors.Is(err, ErrNotFound) {
				t.Fatalf("known quarantine was reported as absence: %v", err)
			}
		})
	}
	files, err := os.ReadDir(directory)
	if err != nil || len(files) != 3 {
		t.Fatalf("opaque hold created or deleted a journal: %v %v", files, err)
	}
}

func TestValidProcessAdmissionRetainsRawEventsAndTruncatesOnlyUncommittedTail(t *testing.T) {
	directory := t.TempDir()
	record := quarantineRecord("valid", t.TempDir())
	first := processLine(t, Event{Sequence: 1, Kind: "state", Process: &record})
	raw := `{"sequence":2,"process_id":"valid","kind":"future","data":"/wAB","native":{"integer":9007199254740993},"cursor":"opaque"}`
	committed := append(first, []byte(raw+"\n")...)
	path := filepath.Join(directory, record.ID+".jsonl")
	if err := os.WriteFile(path, append(bytes.Clone(committed), []byte("{\"sequence\":3")...), 0600); err != nil {
		t.Fatal(err)
	}
	m, err := New(t.Context(), directory)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := m.Close(); err != nil {
			t.Error(err)
		}
	}()
	if len(m.Problems()) != 0 {
		t.Fatalf("valid admission was quarantined: %+v", m.Problems())
	}
	for _, read := range []func(string, uint64) (View, <-chan struct{}, error){m.Snapshot, m.EventBatch} {
		view, _, err := read(record.ID, 1)
		if err != nil || len(view.Events) != 1 {
			t.Fatalf("intact suffix lost unknown event: %+v %v", view, err)
		}
		encoded, err := json.Marshal(view.Events[0])
		if err != nil || string(encoded) != raw {
			t.Fatalf("unknown event bytes changed: %s %v", encoded, err)
		}
	}
	actual, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(actual, committed) {
		t.Fatalf("valid incomplete-tail recovery changed committed bytes: %v", err)
	}
}
