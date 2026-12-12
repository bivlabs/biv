package provider

import (
	"strings"
	"unicode"
)

const (
	ChatGPTPlanPage = "https://chatgpt.com/pricing/"
	ClaudePlanPage  = "https://claude.ai/upgrade"
)

func PlanPage(name Name) string {
	switch name {
	case OpenAI:
		return ChatGPTPlanPage
	case Anthropic:
		return ClaudePlanPage
	}
	return ""
}

func MaskAccount(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || strings.ContainsFunc(s, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) }) {
		return ""
	}
	if local, domain, ok := strings.Cut(s, "@"); ok && local != "" && domain != "" && !strings.Contains(domain, "@") {
		return maskHead(local) + "@" + domain
	}
	return maskHead(s)
}

func maskHead(s string) string {
	r := []rune(s)
	keep := min(2, len(r)-1)
	return string(r[:keep]) + "•••"
}
