package quota_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/quota"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
)

var start = time.Date(2026, 11, 12, 1, 0, 0, 0, time.UTC)

func status(binding string, at time.Time, used float64) quota.Status {
	reset := at.Add(time.Hour)
	return quota.Status{Provider: "openai", Auth: "oauth", BindingID: binding, ObservedAt: at, Source: "response",
		Windows: []quota.Window{{Name: "primary", UsedPercent: used, Minutes: 300, ResetAt: &reset},
			{Name: "secondary", UsedPercent: 5}}}
}

func listed(t *testing.T, store quota.Recorder) string {
	t.Helper()
	statuses, err := store.List()
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(statuses)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestStoreKeepsTheLatestStatusOfEachRouteAcrossRestarts(t *testing.T) {
	directory := t.TempDir()
	store, err := quota.OpenSQL(t.Context(), storagecheck.ProfileDB(t, directory))
	if err != nil {
		t.Fatal(err)
	}
	first, other, latest := status("a", start, 10), status("b", start.Add(time.Minute), 20), status("a", start.Add(2*time.Minute), 90)
	for _, entry := range []quota.Status{first, other, latest} {
		if err := store.Record(entry); err != nil {
			t.Fatal(err)
		}
	}
	want, err := json.Marshal([]quota.Status{latest, other})
	if err != nil {
		t.Fatal(err)
	}
	reopened, err := quota.OpenSQL(t.Context(), storagecheck.ProfileDB(t, directory))
	if err != nil {
		t.Fatal(err)
	}
	if got := listed(t, reopened); got != string(want) {
		t.Fatalf("stored %s, want %s", got, want)
	}
}

func TestStoreKeepsForRoutingTheWindowsALaterReportOmits(t *testing.T) {
	directory := t.TempDir()
	store, err := quota.OpenSQL(t.Context(), storagecheck.ProfileDB(t, directory))
	if err != nil {
		t.Fatal(err)
	}
	week, soon := start.Add(5*24*time.Hour), start.Add(30*time.Second)
	query := quota.Status{Provider: "anthropic", Auth: "oauth", ObservedAt: start, Source: "query",
		Windows: []quota.Window{{Name: "five_hour", UsedPercent: 30, ResetAt: &soon},
			{Name: "seven_day", UsedPercent: 40, ResetAt: &week}, {Name: "seven_day_fable", UsedPercent: 85, ResetAt: &week}}}
	response := quota.Status{Provider: "anthropic", Auth: "oauth", ObservedAt: start.Add(time.Minute), Source: "response",
		Windows: []quota.Window{{Name: "seven_day", UsedPercent: 42, ResetAt: &week}}}
	again := quota.Status{Provider: "anthropic", Auth: "oauth", ObservedAt: start.Add(2 * time.Minute), Source: "response",
		Windows: []quota.Window{{Name: "seven_day_fable", UsedPercent: 90, ResetAt: &week}}}
	routed := func(store quota.Recorder) string {
		t.Helper()
		statuses, err := store.Routing()
		if err != nil || len(statuses) != 1 {
			t.Fatalf("routing %+v: %v", statuses, err)
		}
		data, err := json.Marshal(statuses[0].Windows)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	windows := func(entries ...quota.Window) string {
		data, err := json.Marshal(entries)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	for _, entry := range []quota.Status{query, response} {
		if err := store.Record(entry); err != nil {
			t.Fatal(err)
		}
	}
	reopened, err := quota.OpenSQL(t.Context(), storagecheck.ProfileDB(t, directory))
	if err != nil {
		t.Fatal(err)
	}
	if want, err := json.Marshal([]quota.Status{response}); err != nil || listed(t, reopened) != string(want) {
		t.Fatalf("published %s, want %s", listed(t, reopened), want)
	}
	if got, want := routed(reopened), windows(response.Windows[0], query.Windows[2]); got != want {
		t.Fatalf("routing reads %s, want %s", got, want)
	}
	if err := reopened.Record(again); err != nil {
		t.Fatal(err)
	}
	if got, want := routed(reopened), windows(again.Windows[0], response.Windows[0]); got != want {
		t.Fatalf("routing reads %s, want %s", got, want)
	}
}

func TestStoreRefusesStatusesItCouldNotServe(t *testing.T) {
	store, err := quota.OpenSQL(t.Context(), storagecheck.ProfileDB(t, t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*quota.Status){
		"no provider":      func(s *quota.Status) { s.Provider = "" },
		"unknown source":   func(s *quota.Status) { s.Source = "guess" },
		"no time":          func(s *quota.Status) { s.ObservedAt = time.Time{} },
		"no windows":       func(s *quota.Status) { s.Windows = nil },
		"more than whole":  func(s *quota.Status) { s.Windows[0].UsedPercent = 100.5 },
		"not a number":     func(s *quota.Status) { s.Windows[0].UsedPercent = math.NaN() },
		"unnamed window":   func(s *quota.Status) { s.Windows[1].Name = "" },
		"control in route": func(s *quota.Status) { s.BindingID = "a\nb" },
	} {
		entry := status("a", start, 10)
		change(&entry)
		if err := store.Record(entry); !errors.Is(err, quota.ErrInvalid) {
			t.Fatalf("%s was accepted: %v", name, err)
		}
	}
	if got := listed(t, store); got != "null" {
		t.Fatalf("a refused status was stored: %s", got)
	}
}

func TestStoreReplacesADocumentItCannotReadAndStaysBounded(t *testing.T) {
	directory := t.TempDir()
	store, err := quota.OpenSQL(t.Context(), storagecheck.ProfileDB(t, directory))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "legacy.json"), []byte(`{"version":2}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := quota.ReadLegacy(filepath.Join(directory, "legacy.json")); !errors.Is(err, quota.ErrUnreadable) {
		t.Fatalf("an unknown document version was read: %v", err)
	}
	for i := range 40 {
		if err := store.Record(status(fmt.Sprintf("account-%02d", i), start.Add(time.Duration(i)*time.Minute), 10)); err != nil {
			t.Fatal(err)
		}
	}
	statuses, err := store.List()
	if err != nil || len(statuses) != 32 || statuses[0].BindingID != "account-39" || statuses[31].BindingID != "account-08" {
		t.Fatalf("kept %d statuses, error %v", len(statuses), err)
	}
}

func TestAFamilyWindowLimitsOnlyThatFamilysModels(t *testing.T) {
	for _, tc := range []struct {
		window, model string
		limits        bool
	}{
		{"seven_day", "claude-opus-5-5", true},
		{"five_hour", "gpt-6.2-sol", true},
		{"primary", "gpt-6.2-sol", true},
		{"seven_day_fable", "claude-fable-5-2", true},
		{"seven_day_fable", "claude-opus-5-5", false},
		{"seven_day_opus", "claude-opus-5-5", true},
		{"five_hour_sonnet", "claude-haiku-5-5", false},
		{"seven_day_oauth_apps", "claude-opus-5-5", true},
	} {
		if got := (quota.Window{Name: tc.window}).Limits(tc.model); got != tc.limits {
			t.Errorf("window %s limits %s: %v, want %v", tc.window, tc.model, got, tc.limits)
		}
	}
}
