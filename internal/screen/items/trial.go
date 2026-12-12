package items

import (
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/parts"
)

func TrialPart(i p.Item) bool {
	return i.Kind == p.ItemPart && i.Detail != nil && i.Detail.Trial != nil
}

func trialRow(i p.Item, f parts.Frame) (string, bool) {
	d := i.Detail
	switch {
	case d == nil:
		return "", false
	case d.TrialPick != nil:
		return parts.TrialPickLine(f, parts.TrialPick{Kept: d.TrialPick.Kept, PutAway: d.TrialPick.PutAway}), true
	case d.Trial == nil:
		return "", false
	}
	var state parts.TrialState
	switch {
	case i.Kind == p.ItemNotice && d.Trial.Opened:
		state = parts.TrialOpened
	case i.Kind == p.ItemPart && i.State == p.ItemRunning:
		state = parts.TrialMaking
	case i.Kind == p.ItemPart && i.State == p.ItemCompleted:
		state = parts.TrialReady
	default:
		return "", false
	}
	return parts.TrialLine(f, parts.Trial{Way: d.Trial.Way, State: state}), true
}
