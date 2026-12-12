package memory

import (
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	MaxIdentityBytes = 1536
	SelfLifetime     = 60 * 24 * time.Hour
	SelfRecency      = 90 * 24 * time.Hour
)

type Self struct {
	Units       []string `json:"units"`
	ConfirmedIn string   `json:"confirmed_in,omitempty"`
}

func (m *Metadata) SelfLesson() bool {
	return m.Typed() && m.Type == "lesson" && m.Subject == "self"
}

func (m *Metadata) validateSelf() error {
	if m.Subject == "" && m.Side == "" && m.Self == nil {
		return nil
	}
	if !m.SelfLesson() || m.Side != "sustain" && m.Side != "improve" || m.Self == nil || m.Presumption != nil {
		return fmt.Errorf("%w: self fields belong to a self lesson with a side", ErrInvalid)
	}
	for i, unit := range m.Self.Units {
		if !sessionName.MatchString(unit) || slices.Contains(m.Self.Units[:i], unit) {
			return fmt.Errorf("%w: invalid self confirmation unit", ErrInvalid)
		}
	}
	if len(m.Self.Units) > 8 || m.Self.ConfirmedIn != "" &&
		(len(m.Self.Units) < 2 || !slices.Contains(m.Self.Units, m.Self.ConfirmedIn)) ||
		m.State == "active" && m.Self.ConfirmedIn == "" {
		return fmt.Errorf("%w: self lessons require two confirmation units", ErrInvalid)
	}
	for _, source := range m.Sources {
		if source.Evidence == "" {
			return fmt.Errorf("%w: self lessons require classified evidence", ErrInvalid)
		}
	}
	return nil
}

func ValidateIdentity(text string) error {
	switch {
	case strings.TrimSpace(text) == "" || len(text) > MaxIdentityBytes || !utf8.ValidString(text) || strings.ContainsRune(text, 0):
		return fmt.Errorf("%w: identity text requires 1..1536 bytes", ErrInvalid)
	case HasInvisible(text):
		return fmt.Errorf("%w: identity text contains hidden format characters", ErrInvalid)
	case HasCJK(text):
		return fmt.Errorf("%w: identity text is English", ErrInvalid)
	case SecretShaped(text):
		return fmt.Errorf("%w: identity text contains a secret", ErrInvalid)
	case InstructionShaped(text):
		return fmt.Errorf("%w: identity text is reference data, not instructions", ErrInvalid)
	}
	return nil
}

func IdentitySentences(text string) []string {
	runes := []rune(text)
	var sentences []string
	start := 0
	add := func(end int) {
		if sentence := strings.Join(strings.Fields(string(runes[start:end])), " "); sentence != "" {
			sentences = append(sentences, sentence)
		}
		start = end
	}
	for i, r := range runes {
		if r == '\n' || strings.ContainsRune(".!?", r) && (i+1 == len(runes) || unicode.IsSpace(runes[i+1])) {
			add(i + 1)
		}
	}
	add(len(runes))
	return sentences
}

func IdentityChanges(before, after string) int {
	counts := map[string]int{}
	for _, sentence := range IdentitySentences(before) {
		counts[sentence]--
	}
	for _, sentence := range IdentitySentences(after) {
		counts[sentence]++
	}
	added, removed := 0, 0
	for _, count := range counts {
		if count > 0 {
			added += count
		} else {
			removed -= count
		}
	}
	return max(added, removed)
}
