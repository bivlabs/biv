package openai

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/bivlabs/biv/core/internal/provider"
)

func usageReset(header http.Header, body json.Number, now time.Time) time.Time {
	reset, _ := body.Float64()
	if reset <= 0 {
		for _, window := range []string{"primary", "secondary"} {
			used, usedErr := strconv.ParseFloat(header.Get("x-codex-"+window+"-used-percent"), 64)
			at, atErr := strconv.ParseFloat(header.Get("x-codex-"+window+"-reset-at"), 64)
			if usedErr == nil && atErr == nil && used >= 100 && at > reset {
				reset = at
			}
		}
	}
	if reset <= float64(now.Unix()) || reset > float64(now.Add(35*24*time.Hour).Unix()) {
		return time.Time{}
	}
	return time.Unix(int64(reset), 0).UTC()
}

func quotaStatus(header http.Header, now time.Time) *provider.Quota {
	var quota provider.Quota
	for _, name := range []string{"primary", "secondary"} {
		used, err := strconv.ParseFloat(header.Get("x-codex-"+name+"-used-percent"), 64)
		if err != nil || math.IsNaN(used) || used < 0 {
			continue
		}
		window := provider.QuotaWindow{Name: name, UsedPercent: min(used, 100)}
		if minutes, err := strconv.Atoi(header.Get("x-codex-" + name + "-window-minutes")); err == nil && minutes > 0 {
			window.Minutes = minutes
		}
		at, err := strconv.ParseFloat(header.Get("x-codex-"+name+"-reset-at"), 64)
		if err == nil && math.Abs(at-float64(now.Unix())) <= float64(35*24*time.Hour/time.Second) {
			window.ResetAt = time.Unix(int64(at), 0).UTC()
		}
		quota.Windows = append(quota.Windows, window)
	}
	if len(quota.Windows) == 0 {
		return nil
	}
	return &quota
}

type usageWindow struct {
	UsedPercent   *float64 `json:"used_percent"`
	WindowSeconds float64  `json:"limit_window_seconds"`
	ResetAfter    float64  `json:"reset_after_seconds"`
	ResetAt       float64  `json:"reset_at"`
}

var _ provider.QuotaReader = (*Client)(nil)

func (c *Client) ReadQuota(ctx context.Context, credential provider.Credential) (*provider.Quota, error) {
	if credential.Mode != provider.OAuth {
		return nil, provider.ErrInvalidInput
	}
	data, err := c.readModels(ctx, strings.TrimSuffix(codexEndpoint, "/codex/responses")+"/wham/usage", credential)
	if err != nil {
		return nil, err
	}
	var body struct {
		RateLimit struct {
			Primary   *usageWindow `json:"primary_window"`
			Secondary *usageWindow `json:"secondary_window"`
		} `json:"rate_limit"`
	}
	if json.Unmarshal(data, &body) != nil {
		return nil, ErrProtocol
	}
	now := float64(time.Now().Unix())
	horizon := float64(35 * 24 * time.Hour / time.Second)
	var quota provider.Quota
	for _, entry := range []struct {
		name   string
		window *usageWindow
	}{{"primary", body.RateLimit.Primary}, {"secondary", body.RateLimit.Secondary}} {
		if entry.window == nil || entry.window.UsedPercent == nil || *entry.window.UsedPercent < 0 {
			continue
		}
		window := provider.QuotaWindow{Name: entry.name, UsedPercent: min(*entry.window.UsedPercent, 100)}
		if seconds := entry.window.WindowSeconds; seconds >= 60 && seconds <= horizon {
			window.Minutes = int(math.Round(seconds / 60))
		}
		at := entry.window.ResetAt
		if at > 1e12 {
			at /= 1000
		}
		if at <= 0 && entry.window.ResetAfter > 0 {
			at = now + entry.window.ResetAfter
		}
		if at > 0 && math.Abs(at-now) <= horizon {
			window.ResetAt = time.Unix(int64(at), 0).UTC()
		}
		quota.Windows = append(quota.Windows, window)
	}
	if len(quota.Windows) == 0 {
		return nil, ErrProtocol
	}
	return &quota, nil
}
