package trust

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

func PluginFingerprint(dir string) (Fingerprint, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	var names []string
	err = fs.WalkDir(root.FS(), ".", func(path string, _ fs.DirEntry, err error) error {
		if path != "." && err == nil {
			names = append(names, path)
		}
		return err
	})
	if err != nil {
		return "", err
	}
	slices.Sort(names)
	h := sha256.New()
	frame(h, "biv.plugin.v1")
	for _, name := range names {
		if err := hashEntry(h, root, filepath.FromSlash(name), true); err != nil {
			return "", fmt.Errorf("plugin entry %q: %w", name, err)
		}
	}
	return Fingerprint(hex.EncodeToString(h.Sum(nil))), nil
}

func ProjectFingerprint(dir string, definitions json.RawMessage, references []string) (Fingerprint, error) {
	def, err := DefinitionFingerprint(definitions)
	if err != nil {
		return "", err
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	names := make([]string, 0, len(references))
	for _, ref := range references {
		if slices.Contains(strings.Split(filepath.ToSlash(ref), "/"), "..") {
			return "", fmt.Errorf("project reference %q contains parent traversal", ref)
		}
		name := ref
		if filepath.IsAbs(ref) {
			name, err = filepath.Rel(abs, ref)
			if err != nil {
				return "", fmt.Errorf("project reference %q: %w", ref, err)
			}
		}
		if !filepath.IsLocal(name) {
			return "", fmt.Errorf("project reference %q is not inside the project", ref)
		}
		names = append(names, filepath.Clean(name))
	}
	slices.Sort(names)
	h := sha256.New()
	frame(h, "biv.project.v1")
	frame(h, string(def))
	for _, name := range slices.Compact(names) {
		if err := hashEntry(h, root, name, false); err != nil {
			return "", fmt.Errorf("project reference %q: %w", name, err)
		}
	}
	return Fingerprint(hex.EncodeToString(h.Sum(nil))), nil
}

func frame(h hash.Hash, value string) {
	h.Write(binary.AppendUvarint(nil, uint64(len(value))))
	io.WriteString(h, value)
}

func hashEntry(h hash.Hash, root *os.Root, name string, allowDirectory bool) error {
	entry, err := root.Lstat(name)
	if err != nil {
		return err
	}
	frame(h, filepath.ToSlash(name))
	h.Write(binary.BigEndian.AppendUint32(nil, uint32(entry.Mode())))
	if entry.Mode()&os.ModeSymlink != 0 {
		target, err := root.Readlink(name)
		if err != nil {
			return err
		}
		frame(h, target)
		entry, err = root.Stat(name)
		if err != nil {
			return err
		}
		h.Write(binary.BigEndian.AppendUint32(nil, uint32(entry.Mode())))
	}
	if entry.IsDir() && allowDirectory {
		return nil
	}
	if !entry.Mode().IsRegular() {
		return fmt.Errorf("not a regular file: %s", entry.Mode())
	}
	file, err := root.OpenFile(name, os.O_RDONLY|nonblock, 0)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if info.Mode() != entry.Mode() || !os.SameFile(info, entry) {
		return fmt.Errorf("file changed while fingerprinting %q", name)
	}
	content := sha256.New()
	if _, err := io.Copy(content, file); err != nil {
		return err
	}
	h.Write(content.Sum(nil))
	return nil
}
