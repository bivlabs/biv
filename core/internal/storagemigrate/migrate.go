package storagemigrate

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/bivlabs/biv/core/internal/access"
	"github.com/bivlabs/biv/core/internal/authflow"
	"github.com/bivlabs/biv/core/internal/drafts"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/provider/claudecode"
	"github.com/bivlabs/biv/core/internal/quota"
	"github.com/bivlabs/biv/core/internal/skills"
	"github.com/bivlabs/biv/core/internal/store/legacyio"
	"github.com/bivlabs/biv/core/internal/store/sqlite"
	"golang.org/x/sys/unix"
)

type Source struct {
	Name, Path string
	legacyio.Report
}
type Problem struct {
	Source string
	Err    error
}
type Report struct {
	Sources            []Source
	TotalBytes         int64
	Blocking, Warnings []Problem
}
type Change struct {
	Source string
	legacyio.Difference
}
type Diff struct{ Changes []Change }
type operation func(context.Context, *sqlite.DB) error
type comparison func(context.Context, *sqlite.DB) ([]legacyio.Difference, error)
type source struct {
	name, path string
	read       func(legacyio.Path) (legacyio.Report, operation, comparison, error)
}

func bind[T any](name, path string, read func(legacyio.Path) (T, legacyio.Report, error), put func(context.Context, *sqlite.DB, T) error, compare func(context.Context, *sqlite.DB, T) ([]legacyio.Difference, error)) source {
	return source{name, path, func(p legacyio.Path) (legacyio.Report, operation, comparison, error) {
		v, r, e := read(p)
		return r, func(ctx context.Context, db *sqlite.DB) error { return put(ctx, db, v) }, func(ctx context.Context, db *sqlite.DB) ([]legacyio.Difference, error) { return compare(ctx, db, v) }, e
	}}
}

var inventory = []source{
	bind("memory", memory.ProfileFile, memory.ReadLegacySource, memory.ImportLegacy, memory.CompareLegacy),
	bind("modelroster", modelroster.ProfileDirectory, modelroster.ReadLegacySource, modelroster.ImportLegacy, modelroster.CompareLegacy),
	bind("quota", quota.ProfileFile, quota.ReadLegacySource, quota.ImportLegacy, quota.CompareLegacy),
	bind("drafts", drafts.ProfileDirectory, drafts.ReadLegacySource, drafts.ImportLegacy, drafts.CompareLegacy),
	bind("skills", skills.ProfileDirectory, skills.ReadLegacySource, skills.ImportLegacy, skills.CompareLegacy),
	bind("route", claudecode.ProfileFile, claudecode.ReadLegacySource, claudecode.ImportLegacy, claudecode.CompareLegacy),
	bind("access", access.ProfileFile, access.ReadLegacySource, access.ImportLegacy, access.CompareLegacy),
	bind("authflow", authflow.ProfileFile, authflow.ReadLegacySource, authflow.ImportLegacy, authflow.CompareLegacy),
}

func Presence(dir string) (map[string]bool, error) {
	root, err := legacyio.OpenDir(dir, nil)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	found := map[string]bool{}
	exists := func(d *os.File, name string) (bool, error) {
		var st unix.Stat_t
		err := unix.Fstatat(int(d.Fd()), name, &st, unix.AT_SYMLINK_NOFOLLOW)
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return err == nil, err
	}
	for _, s := range inventory {
		found[s.name] = false
		d := root
		if parent := filepath.Dir(s.path); parent != "." {
			d, err = legacyio.At(root, parent).Directory(nil)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return nil, err
			}
			defer d.Close()
		}
		found[s.name], err = exists(d, filepath.Base(s.path))
		if err != nil {
			return nil, err
		}
		if !found[s.name] && (s.name == "skills" || s.name == "modelroster") {
			found[s.name], err = exists(root, s.path+".initialized")
			if err != nil {
				return nil, err
			}
		}
	}
	return found, nil
}

type snapshot struct {
	put     operation
	compare comparison
}

func inspect(ctx context.Context, dir string) (Report, []snapshot, error) {
	var report Report
	var snapshots []snapshot
	if dir == "" {
		return report, nil, errors.New("explicit data directory required")
	}
	root, err := legacyio.OpenDir(dir, nil)
	if err != nil {
		return report, nil, err
	}
	defer root.Close()
	for _, s := range inventory {
		if err := ctx.Err(); err != nil {
			return report, nil, err
		}
		r, put, compare, e := s.read(legacyio.At(root, s.path))
		for i := range r.Files {
			f := &r.Files[i]
			p, err := filepath.Rel(dir, f.Path)
			if err != nil || !filepath.IsLocal(p) {
				return report, nil, fmt.Errorf("%s: invalid inventory path", s.name)
			}
			f.Path = p
			report.TotalBytes += f.Size
		}
		sort.Slice(r.Files, func(i, j int) bool { return strings.Compare(r.Files[i].Path, r.Files[j].Path) < 0 })
		report.Sources = append(report.Sources, Source{s.name, s.path, r})
		if e != nil {
			report.Blocking = append(report.Blocking, Problem{s.name, e})
		}
		if r.TornTail != nil {
			report.Warnings = append(report.Warnings, Problem{s.name, fmt.Errorf("unterminated final line at byte %d excluded", *r.TornTail)})
		}
		snapshots = append(snapshots, snapshot{put, compare})
	}
	if len(report.Blocking) > 0 {
		p := report.Blocking[0]
		return report, nil, fmt.Errorf("%s: %w", p.Source, p.Err)
	}
	return report, snapshots, nil
}

func Plan(dataDir string) (Report, error) {
	r, _, err := inspect(context.Background(), dataDir)
	return r, err
}

func Import(ctx context.Context, dataDir string, stagingDB *sqlite.DB) (Report, error) {
	r, values, err := inspect(ctx, dataDir)
	if err != nil {
		return r, err
	}
	if stagingDB == nil {
		return r, errors.New("staging database required")
	}
	for i, s := range values {
		if !r.Sources[i].Missing {
			if err := s.put(ctx, stagingDB); err != nil {
				return r, fmt.Errorf("%s: %w", r.Sources[i].Name, err)
			}
		}
	}
	return r, nil
}

func Compare(ctx context.Context, dataDir string, db *sqlite.DB) (Diff, error) {
	var diff Diff
	r, values, err := inspect(ctx, dataDir)
	if err != nil {
		return diff, err
	}
	if db == nil {
		return diff, errors.New("comparison database required")
	}
	var failures []error
	for i, s := range values {
		if err := ctx.Err(); err != nil {
			return diff, err
		}
		ds, err := s.compare(ctx, db)
		name := r.Sources[i].Name
		if err != nil {
			diff.Changes = append(diff.Changes, Change{name, legacyio.Difference{Path: "$", Detail: "SQL store unreadable"}})
			failures = append(failures, fmt.Errorf("%s: %w", name, err))
			continue
		}
		for _, d := range ds {
			diff.Changes = append(diff.Changes, Change{name, d})
		}
	}
	return diff, errors.Join(failures...)
}
