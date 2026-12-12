package reminders

import (
	"cmp"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/bivlabs/biv/core/internal/store/recordlog"
)

const (
	compactAfter = 4096
	endedKept    = 30 * 24 * time.Hour
)

func (s *Store) compactLocked() error {
	var newest time.Time
	for _, at := range s.touched {
		if at.After(newest) {
			newest = at
		}
	}
	kept := []string{}
	for id, e := range s.entries {
		if e.State.live() || newest.Sub(s.touched[id]) <= endedKept {
			kept = append(kept, id)
		}
	}
	slices.SortFunc(kept, func(a, b string) int { return cmp.Or(s.touched[a].Compare(s.touched[b]), cmp.Compare(a, b)) })
	var lines []byte
	for i, id := range kept {
		raw, err := json.Marshal(record{Version: 1, Sequence: uint64(i + 1), Change: snapshot, At: s.touched[id], Entry: s.entries[id]})
		if err != nil {
			return err
		}
		lines = append(append(lines, raw...), '\n')
	}
	path := s.file.Name()
	temp := path + ".compact"
	file, err := os.OpenFile(temp, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := file.Write(lines); err != nil {
		return errors.Join(err, file.Close(), os.Remove(temp))
	}
	if err := file.Sync(); err != nil {
		return errors.Join(err, file.Close(), os.Remove(temp))
	}
	if err := os.Rename(temp, path); err != nil {
		return errors.Join(err, file.Close(), os.Remove(temp))
	}
	log, err := recordlog.Open(file, nil)
	if err == nil {
		err = syncDir(filepath.Dir(path))
	}
	old := s.file
	if err != nil {
		s.file, s.log = nil, nil
		return errors.Join(err, file.Close(), old.Close())
	}
	s.file, s.log = file, log
	for id := range s.entries {
		if !slices.Contains(kept, id) {
			delete(s.entries, id)
			delete(s.touched, id)
		}
	}
	return old.Close()
}
