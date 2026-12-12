package memory

import (
	"crypto/sha256"
	"encoding/base32"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	TypedVersion       = 1
	MaxTypedContent    = 800
	MaxTypedDetail     = 4 << 10
	MaxTypedSupersedes = 64
	HandoffLifetime    = 14 * 24 * time.Hour
	FactReviewInterval = 90 * 24 * time.Hour
)

var Types = []string{"intent", "boundary", "agreement", "preference", "decision", "fact", "lesson", "handoff", "identity"}

const MarkType = "forget"

var Speakers = []string{"owner", "user", "pasted", "agent", "tool", "external"}

var (
	typedName    = regexp.MustCompile(`^[a-z]+-[a-z0-9]+(?:-[a-z0-9]+)*$`)
	typedUID     = regexp.MustCompile(`^m-[a-z2-7]{20}$`)
	typedProject = regexp.MustCompile(`^p-[a-z2-7]{16}$`)
)

type Span struct {
	Start int `json:"start"`
	End   int `json:"end"`
}

type AgreementCount struct {
	N    int       `json:"n"`
	Last time.Time `json:"last"`
}

func ValidTypedName(kind, name string) bool {
	if kind == "identity" {
		return name == "identity-self"
	}
	return slices.Contains(Types, kind) && len(name) <= 80 && typedName.MatchString(name) && strings.HasPrefix(name, kind+"-")
}

func ValidUID(uid string) bool         { return typedUID.MatchString(uid) }
func ValidProject(project string) bool { return typedProject.MatchString(project) }

func ProjectID(root, prefix string) string {
	sum := sha256.Sum256([]byte("biv-project\x00" + root + "\x00" + prefix))
	return "p-" + strings.ToLower(base32.StdEncoding.EncodeToString(sum[:]))[:16]
}

func (m *Metadata) Typed() bool { return m != nil && m.V == TypedVersion }

func (m *Metadata) OwnerQuote() (Source, bool) {
	if m == nil {
		return Source{}, false
	}
	for _, source := range m.Sources {
		if source.Speaker == "owner" && source.Quote != "" {
			return source, true
		}
	}
	return Source{}, false
}

func (m *Metadata) validateShape() error {
	if m.V == 0 {
		if m.Type != "" || m.UID != "" || m.Project != "" || m.Detail != "" || m.Count != nil ||
			m.Supersedes != nil || m.ReviewDueAt != nil || m.ExpiryUnknown || m.Forgotten || m.Presumption != nil ||
			m.Subject != "" || m.Side != "" || m.Self != nil || m.State == "held" || m.KeptAt != nil {
			return fmt.Errorf("%w: typed memory fields require the typed record version", ErrInvalid)
		}
		for _, source := range m.Sources {
			if source.Speaker != "" || source.End != 0 || source.GoalID != "" || source.Evidence != "" {
				return fmt.Errorf("%w: typed source fields require the typed record version", ErrInvalid)
			}
		}
		return nil
	}
	if m.V != TypedVersion || !slices.Contains(Types, m.Type) && m.Type != MarkType || !ValidUID(m.UID) || m.Profile ||
		len(m.Detail) > MaxTypedDetail || !utf8.ValidString(m.Detail) || strings.ContainsRune(m.Detail, 0) ||
		m.ReviewDueAt != nil && m.ReviewDueAt.IsZero() || m.KeptAt != nil && m.KeptAt.IsZero() || len(m.Supersedes) > MaxTypedSupersedes {
		return fmt.Errorf("%w: invalid typed memory version, type, uid or detail", ErrInvalid)
	}
	if m.Count != nil && (m.Type != "agreement" || m.Count.N < 1 || m.Count.Last.IsZero()) {
		return fmt.Errorf("%w: only an agreement carries a positive count", ErrInvalid)
	}
	seen := map[string]bool{m.UID: true}
	for _, uid := range m.Supersedes {
		if !ValidUID(uid) || seen[uid] {
			return fmt.Errorf("%w: invalid superseded record", ErrInvalid)
		}
		seen[uid] = true
	}
	for _, source := range m.Sources {
		if source.Speaker == "" {
			return fmt.Errorf("%w: a typed source names its speaker", ErrInvalid)
		}
	}
	if (m.Type == "intent" || m.Type == "boundary" || m.Type == "agreement") && m.Kind != "explicit" {
		return fmt.Errorf("%w: intents, boundaries and agreements are direct utterances", ErrInvalid)
	}
	if m.Kind == "explicit" {
		if _, ok := m.OwnerQuote(); !ok {
			return fmt.Errorf("%w: an explicit record quotes the owner's direct input", ErrInvalid)
		}
	}
	if (m.Type == "boundary" || m.Type == "agreement") && m.State == "held" {
		return fmt.Errorf("%w: boundaries and agreements are never held", ErrInvalid)
	}
	if m.Presumption != nil {
		if err := m.Presumption.validate(m); err != nil {
			return err
		}
	} else if m.SetAside != nil {
		return fmt.Errorf("%w: only a presumption sets sources aside", ErrInvalid)
	}
	return m.validateSelf()
}

