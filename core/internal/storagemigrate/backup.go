package storagemigrate

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/bivlabs/biv/core/internal/store/legacyio"
	"golang.org/x/sys/unix"
)

type Entry struct {
	Path   string      `json:"path"`
	Type   string      `json:"type"`
	Mode   os.FileMode `json:"mode"`
	Size   int64       `json:"size"`
	SHA256 string      `json:"sha256"`
}
type Manifest struct {
	Entries []Entry `json:"entries"`
}

var journalTrees = []string{"runs", "goals", "queues", "processes", "recovery", "proposal-inbox"}
var journalFiles = []string{"intents.jsonl", "threads/reservations.jsonl", "reminders/reminders.jsonl"}

func scan(dir, dest string, r Report) (Manifest, error) {
	root, err := legacyio.OpenDir(dir, nil)
	if err != nil {
		return Manifest{}, err
	}
	defer root.Close()
	s := scanner{dest: dest, entries: map[string]Entry{}}
	for _, src := range r.Sources {
		if src.Missing {
			continue
		}
		if src.Name == "drafts" || src.Name == "modelroster" || src.Name == "skills" {
			if err := s.visit(root, src.Path, "", false, true); err != nil {
				return Manifest{}, err
			}
		}
		for _, f := range src.Files {
			if err := s.named(root, f.Path, false); err != nil {
				return Manifest{}, err
			}
			e := s.entries[f.Path]
			if e.SHA256 != f.SHA256 || e.Size != f.Size {
				return Manifest{}, fmt.Errorf("%s changed since plan", f.Path)
			}
		}
	}
	for _, name := range journalTrees {
		if err := s.visit(root, name, "", true, true); err != nil && !errors.Is(err, os.ErrNotExist) {
			return Manifest{}, err
		}
	}
	for _, name := range journalFiles {
		if err := s.named(root, name, true); err != nil {
			return Manifest{}, err
		}
	}
	m := Manifest{Entries: make([]Entry, 0, len(s.entries))}
	for _, e := range s.entries {
		m.Entries = append(m.Entries, e)
	}
	sort.Slice(m.Entries, func(i, j int) bool { return m.Entries[i].Path < m.Entries[j].Path })
	if dest != "" {
		for _, e := range slices.Backward(m.Entries) {
			if e.Type == "directory" {
				path := filepath.Join(dest, e.Path)
				if err := os.Chmod(path, e.Mode); err != nil {
					return m, err
				}
				if err := SyncDir(path); err != nil {
					return m, err
				}
			}
		}
	}
	return m, nil
}

type scanner struct {
	dest    string
	entries map[string]Entry
}

func (s *scanner) named(root *os.File, path string, optional bool) error {
	parent, name := filepath.Split(path)
	parent = strings.TrimSuffix(parent, string(filepath.Separator))
	dir := root
	if parent != "" {
		if filepath.Base(parent) != parent {
			return os.ErrInvalid
		}
		d, err := legacyio.At(root, parent).Directory(nil)
		if optional && errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		defer d.Close()
		if optional {
			var st unix.Stat_t
			if err := unix.Fstatat(int(d.Fd()), name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
				if errors.Is(err, os.ErrNotExist) {
					return nil
				}
				return err
			}
		}
		if err := s.recordDir(d, parent); err != nil {
			return err
		}
		dir = d
	}
	err := s.visit(dir, name, parent, false, false)
	if optional && errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func (s *scanner) recordDir(d *os.File, path string) error {
	if _, ok := s.entries[path]; ok {
		return nil
	}
	st, err := d.Stat()
	if err != nil {
		return err
	}
	s.entries[path] = Entry{Path: path, Type: "directory", Mode: st.Mode().Perm()}
	if s.dest != "" {
		return os.Mkdir(filepath.Join(s.dest, path), 0700)
	}
	return nil
}

func (s *scanner) visit(parent *os.File, name, prefix string, recurse, wantDir bool) error {
	path := filepath.Join(prefix, name)
	if !filepath.IsLocal(name) || filepath.Base(name) != name {
		return os.ErrInvalid
	}
	var st unix.Stat_t
	if err := unix.Fstatat(int(parent.Fd()), name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return err
	}
	switch st.Mode & unix.S_IFMT {
	case unix.S_IFDIR:
		if !wantDir {
			return fmt.Errorf("%s is not a regular file", path)
		}
		d, err := legacyio.At(parent, name).Directory(nil)
		if err != nil {
			return err
		}
		defer d.Close()
		if err = s.recordDir(d, path); err != nil || !recurse {
			return err
		}
		names, err := d.Readdirnames(-1)
		if err != nil {
			return err
		}
		for _, child := range names {
			if err := s.visit(d, child, path, true, true); err != nil {
				return fmt.Errorf("journal entry %s: %v", filepath.Join(path, child), err)
			}
		}
		return nil
	case unix.S_IFREG:
		if wantDir && (!recurse || prefix == "") {
			return fmt.Errorf("%s is not a directory", path)
		}
	default:
		return fmt.Errorf("%s: refusing link or special file", path)
	}
	fd, err := unix.Openat(int(parent.Fd()), name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	f := os.NewFile(uintptr(fd), path)
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s: not a regular file", path)
	}
	h := sha256.New()
	var sink io.Writer = h
	var out *os.File
	if s.dest != "" {
		out, err = os.OpenFile(filepath.Join(s.dest, path), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		sink = io.MultiWriter(out, h)
	}
	n, err := io.Copy(sink, f)
	if out != nil {
		err = errors.Join(err, out.Chmod(info.Mode().Perm()), out.Sync(), out.Close())
	}
	if err != nil {
		return err
	}
	s.entries[path] = Entry{path, "file", info.Mode().Perm(), n, hex.EncodeToString(h.Sum(nil))}
	return nil
}

func Inventory(dir string, r Report) (Manifest, error) { return scan(dir, "", r) }

func (m Manifest) Bytes() int64 {
	var n int64
	for _, e := range m.Entries {
		n += e.Size
	}
	return n
}

func (m Manifest) check(other Manifest) error {
	if !slices.Equal(m.Entries, other.Entries) {
		return errors.New("source inventory, mode, size or SHA-256 differs from manifest")
	}
	return nil
}
