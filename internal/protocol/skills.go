package protocol

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

var skillID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,79}$`)

type SkillRef struct {
	Scope  string `json:"scope"`
	ID     string `json:"id"`
	SHA256 string `json:"sha256"`
}

func SkillScope(scope string) bool {
	return scope == "workspace" || scope == "user" || scope == "pack"
}

func (r SkillRef) Validate() error {
	hash, err := hex.DecodeString(r.SHA256)
	if !SkillScope(r.Scope) || !skillID.MatchString(r.ID) || err != nil || len(hash) != 32 {
		return fmt.Errorf("%w: skill requires user|workspace|pack scope, valid ID and SHA-256", ErrInvalid)
	}
	return nil
}

func ParseSkillRef(value string) (SkillRef, error) {
	name, hash, ok := strings.Cut(value, "@")
	scope, id, scoped := strings.Cut(name, "/")
	ref := SkillRef{Scope: scope, ID: id, SHA256: hash}
	if !ok || !scoped {
		return SkillRef{}, fmt.Errorf("%w: use --skill scope/id@sha256 from 'skills get'", ErrInvalid)
	}
	return ref, ref.Validate()
}

type Skill struct {
	Scope       string  `json:"scope"`
	ID          string  `json:"id"`
	Name        string  `json:"name"`
	Description string  `json:"description"`
	Path        string  `json:"path"`
	SHA256      string  `json:"sha256,omitempty"`
	Bytes       int     `json:"bytes"`
	Available   bool    `json:"available"`
	Problem     string  `json:"problem,omitempty"`
	Content     *string `json:"content,omitempty"`
	raw         json.RawMessage
}

func (s Skill) Ref() SkillRef {
	return SkillRef{Scope: s.Scope, ID: s.ID, SHA256: s.SHA256}
}

func (s *Skill) UnmarshalJSON(data []byte) error {
	type fields Skill
	var value fields
	if err := json.Unmarshal(data, &value); err != nil {
		return fmt.Errorf("%w: skill: %v", ErrProtocol, err)
	}
	if !SkillScope(value.Scope) || !skillID.MatchString(value.ID) ||
		value.Bytes < 0 || value.Bytes > 64<<10 || value.Name == "" || value.Path == "" ||
		value.Available && (Skill(value).Ref().Validate() != nil || value.Problem != "") ||
		!value.Available && (value.Problem == "" || value.Content != nil) {
		return fmt.Errorf("%w: invalid skill descriptor", ErrProtocol)
	}
	if value.Content != nil {
		text := *value.Content
		hash := fmt.Sprintf("%x", sha256.Sum256([]byte(text)))
		if !utf8.ValidString(text) || len(text) != value.Bytes || !strings.EqualFold(hash, value.SHA256) {
			return fmt.Errorf("%w: skill content differs from descriptor hash or size", ErrProtocol)
		}
	}
	*s = Skill(value)
	s.raw = append(json.RawMessage(nil), data...)
	return nil
}

func (s Skill) MarshalJSON() ([]byte, error) {
	if len(s.raw) == 0 {
		return nil, fmt.Errorf("%w: missing original skill record", ErrProtocol)
	}
	return s.raw, nil
}
