package tools

import (
	"cmp"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"unicode/utf8"
)

const directoryFlags = syscall.O_DIRECTORY | syscall.O_NONBLOCK
const inventoryCount = 64 << 10
const inventoryBytes = 4 << 20

var errScopeTooLarge = errors.New("scope_too_large: select a narrower directory")

type inventoryBudget struct{ count, bytes int }

func (b *inventoryBudget) charge(name string) error {
	if !utf8.ValidString(name) {
		return errors.New("unsupported_filename: workspace names must be UTF-8")
	}
	b.count++
	b.bytes += len(name) + 1
	if b.count > inventoryCount || b.bytes > inventoryBytes {
		return errScopeTooLarge
	}
	return nil
}

type pageEntry struct {
	Name string `json:"name"`
	Kind string `json:"kind"`
}

func entryKind(mode fs.FileMode) string {
	switch {
	case mode.IsDir():
		return "directory"
	case mode.IsRegular():
		return "file"
	case mode&fs.ModeSymlink != 0:
		return "symlink"
	default:
		return "other"
	}
}
func directoryEntries(ctx context.Context, root *os.Root, name string, b *inventoryBudget) (_ []pageEntry, err error) {
	dir, err := root.OpenFile(name, os.O_RDONLY|directoryFlags, 0)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, dir.Close()) }()
	entries := []pageEntry{}
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		batch, err := dir.ReadDir(256)
		for _, d := range batch {
			if err := b.charge(path.Join(name, d.Name())); err != nil {
				return nil, err
			}
			entries = append(entries, pageEntry{d.Name(), entryKind(d.Type())})
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
	}
	return entries, nil
}
func sortEntries(entries []pageEntry) {
	slices.SortFunc(entries, func(a, b pageEntry) int { return cmp.Compare(a.Name, b.Name) })
}

type searchInventory struct {
	ctx     context.Context
	root    *os.Root
	budget  inventoryBudget
	entries []pageEntry
	skip    func(string) bool
}

func (v *searchInventory) skipped(name string) bool { return v.skip != nil && v.skip(name) }

func (v *searchInventory) walk(dir string, skipVendor bool) error {
	entries, err := directoryEntries(v.ctx, v.root, dir, &v.budget)
	if err != nil {
		return err
	}
	sortEntries(entries)
	for _, d := range entries {
		name := path.Join(dir, d.Name)
		if v.skipped(name) {
			continue
		}
		switch d.Kind {
		case "symlink":
			continue
		case "directory":
			if d.Name != ".git" && !(skipVendor && vendoredDirs[d.Name]) {
				if err := v.walk(name, skipVendor); err != nil {
					return err
				}
			}
		default:
			v.entries = append(v.entries, pageEntry{name, d.Kind})
		}
	}
	return nil
}
func (v *searchInventory) collect(start string) error {
	if err := v.ctx.Err(); err != nil {
		return err
	}
	dir, err := v.root.OpenFile(start, os.O_RDONLY|directoryFlags, 0)
	if err != nil {
		return err
	}
	name := filepath.Join(v.root.Name(), filepath.FromSlash(start))
	pinned, statErr := dir.Stat()
	if closeErr := dir.Close(); statErr != nil || closeErr != nil {
		return errors.Join(statErr, closeErr)
	}
	verify := func() error {
		inside, err := v.root.Stat(start)
		if err != nil {
			return err
		}
		outside, err := os.Stat(name)
		if err != nil {
			return err
		}
		if !os.SameFile(pinned, inside) || !os.SameFile(inside, outside) {
			return errStaleCursor
		}
		return nil
	}
	if err := verify(); err != nil {
		return err
	}
	ignored := gitCommand(v.ctx, name, "check-ignore", "-q", "--no-index", "--", ".").Run() == nil
	var files []string
	inGit := !ignored && gitCommand(v.ctx, name, "rev-parse", "--is-inside-work-tree").Run() == nil
	if inGit {
		files, err = boundedGitFiles(v.ctx, name)
	}
	if e := verify(); e != nil {
		return e
	}
	if err := v.ctx.Err(); err != nil {
		return err
	}
	if err != nil {
		return err
	}
	if !inGit {
		vendored := slices.ContainsFunc(strings.Split(start, "/"), func(s string) bool { return vendoredDirs[s] })
		return v.walk(start, !ignored && !vendored)
	}
	for _, file := range files {
		if err := v.ctx.Err(); err != nil {
			return err
		}
		name := path.Join(start, file)
		if v.skipped(name) {
			continue
		}
		if err := v.budget.charge(name); err != nil {
			return err
		}
		info, err := v.root.Lstat(name)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			continue
		case err != nil:
			return err
		case info.Mode()&fs.ModeSymlink != 0:
			continue
		case info.IsDir():
			if err := v.collect(name); err != nil {
				return err
			}
		default:
			v.entries = append(v.entries, pageEntry{name, entryKind(info.Mode())})
		}
	}
	return nil
}
