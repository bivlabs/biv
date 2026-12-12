package sqlite

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"runtime"
	"strings"

	"modernc.org/sqlite"
)

type Options struct {
	Readers int
}

type DB struct {
	writer, readers *sql.DB
}

func Open(ctx context.Context, path string, opt Options) (*DB, error) {
	if opt.Readers < 0 {
		return nil, errors.New("negative SQLite reader count")
	}
	if opt.Readers == 0 {
		opt.Readers = 2
	}
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	if err := prepareFiles(path); err != nil {
		return nil, err
	}
	writer, err := openPool(ctx, path, "rw", 1)
	if err != nil {
		return nil, err
	}
	readers, err := openPool(ctx, path, "ro", opt.Readers)
	if err != nil {
		return nil, errors.Join(err, writer.Close())
	}
	db := &DB{writer: writer, readers: readers}
	if err := checkFiles(path); err != nil {
		return nil, errors.Join(err, db.Close())
	}
	return db, nil
}

type connector struct {
	driver.Connector
	pragmas []pragma
}

type pragma struct{ name, setting, want string }

const busyTimeout = "2500"

func (c connector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	q := conn.(driver.QueryerContext)
	for _, p := range c.pragmas {
		rows, err := q.QueryContext(ctx, "PRAGMA "+p.name, nil)
		if err != nil {
			return nil, errors.Join(fmt.Errorf("read PRAGMA %s: %w", p.name, err), conn.Close())
		}
		var value [1]driver.Value
		err = errors.Join(rows.Next(value[:]), rows.Close())
		if err == nil && fmt.Sprint(value[0]) != p.want {
			err = fmt.Errorf("got %v, want %s", value[0], p.want)
		}
		if err != nil {
			return nil, errors.Join(fmt.Errorf("verify PRAGMA %s: %w", p.name, err), conn.Close())
		}
	}
	return conn, nil
}

func openPool(ctx context.Context, path, mode string, size int) (*sql.DB, error) {
	settings := []pragma{
		{"busy_timeout", busyTimeout, busyTimeout}, {"journal_mode", "WAL", "wal"},
		{"foreign_keys", "ON", "1"}, {"synchronous", "FULL", "2"},
		{"secure_delete", "ON", "1"},
	}
	if runtime.GOOS == "darwin" {
		settings = append(settings, pragma{"fullfsync", "ON", "1"}, pragma{"checkpoint_fullfsync", "ON", "1"})
	}
	params := url.Values{"mode": {mode}}
	if mode == "rw" {
		params.Set("_txlock", "immediate")
	}
	for _, p := range settings {
		params.Add("_pragma", p.name+"("+p.setting+")")
	}
	u := url.URL{Scheme: "file", Path: "/" + strings.TrimPrefix(filepath.ToSlash(path), "/"), RawQuery: params.Encode()}
	base, err := sqlite.NewConnector(u.String())
	if err != nil {
		return nil, err
	}
	pool := sql.OpenDB(connector{base, settings})
	pool.SetMaxOpenConns(size)
	pool.SetMaxIdleConns(size)
	var held []*sql.Conn
	for range size {
		var conn *sql.Conn
		conn, err = pool.Conn(ctx)
		if err != nil {
			break
		}
		held = append(held, conn)
	}
	for _, conn := range held {
		err = errors.Join(err, conn.Close())
	}
	if err != nil {
		return nil, errors.Join(err, pool.Close())
	}
	return pool, nil
}

func (db *DB) Write(ctx context.Context, fn func(*sql.Tx) error) error {
	return transact(ctx, db.writer, nil, fn)
}

func (db *DB) Read(ctx context.Context, fn func(*sql.Tx) error) error {
	return transact(ctx, db.readers, &sql.TxOptions{ReadOnly: true}, fn)
}

type beginner interface {
	BeginTx(context.Context, *sql.TxOptions) (*sql.Tx, error)
}

func transact(ctx context.Context, pool beginner, opt *sql.TxOptions, fn func(*sql.Tx) error) error {
	tx, err := pool.BeginTx(ctx, opt)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func (db *DB) Close() error { return errors.Join(db.readers.Close(), db.writer.Close()) }
