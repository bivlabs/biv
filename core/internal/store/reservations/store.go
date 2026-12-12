package reservations

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/bivlabs/biv/core/internal/store/recordlog"
	"golang.org/x/sys/unix"
)

type Record struct {
	Thread    string    `json:"thread"`
	Workspace string    `json:"workspace"`
	Client    string    `json:"client,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	Key       string    `json:"key"`
	Digest    string    `json:"digest"`
	Parent    string    `json:"parent,omitempty"`
	ForkRun   string    `json:"fork_run,omitempty"`
	ForkSeq   uint64    `json:"fork_seq,omitempty"`
	ForkFrom  string    `json:"fork_from,omitempty"`
}

type entry struct {
	Version int    `json:"v"`
	Seq     uint64 `json:"seq"`
	Kind    string `json:"kind"`
	Record
}

type Store struct {
	mu      sync.Mutex
	file    *os.File
	log     *recordlog.Log
	seq     uint64
	threads map[string]bool
	keys    map[string]bool
}

func Open(dir string) (*Store, []Record, error) {
	file, err := openFile(dir)
	if err != nil {
		return nil, nil, err
	}
	s := &Store{file: file, threads: map[string]bool{}, keys: map[string]bool{}}
	var records []Record
	s.log, err = recordlog.Open(file, func(_ uint64, raw []byte) error {
		var e entry
		if err := json.Unmarshal(raw, &e); err != nil {
			return err
		}
		if err := s.validate(e); err != nil {
			return err
		}
		s.accept(e)
		records = append(records, e.Record)
		return nil
	})
	if err != nil {
		return nil, nil, errors.Join(err, file.Close())
	}
	return s, records, nil
}

func openFile(dir string) (*os.File, error) {
	path := filepath.Join(dir, "threads")
	if err := os.Mkdir(path, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	parent, err := os.Open(dir)
	if err != nil {
		return nil, err
	}
	if err := errors.Join(parent.Sync(), parent.Close()); err != nil {
		return nil, err
	}
	d, err := os.OpenFile(path, os.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	defer d.Close()
	info, err := d.Stat()
	if err != nil {
		return nil, err
	}
	if info.Mode().Perm() != 0700 {
		return nil, errors.New("reservation directory must have mode 0700")
	}
	const name = "reservations.jsonl"
	fd, err := unix.Openat(int(d.Fd()), name, unix.O_RDWR|unix.O_CREAT|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0600)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), filepath.Join(path, name))
	info, err = f.Stat()
	if err == nil && (!info.Mode().IsRegular() || info.Mode().Perm() != 0600) {
		err = errors.New("reservation log must be a regular file with mode 0600")
	}
	if err == nil {
		err = d.Sync()
	}
	if err != nil {
		return nil, errors.Join(err, f.Close())
	}
	return f, nil
}

func hashOK(s string) bool {
	if len(s) != 64 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

func (s *Store) validate(e entry) error {
	if e.Version != 1 || e.Kind != "reserved" || e.Seq <= s.seq {
		return errors.New("invalid reservation version, kind or sequence")
	}
	_, offset := e.CreatedAt.Zone()
	if e.Thread == "" || !filepath.IsAbs(e.Workspace) || e.Workspace != filepath.Clean(e.Workspace) ||
		e.CreatedAt.IsZero() || offset != 0 || !hashOK(e.Key) || !hashOK(e.Digest) {
		return errors.New("invalid reservation identity")
	}
	if (e.Parent == "") != (e.ForkRun == "") || (e.Parent == "") != (e.ForkSeq == 0) || e.ForkFrom != "" && (e.Parent == "" || !filepath.IsAbs(e.ForkFrom) || e.ForkFrom != filepath.Clean(e.ForkFrom)) {
		return errors.New("incomplete reservation fork reference")
	}
	if s.threads[e.Thread] || s.keys[e.Key] {
		return errors.New("duplicate reservation thread or key")
	}
	return nil
}

func (s *Store) accept(e entry) {
	s.seq = e.Seq
	s.threads[e.Thread] = true
	s.keys[e.Key] = true
}

func (s *Store) Append(r Record) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	r.CreatedAt = r.CreatedAt.UTC()
	e := entry{Version: 1, Seq: s.seq + 1, Kind: "reserved", Record: r}
	if err := s.validate(e); err != nil {
		return err
	}
	raw, err := json.Marshal(e)
	if err != nil {
		return err
	}
	if err := s.log.Append(raw); err != nil {
		return err
	}
	s.accept(e)
	return nil
}

func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.file.Close()
}
