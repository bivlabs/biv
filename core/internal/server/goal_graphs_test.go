package server_test

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/bivlabs/biv/core/internal/server"
)

func TestGoalGraphsFeatureIsAdvertised(t *testing.T) {
	f := newCapabilityFixture(t, &capabilityBackend{})
	var runtime server.RuntimeInfo
	if err := json.Unmarshal(f.call(t, "", "GET", "/v1/capabilities", nil, 200), &runtime); err != nil ||
		!slices.Contains(runtime.Features, server.GoalGraphsFeature) {
		t.Fatalf("goal graph capability missing: %v %v", runtime.Features, err)
	}
}

func TestProcessLifetimeFeatureIsAdvertised(t *testing.T) {
	f := newCapabilityFixture(t, &capabilityBackend{})
	var runtime server.RuntimeInfo
	if err := json.Unmarshal(f.call(t, "", "GET", "/v1/capabilities", nil, 200), &runtime); err != nil ||
		!slices.Contains(runtime.Features, server.ProcessLifetimeFeature) || server.ProcessLifetimeFeature != "runtime.process-lifetime.v1" {
		t.Fatalf("process lifetime capability missing: %v %v", runtime.Features, err)
	}
}

func TestCompletionAuditFeatureIsAdvertised(t *testing.T) {
	f := newCapabilityFixture(t, &capabilityBackend{})
	var runtime server.RuntimeInfo
	if err := json.Unmarshal(f.call(t, "", "GET", "/v1/capabilities", nil, 200), &runtime); err != nil ||
		!slices.Contains(runtime.Features, server.CompletionAuditFeature) || server.CompletionAuditFeature != "runtime.completion-audit.v1" {
		t.Fatalf("completion audit capability missing: %v %v", runtime.Features, err)
	}
}

func TestHostedSearchFeatureIsAdvertised(t *testing.T) {
	f := newCapabilityFixture(t, &capabilityBackend{})
	var runtime server.RuntimeInfo
	if err := json.Unmarshal(f.call(t, "", "GET", "/v1/capabilities", nil, 200), &runtime); err != nil ||
		!slices.Contains(runtime.Features, server.HostedSearchFeature) || server.HostedSearchFeature != "runtime.hosted-search.v1" {
		t.Fatalf("hosted search capability missing: %v %v", runtime.Features, err)
	}
}

func TestGoalWriteScopesFeatureIsAdvertised(t *testing.T) {
	f := newCapabilityFixture(t, &capabilityBackend{})
	var runtime server.RuntimeInfo
	if err := json.Unmarshal(f.call(t, "", "GET", "/v1/capabilities", nil, 200), &runtime); err != nil ||
		!slices.Contains(runtime.Features, server.GoalWriteScopesFeature) || server.GoalWriteScopesFeature != "runtime.goal-write-scopes.v1" {
		t.Fatalf("goal write scope capability missing: %v %v", runtime.Features, err)
	}
}
