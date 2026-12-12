package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
)

func OpenCheckpointed(ctx context.Context, path string) (*DB, error) {
	if err := CheckPrivateFiles(path); err != nil {
		return nil, err
	}
	for _, suffix := range []string{"-wal", "-journal"} {
		st, err := os.Lstat(path + suffix)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		if st != nil && st.Size() != 0 {
			return nil, fmt.Errorf("database has uncheckpointed %s", suffix)
		}
	}
	u := url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro&immutable=1"}
	pool, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	if err = pool.PingContext(ctx); err != nil {
		return nil, errors.Join(err, pool.Close())
	}
	return &DB{writer: pool, readers: pool}, nil
}

func (db *DB) SnapshotInto(ctx context.Context, path string) error {
	conn, err := db.readers.Conn(ctx)
	if err != nil {
		return err
	}
	_, err = conn.ExecContext(ctx, "VACUUM INTO ?", path)
	return errors.Join(err, conn.Close())
}
