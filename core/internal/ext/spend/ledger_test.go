package spend

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/store/sqlite"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
)

var spendNoon = time.Date(2030, 1, 2, 12, 0, 0, 0, time.UTC)

func spendAt(at time.Time) func() time.Time { return func() time.Time { return at } }

func spendAmount(t *testing.T, value, code string) *Amount {
	t.Helper()
	a, err := ParseAmount(value, code)
	if err != nil {
		t.Fatal(err)
	}
	return &a
}

func spendLedger(t *testing.T, db *sqlite.DB, now func() time.Time, zone *time.Location) *Ledger {
	t.Helper()
	l, err := Open(t.Context(), db, now, zone)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func spendStatus(t *testing.T, l *Ledger, service string) Status {
	t.Helper()
	s, err := l.Status(t.Context(), service)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func spendReserveThree(t *testing.T, l *Ledger, price *Amount) {
	t.Helper()
	for i := range 3 {
		if _, err := l.Reserve(t.Context(), "notes", "search", fmt.Sprint("call-", i), price); err != nil {
			t.Fatalf("call %d: %v", i, err)
		}
	}
}

func TestSpendFourthCallRefused(t *testing.T) {
	ctx := t.Context()
	l := spendLedger(t, storagecheck.ProfileDB(t, t.TempDir()), spendAt(spendNoon), time.UTC)
	price := spendAmount(t, "0.30", "USD")
	if _, err := l.SetLimit(ctx, "notes", spendAmount(t, "1.00", "USD"), []Amount{*price}); err != nil {
		t.Fatal(err)
	}
	spendReserveThree(t, l, price)
	_, err := l.Reserve(ctx, "notes", "search", "call-3", price)
	var r *Refusal
	if !errors.Is(err, ErrOverLimit) || !errors.As(err, &r) || r.Spent.Micros != 900_000 || r.Limit.Micros != 1_000_000 {
		t.Fatalf("fourth call: %v", err)
	}
	if s := spendStatus(t, l, "notes"); !slices.Equal(s.SpentToday, []Amount{{900_000, "USD"}}) {
		t.Fatalf("a refused call was booked: %+v", s)
	}
	if _, err := l.SetLimit(ctx, "notes", spendAmount(t, "1.20", "USD"), []Amount{*price}); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Reserve(ctx, "notes", "search", "call-4", price); err != nil {
		t.Fatalf("call up to the limit: %v", err)
	}
}

func TestSpendReportedAmountReplacesDeclared(t *testing.T) {
	ctx := t.Context()
	l := spendLedger(t, storagecheck.ProfileDB(t, t.TempDir()), spendAt(spendNoon), time.UTC)
	price := spendAmount(t, "0.30", "USD")
	higher, err := l.Reserve(ctx, "notes", "search", "a", price)
	if err != nil || higher == 0 {
		t.Fatal(higher, err)
	}
	other, err := l.Reserve(ctx, "notes", "search", "b", price)
	if err != nil {
		t.Fatal(err)
	}
	if err := l.Settle(ctx, higher, spendAmount(t, "0.45", "USD")); err != nil {
		t.Fatal(err)
	}
	if err := l.Settle(ctx, other, spendAmount(t, "0.10", "EUR")); err != nil {
		t.Fatal(err)
	}
	if s := spendStatus(t, l, "notes"); !slices.Equal(s.SpentToday, []Amount{{750_000, "USD"}}) {
		t.Fatalf("spent: %+v", s.SpentToday)
	}
}

func TestSpendUnmeasurableToolCannotRunUnderLimit(t *testing.T) {
	ctx := t.Context()
	l := spendLedger(t, storagecheck.ProfileDB(t, t.TempDir()), spendAt(spendNoon), time.UTC)
	limit := spendAmount(t, "1.00", "USD")
	for _, offered := range [][]Amount{nil, {*spendAmount(t, "0.30", "EUR")}} {
		if _, err := l.SetLimit(ctx, "notes", limit, offered); !errors.Is(err, ErrUnmeasurable) {
			t.Fatalf("limit without a price in its currency: %v", err)
		}
	}
	if s := spendStatus(t, l, "notes"); s.Limit != nil {
		t.Fatalf("an unenforceable limit was kept: %+v", s)
	}
	if _, err := l.SetLimit(ctx, "notes", limit, []Amount{*spendAmount(t, "0.30", "USD")}); err != nil {
		t.Fatal(err)
	}
	for _, price := range []*Amount{nil, spendAmount(t, "0.01", "EUR")} {
		if _, err := l.Reserve(ctx, "notes", "read", "call", price); !errors.Is(err, ErrUnmeasurable) {
			t.Fatalf("price %v under a limit: %v", price, err)
		}
	}
	if s, err := l.SetLimit(ctx, "notes", nil, nil); err != nil || s.Limit != nil {
		t.Fatal(s, err)
	}
	if charge, err := l.Reserve(ctx, "notes", "read", "call", nil); err != nil || charge != 0 {
		t.Fatal(charge, err)
	}
}

func TestSpendDayRollsOverAtLocalMidnight(t *testing.T) {
	zone := time.FixedZone("plus9", 9*60*60)
	now := time.Date(2030, 1, 2, 23, 50, 0, 0, zone)
	l := spendLedger(t, storagecheck.ProfileDB(t, t.TempDir()), func() time.Time { return now }, zone)
	price := spendAmount(t, "0.30", "USD")
	if _, err := l.SetLimit(t.Context(), "notes", spendAmount(t, "1.00", "USD"), []Amount{*price}); err != nil {
		t.Fatal(err)
	}
	spendReserveThree(t, l, price)
	if _, err := l.Reserve(t.Context(), "notes", "search", "late", price); !errors.Is(err, ErrOverLimit) {
		t.Fatal(err)
	}
	now = now.Add(20 * time.Minute)
	if _, err := l.Reserve(t.Context(), "notes", "search", "next-day", price); err != nil {
		t.Fatalf("a new day kept yesterday's spending: %v", err)
	}
}

func TestSpendLedgerSurvivesReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.sqlite")
	db := storagecheck.Database(t, path)
	l := spendLedger(t, db, spendAt(spendNoon), time.UTC)
	price := spendAmount(t, "0.30", "USD")
	if _, err := l.SetLimit(t.Context(), "notes", spendAmount(t, "1.00", "USD"), []Amount{*price}); err != nil {
		t.Fatal(err)
	}
	spendReserveThree(t, l, price)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	again := spendLedger(t, storagecheck.Database(t, path), spendAt(spendNoon), time.UTC)
	if _, err := again.Reserve(t.Context(), "notes", "search", "call-3", price); !errors.Is(err, ErrOverLimit) {
		t.Fatalf("after reopening: %v", err)
	}
}

func TestSpendAmountForms(t *testing.T) {
	for _, tc := range []struct {
		entry  string
		micros int64
		ok     bool
	}{
		{`{"amount":"0.30","currency":"USD"}`, 300_000, true},
		{`{"amount":0.3,"currency":"USD"}`, 300_000, true},
		{`{"amount":"12","currency":"KRW"}`, 12_000_000, true},
		{`{"amount":"1.234567","currency":"USD"}`, 1_234_567, true},
		{`{"amount":"-1","currency":"USD"}`, 0, false},
		{`{"amount":"1e3","currency":"USD"}`, 0, false},
		{`{"amount":"0.1234567","currency":"USD"}`, 0, false},
		{`{"amount":"01","currency":"USD"}`, 0, false},
		{`{"amount":"1","currency":"usd"}`, 0, false},
		{`{"amount":"1"}`, 0, false},
		{`"1 USD"`, 0, false},
		{`null`, 0, false},
	} {
		got := FromMeta(json.RawMessage(`{"`+PriceKey+`":`+tc.entry+`}`), PriceKey)
		if (got != nil) != tc.ok || got != nil && got.Micros != tc.micros {
			t.Errorf("%s: %+v", tc.entry, got)
		}
	}
	if FromMeta(nil, PriceKey) != nil || FromMeta(json.RawMessage(`[1]`), PriceKey) != nil {
		t.Error("a missing or malformed _meta read as an amount")
	}
	for micros, want := range map[int64]string{300_000: `{"amount":"0.30","currency":"USD"}`, 1_234_567: `{"amount":"1.234567","currency":"USD"}`, 5_000_000: `{"amount":"5.00","currency":"USD"}`} {
		data, err := json.Marshal(Amount{micros, "USD"})
		if err != nil || string(data) != want {
			t.Errorf("%d: %s %v", micros, data, err)
		}
	}
}
