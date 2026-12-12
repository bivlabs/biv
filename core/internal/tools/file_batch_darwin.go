package tools

import (
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"

	"golang.org/x/sys/unix"
)

type BatchTarget struct {
	Source      string `json:"source"`
	Destination string `json:"destination,omitempty"`
}

type batchItem struct {
	BatchTarget
	file                     FileIdentity
	sourceParent, destParent FileObject
}

type BatchOutcome struct {
	Committed    []BatchTarget
	ConsentSpent bool
	RecoveryPath string
}

var ErrBatchSpent = errors.New("file batch already consumed")

type BatchRecoveryError struct {
	BatchOutcome
	Cause error
}

func (e *BatchRecoveryError) Error() string { return "batch file needs recovery: " + e.Cause.Error() }
func (e *BatchRecoveryError) Unwrap() error { return e.Cause }

type PreparedFileBatch struct {
	workspace      string
	items          []batchItem
	needsOwner     bool
	used           *atomic.Bool
	afterPreflight func()
	afterVerify    func(*os.File, string)
}

func (b *PreparedFileBatch) NeedsOwner() bool { return b.needsOwner }

func inspectItem(root *os.File, target BatchTarget) (batchItem, error) {
	item := batchItem{BatchTarget: target}
	src, err := openBatchEnd(root, target.Source)
	if err != nil {
		return item, err
	}
	defer src.dir.Close()
	item.sourceParent = src.id
	item.file, err = identityAt(src.dir, src.name)
	if err != nil || target.Destination == "" {
		return item, err
	}
	dst, err := openBatchEnd(root, target.Destination)
	if err != nil {
		return item, err
	}
	defer dst.dir.Close()
	item.destParent = dst.id
	if item.file.Device != dst.id.Device {
		return item, unix.EXDEV
	}
	return item, dst.absent()
}

func PrepareFileBatch(workspace string, targets []BatchTarget, receipts []CreationReceipt) (*PreparedFileBatch, error) {
	if !filepath.IsAbs(workspace) || len(targets) == 0 {
		return nil, ErrArguments
	}
	root, err := os.Open(workspace)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	b := &PreparedFileBatch{workspace: workspace, used: new(atomic.Bool)}
	seen := make(map[string]bool)
	for _, target := range targets {
		if !exactFilePath(target.Source) {
			return nil, ErrArguments
		}
		for _, name := range []string{target.Source, target.Destination} {
			if name == "" {
				continue
			}
			if !exactFilePath(name) || seen[name] {
				return nil, ErrArguments
			}
			seen[name] = true
		}
		item, err := inspectItem(root, target)
		if err != nil {
			return nil, err
		}
		b.items = append(b.items, item)
		b.needsOwner = b.needsOwner || !batchOwned(item.Source, item.file, receipts)
	}
	return b, nil
}

func preflightItems(root *os.File, items []batchItem) error {
	for _, want := range items {
		got, err := inspectItem(root, want.BatchTarget)
		if err != nil {
			return err
		}
		if got != want {
			return ErrFileChanged
		}
	}
	return nil
}

func (b *PreparedFileBatch) Apply(confirmed bool, trash BatchTrash) (out BatchOutcome, err error) {
	if b == nil || b.used == nil || !b.used.CompareAndSwap(false, true) {
		return BatchOutcome{ConsentSpent: true}, ErrBatchSpent
	}
	out.ConsentSpent = true
	if b.needsOwner && !confirmed {
		return out, ErrPermission
	}
	root, err := os.Open(b.workspace)
	if err != nil {
		return out, err
	}
	defer root.Close()
	if err := preflightItems(root, b.items); err != nil {
		return out, err
	}
	stage, err := newBatchStage(root)
	if err != nil {
		return out, err
	}
	defer func() { err = errors.Join(err, stage.close(out.RecoveryPath != "")) }()
	info, err := fileStat(stage.dir)
	if err != nil {
		return out, err
	}
	for _, item := range b.items {
		if item.Destination == "" && trash == nil {
			return out, ErrArguments
		}
		if item.file.Device != info.Device {
			return out, unix.EXDEV
		}
	}
	if b.afterPreflight != nil {
		b.afterPreflight()
	}
	for i, item := range b.items {
		var pending []batchItem
		if i == 0 {
			pending = b.items[1:]
		}
		out.RecoveryPath, err = b.applyItem(root, stage.dir, item, pending, trash)
		if err != nil {
			if out.RecoveryPath != "" {
				return out, &BatchRecoveryError{BatchOutcome: out, Cause: err}
			}
			return out, err
		}
		out.Committed = append(out.Committed, item.BatchTarget)
	}
	return out, nil
}

func (b *PreparedFileBatch) applyItem(root, stage *os.File, item batchItem, pending []batchItem, trash BatchTrash) (recovery string, err error) {
	src, err := openBatchEnd(root, item.Source)
	if err != nil {
		return "", err
	}
	defer src.dir.Close()
	if src.id != item.sourceParent {
		return "", ErrFileChanged
	}
	if err := renameExclusive(src.dir, src.name, stage, src.name); err != nil {
		return "", err
	}
	defer func() {
		if err != nil {
			if restore := renameExclusive(stage, src.name, src.dir, src.name); restore != nil {
				recovery = filepath.Join(stage.Name(), src.name)
				err = errors.Join(err, restore)
			}
		}
	}()
	if err := preflightItems(root, pending); err != nil {
		return "", err
	}
	now, err := identityAt(stage, src.name)
	if err != nil {
		return "", err
	}
	if now != item.file {
		return "", ErrFileChanged
	}
	if b.afterVerify != nil {
		b.afterVerify(stage, src.name)
	}
	var dst batchEnd
	if item.Destination != "" {
		dst, err = openBatchEnd(root, item.Destination)
		if err != nil {
			return "", err
		}
		defer dst.dir.Close()
		if dst.id != item.destParent {
			return "", ErrFileChanged
		}
	}
	var st unix.Stat_t
	if err := unix.Fstatat(int(stage.Fd()), src.name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return "", err
	}
	if (FileObject{uint64(st.Dev), st.Ino}) != item.file.FileObject {
		return "", ErrFileChanged
	}
	if item.Destination == "" {
		return "", trash.Trash(stage, src.name)
	}
	return "", renameExclusive(stage, src.name, dst.dir, dst.name)
}
