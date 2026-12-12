package screen

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
)

type removedFilesSlot struct {
	incarnation string
	seq         uint64
}

func init() {
	register(feature{name: "conversation-removed", rank: 30, synced: removedFilesSynced})
}

func removedFilesSynced(m *Model) tea.Cmd {
	s := slot[removedFilesSlot](m)
	if m.state.Incarnation != s.incarnation {
		s.incarnation, s.seq = m.state.Incarnation, 0
	}
	seen, changed := s.seq, false
	for _, n := range m.state.Removed {
		if n.Seq <= seen {
			continue
		}
		s.seq, changed = max(s.seq, n.Seq), true
		if n.State == p.ThreadRemovedDeleted {
			if err := removedFilesDelete(m.options.DraftDir, n.Thread); err != nil {
				m.draftWarning()
			}
		}
	}
	if changed && m.list != nil && m.request == nil {
		return conversationCall(m, "/resume", m.options.Thread)
	}
	return nil
}

func removedFilesDelete(dir string, thread p.ThreadID) error {
	draft, err := draftFile(dir, thread)
	if err != nil {
		return err
	}
	entries, err := os.ReadDir(filepath.Dir(draft))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	base := filepath.Base(draft)
	for _, e := range entries {
		if name := e.Name(); !e.IsDir() && (name == base || strings.HasPrefix(name, base+".")) {
			err = errors.Join(err, os.Remove(filepath.Join(filepath.Dir(draft), name)))
		}
	}
	return err
}
