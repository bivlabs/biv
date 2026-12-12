package modelroster

import (
	"encoding/json"
	"testing"
)

func TestCapabilitiesComeFromTheRecordOrWholeCuratedWords(t *testing.T) {
	yes := func(source string) Fact { return Fact{Value: FactYes, Source: source} }
	unknown := Fact{Value: FactUnknown}
	for _, tc := range []struct {
		provider, model, record string
		want                    Facts
	}{
		{"openai", "gpt-6.1-codex-mini", "", Facts{Fast: yes("curated"), Deep: unknown, Vision: unknown}},
		{"openai", "gpt-6.1-minimal", "", Facts{Fast: unknown, Deep: unknown, Vision: unknown}},
		{"openai", "claude-opus-5-5", "", Facts{Fast: unknown, Deep: unknown, Vision: unknown}},
		{"anthropic", "claude-opus-5-5", "", Facts{Fast: unknown, Deep: yes("curated"), Vision: unknown}},
		{"anthropic", "Claude-Haiku-5", "", Facts{Fast: yes("curated"), Deep: unknown, Vision: unknown}},
		{"openai", "gpt-6.1-sol", `{"input_modalities":["text","image"]}`, Facts{Fast: unknown, Deep: unknown, Vision: yes("catalog")}},
		{"openai", "gpt-6.1-sol", `{"input_modalities":["text"]}`, Facts{Fast: unknown, Deep: unknown, Vision: Fact{Value: FactNo, Source: "catalog"}}},
		{"openai", "gpt-6.1-sol", `{"slug":"gpt-6.1-sol"}`, Facts{Fast: unknown, Deep: unknown, Vision: unknown}},
	} {
		var record json.RawMessage
		if tc.record != "" {
			record = json.RawMessage(tc.record)
		}
		if got := Capabilities(tc.provider, tc.model, record); got != tc.want {
			t.Errorf("%s/%s %s: %+v", tc.provider, tc.model, tc.record, got)
		}
	}
}

func TestResolveProfilePrefersTheCurrentProviderAndNeverAnUnknownFact(t *testing.T) {
	candidates := []Candidate{
		{Provider: "openai", Model: "first", Facts: Capabilities("openai", "first", nil)},
		{Provider: "anthropic", Model: "claude-haiku-5", Facts: Capabilities("anthropic", "claude-haiku-5", nil)},
		{Provider: "openai", Model: "gpt-mini", Facts: Capabilities("openai", "gpt-mini", nil)},
		{Provider: "openai", Model: "gpt-mini-2", Facts: Capabilities("openai", "gpt-mini-2", nil)},
	}
	if got, ok := chooseProfile("fast", "openai", candidates); !ok || got.Model != "gpt-mini" {
		t.Fatalf("fast on openai = %+v %v", got, ok)
	}
	if got, ok := chooseProfile("fast", "anthropic", candidates); !ok || got.Model != "claude-haiku-5" {
		t.Fatalf("fast on anthropic = %+v %v", got, ok)
	}
	for _, profile := range []string{"deep", "vision", "cheap"} {
		if got, ok := chooseProfile(profile, "openai", candidates); ok {
			t.Fatalf("%s picked %+v from unknown facts", profile, got)
		}
	}
}
