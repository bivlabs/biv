package client

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/bivlabs/biv/internal/protocol"
)

type TrackRecord struct {
	Relays                               int
	More                                 bool
	Complete, Incomplete, Stopped, Clean int
	Repairs, ModelCalls, Notes           int
	Median                               time.Duration
	Unmet, Ends                          []TrackCount
	Unread                               int
}

type TrackCount struct {
	Text  string
	Count int
}

const TrackRecordRelays = 20

func (c *Client) TrackRecord(ctx context.Context, workspace string) (TrackRecord, error) {
	goals, err := c.Goals(ctx, workspace)
	if err != nil {
		return TrackRecord{}, err
	}
	var relays []protocol.Goal
	for _, g := range goals {
		if trackFinished(g.Goal) {
			relays = append(relays, g.Goal)
		}
	}
	slices.SortStableFunc(relays, func(a, b protocol.Goal) int { return b.UpdatedAt.Compare(a.UpdatedAt) })
	more := len(relays) > TrackRecordRelays
	if more {
		relays = relays[:TrackRecordRelays]
	}
	comparisons := make(map[string][]protocol.IntentComparisonReceipt, len(relays))
	unread := 0
	for _, g := range relays {
		ids, err := c.trackComparisonRuns(ctx, g)
		if err != nil {
			return TrackRecord{}, err
		}
		for _, id := range ids {
			receipt, err := c.IntentComparison(ctx, id)
			if err != nil {
				unread++
				continue
			}
			comparisons[g.ID] = append(comparisons[g.ID], receipt)
		}
	}
	record := countTrackRecord(relays, comparisons)
	record.More, record.Unread = more, unread
	return record, nil
}

func trackFinished(g protocol.Goal) bool {
	switch g.State {
	case "complete", "incomplete", "stopped":
	default:
		return false
	}
	var cp protocol.GoalCheckpoint
	return json.Unmarshal(g.Checkpoint, &cp) == nil && cp.Lead
}

func (c *Client) trackComparisonRuns(ctx context.Context, g protocol.Goal) ([]string, error) {
	var ids []string
	add := func(raw json.RawMessage) {
		var cp protocol.GoalCheckpoint
		if len(raw) > 0 && json.Unmarshal(raw, &cp) == nil && cp.Comparison != "" && !slices.Contains(ids, cp.Comparison) {
			ids = append(ids, cp.Comparison)
		}
	}
	if _, err := c.GoalEvents(ctx, g.ID, 0, func(event protocol.GoalEvent) error {
		if event.Goal != nil {
			add(event.Goal.Checkpoint)
		}
		if event.Sequence >= g.Sequence {
			return errTrackRecordRead
		}
		return nil
	}); err != nil && !errors.Is(err, errTrackRecordRead) {
		return nil, err
	}
	add(g.Checkpoint)
	return ids, nil
}

func countTrackRecord(relays []protocol.Goal, comparisons map[string][]protocol.IntentComparisonReceipt) TrackRecord {
	var record TrackRecord
	unmet, ends := map[string]int{}, map[string]int{}
	var spans []time.Duration
	for _, g := range relays {
		record.Relays++
		switch g.State {
		case "complete":
			record.Complete++
			if g.Usage.Repairs == 0 {
				record.Clean++
			}
		case "incomplete":
			record.Incomplete++
			reason := g.Reason
			if reason == "" && g.Completion != nil {
				reason = g.Completion.Reason
			}
			ends[trackLine(reason, "no reason recorded")]++
		case "stopped":
			record.Stopped++
		}
		record.Repairs += g.Usage.Repairs
		record.ModelCalls += g.Usage.ModelCalls
		record.Notes += len(g.Notes)
		if !g.CreatedAt.IsZero() && g.UpdatedAt.After(g.CreatedAt) {
			spans = append(spans, g.UpdatedAt.Sub(g.CreatedAt))
		}
		for _, receipt := range comparisons[g.ID] {
			texts := criterionTexts(receipt.Intent)
			for _, v := range receipt.Comparison.Criteria {
				if v.Verdict == "not_met" {
					unmet[trackLine(cmp.Or(texts[v.ID], v.ID), v.ID)]++
				}
			}
		}
	}
	record.Median = trackMedian(spans)
	record.Unmet, record.Ends = trackTop(unmet), trackTop(ends)
	return record
}

func criterionTexts(intent protocol.IntentRecord) map[string]string {
	texts := map[string]string{}
	doc, err := protocol.ParseIntentDocument(intent.Change.Document)
	if err != nil || doc.Definition == nil {
		return texts
	}
	for _, criterion := range doc.Definition.Criteria {
		texts[criterion.ID] = criterion.Text
	}
	return texts
}

func trackLine(text, fallback string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(text), "\n")
	line = strings.TrimSpace(line)
	if runes := []rune(line); len(runes) > 120 {
		line = string(runes[:119]) + "…"
	}
	return cmp.Or(line, fallback)
}

func trackMedian(spans []time.Duration) time.Duration {
	if len(spans) == 0 {
		return 0
	}
	sorted := slices.Clone(spans)
	slices.Sort(sorted)
	middle := len(sorted) / 2
	if len(sorted)%2 == 1 {
		return sorted[middle]
	}
	return (sorted[middle-1] + sorted[middle]) / 2
}

func trackTop(counts map[string]int) []TrackCount {
	var top []TrackCount
	for text, n := range counts {
		top = append(top, TrackCount{Text: text, Count: n})
	}
	slices.SortFunc(top, func(a, b TrackCount) int {
		return cmp.Or(cmp.Compare(b.Count, a.Count), strings.Compare(a.Text, b.Text))
	})
	if len(top) > 3 {
		top = top[:3]
	}
	return top
}

var errTrackRecordRead = errors.New("the listed goal events are read")
