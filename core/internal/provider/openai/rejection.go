package openai

import "strings"

func rejectionCode(status int, message, detail string) string {
	if status != 400 {
		return ""
	}
	message = strings.ToLower(message)
	sealed := strings.Contains(message, "encrypted content") || strings.Contains(message, "encrypted_content")
	switch {
	case strings.Contains(message, "invalid_encrypted_content"),
		sealed && (strings.Contains(message, "could not") || strings.Contains(message, "was not issued")):
		return "invalid_encrypted_content"
	case strings.HasPrefix(strings.TrimSpace(message), "request blocked"):
		return "invalid_prompt"
	case strings.EqualFold(strings.TrimSpace(detail), "unsupported content type"):
		return "unsupported_content_type"
	}
	return ""
}
