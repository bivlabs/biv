package screen

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/bivhome"
)

func (m *Model) restoreDraft() {
	if m.options.Thread == "" {
		return
	}
	path, err := draftFile(m.options.DraftDir, m.options.Thread)
	if err != nil {
		m.draftWarning()
		return
	}
	m.draftPath = path
	data, err := os.ReadFile(m.draftPath)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		m.notice = m.words("Couldn't read the saved draft.", "저장한 입력 내용을 읽지 못했어요.")
		return
	}
	m.input.insert(string(data))
	restoreNext(m)
}

func draftFile(dir string, thread p.ThreadID) (string, error) {
	if dir == "" {
		drafts, err := bivhome.Drafts()
		if err != nil {
			return "", err
		}
		dir = drafts
	}
	return filepath.Join(dir, fmt.Sprintf("%x", sha256.Sum256([]byte(thread)))), nil
}

func (m *Model) draftWarning() {
	m.notice = m.words("Couldn't save the draft on this device.", "이 기기에 입력 내용을 저장하지 못했어요.")
}

func (m *Model) saveDraft() {
	if m.options.Thread != "" && (m.draftPath == "" || storeDraft(m.draftPath, m.input.text) != nil) {
		m.draftWarning()
	}
}

func storeDraft(path, text string) error {
	if text == "" {
		err := os.Remove(path)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".draft-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.WriteString(text)
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
