package threadindex

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"

	q "github.com/bivlabs/biv/core/internal/store/threadindex/indexsql"
)

var ErrCutChanged = errors.New("thread index source cut changed")

func (i *Index) ApplyRun(ctx context.Context, r RunRows) error { return i.writeRun(ctx, r, nil) }

func (i *Index) AdvanceRun(ctx context.Context, r RunRows, from CutRow) error {
	return i.writeRun(ctx, r, &from)
}

func (i *Index) writeRun(ctx context.Context, r RunRows, from *CutRow) error {
	id := r.Turn.RunID
	if id == "" || r.Cut.RunID != id || r.Projection.RunID != id || r.Turn.Through != r.Cut.Through ||
		r.Cut.Through < 1 || r.Cut.ByteEnd <= 0 || len(r.Cut.PrefixSHA256) != sha256.Size {
		return errors.New("inconsistent thread index run rows")
	}
	return i.db.Write(ctx, func(tx *sql.Tx) error {
		s := q.New(tx)
		old, err := oldThread(ctx, s, id)
		if err != nil {
			return err
		}
		var ordinal int64
		var after int64
		if from == nil {
			if err := s.DeleteScans(ctx, id); err != nil {
				return err
			}
			if err := s.DeleteItems(ctx, id); err != nil {
				return err
			}
		} else {
			c, err := s.Cut(ctx, id)
			if errors.Is(err, sql.ErrNoRows) {
				return ErrCutChanged
			}
			if err != nil {
				return err
			}
			if c.RunID != from.RunID || c.ByteEnd != from.ByteEnd || c.Through != from.Through || c.ProjectorVersion != from.ProjectorVersion ||
				!bytes.Equal(c.PrefixSHA256, from.PrefixSHA256) || r.Cut.Through <= c.Through {
				return ErrCutChanged
			}
			ordinal, err = s.CountItems(ctx, id)
			if err != nil {
				return err
			}
			after = c.Through
		}
		if err := s.PutTurn(ctx, q.PutTurnParams(r.Turn)); err != nil {
			return err
		}
		if err := s.PutProjection(ctx, q.PutProjectionParams(r.Projection)); err != nil {
			return err
		}
		for _, item := range r.Items {
			if item.RunID != id || item.Ordinal != ordinal {
				return errors.New("inconsistent item run or ordinal")
			}
			if err := s.AddItem(ctx, q.AddItemParams(item)); err != nil {
				return err
			}
			ordinal++
		}
		if int64(len(r.Scans)) != r.Cut.Through-after {
			return errors.New("incomplete event scan rows")
		}
		for j, row := range r.Scans {
			if row.RunID != id || row.Seq != after+int64(j)+1 {
				return errors.New("inconsistent event scan row")
			}
			if err := s.AddScan(ctx, q.AddScanParams(row)); err != nil {
				return err
			}
		}
		for _, doc := range r.Docs {
			if doc.RunID != id || doc.Seq <= after || doc.Seq > r.Cut.Through {
				return errors.New("inconsistent search document")
			}
			if err := s.AddDoc(ctx, q.AddDocParams(doc)); err != nil {
				return err
			}
		}
		if err := s.PutCut(ctx, q.PutCutParams(r.Cut)); err != nil {
			return err
		}
		if old != "" && old != r.Turn.ThreadID {
			if err := aggregate(ctx, s, old); err != nil {
				return err
			}
		}
		if err := aggregate(ctx, s, r.Turn.ThreadID); err != nil {
			return err
		}
		return s.UpdateForks(ctx, id)
	})
}

func oldThread(ctx context.Context, s *q.Queries, id string) (string, error) {
	old, err := s.RunThread(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return old, err
}

func aggregate(ctx context.Context, s *q.Queries, id string) error {
	if err := s.DeleteThread(ctx, id); err != nil {
		return err
	}
	return s.AggregateThread(ctx, id)
}

func (i *Index) DeleteRun(ctx context.Context, id string) error {
	return i.db.Write(ctx, func(tx *sql.Tx) error {
		s := q.New(tx)
		thread, err := oldThread(ctx, s, id)
		if err != nil {
			return err
		}
		if err := s.DeleteScans(ctx, id); err != nil {
			return err
		}
		if err := s.DeleteItems(ctx, id); err != nil {
			return err
		}
		if err := s.DeleteTurn(ctx, id); err != nil {
			return err
		}
		if err := s.DeleteCut(ctx, id); err != nil {
			return err
		}
		if err := aggregate(ctx, s, thread); err != nil {
			return err
		}
		return s.UpdateForks(ctx, id)
	})
}
