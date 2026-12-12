package core

import (
	"bytes"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/stateboot"
	"github.com/bivlabs/biv/core/internal/store/recordlog"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
)

func TestOpaqueCommittedRunIsPreservedBeforeTailRecovery(t *testing.T) {
	for name, original := range map[string]string{
		"malformed":      `{"sequence":1,"secret":"never-expose-this","bad":}` + "\npartial",
		"unattributed":   `{"sequence":1,"kind":"future","opaque":"preserved"}` + "\npartial",
		"wrong-sequence": `{"sequence":2,"kind":"future"}` + "\npartial",
		"wire-identity":  `{"sequence":1,"run_id":"another","kind":"state","run":{"id":"opaque","state":"completed","request":{"request_id":"original","workspace":"/fixture"}}}` + "\npartial",
	} {
		t.Run(name, func(t *testing.T) {
			directory := t.TempDir()
			path := filepath.Join(directory, "runs", "opaque.jsonl")
			if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(original), 0600); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				engine, err := newTestEngine(t, t.Context(), Config{Directory: directory})
				if err != nil {
					t.Fatal(err)
				}
				problems := engine.Recovery()
				if len(problems) != 1 || problems[0].Attributed || problems[0].Workspace != "" ||
					problems[0].RequestID != "" || problems[0].Sequence != 1 {
					t.Fatalf("opaque bytes acquired an invented admission: %+v", problems)
				}
				if _, _, err := engine.Status("opaque"); !errors.Is(err, ErrQuarantined) {
					t.Fatalf("opaque identity looked absent or usable: %v", err)
				}
				if len(engine.List()) != 0 {
					t.Fatal("opaque record became a fabricated Run")
				}
				if err := engine.Close(); err != nil {
					t.Fatal(err)
				}
				preserved, err := os.ReadFile(path)
				if err != nil || string(preserved) != original {
					t.Fatalf("opaque complete record or tail was altered: %v", err)
				}
			}
		})
	}
}

func TestRunJournalForeignEventIsRejectedBeforeTailRecovery(t *testing.T) {
	path, _ := journalCostFixture(t, 2)
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	original = append(original, []byte("{\"sequence\":4,\"run_id\":\"another\",\"kind\":\"future\"}\npartial")...)
	if err := os.WriteFile(path, original, 0600); err != nil {
		t.Fatal(err)
	}
	journal, err := openJournal(path)
	if err == nil {
		_ = journal.close()
		t.Fatal("a foreign run event was accepted into the journal")
	}
	corruption, ok := err.(*recordlog.Corruption)
	if !ok || corruption.Problem.Code != "identity_mismatch" ||
		corruption.Problem.Sequence != 4 || corruption.Problem.Attributed {
		t.Fatalf("conflicting identity was attributed or misclassified: %v", err)
	}
	after, readErr := os.ReadFile(path)
	if readErr != nil || !bytes.Equal(after, original) {
		t.Fatalf("conflicting complete record or tail changed: %v", readErr)
	}
}

func TestSharedAndOrchestrationMetadataFailureStaysFatal(t *testing.T) {
	for _, test := range []struct {
		file, context string
	}{
		{"intents.jsonl", "shared intent metadata"},
		{"queues/broken.jsonl", "queue orchestration metadata"},
		{"goals/broken.jsonl", "goal orchestration metadata"},
		{"recovery/releases.jsonl", "recovery release registry"},
	} {
		t.Run(test.file, func(t *testing.T) {
			directory := t.TempDir()
			path := filepath.Join(directory, filepath.FromSlash(test.file))
			if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				t.Fatal(err)
			}
			original := []byte("{\"broken\":}\n")
			if err := os.WriteFile(path, original, 0600); err != nil {
				t.Fatal(err)
			}
			engine, err := newTestEngine(t, t.Context(), Config{Directory: directory})
			if err == nil {
				_ = engine.Close()
				t.Fatal("unavailable coordination metadata reported a ready runtime")
			}
			if !strings.Contains(err.Error(), test.context) {
				t.Fatalf("startup failure lost its component: %v", err)
			}
			preserved, readErr := os.ReadFile(path)
			if readErr != nil || !bytes.Equal(preserved, original) {
				t.Fatalf("fatal metadata was repaired or discarded: %v", readErr)
			}
		})
	}
	t.Run("damaged memory SQL", func(t *testing.T) {
		dir := t.TempDir()
		db := storagecheck.ProfileDB(t, dir)
		store, err := memory.OpenSQL(t.Context(), db)
		storagecheck.OK(t, err)
		_, err = store.Apply(t.Context(), memory.Change{Key: memory.Key{Scope: "user", ID: "bad"}, RequestID: "create", Content: "before"}, memory.Origin{Kind: "operator"})
		storagecheck.OK(t, err)
		storagecheck.OK(t, store.Close())
		storagecheck.OK(t, db.Write(t.Context(), func(tx *sql.Tx) error { _, err := tx.Exec(`UPDATE memory_event SET raw=x'7b'`); return err }))
		if _, err := stateboot.EngineStores(t.Context(), db, t.TempDir()); err == nil || !strings.Contains(err.Error(), "memory:") {
			t.Fatal("damaged memory accepted", err)
		}
		storagecheck.OK(t, db.Read(t.Context(), func(tx *sql.Tx) error {
			var raw string
			err := tx.QueryRow(`SELECT raw FROM memory_event`).Scan(&raw)
			if raw != "{" {
				t.Fatal("corrupt record rewritten", raw)
			}
			return err
		}))
	})
	t.Run("uncommitted release registry tail", func(t *testing.T) {
		directory := t.TempDir()
		path := filepath.Join(directory, "recovery", "releases.jsonl")
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(`{"v":1,"request_id":"tor`), 0600); err != nil {
			t.Fatal(err)
		}
		engine, err := newTestEngine(t, t.Context(), Config{Directory: directory})
		if err != nil {
			t.Fatalf("a torn registry tail stopped the engine: %v", err)
		}
		if err := engine.Close(); err != nil {
			t.Fatal(err)
		}
	})
}

func TestRunJournalInfrastructureErrorIsNotQuarantined(t *testing.T) {
	for _, folder := range []string{"runs", "processes"} {
		t.Run(folder, func(t *testing.T) {
			directory := t.TempDir()
			path := filepath.Join(directory, folder, "not-a-journal.jsonl")
			if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				t.Fatal(err)
			}
			target := filepath.Join(t.TempDir(), "owned-fixture")
			original := []byte("must not be opened as a journal")
			if err := os.WriteFile(target, original, 0600); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				got, readErr := os.ReadFile(target)
				if readErr != nil || !bytes.Equal(got, original) {
					t.Errorf("journal loader followed and changed another file: %v", readErr)
				}
			})
			if err := os.Symlink(target, path); err != nil {
				t.Fatal(err)
			}
			engine, err := newTestEngine(t, t.Context(), Config{Directory: directory})
			if err == nil {
				_ = engine.Close()
				t.Fatal("non-regular journal artifact was hidden as isolated corruption")
			}
		})
	}
}
