package protocol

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
		slot("plan", claude("claude-opus-5-5", "xhigh"), gpt("gpt-6.3-astra", "xhigh")),
		slot("work", gpt("gpt-6.2-sol", "xhigh"), claude("claude-sonnet-5-5", "xhigh")),
		slot("review", claude("claude-opus-5-5", "xhigh"), gpt("gpt-6.3-astra", "xhigh")),
		slot("light", claude("claude-haiku-5-5", "high"), gpt("gpt-6-luna", "medium")),
		slot("consult", gpt("gpt-6.3-astra", "max"), claude("claude-opus-5-5", "xhigh")),
		slot("engineering", gpt("gpt-6.3-astra", "xhigh"), claude("claude-opus-5-5", "xhigh")),
		slot("frontend", claude("claude-sonnet-5-5", "max"), gpt("gpt-6.2-sol", "xhigh")),
		slot("design", gpt("gpt-6.3-astra", "xhigh"), claude("claude-opus-5-5", "xhigh")),
		slot("repair", claude("claude-opus-5-5", "xhigh"), gpt("gpt-6.3-astra", "xhigh")),
		slot("documents", gpt("gpt-6.3-astra", "high"), claude("claude-opus-5-5", "xhigh")),
		slot("research", gpt("gpt-6.2-sol", "high"), claude("claude-sonnet-5-5", "high")),
		slot("explore", gpt("gpt-6-luna", "high"), claude("claude-haiku-5-5", "high")),
		slot("visual-check", claude("claude-opus-5-5", "xhigh"), gpt("gpt-6.1-terra", "high")),
	}
}
