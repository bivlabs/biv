package protocol

import (
	"fmt"
	"slices"
)

func ModeSlot(mode string) string {
	if mode == "plan" || mode == "work" {
		return mode
	}
	return ""
}

func RecommendedModelSlots() []ModelSlot {
	claude := func(model, effort string) ModelDefault {
		return ModelDefault{Provider: "anthropic", Auth: "oauth", Model: model, Effort: effort}
	}
	gpt := func(model, effort string) ModelDefault {
		return ModelDefault{Provider: "openai", Auth: "oauth", Model: model, Effort: effort}
	}
	slot := func(name string, primary, fallback ModelDefault) ModelSlot {
		return ModelSlot{Name: name, Primary: primary, Fallback: &fallback, SwitchAt: 20, StopAt: 3}
	}
	return []ModelSlot{
		slot("plan", claude("claude-opus-5-6", "xhigh"), gpt("gpt-6.3-astra", "xhigh")),
		slot("work", gpt("gpt-6.2-sol", "xhigh"), claude("claude-sonnet-5-6", "xhigh")),
		slot("review", claude("claude-opus-5-6", "xhigh"), gpt("gpt-6.3-astra", "xhigh")),
		slot("light", claude("claude-haiku-5-5", "high"), gpt("gpt-6-luna", "medium")),
		slot("consult", gpt("gpt-6.3-astra", "max"), claude("claude-opus-5-6", "xhigh")),
		slot("engineering", gpt("gpt-6.3-astra", "xhigh"), claude("claude-opus-5-6", "xhigh")),
		slot("frontend", claude("claude-opus-5-6", "xhigh"), gpt("gpt-6.2-sol", "xhigh")),
		slot("design", gpt("gpt-6.3-astra", "xhigh"), claude("claude-opus-5-6", "xhigh")),
		slot("repair", claude("claude-opus-5-6", "xhigh"), gpt("gpt-6.3-astra", "xhigh")),
		slot("documents", gpt("gpt-6.3-astra", "high"), claude("claude-opus-5-6", "xhigh")),
		slot("research", gpt("gpt-6.2-sol", "high"), claude("claude-sonnet-5-6", "high")),
		slot("explore", gpt("gpt-6-luna", "high"), claude("claude-haiku-5-5", "high")),
		slot("visual-check", claude("claude-opus-5-6", "xhigh"), gpt("gpt-6.1-terra", "high")),
	}
}

var claudeCodeNeeds = map[string]string{
	"claude-fable-5-2":  "2.1.321",
	"claude-haiku-5-5":  "2.1.293",
	"claude-opus-5-5":   "2.1.280",
	"claude-opus-5-6":   "2.1.354",
	"claude-sonnet-5-5": "2.1.284",
	"claude-sonnet-5-6": "2.1.354",
}

func ClaudeCodeNeeded(slots []ModelSlot) string {
	needed := ""
	for _, slot := range slots {
		models := []string{slot.Primary.Model}
		if slot.Fallback != nil {
			models = append(models, slot.Fallback.Model)
		}
		for _, model := range models {
			if version := claudeCodeNeeds[model]; needed == "" || ClaudeCodeOlder(needed, version) {
				needed = version
			}
		}
	}
	return needed
}

func ClaudeCodeOlder(version, than string) bool {
	var have, want [3]int
	_, err := fmt.Sscanf(version, "%d.%d.%d", &have[0], &have[1], &have[2])
	_, wantErr := fmt.Sscanf(than, "%d.%d.%d", &want[0], &want[1], &want[2])
	return err == nil && wantErr == nil && slices.Compare(have[:], want[:]) < 0
}
