package intents

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"time"
)

type receiptKey struct {
	id        string
	requestID string
}

type Store struct {
	mu       sync.Mutex
	file     *os.File
	records  []Record
	history  map[string][]Record
	receipts map[receiptKey]Record
	size     int64
	closed   bool
	broken   error
}

func Open(path string) (_ *Store, err error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, fmt.Errorf("open intent ledger: %w", err)
	}
	ready := false
	defer func() {
		if !ready {
			err = errors.Join(err, file.Close())
		}
	}()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > maxLedger {
		return nil, fmt.Errorf("%w: intent ledger must be private, regular and at most 64 MiB", ErrInvalid)
	}
	s := &Store{file: file, history: make(map[string][]Record), receipts: make(map[receiptKey]Record)}
	reader := bufio.NewReader(file)
	for {
		line, readErr := reader.ReadBytes('\n')
		if errors.Is(readErr, io.EOF) {
			if len(line) != 0 {
				if err := errors.Join(file.Truncate(s.size), file.Sync()); err != nil {
					return nil, fmt.Errorf("recover uncommitted intent tail: %w", err)
				}
			}
			break
		}
		if readErr != nil {
			return nil, readErr
		}
		var record Record
		if err := json.Unmarshal(line, &record); err != nil {
			return nil, fmt.Errorf("decode committed intent: %w", err)
		}
		change, err := parseChange(record.Change)
		if err != nil {
			return nil, err
		}
		if record.Sequence != uint64(len(s.records)+1) ||
			record.Revision != change.ExpectedRevision+1 || record.Time.IsZero() ||
			record.SHA256 != digest(change.Document) {
			return nil, fmt.Errorf("%w: corrupt intent sequence or digest", ErrInvalid)
		}
		if _, exists := s.receipts[receiptKey{change.ID, change.RequestID}]; exists {
			return nil, fmt.Errorf("%w: duplicate committed intent receipt", ErrInvalid)
		}
		if err := s.check(change); err != nil {
			return nil, err
		}
		record.Change = change
		s.accept(record, len(line))
	}
	if _, err := file.Seek(0, io.SeekEnd); err != nil {
		return nil, err
	}
	ready = true
	return s, nil
}

func (s *Store) Apply(ctx context.Context, input Change) (Record, error) {
	change, err := parseChange(input)
	if err != nil {
		return Record{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.available(ctx); err != nil {
		return Record{}, err
	}
	if prior, exists := s.receipts[receiptKey{change.ID, change.RequestID}]; exists {
		p := prior.Change
		if p.Workspace != change.Workspace || p.ExpectedRevision != change.ExpectedRevision ||
			string(p.Document) != string(change.Document) {
			return Record{}, fmt.Errorf("%w: request ID reused with different content", ErrConflict)
		}
		return prior.clone(), nil
	}
	if err := s.check(change); err != nil {
		return Record{}, err
	}
	record := Record{Sequence: uint64(len(s.records) + 1), Revision: change.ExpectedRevision + 1,
		Time: time.Now().UTC(), SHA256: digest(change.Document), Change: change}
	data, err := json.Marshal(record)
	if err != nil {
		return Record{}, err
	}
	record.raw = append(json.RawMessage(nil), data...)
	data = append(data, '\n')
	if s.size+int64(len(data)) > maxLedger {
		return Record{}, fmt.Errorf("%w: intent ledger limit reached", ErrConflict)
	}
	if n, err := s.file.Write(data); err != nil || n != len(data) {
		if err == nil {
			err = io.ErrShortWrite
		}
		s.broken = err
		return Record{}, fmt.Errorf("persist intent: %w", err)
	}
	if err := s.file.Sync(); err != nil {
		s.broken = err
		return Record{}, fmt.Errorf("sync intent: %w", err)
	}
	s.accept(record, len(data))
	return record.clone(), nil
}

func (s *Store) check(change Change) error {
	history := s.history[change.ID]
	if change.ExpectedRevision != uint64(len(history)) {
		return ErrConflict
	}
	if len(history) == 0 {
		if len(s.history) >= 1024 {
			return fmt.Errorf("%w: intent count limit reached", ErrConflict)
		}
		return nil
	}
	original := history[0].Change
	if original.Workspace != change.Workspace || !sameOrigin(original.Document, change.Document) {
		return fmt.Errorf("%w: original input, caller and workspace are immutable", ErrConflict)
	}
	return nil
}

func (s *Store) accept(record Record, size int) {
	s.records = append(s.records, record)
	s.history[record.Change.ID] = append(s.history[record.Change.ID], record)
	s.receipts[receiptKey{record.Change.ID, record.Change.RequestID}] = record
	s.size += int64(size)
}

func (s *Store) available(ctx context.Context) error {
	if s.closed || s.broken != nil {
		return errors.Join(ErrClosed, s.broken)
	}
	return ctx.Err()
}

func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	return s.file.Close()
}
