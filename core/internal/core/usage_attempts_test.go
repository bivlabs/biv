package core

import (
	"testing"

	"github.com/bivlabs/biv/core/internal/provider"
)

func TestUsageAttemptKindsAndLegacyUnknown(t *testing.T) {
	events := []Event{
		{Kind: "compaction_started"},
		{Kind: "model_metrics", Purpose: "compaction", ModelMetrics: &ModelMetrics{}},
		{Kind: "usage", Purpose: "compaction", Usage: &provider.Usage{}},
		{Kind: "model_request"},
		{Kind: "model_metrics", ModelMetrics: &ModelMetrics{}},
		{Kind: "usage", Purpose: "failed_attempt", Usage: &provider.Usage{}},
		{Kind: "model_request"},
	}
	var attempts []usageAttempt
	for _, event := range events {
		attempts = appendUsageAttempt(attempts, event)
	}
	if len(attempts) != 3 || attempts[0].purpose != "compaction" || attempts[0].metrics.Succeeded ||
		attempts[0].usage == nil || attempts[1].purpose != "failed_attempt" || attempts[1].usage == nil ||
		attempts[2].metrics != nil || attempts[2].usage != nil {
		t.Fatalf("attempts: %+v", attempts)
	}
	legacy := appendUsageAttempt(nil, Event{Kind: "usage", Usage: &provider.Usage{Known: true, InputTokens: 7}})
	if len(legacy) != 1 || legacy[0].usage.Normalized != nil || legacy[0].metrics != nil {
		t.Fatalf("legacy observations were invented: %+v", legacy)
	}
}
