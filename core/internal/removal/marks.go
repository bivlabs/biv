package removal

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/bivlabs/biv/core/internal/store/recordlog"
)

type LeaveState string

const (
	LeaveMarked LeaveState = "marked"
	LeaveKept   LeaveState = "kept"
	LeaveDone   LeaveState = "done"
)

type Mark struct {
	Version   int        `json:"v"`
	Thread    string     `json:"thread"`
	Workspace string     `json:"workspace"`
	State     LeaveState `json:"state"`
	PriorMode string     `json:"prior_memory_mode,omitempty"`
	Revision  uint64     `json:"memory_revision,omitempty"`
	At        time.Time  `json:"at"`
}

func (m Mark) validate() error {
	if m.Version != 1 || m.Thread == "" || m.Workspace == "" || m.State != LeaveMarked && m.State != LeaveKept && m.State != LeaveDone {
		return errors.New("removal: invalid leave mark")
	}
	return nil
}

type Marks struct {
	mu     sync.Mutex
	file   *os.File
	log    *recordlog.Log
	latest map[string]Mark
}

func OpenMarks(dir string, skipped func(error)) (*Marks, error) {
	path := filepath.Join(dir, "removed", "marks.jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	file, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	m := &Marks{file: file, latest: map[string]Mark{}}
	m.log, err = recordlog.Open(file, func(sequence uint64, raw []byte) error {
		var mark Mark
		if err := json.Unmarshal(raw, &mark); err != nil {
			return err
		}
		if err := mark.validate(); err != nil {
			delete(m.latest, mark.Thread)
			if skipped != nil {
				skipped(fmt.Errorf("skipped leave mark %d in %s (version %d, state %q): %w", sequence, path, mark.Version, mark.State, err))
			}
			return nil
		}
		m.latest[mark.Thread] = mark
		return nil
	})
	if err != nil {
		return nil, errors.Join(fmt.Errorf("leave marks %s are damaged: %w", path, err), file.Close())
	}
	return m, nil
}

func (m *Marks) Close() error { return m.file.Close() }

func (m *Marks) Append(mark Mark) error {
	if err := mark.validate(); err != nil {
		return err
	}
	raw, err := json.Marshal(mark)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.log.Append(raw); err != nil {
		return err
	}
	m.latest[mark.Thread] = mark
	return nil
}

func (m *Marks) Marked(thread string) (Mark, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	mark, ok := m.latest[thread]
	return mark, ok && mark.State == LeaveMarked
}

func (m *Marks) Holding() []Mark {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Mark
	for _, mark := range m.latest {
		if mark.State == LeaveMarked {
			out = append(out, mark)
		}
	}
	slices.SortFunc(out, func(a, b Mark) int {
		if c := a.At.Compare(b.At); c != 0 {
			return c
		}
		return strings.Compare(a.Thread, b.Thread)
	})
	return out
}
