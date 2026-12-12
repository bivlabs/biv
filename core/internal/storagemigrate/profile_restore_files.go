package storagemigrate

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/bivlabs/biv/core/internal/policy"
	"github.com/bivlabs/biv/core/internal/removal"
	"golang.org/x/sys/unix"
)

func removedRuns(dir string) (map[string]bool, error) {
	runs := map[string]bool{}
	f, err := os.Open(filepath.Join(dir, "removed", "conversations.jsonl"))
	if errors.Is(err, os.ErrNotExist) {
		return runs, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	lines := bufio.NewReader(f)
	for n := 1; ; n++ {
		line, err := lines.ReadBytes('\n')
		if errors.Is(err, io.EOF) {
			return runs, nil
		}
		if err != nil {
			return nil, err
		}
		var record removal.Record
		if err := json.Unmarshal(line, &record); err != nil {
			return nil, fmt.Errorf("removal record line %d is damaged: %w", n, err)
		}
		for _, run := range record.Runs {
			runs[run.ID] = true
		}
	}
}

func restoreFiles(dir, from string, m ProfileManifest, removed map[string]bool) ([]RestoreItem, error) {
	var items []RestoreItem
	for _, e := range m.Entries {
		if e.Path == backupStateName {
			continue
		}
		item := RestoreItem{Kind: restoreFileKind(e.Path), Key: e.Path}
		src, dest := filepath.Join(from, filepath.FromSlash(e.Path)), filepath.Join(dir, filepath.FromSlash(e.Path))
		_, err := os.Lstat(dest)
		switch {
		case err == nil:
			item.Outcome = RestoreKept
			if same, err := restoreSameFile(dest, e); err != nil {
				return nil, err
			} else if same {
				item.Outcome = RestoreAlreadyHere
			}
		case !errors.Is(err, os.ErrNotExist):
			return nil, err
		case removed[restoreRunID(e.Path)]:
			item.Outcome = RestoreKeptRemoved
		case strings.HasPrefix(e.Path, "policies/"):
			if err := installRestorePolicy(dir, src, e); err != nil {
				return nil, err
			}
			item.Outcome = RestoreBroughtBack
		default:
			if err := addRestoreFile(src, dest); err != nil {
				return nil, err
			}
			item.Outcome = RestoreBroughtBack
		}
		if strings.HasPrefix(e.Path, "ext/") && item.Outcome != RestoreKept {
			data, err := os.ReadFile(src)
			if err != nil {
				return nil, err
			}
			item.ClearedSecrets = countClearedSecrets(data)
		}
		items = append(items, item)
	}
	return items, nil
}

func installRestorePolicy(dir, src string, e Entry) error {
	registry, err := policy.Open(filepath.Join(dir, "policies"))
	if err != nil {
		return err
	}
	if err := os.Chmod(src, 0500); err != nil {
		return err
	}
	artifact, err := registry.Install(src)
	if err == nil && "policies/"+artifact.SHA256 != e.Path {
		err = fmt.Errorf("%w: member %s", ErrBackupDamaged, e.Path)
	}
	return err
}

var ErrNoRoom = errors.New("not enough free space for the restore")

func (r ProfileRestore) room(m ProfileManifest) error {
	free := r.free
	if free == nil {
		free = restoreFreeBytes
	}
	scratch, err := filepath.EvalSymlinks(os.TempDir())
	if err != nil {
		return err
	}
	var unpack, dbCopy uint64
	for _, e := range m.Entries {
		unpack += uint64(e.Size)
	}
	storage := filepath.Join(r.Dir, "storage")
	if p, present, err := ReadPointer(r.Dir); err == nil && present {
		for _, part := range []string{"", "-wal", "-journal"} {
			if st, err := os.Stat(filepath.Join(storage, p.Generation, backupStateName+part)); err == nil {
				dbCopy += uint64(st.Size())
			}
		}
	}
	needs := map[string]uint64{scratch: unpack, storage: dbCopy}
	if a, errA := os.Stat(scratch); errA == nil {
		if b, errB := os.Stat(storage); errB == nil && a.Sys().(*syscall.Stat_t).Dev == b.Sys().(*syscall.Stat_t).Dev {
			needs = map[string]uint64{scratch: unpack + dbCopy}
		}
	}
	for path, need := range needs {
		have, err := free(path)
		if err != nil {
			return err
		}
		if have < need {
			return fmt.Errorf("%w: %d bytes needed, %d free", ErrNoRoom, need, have)
		}
	}
	return nil
}

func restoreFreeBytes(path string) (uint64, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(path, &st); err != nil {
		return 0, err
	}
	return st.Bavail * uint64(st.Bsize), nil
}

func restoreFileKind(p string) string {
	switch {
	case restoreRunID(p) != "":
		return restoreKindChat
	case strings.HasPrefix(p, "ext/"), strings.HasPrefix(p, "policies/"):
		return restoreKindSetting
	}
	return restoreKindHistory
}

func restoreRunID(p string) string {
	name, ok := strings.CutPrefix(p, "runs/")
	if !ok || strings.Contains(name, "/") {
		return ""
	}
	id, _ := strings.CutSuffix(name, ".jsonl")
	return id
}

func restoreSameFile(path string, e Entry) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	return n == e.Size && hex.EncodeToString(h.Sum(nil)) == e.SHA256, err
}

func addRestoreFile(src, dest string) (err error) {
	parent := filepath.Dir(dest)
	if err = os.MkdirAll(parent, 0700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(parent, ".restore-")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.Remove(tmp.Name())) }()
	in, err := os.Open(src)
	if err != nil {
		return errors.Join(err, tmp.Close())
	}
	_, err = io.Copy(tmp, in)
	if err = errors.Join(err, in.Close(), tmp.Chmod(0600), tmp.Sync(), tmp.Close()); err != nil {
		return err
	}
	return errors.Join(os.Link(tmp.Name(), dest), SyncDir(parent))
}

func copyRestoreFile(from, to string) (err error) {
	src, err := os.Open(from)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, src.Close()) }()
	dst, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, err = io.Copy(dst, src)
	return errors.Join(err, dst.Sync(), dst.Close())
}

func countClearedSecrets(data []byte) int {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var v any
	if dec.Decode(&v) != nil {
		return 0
	}
	var count func(v any, secret bool) int
	count = func(v any, secret bool) int {
		n := 0
		switch t := v.(type) {
		case map[string]any:
			for k, child := range t {
				n += count(child, secret || secretName(k))
			}
		case []any:
			for _, child := range t {
				n += count(child, secret)
			}
		case string:
			if secret && t == "" {
				n++
			}
		}
		return n
	}
	return count(v, false)
}
