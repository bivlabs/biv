package protocol

import "time"

const (
	ItemTimesMethod = "session/item_times"
	MaxItemTimes    = 256
)

type ItemTimesParams struct {
	Thread ThreadID `json:"thread"`
	Items  []ItemID `json:"items"`
}

type ItemTime struct {
	Item       ItemID    `json:"item"`
	At         time.Time `json:"at"`
	DurationMS int64     `json:"duration_ms,omitempty"`
}

type ItemTimesResult struct {
	Times []ItemTime `json:"times"`
}
