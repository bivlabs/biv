package service

import (
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/quota"
	"github.com/bivlabs/biv/core/internal/testdata/statefixture"
	p "github.com/bivlabs/biv/core/protocol"
)

func TestOnlyFreshAccountBoundReadingsReachScreens(t *testing.T) {
	ctx := t.Context()
	s := statefixture.Stores(t, t.TempDir())
	now := time.Date(2026, 11, 28, 13, 0, 0, 0, time.FixedZone("fixture", 9*3600))
	read := quota.Status{Provider: "openai", Auth: "oauth", BindingID: "current", ObservedAt: now, Source: "response", Windows: []quota.Window{
		{Name: "five_hour", UsedPercent: 100}, {Name: "seven_day", UsedPercent: 75, ResetAt: new(now.Add(2 * time.Hour))},
		{Name: "expired", UsedPercent: 2, ResetAt: &now},
	}}
	if err := s.Quota.Record(read); err != nil {
		t.Fatal(err)
	}
	for _, route := range []struct{ provider, auth, binding string }{{"openai", "oauth", "old"}, {"anthropic", "oauth", "signed-out"}, {"openai", "api_key", "current"}} {
		read.Provider, read.Auth, read.BindingID = route.provider, route.auth, route.binding
		if err := s.Quota.Record(read); err != nil {
			t.Fatal(err)
		}
	}
	lang, err := OpenLanguage(ctx, s.Roster)
	if err != nil {
		t.Fatal(err)
	}
	if err := lang.Set(ctx, "ko"); err != nil {
		t.Fatal(err)
	}
	if err := lang.Admit(ctx, func(string) error { return nil }); err != nil {
		t.Fatal(err)
	}
	updates := 0
	l := SubscriptionLimits{Store: s.Quota, Language: lang, Now: func() time.Time { return now }, Subscriptions: func() (map[string]string, <-chan struct{}) { return map[string]string{"openai": "current"}, nil }, publish: func(p.QuotaResult) error { updates++; return nil }}
	got, wake, err := l.refresh(ctx)
	if err != nil || len(got.Windows) != 2 || !wake.until.Equal(now.Add(quota.FreshFor)) {
		t.Fatalf("fresh: %+v %v", got, err)
	}
	a, b := got.Windows[0], got.Windows[1]
	if a.RemainingPercent == nil || *a.RemainingPercent != 0 || a.ResetsAt != nil || b.Display.Title != "ChatGPT · 주간 · 25% 남음" || b.Display.Summary != "15시에 채워져요" {
		t.Fatal(a, b)
	}
	if _, _, err := l.refresh(ctx); err != nil || updates != 1 {
		t.Fatalf("duplicate update %d %v", updates, err)
	}
	now = now.Add(quota.FreshFor)
	got, _, err = l.refresh(ctx)
	if err != nil || len(got.Windows) != 0 || updates != 2 {
		t.Fatalf("expired: %+v updates %d %v", got, updates, err)
	}
}
