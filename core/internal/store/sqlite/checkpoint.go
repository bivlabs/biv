package sqlite

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"time"
)

func (db *DB) Checkpoint(ctx context.Context) (err error) {
	conn, err := db.writer.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	defer func() {
		if _, reset := conn.ExecContext(context.WithoutCancel(ctx), "PRAGMA busy_timeout="+busyTimeout); reset != nil {
			conn.Raw(func(any) error { return driver.ErrBadConn })
			err = errors.Join(err, reset)
		}
	}()
	if _, err := conn.ExecContext(ctx, "PRAGMA busy_timeout=0"); err != nil {
		return err
	}
	for {
		var busy, frames, copied int
		if err := conn.QueryRowContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &frames, &copied); err != nil {
			return err
		}
		if busy == 0 {
			return nil
		}
		if ctx.Done() == nil {
			return fmt.Errorf("WAL checkpoint busy (%d/%d frames copied)", copied, frames)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("WAL checkpoint busy (%d/%d frames copied): %w", copied, frames, ctx.Err())
		case <-time.After(10 * time.Millisecond):
		}
	}
}
