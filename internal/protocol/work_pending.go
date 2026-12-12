package protocol

import (
	"fmt"
	"time"
)

type WorkPendingPage struct {
	Version    int               `json:"version"`
	ObservedAt string            `json:"observed_at"`
	Items      []WorkPendingItem `json:"items"`
	NextCursor string            `json:"next_cursor,omitempty"`
}

type WorkPendingItem struct {
	Ref           PendingRef          `json:"ref"`
	Workspace     string              `json:"workspace"`
	SessionID     string              `json:"session_id"`
	Kind          string              `json:"kind"`
	Final         EventRef            `json:"final"`
	Item          RemainingItem       `json:"item"`
	ResumeState   string              `json:"resume_state"`
	LatestAttempt *WorkPendingAttempt `json:"latest_attempt,omitempty"`
}

type WorkPendingAttempt struct {
	RunID               string `json:"run_id"`
	State               State  `json:"state"`
	DispositionSequence uint64 `json:"disposition_sequence,omitempty"`
}

func (p PendingRef) precedes(next PendingRef) bool {
	if p.RunID != next.RunID {
		return p.RunID < next.RunID
	}
	if p.ReceiptSequence != next.ReceiptSequence {
		return p.ReceiptSequence < next.ReceiptSequence
	}
	return p.ReceiptSHA256 == next.ReceiptSHA256 && p.ItemIndex < next.ItemIndex
}

func DecodeWorkPendingPage(data []byte, workspace string, limit int, cursor string) (WorkPendingPage, error) {
	var page WorkPendingPage
	if err := decodeWorkWire(data, &page); err != nil {
		return WorkPendingPage{}, fmt.Errorf("%w: pending page: %v", ErrProtocol, err)
	}
	if _, err := time.Parse(time.RFC3339Nano, page.ObservedAt); err != nil || page.Version != 1 || !validMemoryWorkspace(workspace) || len(page.Items) > limit ||
		page.NextCursor != "" && (page.NextCursor == cursor || len(page.Items) == 0) {
		return WorkPendingPage{}, fmt.Errorf("%w: invalid pending page or cursor", ErrProtocol)
	}
	for i, it := range page.Items {
		if !it.Ref.valid() || it.Ref.ItemIndex >= 16 || !it.Final.valid() || it.Ref.RunID != it.Final.RunID || it.Final.Sequence >= it.Ref.ReceiptSequence ||
			it.Workspace != workspace || !safeID.MatchString(it.SessionID) || (it.Kind != "partial" && it.Kind != "deferred" && it.Kind != "blocked") ||
			(it.ResumeState != "idle" && it.ResumeState != "running") || !it.Item.valid() || i > 0 && !page.Items[i-1].Ref.precedes(it.Ref) {
			return WorkPendingPage{}, fmt.Errorf("%w: invalid pending item or source order", ErrProtocol)
		}
		if a := it.LatestAttempt; a != nil {
			if !safeID.MatchString(a.RunID) || a.RunID == it.Ref.RunID {
				return WorkPendingPage{}, fmt.Errorf("%w: invalid attempt reference", ErrProtocol)
			}
			switch a.State {
			case Running, Completed, Failed, Cancelled, Interrupted:
			default:
				return WorkPendingPage{}, fmt.Errorf("%w: invalid attempt state", ErrProtocol)
			}
		}
	}
	return page, nil
}
