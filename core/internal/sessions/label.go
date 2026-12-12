package sessions

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/bivlabs/biv/core/internal/runstate"
	"github.com/bivlabs/biv/core/protocol"
)

type LabelChange struct {
	Workspace        string             `json:"workspace"`
	SessionID        runstate.SessionID `json:"session_id"`
	RequestID        string             `json:"request_id"`
	ExpectedRevision uint64             `json:"expected_revision"`
	Label            string             `json:"label"`
}

func ValidLabelWorkspace(workspace string) bool {
	return filepath.IsAbs(workspace) && filepath.Clean(workspace) == workspace && len(workspace) <= 4096 &&
		utf8.ValidString(workspace) && !strings.ContainsRune(workspace, 0)
}

func (input LabelChange) Validate() error {
	if !ValidLabelWorkspace(input.Workspace) || !safeID.MatchString(string(input.SessionID)) ||
		!safeID.MatchString(input.RequestID) || input.Label != "" && !protocol.ValidRunWords(input.Label) {
		return fmt.Errorf("%w: a session label needs its scope, request ID and at most 120 single-line characters", runstate.ErrInvalid)
	}
	return nil
}

func DefaultLabel(prompt string) string {
	breaks := func(r rune) bool { return r == '\n' || r == '\r' || r == '\u0085' || r == '\u2028' || r == '\u2029' }
	blank := func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }
	for _, line := range strings.FieldsFunc(strings.ToValidUTF8(prompt, ""), breaks) {
		words := strings.FieldsFunc(line, blank)
		if len(words) == 0 {
			continue
		}
		text := []rune(strings.Join(words, " "))
		if !slices.ContainsFunc(text, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }) {
			return ""
		}
		if len(text) <= 60 {
			return string(text)
		}
		cut := 60
		for i := 59; i >= 30; i-- {
			if text[i] == ' ' {
				cut = i
				break
			}
		}
		return string(text[:cut]) + "…"
	}
	return ""
}
