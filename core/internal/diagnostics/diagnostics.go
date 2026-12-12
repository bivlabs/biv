package diagnostics

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	Retention = 30 * 24 * time.Hour
	MaxBody   = 4 << 10
)

var ErrNotFound = errors.New("diagnostic record not found")

type Record struct {
	ID            string    `json:"id"`
	CreatedAt     time.Time `json:"created_at"`
	RunID         string    `json:"run_id"`
	Turn          int       `json:"turn,omitempty"`
	Attempt       int       `json:"attempt,omitempty"`
	Reason        string    `json:"failure_reason"`
	HTTPStatus    int       `json:"http_status,omitempty"`
	ProviderCode  string    `json:"provider_code,omitempty"`
	Provider      string    `json:"provider"`
	Auth          string    `json:"auth"`
	Model         string    `json:"model"`
	Body          string    `json:"body"`
	BodyBytes     int       `json:"body_bytes"`
	Truncated     bool      `json:"truncated,omitempty"`
	Redactions    int       `json:"redactions"`
	EchoesDropped int       `json:"echoes_dropped"`
}

type Store struct {
	mu  sync.Mutex
	dir string
	now func() time.Time
}

func Open(dir string) (*Store, error) { return OpenWithClock(dir, time.Now) }

func OpenWithClock(dir string, now func() time.Time) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create diagnostic store: %w", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return nil, fmt.Errorf("protect diagnostic store: %w", err)
	}
	s := &Store{dir: dir, now: now}
	if _, err := s.Prune(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Store) Put(record Record, body []byte, echoes []string) (Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.pruneLocked(); err != nil {
		return Record{}, err
	}
	record.ID, record.CreatedAt, record.BodyBytes = rand.Text(), s.now().UTC(), len(body)
	record.Body, record.Truncated, record.Redactions, record.EchoesDropped = Mask(body, echoes)
	data, err := json.Marshal(record)
	if err != nil {
		return Record{}, err
	}
	file, err := os.CreateTemp(s.dir, ".pending-*")
	if err != nil {
		return Record{}, fmt.Errorf("store diagnostic record: %w", err)
	}
	_, err = file.Write(data)
	err = errors.Join(err, file.Sync(), file.Close())
	if err == nil {
		err = os.Rename(file.Name(), s.path(record.ID))
	}
	if err != nil {
		return Record{}, errors.Join(fmt.Errorf("store diagnostic record: %w", err), os.Remove(file.Name()))
	}
	return record, nil
}

func (s *Store) Get(id string) (Record, error) {
	if !validID(id) {
		return Record{}, ErrNotFound
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	record, err := s.read(s.path(id))
	if errors.Is(err, os.ErrNotExist) {
		return Record{}, ErrNotFound
	}
	if err != nil {
		return Record{}, err
	}
	if s.expired(record) {
		if err := os.Remove(s.path(id)); err != nil {
			return Record{}, err
		}
		return Record{}, ErrNotFound
	}
	return record, nil
}

func (s *Store) Prune() (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pruneLocked()
}

func (s *Store) pruneLocked() (int, error) {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return 0, fmt.Errorf("list diagnostic records: %w", err)
	}
	removed := 0
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".json") || !validID(strings.TrimSuffix(name, ".json")) {
			continue
		}
		record, err := s.read(filepath.Join(s.dir, name))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return removed, err
		}
		if err == nil && s.expired(record) {
			if err := os.Remove(filepath.Join(s.dir, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
				return removed, err
			}
			removed++
		}
	}
	return removed, nil
}

func (s *Store) expired(record Record) bool { return s.now().Sub(record.CreatedAt) > Retention }

func (s *Store) read(path string) (Record, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Record{}, err
	}
	var record Record
	if err := json.Unmarshal(data, &record); err != nil {
		return Record{}, fmt.Errorf("read diagnostic record %s: %w", filepath.Base(path), err)
	}
	return record, nil
}

func (s *Store) path(id string) string { return filepath.Join(s.dir, id+".json") }

func validID(id string) bool {
	return len(id) == 26 && strings.Trim(id, "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567") == ""
}
