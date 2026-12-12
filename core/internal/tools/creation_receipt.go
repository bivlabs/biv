package tools

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

type FileObject struct {
	Device uint64
	Inode  uint64
}

type FileIdentity struct {
	FileObject
	Size, MtimeNS int64
	SHA256        [sha256.Size]byte
}

var ErrFileChanged = errors.New("batch file state changed")

func openedFileIdentity(f *os.File) (FileIdentity, error) {
	info, err := f.Stat()
	if err != nil {
		return FileIdentity{}, err
	}
	if !info.Mode().IsRegular() {
		return FileIdentity{}, ErrArguments
	}
	id := fileIdentity(info)
	h := sha256.New()
	if _, err := io.CopyN(h, f, id.Size); err != nil {
		return FileIdentity{}, err
	}
	after, err := f.Stat()
	if err != nil {
		return FileIdentity{}, err
	}
	if fileIdentity(after) != id {
		return FileIdentity{}, ErrFileChanged
	}
	copy(id.SHA256[:], h.Sum(nil))
	return id, nil
}

type CreationReceipt struct {
	Path         string
	AbsentBefore bool
	Created      FileIdentity
}

type BatchTrash interface {
	Trash(dir *os.File, name string) error
}

func createdIdentity(f *os.File, content []byte) (FileIdentity, error) {
	info, err := f.Stat()
	if err != nil {
		return FileIdentity{}, err
	}
	id := fileIdentity(info)
	id.SHA256 = sha256.Sum256(content)
	return id, nil
}

func batchOwned(path string, now FileIdentity, receipts []CreationReceipt) bool {
	found := false
	for _, r := range receipts {
		if r.Path != path {
			continue
		}
		if !r.AbsentBefore || r.Created != now {
			return false
		}
		found = true
	}
	return found
}

func (e Executor) receiptPath(path string) string {
	return filepath.Join(e.CreationDir, fmt.Sprintf("%x", sha256.Sum256([]byte(e.Workspace+"\x00"+path))))
}

func (e Executor) ownsFile(path string, id FileIdentity) bool {
	path = filepath.Clean(path)
	if e.CreationDir == "" {
		return false
	}
	data, err := os.ReadFile(e.receiptPath(path))
	var r CreationReceipt
	return err == nil && json.Unmarshal(data, &r) == nil && batchOwned(path, id, []CreationReceipt{r})
}

func (e Executor) recordCreation(path string, id FileIdentity) error {
	path = filepath.Clean(path)
	if e.CreationDir == "" {
		return nil
	}
	if err := os.MkdirAll(e.CreationDir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(e.CreationDir, ".receipt-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err := json.NewEncoder(f).Encode(CreationReceipt{Path: path, AbsentBefore: true, Created: id}); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), e.receiptPath(path))
}
