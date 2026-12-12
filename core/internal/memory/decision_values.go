package memory

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
)

func GrantSource(source Source) Source {
	return Source{Workspace: source.Workspace, RunID: source.RunID, Sequence: source.Sequence, IntentID: source.IntentID,
		Revision: source.Revision, GoalID: source.GoalID, Note: source.Note, SHA256: source.SHA256}
}

func CommonMemoryLine(entry Entry) ([]byte, error) {
	return json.Marshal(struct {
		Type    string `json:"type"`
		Scope   string `json:"scope"`
		Text    string `json:"text"`
		Subject string `json:"subject,omitempty"`
		Side    string `json:"side,omitempty"`
	}{entry.Metadata.Type, "user", entry.CorrectionRecallText(), entry.Metadata.Subject, entry.Metadata.Side})
}

func ApplicabilityDigest(value any) (string, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sha256.Sum256(data)), nil
}

const CorrectionLimitReason = "Limit set by the user"

func (m *Metadata) correctionLimit() bool {
	return m.Typed() && m.Type == "preference" && m.Kind == "inferred" && m.Reason == CorrectionLimitReason
}

func (c *Change) UseCorrectionWords() *TextRejection {
	m := c.Metadata
	s, ok := m.OwnerQuote()
	if !m.correctionLimit() || !ok || s.End <= s.Start {
		return &TextRejection{"not_direct_utterance", "C3", "a correction needs a verified user span"}
	}
	text := ExtractionChange{Type: m.Type, Kind: m.Kind, Reason: m.Reason,
		Content: s.Quote, Detail: c.Content, ownerWords: true}
	if r := CheckTypedText(c.Key, text); r != nil {
		return r
	}
	c.Content, m.Detail = text.Content, text.Detail
	return nil
}

func (m *Metadata) liveCorrectionContent(content string) string {
	if !m.correctionLimit() {
		return content
	}
	if source, ok := m.OwnerQuote(); ok {
		return source.Quote
	}
	return Mask(content)
}

func (e Entry) UserSetLimit() bool {
	m := e.Metadata
	if !m.correctionLimit() || !m.Presumed() || m.Detail == "" {
		return false
	}
	s, ok := m.OwnerQuote()
	return ok && s.End > s.Start && e.Content == s.Quote
}

func (e Entry) CorrectionRecallText() string {
	if e.UserSetLimit() {
		return CorrectionLimitReason + ": " + e.Content
	}
	if e.Metadata.correctionLimit() && e.Metadata.State == "held" {
		return "Unconfirmed correction topic: " + e.Content
	}
	return e.Content
}

func CheckTypedText(key Key, c ExtractionChange) *TextRejection {
	switch {
	case c.Kind != "explicit" && c.Kind != "observed" && c.Kind != "inferred":
		return &TextRejection{"invalid", "", "kind is explicit, observed or inferred"}
	case (c.Type == "intent" || c.Type == "boundary" || c.Type == "agreement") && c.Kind != "explicit":
		return &TextRejection{"direct_utterance_required", "B3", "intents, boundaries and agreements come from the owner's words"}
	case c.Type == "handoff" && (c.Kind != "observed" || key.Scope != "workspace"):
		return &TextRejection{"invalid", "M4", "a handoff is an observed project record"}
	case strings.TrimSpace(c.Reason) == "" || len(c.Reason) > 2048:
		return &TextRejection{"invalid", "", "a change states a bounded reason"}
	case c.Until != "" && c.ExpiresAt != nil:
		return &TextRejection{"invalid", "C9", "give either a relative limit or an absolute expiry"}
	}
	texts := []string{c.Reason}
	if c.Op == "retract" {
		if c.Content != "" || c.Detail != "" {
			return &TextRejection{"invalid", "", "a retraction carries no text"}
		}
	} else {
		switch {
		case strings.TrimSpace(c.Content) == "":
			return &TextRejection{"invalid", "", "a record states one sentence"}
		case len(c.Content) > MaxTypedContent:
			return &TextRejection{"too_long", "", fmt.Sprintf("record text is at most %d bytes", MaxTypedContent)}
		case len(c.Detail) > MaxTypedDetail:
			return &TextRejection{"too_long", "", "detail is at most 4 KiB"}
		}
		texts = append(texts, c.Content, c.Detail)
	}
	for _, text := range texts {
		if HasInvisible(text) {
			return &TextRejection{"invisible_characters", "C4", "text contains hidden format characters"}
		}
		if SecretShaped(text) {
			return &TextRejection{"secret", "C5", "secret values are never stored, even when asked to remember them"}
		}
	}
	if c.Op == "retract" || c.Type == "boundary" || c.ownerWords {
		return nil
	}
	if c.Type == "identity" {
		if len(IdentitySentences(c.Content)) != 1 {
			return &TextRejection{"invalid", "C4", "identity content is one English summary sentence"}
		}
		if err := ValidateIdentity(c.Detail); err != nil {
			return &TextRejection{"identity_text", "C4", err.Error()}
		}
	}
	switch {
	case InstructionShaped(c.Content):
		return &TextRejection{"instruction_text", "C4", "record text is a declarative statement, not an instruction"}
	case HasCJK(c.Content):
		return &TextRejection{"text_not_english", "C17", "record text is English; the owner's words stay in the quote"}
	case RelativeDateInText(c.Content):
		return &TextRejection{"relative_date_in_text", "C9", "state a time limit through until or expires_at"}
	}
	return nil
}

type TextRejection struct{ Reason, Rule, Detail string }
