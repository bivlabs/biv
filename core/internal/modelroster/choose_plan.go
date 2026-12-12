package modelroster

import "slices"

const (
	PlanClaude  = "claude"
	PlanChatGPT = "chatgpt"
	PlanOther   = "other"
)

const (
	ChoiceSignInNeeded = "sign_in_needed"
	ChoicePlanStopped  = "plan_stopped"
)

func chooseOffered(sel Selection, provider string) []string {
	models := slices.Clone(sel.Document.Providers[provider])
	add := func(c Choice) {
		if c.Provider == provider && !slices.Contains(models, c.Model) {
			models = append(models, c.Model)
		}
	}
	if sel.Default != nil {
		add(Choice(*sel.Default))
	}
	for _, slot := range sel.Slots {
		add(slot.Primary)
		if slot.Fallback != nil {
			add(*slot.Fallback)
		}
	}
	return models
}

func choosePlanProvider(plan, current string) string {
	switch {
	case plan == PlanClaude || plan == PlanOther && current == "openai":
		return "anthropic"
	default:
		return "openai"
	}
}

func choosePlanRoute(sel Selection, slot, provider string, offered []Candidate) (Choice, bool) {
	var routes []Choice
	named := func(name string) {
		for _, s := range sel.Slots {
			if name != "" && s.Name == name {
				routes = append(routes, s.Primary)
				if s.Fallback != nil {
					routes = append(routes, *s.Fallback)
				}
			}
		}
	}
	named(slot)
	if sel.Default != nil {
		routes = append(routes, Choice(*sel.Default))
	}
	named("default")
	named("work")
	for _, route := range routes {
		if route.Provider == provider && slices.ContainsFunc(offered, func(c Candidate) bool {
			return c.Provider == route.Provider && c.Model == route.Model
		}) {
			return route, true
		}
	}
	for _, c := range offered {
		if c.Provider == provider {
			return Choice{Provider: c.Provider, Auth: "oauth", Model: c.Model}, true
		}
	}
	return Choice{}, false
}

func chooseStopAt(sel Selection, slot string, route Choice) int {
	names := func(c *Choice) bool { return c != nil && c.Provider == route.Provider && c.Model == route.Model }
	for _, first := range []bool{true, false} {
		for _, s := range sel.Slots {
			if (s.Name == slot) == first && (names(&s.Primary) || names(s.Fallback)) {
				return s.StopAt
			}
		}
	}
	return 0
}
