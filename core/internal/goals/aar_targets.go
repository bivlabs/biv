package goals

import (
	"encoding/json"
	"sort"
	"time"

	"github.com/bivlabs/biv/core/internal/memory"
)

func AARSelfTargets(entries []memory.Entry, seen map[memory.Key]bool, at time.Time) ([]memory.Entry, error) {
	candidates := make([]memory.Entry, 0, len(entries))
	for _, entry := range entries {
		if seen[entry.Key] || !entry.Metadata.SelfLesson() || entry.Retracted || entry.Erased || entry.Metadata.Forgotten ||
			entry.Metadata.State != "held" && entry.Metadata.State != "active" || entry.RecallReason(at) == "expired" {
			continue
		}
		candidates = append(candidates, entry)
	}
	sort.Slice(candidates, func(i, j int) bool {
		a, b := candidates[i], candidates[j]
		if a.Metadata.State != b.Metadata.State {
			return a.Metadata.State == "held"
		}
		if a.Revision != b.Revision {
			return a.Revision > b.Revision
		}
		if a.Scope != b.Scope {
			return a.Scope < b.Scope
		}
		return a.ID < b.ID
	})
	bytes, keep := 2, 0
	for _, entry := range candidates {
		raw, err := json.Marshal(entry)
		if err != nil {
			return nil, err
		}
		size := len(raw)
		if keep > 0 {
			size++
		}
		if keep == 16 || bytes+size > 24<<10 {
			break
		}
		bytes += size
		keep++
	}
	return candidates[:keep], nil
}
