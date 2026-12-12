package recall

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"github.com/bivlabs/biv/core/internal/memory"
)

const (
	MaxRuns   = 256
	MaxEvents = 4096
	MaxBytes  = 4 << 20
)

type Query struct{ needles []string }

func NewQuery(text string) Query {
	return Query{append(memory.QueryTerms(text), strings.ToLower(text))}
}

func (q Query) Needles() []string { return q.needles }

func (q Query) Score(folded string) int {
	score := 0
	for i, needle := range q.needles {
		if strings.Contains(folded, needle) {
			if i == len(q.needles)-1 {
				score += len(q.needles)
			} else {
				score++
			}
		}
	}
	return score
}

func Excerpt(content string) (string, bool) {
	runes := []rune(content)
	return string(runes[:min(512, len(runes))]), len(runes) > 512
}

type Hit[T any] struct {
	Value    T
	Score    int
	Time     time.Time
	Run      string
	Sequence uint64
}

func Top[T any](hits []Hit[T], limit int) []T {
	slices.SortFunc(hits, func(a, b Hit[T]) int {
		return cmp.Or(cmp.Compare(b.Score, a.Score), b.Time.Compare(a.Time),
			cmp.Compare(a.Run, b.Run), cmp.Compare(b.Sequence, a.Sequence))
	})
	result := make([]T, min(limit, len(hits)))
	for i := range result {
		result[i] = hits[i].Value
	}
	return result
}
