package storagemigrate

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/bivlabs/biv/core/internal/store/legacyio"
	"golang.org/x/sys/unix"
)

const backupStateName = "state.sqlite"

var (
	backupTrees   = append(slices.Clone(journalTrees), "images", "evidence-manifests", "policies")
	backupConfigs = []string{"ext/mcp.json", "ext/hooks.json"}
)

const maxConfigBytes = 1 << 20

type copyKind int

const (
	copyWhole copyKind = iota
	copyRecords
	copyConfig
)

type profileCopier struct {
	stage   string
	cleared int
}

func copyProfileFiles(dir, stage string) (int, error) {
	root, err := legacyio.OpenDir(dir, nil)
	if err != nil {
		return 0, err
	}
	defer root.Close()
	c := profileCopier{stage: stage}
	for _, name := range backupTrees {
		if err := c.tree(root, name, name); err != nil && !errors.Is(err, os.ErrNotExist) {
			return 0, err
		}
	}
	for _, name := range journalFiles {
		if err := c.named(root, name, copyRecords); err != nil {
			return 0, err
		}
	}
	for _, name := range backupConfigs {
		if err := c.named(root, name, copyConfig); err != nil {
			return 0, err
		}
	}
	return c.cleared, nil
}

func (c *profileCopier) named(root *os.File, name string, kind copyKind) error {
	parent, base := path.Split(name)
	d := root
	if parent != "" {
		sub, err := legacyio.At(root, strings.TrimSuffix(parent, "/")).Directory(nil)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		defer sub.Close()
		d = sub
	}
	if err := c.file(d, base, name, kind); !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func (c *profileCopier) tree(parent *os.File, name, rel string) error {
	d, err := legacyio.At(parent, name).Directory(nil)
	if err != nil {
		return err
	}
	defer d.Close()
	names, err := d.Readdirnames(-1)
	if err != nil {
		return err
	}
	slices.Sort(names)
	for _, child := range names {
		if strings.HasPrefix(child, ".") {
			continue
		}
		childRel := rel + "/" + child
		var st unix.Stat_t
		err := unix.Fstatat(int(d.Fd()), child, &st, unix.AT_SYMLINK_NOFOLLOW)
		if err == nil {
			switch st.Mode & unix.S_IFMT {
			case unix.S_IFDIR:
				err = c.tree(d, child, childRel)
			case unix.S_IFREG:
				kind := copyWhole
				if strings.HasSuffix(child, ".jsonl") {
					kind = copyRecords
				}
				err = c.file(d, child, childRel, kind)
			default:
				return fmt.Errorf("%s: refusing link or special file", childRel)
			}
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func (c *profileCopier) file(parent *os.File, name, rel string, kind copyKind) (err error) {
	fd, err := unix.Openat(int(parent.Fd()), name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	src := os.NewFile(uintptr(fd), rel)
	defer src.Close()
	info, err := src.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s: not a regular file", rel)
	}
	in := io.LimitReader(src, info.Size())
	if kind == copyConfig {
		if info.Size() > maxConfigBytes {
			return fmt.Errorf("%s exceeds 1 MiB", rel)
		}
		data, err := io.ReadAll(in)
		if err != nil {
			return err
		}
		data, n, err := clearTypedSecrets(data)
		if err != nil {
			return fmt.Errorf("%s: %w", rel, err)
		}
		c.cleared += n
		in = bytes.NewReader(data)
	}
	dest := filepath.Join(c.stage, filepath.FromSlash(rel))
	if err = os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
		return err
	}
	out, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, out.Close()) }()
	cut := &recordCut{w: out}
	if _, err = io.Copy(cut, in); err != nil {
		return err
	}
	if kind == copyRecords {
		return out.Truncate(cut.end)
	}
	return nil
}

type recordCut struct {
	w      io.Writer
	n, end int64
}

func (r *recordCut) Write(p []byte) (int, error) {
	if i := bytes.LastIndexByte(p, '\n'); i >= 0 {
		r.end = r.n + int64(i) + 1
	}
	n, err := r.w.Write(p)
	r.n += int64(n)
	return n, err
}

func clearTypedSecrets(data []byte) ([]byte, int, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, 0, errors.New("settings are not valid JSON; fix or move the file before a backup")
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, 0, errors.New("settings hold more than one JSON value")
	}
	n := 0
	v = clearValue(v, false, &n)
	out, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return nil, 0, err
	}
	return append(out, '\n'), n, nil
}

func clearValue(v any, secret bool, n *int) any {
	switch t := v.(type) {
	case map[string]any:
		for k, child := range t {
			t[k] = clearValue(child, secret || secretName(k), n)
		}
	case []any:
		for i, child := range t {
			t[i] = clearValue(child, secret, n)
		}
	case string:
		if secret && t != "" {
			*n++
			return ""
		}
	}
	return v
}

var secretWords = map[string]bool{"header": true, "headers": true, "auth": true, "authorization": true, "token": true,
	"secret": true, "password": true, "passwd": true, "key": true, "apikey": true, "credential": true, "credentials": true, "cookie": true}

func secretName(key string) bool {
	if k := strings.ToLower(key); k == "env" || k == "environment" {
		return true
	}
	var b strings.Builder
	prev := ' '
	for _, r := range key {
		if unicode.IsUpper(r) && unicode.IsLower(prev) {
			b.WriteByte(' ')
		}
		b.WriteRune(unicode.ToLower(r))
		prev = r
	}
	words := strings.FieldsFunc(b.String(), func(r rune) bool { return !unicode.IsLetter(r) })
	return slices.ContainsFunc(words, func(w string) bool { return secretWords[w] })
}
