package threadindex

import (
	"context"
	"errors"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/recall"
	store "github.com/bivlabs/biv/core/internal/store/threadindex"
)

type Searcher struct{ index *store.Index }

func NewSearcher(i *store.Index) *Searcher { return &Searcher{index: i} }

type RunCandidate struct {
	ID        core.RunID
	SessionID core.SessionID
	State     core.State
}

func (s *Searcher) Search(ctx context.Context, query string, limit int, before time.Time, runs []RunCandidate,
	forgotten func(string, uint64) bool) (core.ConversationSearch, error) {
	if limit < 0 {
		return core.ConversationSearch{}, errors.New("negative conversation search limit")
	}
	result := core.ConversationSearch{Matches: []core.ConversationMatch{}, Complete: len(runs) <= recall.MaxRuns}
	var hits []recall.Hit[core.ConversationMatch]
	ranking := recall.NewQuery(query)
	var charged int64
	err := s.index.ReadSearch(ctx, func(reader store.SearchReader) error {
		for _, run := range runs[:min(len(runs), recall.MaxRuns)] {
			id := string(run.ID)
			rows, err := reader.Newest(ctx, id, recall.MaxEvents-result.Scanned)
			if err != nil {
				return err
			}
			var lo, hi int64
			var excluded []int64
			for _, row := range rows {
				result.Scanned++
				if row.KindEligible != 0 && (row.Role == string(provider.User) || row.Role == string(provider.Assistant)) {
					if !time.Unix(0, row.AtNS).Before(before) || forgotten != nil && forgotten(id, uint64(row.Seq)) {
						excluded = append(excluded, row.Seq)
					} else {
						charged += row.ContentBytes
						if charged <= recall.MaxBytes {
							lo = row.Seq
							if hi == 0 {
								hi = lo
							}
						}
					}
				}
				if charged >= recall.MaxBytes {
					break
				}
			}
			if hi != 0 {
				docs, err := reader.Candidates(ctx, id, lo, hi, excluded, ranking.Needles())
				if err != nil {
					return err
				}
				for _, doc := range docs {
					row := rows[rows[0].Seq-doc.Seq]
					excerpt, truncated := recall.Excerpt(doc.Content)
					match := core.ConversationMatch{RunID: run.ID, SessionID: run.SessionID, State: run.State,
						Sequence: uint64(row.Seq), Time: time.Unix(0, row.AtNS).UTC(), Role: provider.Role(row.Role),
						SHA256: doc.RawSHA256, Excerpt: excerpt, Truncated: truncated}
					hits = append(hits, match.Ranked(ranking.Score(doc.Folded)))
				}
			}
			if result.Scanned == recall.MaxEvents || charged >= recall.MaxBytes {
				result.Complete = false
				break
			}
		}
		return nil
	})
	if err == nil {
		result.Matches = recall.Top(hits, limit)
	}
	return result, err
}
