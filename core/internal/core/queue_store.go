package core

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"
)

type followQueue struct {
	key           QueueKey
	file          *os.File
	events        []QueueEvent
	receipts      map[string]int
	items         map[string]QueueItem
	order         []string
	policy        QueuePolicy
	hold          string
	problem       string
	bytes         int64
	changed       chan struct{}
	worker        bool
	stopDispatch  context.CancelFunc
	consumedDraft uint64
}

func queueName(key QueueKey) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(key.Workspace+"\x00"+string(key.SessionID))))
}

func openQueue(path string, key QueueKey) (_ *followQueue, err error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	ready := false
	defer func() {
		if !ready {
			err = errors.Join(err, file.Close())
		}
	}()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > 64<<20 {
		return nil, errors.Join(ErrInvalid, err)
	}
	q := &followQueue{key: key, file: file, items: map[string]QueueItem{}, receipts: map[string]int{}, changed: make(chan struct{})}
	reader := bufio.NewReader(file)
	for {
		line, readErr := reader.ReadBytes('\n')
		if errors.Is(readErr, io.EOF) {
			if len(line) != 0 {
				if err := file.Truncate(q.bytes); err != nil {
					return nil, err
				}
			}
			break
		}
		if readErr != nil {
			return nil, readErr
		}
		var event QueueEvent
		if err := json.Unmarshal(line, &event); err != nil {
			return nil, fmt.Errorf("decode committed queue event: %w", err)
		}
		if q.key == (QueueKey{}) {
			q.key = event.Key
		}
		if err := q.apply(event); err != nil {
			return nil, err
		}
		q.events = append(q.events, event)
		q.bytes += int64(len(line))
		if q.bytes > 64<<20 {
			return nil, fmt.Errorf("%w: queue journal exceeds 64 MiB", ErrInvalid)
		}
	}
	if _, err := file.Seek(0, io.SeekEnd); err != nil {
		return nil, err
	}
	if q.key != (QueueKey{}) && filepath.Base(path) != queueName(q.key)+".jsonl" {
		return nil, fmt.Errorf("%w: queue scope differs from its file", ErrInvalid)
	}
	ready = true
	return q, nil
}

func (q *followQueue) append(event QueueEvent) (QueueEvent, error) {
	if q.problem != "" {
		return QueueEvent{}, fmt.Errorf("queue outcome unavailable: %s", q.problem)
	}
	event.Version, event.Revision, event.Key = 1, uint64(len(q.events)+1), q.key
	event.Time, event.raw = time.Now().UTC(), nil
	data, err := json.Marshal(event)
	if err != nil {
		return QueueEvent{}, err
	}
	reserve := 0
	if event.Change != nil {
		reserve = 256 << 10
	}
	if q.bytes+int64(len(data)+1+reserve) > 64<<20 {
		return QueueEvent{}, fmt.Errorf("%w: queue journal capacity reached; use a new session", ErrConflict)
	}
	if _, err = q.file.Write(append(data, '\n')); err == nil {
		err = q.file.Sync()
	}
	if err == nil && len(q.events) == 0 {
		var directory *os.File
		directory, err = os.Open(filepath.Dir(q.file.Name()))
		if err == nil {
			err = errors.Join(directory.Sync(), directory.Close())
		}
	}
	if err != nil {
		q.problem = "queue journal write failed; no further work will be admitted"
		close(q.changed)
		q.changed = make(chan struct{})
		return QueueEvent{}, fmt.Errorf("persist queue event: %w", err)
	}
	if err := q.apply(event); err != nil {
		q.problem = "queue projection failed; no further work will be admitted"
		close(q.changed)
		q.changed = make(chan struct{})
		return QueueEvent{}, err
	}
	event.raw = append(json.RawMessage(nil), data...)
	q.events = append(q.events, event)
	q.bytes += int64(len(data) + 1)
	close(q.changed)
	q.changed = make(chan struct{})
	return event, nil
}
