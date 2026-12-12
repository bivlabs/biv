package intents

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/bivlabs/biv/core/internal/images"
)

func ParseDocument(data []byte) (Document, error) {
	var doc Document
	if len(data) > MaxDocument || !utf8.Valid(data) || json.Unmarshal(data, &doc) != nil ||
		doc.Version != 1 || !utf8.ValidString(doc.Original.Text) ||
		strings.TrimSpace(doc.Original.Text) == "" && len(doc.Original.Images) == 0 {
		return Document{}, fmt.Errorf("%w: version 1 and original input required within 64 KiB", ErrInvalid)
	}
	if err := images.ValidateSelection(doc.Original.Images); err != nil {
		return Document{}, fmt.Errorf("%w: original images: %v", ErrInvalid, err)
	}
	if doc.Caller.Kind != "human" && doc.Caller.Kind != "agent" ||
		doc.Caller.ID != "" && !safeID.MatchString(doc.Caller.ID) ||
		doc.Caller.Kind == "agent" && doc.Caller.ID == "" {
		return Document{}, fmt.Errorf("%w: declared human/agent caller required", ErrInvalid)
	}
	if doc.Definition == nil {
		return doc, nil
	}
	definition := doc.Definition
	if !validText(definition.Objective, 8192) || len(definition.Criteria) < 1 ||
		len(definition.Criteria) > 64 {
		return Document{}, fmt.Errorf("%w: objective and 1..64 completion criteria required", ErrInvalid)
	}
	for _, list := range [][]string{definition.Scope, definition.Exclusions, definition.Constraints} {
		if len(list) > 64 {
			return Document{}, ErrInvalid
		}
		for _, text := range list {
			if !validText(text, 2048) {
				return Document{}, ErrInvalid
			}
		}
	}
	seen := make(map[string]bool)
	for _, criterion := range definition.Criteria {
		if !safeID.MatchString(criterion.ID) || seen[criterion.ID] || !validText(criterion.Text, 2048) {
			return Document{}, fmt.Errorf("%w: completion criteria require unique IDs and text", ErrInvalid)
		}
		seen[criterion.ID] = true
	}
	return doc, nil
}

func validText(text string, limit int) bool {
	return len(text) <= limit && strings.TrimSpace(text) != "" && utf8.ValidString(text) &&
		!strings.ContainsRune(text, 0)
}

func sameOrigin(left, right json.RawMessage) bool {
	var a, b map[string]json.RawMessage
	if json.Unmarshal(left, &a) != nil || json.Unmarshal(right, &b) != nil {
		return false
	}
	return string(a["original"]) == string(b["original"]) && string(a["caller"]) == string(b["caller"])
}
