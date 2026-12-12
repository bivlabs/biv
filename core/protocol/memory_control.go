package protocol

import "time"

type InputSource string

const (
	InputTyped               InputSource = "typed"
	InputPasted              InputSource = "pasted"
	MemoryEraseConfirmMethod             = "memory/confirmErase"
)

type MemoryControlRef struct {
	Turn  TurnID `json:"turn"`
	Scope string `json:"scope" wirevalues:"[\"user\",\"workspace\",\"all\"]"`
}
type MemoryControlKey struct {
	Scope string `json:"scope"`
	ID    string `json:"id"`
}
type MemoryControlNote struct {
	MemoryControlKey
	Revision  uint64     `json:"revision"`
	Content   string     `json:"content,omitempty"`
	Forgotten bool       `json:"forgotten,omitempty"`
	Origin    string     `json:"origin,omitempty" wirevalues:"[\"said\",\"worked_out\",\"seen\"]"`
	Since     *time.Time `json:"since,omitempty"`
	Evidence  []string   `json:"evidence,omitempty"`
	OnDemand  bool       `json:"on_demand,omitempty"`
	Outdated  string     `json:"outdated,omitempty" wirevalues:"[\"newer_note\",\"file_changed\",\"file_gone\"]"`
	Newer     string     `json:"newer,omitempty"`
	File      string     `json:"file,omitempty"`
	Affected  int        `json:"affected,omitempty"`
}
type MemoryControlList struct {
	Notes []MemoryControlNote `json:"notes"`
}
type MemoryControlChange struct {
	MemoryControlRef
	ID               string `json:"id"`
	ExpectedRevision uint64 `json:"expected_revision"`
	Sequence         uint64 `json:"sequence"`
	Start            int    `json:"start"`
	End              int    `json:"end"`
}
type MemoryControlForget struct {
	MemoryControlRef
	ID               string `json:"id"`
	ExpectedRevision uint64 `json:"expected_revision"`
}
type MemoryErasePreview struct {
	Unsupported []MemoryControlKey `json:"unsupported,omitempty"`
	SHA256      string             `json:"sha256"`
	ExpiresAt   time.Time          `json:"expires_at"`
	Keys        []MemoryControlKey `json:"keys"`
	Events      int                `json:"events"`
	Affected    int                `json:"affected"`
	Unreachable int                `json:"unreachable"`
}
type MemoryEraseConfirmation struct {
	SHA256 string `json:"sha256"`
}
type MemoryEraseOutcome struct {
	Erased    []MemoryControlKey `json:"erased"`
	Remaining []MemoryControlKey `json:"remaining"`
	Stopped   string             `json:"stopped,omitempty"`
}