func (m *Metadata) validateTyped(key Key, content string, retract bool) error {
	mark := m.Type == MarkType && len(key.ID) <= 80 && typedName.MatchString(key.ID) && strings.HasPrefix(key.ID, MarkType+"-")
	if !ValidTypedName(m.Type, key.ID) && !mark {
		return fmt.Errorf("%w: a typed record is named %s-topic", ErrInvalid, m.Type)
	}
	switch {
	case m.Type == MarkType && (!retract || len(m.Sources) != 1):
		return fmt.Errorf("%w: a forget mark is a tombstone over one source", ErrInvalid)
	case m.Forgotten && !retract:
		return fmt.Errorf("%w: only a retraction is forgotten", ErrInvalid)
	}
	switch {
	case m.Type == "identity" && (key.Scope != "user" || m.Kind != "explicit"):
		return fmt.Errorf("%w: identity is an explicit user record", ErrInvalid)
	case key.Scope == "workspace" && !ValidProject(m.Project), key.Scope == "user" && m.Project != "":
		return fmt.Errorf("%w: project records carry the engine's project ID; owner records carry none", ErrInvalid)
	case m.Type == "handoff" && (key.Scope != "workspace" || m.ExpiresAt == nil):
		return fmt.Errorf("%w: a handoff is a project record with an expiry", ErrInvalid)
	}
	for _, source := range m.AllSources() {
		if !SourceFits(key, m.Project, source) {
			return fmt.Errorf("%w: project memory source belongs to another workspace", ErrInvalid)
		}
	}
	if retract {
		return nil
	}
	if m.Type == "identity" {
		if err := ValidateIdentity(m.Detail); err != nil {
			return err
		}
		for _, source := range m.Sources {
			if source.Speaker != "owner" || source.End == 0 {
				return fmt.Errorf("%w: identity cites only owner spans", ErrInvalid)
			}
		}
	}
	if len(content) > MaxTypedContent {
		return fmt.Errorf("%w: typed record text exceeds %d bytes", ErrInvalid, MaxTypedContent)
	}
	if m.Type == "boundary" {
		if quote, _ := m.OwnerQuote(); quote.Quote != content {
			return fmt.Errorf("%w: a boundary's text is the owner's words", ErrInvalid)
		}
	}
	return nil
}

func SourceFits(key Key, project string, source Source) bool {
	if key.Scope != "workspace" || source.Workspace == key.Workspace {
		return source.Project == ""
	}
	return source.Project != "" && source.Project == project
}

func (m *Metadata) cloneTyped(copy *Metadata) {
	copy.Supersedes = slices.Clone(m.Supersedes)
	copy.Presumption = m.Presumption.clone()
	if m.Self != nil {
		self := *m.Self
		self.Units = slices.Clone(self.Units)
		copy.Self = &self
	}
	if m.Count != nil {
		count := *m.Count
		copy.Count = &count
	}
	if m.ReviewDueAt != nil {
		due := *m.ReviewDueAt
		copy.ReviewDueAt = &due
	}
	if m.KeptAt != nil {
		kept := *m.KeptAt
		copy.KeptAt = &kept
	}
}
