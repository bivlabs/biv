package openai_test

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/provider/openai"
)

func TestUsageLimitCarriesItsReasonAndResetTime(t *testing.T) {
	reset := time.Now().Add(3 * time.Hour).Unix()
	resetText := strconv.FormatInt(reset, 10)
	for _, test := range []struct {
		name      string
		headers   map[string]string
		body      string
		code      string
		wantReset bool
	}{
		{"reset in the body", nil,
			fmt.Sprintf(`{"error":{"type":"usage_limit_reached","message":"synthetic-secret-echo","resets_at":%d}}`, reset),
			"usage_limit_reached", true},
		{"reset in the headers", map[string]string{
			"x-codex-primary-used-percent": "100", "x-codex-primary-reset-at": resetText,
			"x-codex-secondary-used-percent": "40", "x-codex-secondary-reset-at": strconv.FormatInt(reset+86400, 10)},
			`{"error":{"type":"usage_limit_reached"}}`, "usage_limit_reached", true},
		{"stale reset", nil, `{"error":{"type":"usage_limit_reached","resets_at":1000}}`, "usage_limit_reached", false},
		{"plain rate limit", map[string]string{
			"x-codex-primary-used-percent": "100", "x-codex-primary-reset-at": resetText},
			`{"error":{"code":"rate_limit_exceeded"}}`, "rate_limit_exceeded", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			client := wireClient(t, func(w http.ResponseWriter, _ *http.Request) {
				for name, value := range test.headers {
					w.Header().Set(name, value)
				}
				w.WriteHeader(http.StatusTooManyRequests)
				if _, err := io.WriteString(w, test.body); err != nil {
					t.Error(err)
				}
			})
			_, err := client.Complete(t.Context(), input(provider.OAuth), nil)
			var httpErr *provider.HTTPError
			if !errors.As(err, &httpErr) || httpErr.Code != test.code || strings.Contains(err.Error(), "synthetic-secret-echo") {
				t.Fatalf("reason lost or body exposed: %v", err)
			}
			if got := !httpErr.ResetAt.IsZero(); got != test.wantReset || got && httpErr.ResetAt.Unix() != reset {
				t.Fatalf("reset time %v, want set %v at %d", httpErr.ResetAt, test.wantReset, reset)
			}
			failure := provider.Classify(err)
			if failure.Category != "rate_limit" || failure.Code != test.code ||
				failure.Retryable != (test.code == "rate_limit_exceeded") {
				t.Fatalf("classified as %+v", failure)
			}
		})
	}
}

func TestSubscriptionResponsesReportPlanWindows(t *testing.T) {
	reset := time.Now().Add(2 * time.Hour).Unix()
	headers := map[string]string{
		"x-codex-primary-used-percent": "37.5", "x-codex-primary-window-minutes": "300",
		"x-codex-primary-reset-at":       strconv.FormatInt(reset, 10),
		"x-codex-secondary-used-percent": "140", "x-codex-secondary-window-minutes": "10080",
		"x-codex-secondary-reset-at": strconv.FormatInt(reset+90*86400, 10),
	}
	for _, status := range []int{http.StatusOK, http.StatusTooManyRequests} {
		client := wireClient(t, func(w http.ResponseWriter, _ *http.Request) {
			for name, value := range headers {
				w.Header().Set(name, value)
			}
			if status == http.StatusOK {
				sendEvents(t, w, emptyComplete)
				return
			}
			w.WriteHeader(status)
			if _, err := io.WriteString(w, `{"error":{"code":"rate_limit_exceeded"}}`); err != nil {
				t.Error(err)
			}
		})
		turn, err := client.Complete(t.Context(), input(provider.OAuth), nil)
		quota := turn.Quota
		if status != http.StatusOK {
			quota = provider.QuotaOf(err)
		} else if err != nil {
			t.Fatal(err)
		}
		if quota == nil || len(quota.Windows) != 2 {
			t.Fatalf("status %d: plan windows were not read: %+v", status, quota)
		}
		primary, secondary := quota.Windows[0], quota.Windows[1]
		if primary.Name != "primary" || primary.UsedPercent != 37.5 || primary.Minutes != 300 ||
			primary.ResetAt.Unix() != reset || secondary.Name != "secondary" || secondary.UsedPercent != 100 ||
			secondary.Minutes != 10080 || !secondary.ResetAt.IsZero() {
			t.Fatalf("status %d: windows read as %+v", status, quota.Windows)
		}
	}
	silent := wireClient(t, func(w http.ResponseWriter, _ *http.Request) { sendEvents(t, w, emptyComplete) })
	if turn, err := silent.Complete(t.Context(), input(provider.OAuth), nil); err != nil || turn.Quota != nil {
		t.Fatalf("a response without the headers produced plan windows: %+v, %v", turn.Quota, err)
	}
}

func TestReadQuotaAsksTheUsageEndpointWithTheSubscriptionLogin(t *testing.T) {
	credential := input(provider.OAuth).Credential
	reset := time.Now().Add(3 * time.Hour).Unix()
	client := wireClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/backend-api/wham/usage" ||
			r.Header.Get("Authorization") != "Bearer "+credential.AccessToken ||
			r.Header.Get("ChatGPT-Account-Id") != credential.AccountID {
			t.Errorf("unexpected usage read: %s %s", r.Method, r.URL.Path)
		}
		body := fmt.Sprintf(`{"plan_type":"pro","rate_limit":{"primary_window":{"used_percent":64,`+
			`"limit_window_seconds":18000,"reset_at":%d},"secondary_window":{"used_percent":7.5,`+
			`"limit_window_seconds":604800,"reset_after_seconds":7200}}}`, reset*1000)
		if _, err := io.WriteString(w, body); err != nil {
			t.Error(err)
		}
	})
	before := time.Now().Unix()
	quota, err := client.ReadQuota(t.Context(), credential)
	if err != nil || len(quota.Windows) != 2 {
		t.Fatalf("plan windows were not read: %+v, %v", quota, err)
	}
	primary, secondary := quota.Windows[0], quota.Windows[1]
	if primary.Name != "primary" || primary.UsedPercent != 64 || primary.Minutes != 300 || primary.ResetAt.Unix() != reset ||
		secondary.Name != "secondary" || secondary.UsedPercent != 7.5 || secondary.Minutes != 10080 ||
		secondary.ResetAt.Unix() < before+7200 || secondary.ResetAt.Unix() > time.Now().Unix()+7200 {
		t.Fatalf("windows read as %+v", quota.Windows)
	}
	if _, err := client.ReadQuota(t.Context(), input(provider.APIKey).Credential); !errors.Is(err, provider.ErrInvalidInput) {
		t.Fatalf("an API key was asked for plan windows: %v", err)
	}
	windowless := wireClient(t, func(w http.ResponseWriter, _ *http.Request) {
		if _, err := io.WriteString(w, `{"plan_type":"pro"}`); err != nil {
			t.Error(err)
		}
	})
	if _, err := windowless.ReadQuota(t.Context(), credential); !errors.Is(err, openai.ErrProtocol) {
		t.Fatalf("an answer without plan windows was accepted: %v", err)
	}
}
