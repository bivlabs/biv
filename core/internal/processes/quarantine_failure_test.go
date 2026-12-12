package processes

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/bivlabs/biv/core/internal/store/recordlog"
)

func TestRejectedProcessFileIsIsolatableOnlyAfterSuccessfulClose(t *testing.T) {
	for _, how := range []string{"corruption", "wrapped", "combined", "close-error", "read-error"} {
		t.Run(how, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "rejected.jsonl")
			if err := os.WriteFile(path, []byte("{}\n"), 0600); err != nil {
				t.Fatal(err)
			}
			file, err := os.OpenFile(path, os.O_RDWR, 0600)
			if err != nil {
				t.Fatal(err)
			}
			corruption := &recordlog.Corruption{Problem: recordlog.Problem{
				Kind: "process", ID: "rejected", Code: problemAdmissionMissing, Sequence: 1}, Cause: ErrInvalid}
			if how == "read-error" {
				if err := file.Close(); err != nil {
					t.Fatal(err)
				}
			}
			_, err = readSession(file, func([]byte, uint64) (Event, error) {
				switch how {
				case "wrapped":
					return Event{}, fmt.Errorf("validation boundary: %w", corruption)
				case "combined":
					return Event{}, errors.Join(corruption, os.ErrPermission)
				case "close-error":
					if err := file.Close(); err != nil {
						t.Fatal(err)
					}
				}
				return Event{}, corruption
			})
			_, direct := err.(*recordlog.Corruption)
			if err == nil || direct != (how == "corruption") {
				t.Fatalf("infrastructure/wrapped failure became isolatable: %T %v", err, err)
			}
			if how == "combined" && !errors.Is(err, os.ErrPermission) {
				t.Fatalf("permission error disappeared: %v", err)
			}
			if (how == "close-error" || how == "read-error") && !errors.Is(err, os.ErrClosed) {
				t.Fatalf("file failure disappeared: %v", err)
			}
			if _, err := file.Stat(); !errors.Is(err, os.ErrClosed) {
				t.Fatalf("rejected descriptor remained owned by caller: %v", err)
			}
		})
	}
}

func TestProcessInfrastructureFailureStopsStartupBeforeRecoveryWrites(t *testing.T) {
	directory := t.TempDir()
	record := quarantineRecord("a-intact", t.TempDir())
	record.State = Running
	body := processLine(t, Event{Sequence: 1, Kind: "state", Process: &record})
	path := filepath.Join(directory, record.ID+".jsonl")
	if err := os.WriteFile(path, body, 0600); err != nil {
		t.Fatal(err)
	}
	corrupt := filepath.Join(directory, "b-corrupt.jsonl")
	if err := os.WriteFile(corrupt, []byte("{broken}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(directory, "absent-target")
	link := filepath.Join(directory, "z-infrastructure.jsonl")
	if err := os.Symlink(missing, link); err != nil {
		t.Fatal(err)
	}
	manager, err := New(t.Context(), directory)
	if manager != nil || !errors.Is(err, os.ErrInvalid) {
		t.Fatalf("infrastructure error became isolated startup success: manager=%v error=%v", manager, err)
	}
	if _, ok := err.(*recordlog.Corruption); ok {
		t.Fatalf("open failure became complete corruption: %v", err)
	}
	actual, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(actual, body) {
		t.Fatalf("loader wrote recovery before finishing discovery: %v", err)
	}
	if target, err := os.Readlink(link); err != nil || target != missing {
		t.Fatalf("failed load replaced its original path: %q %v", target, err)
	}
}
