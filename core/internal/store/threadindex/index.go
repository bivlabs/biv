package threadindex

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"os"

	"github.com/bivlabs/biv/core/internal/store/sqlite"
	q "github.com/bivlabs/biv/core/internal/store/threadindex/indexsql"
)

//go:embed migrations/*.sql
var migrations embed.FS

type Index struct{ db *sqlite.DB }

type CutRow = q.SourceCut
type Thread = q.Thread
type Turn = q.Turn
type Item = q.Item
type Projection = q.RunProjection
type Scan = q.EventScan
type Doc = q.SearchDoc

type RunRows struct {
	Cut        CutRow
	Turn       Turn
	Projection Projection
	Items      []Item
	Scans      []Scan
	Docs       []Doc
}

func OpenIndex(ctx context.Context, path string) (*Index, error) {
	db, err := sqlite.Open(ctx, path, sqlite.Options{})
	if err != nil {
		return nil, err
	}
	files, err := fs.Sub(migrations, "migrations")
	if err == nil {
		err = sqlite.Migrate(ctx, db, files)
	}
	if err != nil {
		return nil, errors.Join(err, db.Close())
	}
	return &Index{db}, nil
}

func Rebuild(ctx context.Context, path string, populate func(context.Context, *Index) error) (*Index, error) {
	for _, ext := range []string{"-wal", "-shm", "-journal"} {
		if _, err := os.Lstat(path + ext); !errors.Is(err, fs.ErrNotExist) {
			if err == nil {
				err = fs.ErrExist
			}
			return nil, fmt.Errorf("rebuild sidecar %s: %w", ext, err)
		}
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := f.Close(); err != nil {
		return nil, err
	}
	idx, err := OpenIndex(ctx, path)
	if err != nil {
		return nil, err
	}
	if err := populate(ctx, idx); err != nil {
		return nil, errors.Join(err, idx.Close())
	}
	return idx, nil
}

func (i *Index) Close() error { return i.db.Close() }

func read[T any](ctx context.Context, i *Index, fn func(*q.Queries) (T, error)) (T, error) {
	var result T
	err := i.db.Read(ctx, func(tx *sql.Tx) error {
		var err error
		result, err = fn(q.New(tx))
		return err
	})
	return result, err
}

func (i *Index) Cut(ctx context.Context, id string) (CutRow, bool, error) {
	r, err := read(ctx, i, func(s *q.Queries) (CutRow, error) { return s.Cut(ctx, id) })
	if errors.Is(err, sql.ErrNoRows) {
		return CutRow{}, false, nil
	}
	return r, err == nil, err
}

func (i *Index) Cuts(ctx context.Context) ([]CutRow, error) {
	return read(ctx, i, func(s *q.Queries) ([]CutRow, error) { return s.Cuts(ctx) })
}

func (i *Index) Projection(ctx context.Context, id string) (Projection, error) {
	return read(ctx, i, func(s *q.Queries) (Projection, error) { return s.Projection(ctx, id) })
}

func (i *Index) Turns(ctx context.Context, thread string) ([]Turn, error) {
	return read(ctx, i, func(s *q.Queries) ([]Turn, error) { return s.Turns(ctx, thread) })
}

func (i *Index) Items(ctx context.Context, run string) ([]Item, error) {
	return read(ctx, i, func(s *q.Queries) ([]Item, error) { return s.Items(ctx, run) })
}

type Cursor struct {
	CreatedNS int64
	ThreadID  string
}
type ThreadQuery struct {
	Workspace string
	After     *Cursor
	Limit     int
}

func (i *Index) Threads(ctx context.Context, a ThreadQuery) ([]Thread, error) {
	if a.Limit < 0 {
		return nil, errors.New("negative thread page size")
	}
	n := int64(a.Limit)
	if n == 0 {
		n = 50
	}
	return read(ctx, i, func(s *q.Queries) ([]Thread, error) {
		switch {
		case a.Workspace == "" && a.After == nil:
			return s.ThreadsFirst(ctx, n)
		case a.After == nil:
			return s.WorkspaceThreadsFirst(ctx, q.WorkspaceThreadsFirstParams{Workspace: a.Workspace, Limit: n})
		case a.Workspace == "":
			return s.Threads(ctx, q.ThreadsParams{Created: a.After.CreatedNS, ID: a.After.ThreadID, PageSize: n})
		default:
			return s.WorkspaceThreads(ctx, q.WorkspaceThreadsParams{Workspace: a.Workspace, Created: a.After.CreatedNS, ID: a.After.ThreadID, PageSize: n})
		}
	})
}
