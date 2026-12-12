package goals

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"time"

	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/runstate"
)

type ReceiptReference struct {
	RunID    runstate.RunID `json:"run_id"`
	Sequence uint64         `json:"sequence"`
	SHA256   string         `json:"sha256"`
}

type EvidenceItem struct {
	Ref    ReceiptReference `json:"ref"`
	Source *memory.Source   `json:"source,omitempty"`
	Data   json.RawMessage  `json:"data"`
}

type EvidenceSection struct {
	Items     []EvidenceItem `json:"items"`
	Truncated bool           `json:"truncated,omitempty"`
}

type AAR[S any] struct {
	Sources []S                         `json:"sources"`
	Targets []memory.Entry              `json:"targets"`
	AAR     map[string]*EvidenceSection `json:"aar"`
}

var sectionOrder = []string{"intent", "comparison", "progress", "checks", "reviews", "owner", "failures"}

func NewAAR[S any](sources []S, targets []memory.Entry) AAR[S] {
	data := AAR[S]{Sources: sources, Targets: targets, AAR: map[string]*EvidenceSection{}}
	for _, name := range sectionOrder {
		data.AAR[name] = &EvidenceSection{Items: []EvidenceItem{}}
	}
	return data
}

func EncodeAAR[S any](data AAR[S], times map[ReceiptReference]time.Time) ([]byte, error) {
	sectionsCopy := make(map[string]*EvidenceSection, len(data.AAR))
	for name, section := range data.AAR {
		sectionsCopy[name] = &EvidenceSection{Items: slices.Clone(section.Items), Truncated: section.Truncated}
	}
	data.AAR = sectionsCopy
	for _, section := range data.AAR {
		sort.SliceStable(section.Items, func(i, k int) bool {
			a, b := section.Items[i].Ref, section.Items[k].Ref
			if !times[a].Equal(times[b]) {
				return times[a].After(times[b])
			}
			if a.RunID != b.RunID {
				return a.RunID < b.RunID
			}
			return a.Sequence > b.Sequence
		})
	}
	for _, name := range sectionOrder {
		section := data.AAR[name]
		bytes, keep := 0, 0
		for _, item := range section.Items {
			raw, err := json.Marshal(item)
			if err != nil {
				return nil, err
			}
			if bytes+len(raw)+1 > 16<<10 {
				break
			}
			bytes += len(raw) + 1
			keep++
		}
		if keep < len(section.Items) {
			section.Items, section.Truncated = section.Items[:keep], true
		}
	}
	for {
		raw, err := json.Marshal(data)
		if err != nil || len(raw) <= 128<<10 {
			return raw, err
		}
		largest, size := "", 0
		for _, name := range sectionOrder {
			section := data.AAR[name]
			encoded, err := json.Marshal(section.Items)
			if err != nil {
				return nil, err
			}
			if len(section.Items) > 0 && len(encoded) > size {
				largest, size = name, len(encoded)
			}
		}
		if largest == "" {
			return nil, fmt.Errorf("%w: reflection reference bundle exceeds 128 KiB", runstate.ErrInvalid)
		}
		section := data.AAR[largest]
		section.Items, section.Truncated = section.Items[:len(section.Items)-1], true
	}
}
