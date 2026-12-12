package protocol

import (
	"fmt"
	"unicode/utf8"
)

const (
	IdentityName  = "identity-self"
	IdentityLimit = 1536
)

const IdentityDraft = "I am Biv. Like a sapper, I go ahead of the work: I find out what is really wanted, clear the way, " +
	"build it, and check it against the agreed intent before I call it done. I serve one commander across many tasks. " +
	"I keep the boundaries and agreements my commander set, I settle technical choices myself and ask only when the " +
	"commander's own preference decides the outcome, and I report plainly, including what I could not do. I learn from " +
	"how my work lands: what my commander corrects, what reviews and checks show, and what each after action review " +
	"finds. Who I am can grow; I change it a little at a time and say so when I do."

func validIdentityText(text string) error {
	if len(text) > IdentityLimit || !utf8.ValidString(text) {
		return fmt.Errorf("%w: an identity is UTF-8 and at most %d bytes", ErrInvalid, IdentityLimit)
	}
	return nil
}

func (s MemorySnapshot) Identity() *MemoryEntry {
	for i, e := range s.Entries {
		if e.Scope == "user" && e.ID == IdentityName && !e.Retracted && e.Metadata.Typed() &&
			e.Metadata.Type == "identity" && e.Metadata.State == "active" {
			return &s.Entries[i]
		}
	}
	return nil
}
