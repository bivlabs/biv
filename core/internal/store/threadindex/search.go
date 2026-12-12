package threadindex

import (
	"context"
	"database/sql"
	"strings"

	q "github.com/bivlabs/biv/core/internal/store/threadindex/indexsql"
)

type SearchReader struct{ tx *sql.Tx }

func (i *Index) ReadSearch(ctx context.Context, fn func(SearchReader) error) error {
	return i.db.Read(ctx, func(tx *sql.Tx) error { return fn(SearchReader{tx}) })
}

func (r SearchReader) Newest(ctx context.Context, run string, limit int) ([]Scan, error) {
	return q.New(r.tx).ScanNewest(ctx, q.ScanNewestParams{RunID: run, Limit: int64(limit)})
}

func (r SearchReader) Candidates(ctx context.Context, run string, lo, hi int64, excluded []int64, needles []string) ([]Doc, error) {
	stmt := `SELECT seq,content,folded,raw_sha256 FROM search_doc WHERE run_id=? AND seq BETWEEN ? AND ?`
	args := []any{run, lo, hi}
	if len(excluded) != 0 {
		stmt += ` AND seq NOT IN (?` + strings.Repeat(",?", len(excluded)-1) + `)`
		for _, seq := range excluded {
			args = append(args, seq)
		}
	}
	stmt += ` AND (instr(folded, ?) > 0` + strings.Repeat(` OR instr(folded, ?) > 0`, len(needles)-1) + `)`
	for _, needle := range needles {
		args = append(args, needle)
	}
	rows, err := r.tx.QueryContext(ctx, stmt, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var docs []Doc
	for rows.Next() {
		doc := Doc{RunID: run}
		if err := rows.Scan(&doc.Seq, &doc.Content, &doc.Folded, &doc.RawSHA256); err != nil {
			return nil, err
		}
		docs = append(docs, doc)
	}
	return docs, rows.Err()
}
