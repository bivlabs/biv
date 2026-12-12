package trust

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/store/sqlite"
)

func TestDecideBindsConsentToReviewedFingerprint(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	dir := t.TempDir()
	mustOK(t, os.Chmod(dir, 0700))
	path := filepath.Join(dir, "state.sqlite")
	open := func() Store {
		db, err := sqlite.Open(ctx, path, sqlite.Options{})
		mustOK(t, err)
		t.Cleanup(func() { mustOK(t, db.Close()) })
		s, err := OpenSQL(ctx, db)
		mustOK(t, err)
		return s
	}
	s := open()
	subject := Subject{KindHook, OriginUser, "check"}
	a, b := Fingerprint(strings.Repeat("a", 64)), Fingerprint(strings.Repeat("b", 64))
	get := func(current, previous Fingerprint, want Decision) Record {
		t.Helper()
		r, prev, err := s.Get(ctx, subject, current)
		mustOK(t, err)
		if r.Subject != subject || r.Fingerprint != current || r.Decision != want || prev != previous {
			t.Fatalf("effective %+v, CAS %q; want %s at %s, CAS %q", r, prev, want, current, previous)
		}
		return r
	}
	get(a, "", Undecided)
	if err := s.Decide(ctx, subject, b, a, Allowed); !errors.Is(err, ErrConflict) {
		t.Fatalf("non-empty expectation created a record: %v", err)
	}
	mustOK(t, s.Decide(ctx, subject, "", a, Allowed))
	s = open()
	original := get(a, a, Allowed)
	if original.CreatedAt.IsZero() || original.UpdatedAt != original.CreatedAt {
		t.Fatalf("first timestamps: %+v", original)
	}
	if r := get(b, a, Undecided); !r.UpdatedAt.IsZero() {
		t.Fatalf("inherited prior decision time: %+v", r)
	}
	mustOK(t, s.Decide(ctx, subject, a, b, Declined))
	for _, stale := range []Fingerprint{"", a} {
		if err := s.Decide(ctx, subject, stale, a, Allowed); !errors.Is(err, ErrConflict) {
			t.Fatalf("stale expected %q: %v", stale, err)
		}
	}
	revised := get(b, b, Declined)
	if revised.CreatedAt != original.CreatedAt || revised.UpdatedAt.IsZero() {
		t.Fatalf("replacement timestamps: %+v", revised)
	}
	get(a, b, Undecided)
	project := Subject{KindHook, OriginProject, "check"}
	mustOK(t, s.Decide(ctx, project, "", a, Undecided))
	rows, err := s.List(ctx)
	mustOK(t, err)
	if len(rows) != 2 || rows[0].Subject != project || rows[0].Decision != Undecided || rows[1] != revised {
		t.Fatalf("persisted records: %+v", rows)
	}
	if err := s.Decide(ctx, subject, b, b, Decision("allow")); err == nil {
		t.Fatal("accepted unknown decision")
	}
	get(b, b, Declined)
	mustOK(t, s.Decide(ctx, subject, b, b, Allowed))
	get(b, b, Allowed)
}
