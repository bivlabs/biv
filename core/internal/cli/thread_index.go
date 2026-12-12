package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/service/threadindex"
	"github.com/bivlabs/biv/core/internal/store/sqlite"
	store "github.com/bivlabs/biv/core/internal/store/threadindex"
)

type threadIndex struct {
	reader *threadindex.Reader
	db     *store.Index
	feed   *core.CommitFeed
	report func(error)
}

func openThreadIndex(ctx context.Context, dir string, diagnostics io.Writer) *threadIndex {
	x := &threadIndex{feed: new(core.CommitFeed), report: func(err error) {
		fmt.Fprintf(diagnostics, "thread index: %q\n", fmt.Sprintf("%.240s", err.Error()))
	}}
	dir = filepath.Join(dir, "index")
	if err := os.MkdirAll(dir, 0700); err != nil {
		x.report(err)
		return x
	}
	path := filepath.Join(dir, "index.sqlite")
	probe, clean, err := indexProbe(path)
	if err != nil {
		x.report(err)
		return x
	}
	defer clean()
	db, err := verifiedIndex(ctx, probe)
	if err == nil && probe != path {
		err = db.Close()
		if err == nil {
			db, err = verifiedIndex(ctx, path)
		}
	}
	if err != nil {
		if ctx.Err() != nil {
			return x
		}
		if errors.Is(err, fs.ErrPermission) {
			x.report(err)
			return x
		}
		if moveErr := archiveIndex(path); moveErr != nil {
			x.report(errors.Join(err, moveErr))
			return x
		}
		reason := err
		db, err = store.OpenIndex(ctx, path)
		if err == nil {
			x.report(fmt.Errorf("rebuilding: %w", reason))
		}
		if err != nil {
			x.report(errors.Join(reason, err))
			return x
		}
	}
	x.db = db
	x.reader = threadindex.NewReader(db, x.report)
	return x
}

func verifiedIndex(ctx context.Context, path string) (*store.Index, error) {
	db, err := store.OpenIndex(ctx, path)
	if err != nil {
		return nil, err
	}
	cuts, err := db.Cuts(ctx)
	for _, c := range cuts {
		if c.ProjectorVersion != threadindex.ProjectorVersion {
			err = fmt.Errorf("unsupported projector version %d", c.ProjectorVersion)
			break
		}
	}
	if err != nil {
		return nil, errors.Join(err, db.Close())
	}
	return db, nil
}

func indexProbe(path string) (string, func(), error) {
	names := []string{""}
	for _, s := range []string{"-wal", "-shm", "-journal"} {
		if _, err := os.Lstat(path + s); err == nil {
			names = append(names, s)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return "", nil, err
		}
	}
	if len(names) == 1 {
		return path, func() {}, nil
	}
	if err := sqlite.CheckPrivateFiles(path); err != nil {
		return "", nil, err
	}
	dir, err := os.MkdirTemp(filepath.Dir(path), ".index-probe-")
	if err != nil {
		return "", nil, err
	}
	clean := func() { os.RemoveAll(dir) }
	dest := filepath.Join(dir, filepath.Base(path))
	for _, s := range names {
		if err := copyIndexFile(path+s, dest+s); err != nil {
			clean()
			return "", nil, err
		}
	}
	return dest, clean, nil
}

func copyIndexFile(from, to string) (err error) {
	src, err := os.Open(from)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, src.Close()) }()
	dst, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, err = io.Copy(dst, src)
	return errors.Join(err, dst.Close())
}

func archiveIndex(path string) error {
	dest, _, err := moveIndex(path, true)
	if err != nil {
		return err
	}
	return pruneOldIndexes(path, dest)
}

func moveIndex(path string, requireMain bool) (string, []string, error) {
	suffixes := []string{"-wal", "-shm", "-journal", ""}
	dest := path + ".bad-" + strconv.FormatInt(time.Now().UnixNano(), 10)
	var moved []string
	for _, s := range suffixes {
		err := os.Rename(path+s, dest+s)
		if err == nil {
			moved = append(moved, s)
			continue
		}
		if (s != "" || !requireMain) && errors.Is(err, fs.ErrNotExist) {
			continue
		}
		for _, old := range moved {
			err = errors.Join(err, os.Rename(dest+old, path+old))
		}
		return "", nil, err
	}
	var paths []string
	for _, s := range moved {
		paths = append(paths, dest+s)
	}
	return dest, paths, nil
}

func pruneOldIndexes(path, dest string) error {
	dir := filepath.Dir(path)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		name := e.Name()
		n, ok := strings.CutPrefix(name, filepath.Base(path)+".bad-")
		if !ok || !e.Type().IsRegular() {
			continue
		}
		stamp, sidecar, hasSuffix := strings.Cut(n, "-")
		if hasSuffix && sidecar != "wal" && sidecar != "shm" && sidecar != "journal" {
			continue
		}
		if _, err := strconv.ParseUint(stamp, 10, 64); err != nil {
			continue
		}
		if filepath.Base(path)+".bad-"+stamp != filepath.Base(dest) {
			if err := os.Remove(filepath.Join(dir, name)); err != nil {
				return err
			}
		}
	}
	return nil
}

func (x *threadIndex) start(ctx context.Context, engine *core.Engine) func() {
	if x.reader == nil {
		return func() {}
	}
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := x.reader.Indexer(engine).Run(ctx, x.feed); err != nil && ctx.Err() == nil {
			x.report(err)
		}
	}()
	return func() { cancel(); <-done }
}

func (x *threadIndex) close() {
	if x.db != nil {
		if err := x.db.Close(); err != nil {
			x.report(err)
		}
	}
}
