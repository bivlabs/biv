package control

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestRegistrationLimitsRoundTripAndOldRecordsLoad(t *testing.T) {
	f := setup(t)
	plain := request(f)
	limited := request(f)
	limited.RequestID, limited.MaxActiveRuns, limited.StopAtLeftPercent = "limited", 2, 20
	for _, bad := range []Limits{{MaxActiveRuns: -1}, {MaxActiveRuns: 65}, {StopAtLeftPercent: -1}, {StopAtLeftPercent: 100}} {
		r := limited
		r.RequestID, r.Limits = "bad", bad
		if _, err := f.store.Register(f.operator, r); !errors.Is(err, ErrInvalid) {
			t.Fatalf("limits %+v were accepted: %v", bad, err)
		}
	}
	first, _ := issue(t, f, plain)
	second, _ := issue(t, f, limited)
	if second.Client.MaxActiveRuns != 2 || second.Client.StopAtLeftPercent != 20 || first.Client.Limits != (Limits{}) {
		t.Fatalf("descriptors lost their limits: %+v %+v", first.Client, second.Client)
	}
	changed := limited
	changed.StopAtLeftPercent = 30
	if _, err := f.store.Register(f.operator, changed); !errors.Is(err, ErrConflict) {
		t.Fatalf("changed limits reused the registration: %v", err)
	}
	ledger, err := os.ReadFile(filepath.Join(f.dir, ledgerName))
	if err != nil {
		t.Fatal(err)
	}
	lines := bytes.Split(bytes.TrimSpace(ledger), []byte("\n"))
	if len(lines) != 3 || bytes.Contains(lines[1], []byte("max_active_runs")) ||
		bytes.Contains(lines[1], []byte("stop_at_left_percent")) || !bytes.Contains(lines[2], []byte(`"max_active_runs":2`)) {
		t.Fatalf("ledger records:\n%s", ledger)
	}
	if err := f.store.Close(); err != nil {
		t.Fatal(err)
	}
	f.store, err = Open(f.dir)
	if err != nil {
		t.Fatal(err)
	}
	if f.operator, err = f.store.Authenticate(f.token); err != nil {
		t.Fatal(err)
	}
	for _, want := range []Issued{first, second} {
		r := plain
		if want.Client.ID == second.Client.ID {
			r = limited
		}
		again, p := issue(t, f, r)
		if again.Token != want.Token || p.Descriptor().Limits != want.Client.Limits {
			t.Fatalf("reopened registration changed: %+v, was %+v", p.Descriptor(), want.Client)
		}
	}
}
