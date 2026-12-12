package protocol

const (
	SelfSustain = "sustain"
	SelfImprove = "improve"
)

type MemorySelf struct {
	Units       []string `json:"units"`
	ConfirmedIn string   `json:"confirmed_in,omitempty"`
}

type MemorySelfCounts struct {
	Sustain int `json:"sustain"`
	Improve int `json:"improve"`
}

func (m *MemoryMetadata) SelfLesson() bool {
	return m.Typed() && m.Type == "lesson" && m.Subject == "self"
}
