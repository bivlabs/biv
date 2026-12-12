package removal

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/bivlabs/biv/core/internal/store/recordlog"
)

type State string

const (
	Removed  State = "removed"
	Restored State = "restored"
	Deleted  State = "deleted"
)

const Keep = 7 * 24 * time.Hour

type RunFile struct {
	ID        string `json:"id"`
	RequestID string `json:"request_id"`
	SHA256    string `json:"sha256"`
	Bytes     int64  `json:"bytes"`
}

type Record struct {
	Version   int       `json:"v"`
	ID        string    `json:"id"`
	State     State     `json:"state"`
	Thread    string    `json:"thread"`
	Workspace string    `json:"workspace"`
	Title     string    `json:"title,omitempty"`
	Created   time.Time `json:"created"`
	Turns     int       `json:"turns"`
	Runs      []RunFile `json:"runs"`
	Reads     []string  `json:"reads,omitempty"`
	Reminders []string  `json:"reminders,omitempty"`
	Until     time.Time `json:"until"`
	At        time.Time `json:"at"`
}

var safeName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)

func (r Record) validate() error {
	if r.Version != 1 || !safeName.MatchString(r.ID) || r.Thread == "" || r.Until.IsZero() ||
		r.State != Removed && r.State != Restored && r.State != Deleted {
		return errors.New("removal: invalid record")
	}
	for _, run := range r.Runs {
		if !safeName.MatchString(run.ID) {
			return errors.New("removal: invalid run file")
		}
	}
	return nil
}

type Registry struct {
	dir    string
	mu     sync.Mutex
	file   *os.File
	log    *recordlog.Log
	latest map[string]Record
	moved  func(int) error
}

func Open(dir string) (*Registry, error) {
	path := filepath.Join(dir, "removed", "conversations.jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	file, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	r := &Registry{dir: dir, file: file, latest: map[string]Record{}}
	r.log, err = recordlog.Open(file, func(_ uint64, raw []byte) error {
		var record Record
		if err := json.Unmarshal(raw, &record); err != nil {
			return err
		}
		if err := record.validate(); err != nil {
			return err
		}
		r.latest[record.ID] = record
		return nil
	})
	if err != nil {
		return nil, errors.Join(fmt.Errorf("removal record %s is damaged: %w", path, err), file.Close())
	}
	for _, record := range r.latest {
		if record.State == Restored {
			err = r.MoveBack(record)
		} else {
			err = r.MoveOut(record)
		}
		if err != nil {
			return nil, errors.Join(err, file.Close())
		}
	}
	return r, nil
}

func (r *Registry) Close() error { return r.file.Close() }

func (r *Registry) Append(record Record) error {
	if err := record.validate(); err != nil {
		return err
	}
	raw, err := json.Marshal(record)
	if err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.log.Append(raw); err != nil {
		return err
	}
	r.latest[record.ID] = record
	return nil
}

func (r *Registry) Records() []Record {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]Record, 0, len(r.latest))
	for _, record := range r.latest {
		out = append(out, record)
	}
	slices.SortFunc(out, func(a, b Record) int {
		if c := a.At.Compare(b.At); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out
}

func (r *Registry) Runs() map[string]bool {
	runs := map[string]bool{}
	for _, record := range r.Records() {
		for _, run := range record.Runs {
			switch record.State {
			case Removed:
				runs[run.ID] = false
			case Deleted:
				runs[run.ID] = true
			}
		}
	}
	return runs
}

func (r *Registry) Journal(run RunFile) string {
	return filepath.Join(r.dir, "runs", run.ID+".jsonl")
}

func (r *Registry) held(record Record, run RunFile) string {
	return filepath.Join(r.dir, "removed", record.ID, run.ID+".jsonl")
}

func (r *Registry) Held(record Record) bool {
	_, err := os.Stat(filepath.Join(r.dir, "removed", record.ID))
	return err == nil
}

func (r *Registry) MoveOut(record Record) error {
	for i, run := range record.Runs {
		from, to := r.Journal(run), r.held(record, run)
		if _, err := os.Lstat(from); errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err := move(from, to); err != nil {
			return err
		}
		if r.moved != nil {
			if err := r.moved(i); err != nil {
				return err
			}
		}
	}
	return nil
}

func (r *Registry) MoveBack(record Record) error {
	for i, run := range record.Runs {
		from, to := r.held(record, run), r.Journal(run)
		if _, err := os.Lstat(from); errors.Is(err, os.ErrNotExist) {
			continue
		}
		if _, err := os.Lstat(to); err == nil {
			return fmt.Errorf("removal: %s is in the way of a journal coming back", filepath.Base(to))
		}
		size, digest, err := Digest(from)
		if err != nil {
			return err
		}
		if size != run.Bytes || digest != run.SHA256 {
			return fmt.Errorf("removal: the kept journal %s changed", filepath.Base(from))
		}
		if err := move(from, to); err != nil {
			return err
		}
		if r.moved != nil {
			if err := r.moved(i); err != nil {
				return err
			}
		}
	}
	return removeEmpty(filepath.Join(r.dir, "removed", record.ID))
}

func (r *Registry) Purge(record Record) error {
	var err error
	for _, run := range record.Runs {
		if rmErr := os.Remove(r.Journal(run)); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
			err = errors.Join(err, rmErr)
		}
	}
	return errors.Join(err, os.RemoveAll(filepath.Join(r.dir, "removed", record.ID)), syncDirectory(filepath.Join(r.dir, "removed")))
}

func Digest(path string) (int64, string, error) {
	file, err := os.Open(path)
	if err != nil {
		return 0, "", err
	}
	defer file.Close()
	hash := sha256.New()
	size, err := io.Copy(hash, file)
	if err != nil {
		return 0, "", err
	}
	return size, fmt.Sprintf("%x", hash.Sum(nil)), nil
}

func move(from, to string) error {
	if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
		return err
	}
	if err := os.Rename(from, to); err != nil {
		return err
	}
	return errors.Join(syncDirectory(filepath.Dir(from)), syncDirectory(filepath.Dir(to)))
}

func removeEmpty(dir string) error {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) || err == nil && len(entries) > 0 {
		return nil
	}
	if err != nil {
		return err
	}
	return os.Remove(dir)
}

func syncDirectory(path string) error {
	directory, err := os.Open(path)
	if err != nil {
		return err
	}
	return errors.Join(directory.Sync(), directory.Close())
}
