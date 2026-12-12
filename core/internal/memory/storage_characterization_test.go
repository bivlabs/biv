package memory

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
)

type ledgerFactory func(*testing.T, string) (Ledger, storagecheck.Generation, error)

func TestStorageCharacterization(t *testing.T) {
	WithSQLLog(t, func(t *testing.T, backend *TestLog) {
		runStorageSuite(t, func(t *testing.T, name string) (Ledger, storagecheck.Generation, error) {
			path := filepath.Join(t.TempDir(), "memory.jsonl")
			fixture := name + ".jsonl"
			if name == "oversize" {
				fixture = "memory.jsonl"
			}
			g := storagecheck.FileGeneration(t, fixture, path)
			if name == "oversize" {
				storagecheck.OK(t, os.Truncate(path, (64<<20)+1))
			}
			s, err := backend.Open(t, path)
			if err != nil {
				return nil, g, err
			}
			g.Read = func() []byte { b, err := backend.Read(t, path); storagecheck.OK(t, err); return b }
			return s, g, nil
		})
	})
}

func runStorageSuite(t *testing.T, open ledgerFactory) {
	t.Run("observations", func(t *testing.T) { checkLedgerObservations(t, open) })
	t.Run("boundaries", func(t *testing.T) { checkLedgerBoundaries(t, open) })
}

func checkLedgerObservations(t *testing.T, open ledgerFactory) {
	s, g, err := open(t, "memory")
	storagecheck.OK(t, err)
	t.Cleanup(func() { storagecheck.OK(t, s.Close()) })
	state, err := s.ApplicabilitySnapshot()
	storagecheck.OK(t, err)
	erased := Key{Scope: "user", ID: "old"}
	history, err := s.History(erased)
	storagecheck.OK(t, err)
	control, err := s.Control(ControlKey{Workspace: "/work", SessionID: "session"})
	storagecheck.OK(t, err)
	controlReceipt, found, err := s.ControlReceipt(ControlChange{
		ControlKey: ControlKey{Workspace: "/work", SessionID: "session"}, RequestID: "pause", Mode: MemoryOff,
	})
	storagecheck.OK(t, err)
	if !found || controlReceipt.Revision != control.Receipt.Revision {
		t.Fatal("missing control receipt")
	}
	decision, found, err := s.ApplicabilityReceipt("declare")
	storagecheck.OK(t, err)
	if !found || len(state.Decisions) != 1 || decision.Revision != state.Decisions[0].Revision {
		t.Fatal("missing applicability receipt")
	}
	project, err := s.ProjectFor("/work")
	storagecheck.OK(t, err)
	first := Change{Key: erased, RequestID: "first", Content: "***"}
	origin := Origin{Kind: "operator"}
	receipt, found, err := s.Receipt(t.Context(), first, origin)
	storagecheck.OK(t, err)
	if !found {
		t.Fatal("missing historical receipt")
	}
	retry, err := s.Apply(t.Context(), first, origin)
	storagecheck.OK(t, err)
	if retry != receipt {
		t.Fatal("retry did not return original receipt")
	}
	first.Content = "changed"
	if _, err := s.Apply(t.Context(), first, origin); !errors.Is(err, ErrConflict) {
		t.Fatalf("changed retry: %v", err)
	}
	if !bytes.Equal(g.Original, g.Read()) {
		t.Fatal("retry changed ledger")
	}
	storagecheck.Golden(t, map[string]any{"latest": state, "erased_history": history, "historical_receipt": receipt, "control": control, "project": project})
}

func checkLedgerBoundaries(t *testing.T, open ledgerFactory) {
	for _, name := range []string{"malformed", "sequence", "cas", "oversize", "unterminated"} {
		t.Run(name, func(t *testing.T) {
			s, g, err := open(t, name)
			if s != nil {
				defer func() { storagecheck.OK(t, s.Close()) }()
			}
			switch name {
			case "unterminated":
				storagecheck.OK(t, err)
				before, after := g.Original, g.Read()
				end := bytes.LastIndexByte(before, '\n') + 1
				if end == 0 || end == len(before) || !bytes.Equal(after, before[:end]) {
					t.Fatal("did not discard only the torn tail")
				}
				records, err := s.Records()
				storagecheck.OK(t, err)
				if len(records) != 1 {
					t.Fatalf("kept %d records", len(records))
				}
			case "malformed":
				var syntax *json.SyntaxError
				if !errors.As(err, &syntax) {
					t.Fatalf("malformed committed line: %v", err)
				}
			case "cas":
				if !errors.Is(err, ErrConflict) {
					t.Fatalf("committed CAS: %v", err)
				}
			default:
				if !errors.Is(err, ErrInvalid) {
					t.Fatalf("invalid ledger: %v", err)
				}
			}
		})
	}
}
