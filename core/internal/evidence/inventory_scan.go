package evidence

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"
)

const MaxSourceBytes int64 = 64 << 20
const MaxArtifactBytes int64 = 4 << 30

type streamBudget struct {
	category          string
	used, next, limit int64
}

func (b streamBudget) Error() string {
	return fmt.Sprintf("%s: cumulative %s streaming budget: used %d bytes, next %d bytes, limit %d bytes", ErrLimit, b.category, b.used, b.next, b.limit)
}
func (b streamBudget) Unwrap() error { return ErrLimit }

type inventoryScan struct {
	workspace                  string
	source, artifact, retained int64
	metadata                   int64
	details                    int
}

func artifact(scope Scope, name string) bool {
	return slices.ContainsFunc(scope.GraphPlan.ArtifactPaths, func(p string) bool { return within(name, p) })
}

func (p *inventoryScan) checkLink(root *os.Root, name, target string) error {
	left := path.Dir(name)
	if left == "." {
		left = ""
	}
	todo := strings.Split(target, "/")
	seen := 0
	for len(todo) > 0 {
		if !utf8.ValidString(target) || strings.Contains(target, `\`) {
			return ErrUnsupported
		}
		if filepath.IsAbs(target) {
			rel, err := filepath.Rel(p.workspace, target)
			if err != nil || !filepath.IsLocal(rel) || filepath.Clean(target) != target {
				return ErrScope
			}
			left = ""
			todo = append(strings.Split(rel, "/"), todo[len(strings.Split(target, "/")):]...)
		}
		target = ""
		part := todo[0]
		todo = todo[1:]
		switch part {
		case "", ".":
			continue
		case "..":
			if left == "" || left == "." {
				return ErrScope
			}
			left = path.Dir(left)
			continue
		}
		next := path.Join(left, part)
		info, err := root.Lstat(next)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err == nil && info.Mode()&os.ModeSymlink != 0 {
			seen++
			if seen > 40 {
				return ErrUnsupported
			}
			target, err = root.Readlink(next)
			if err != nil {
				return err
			}
			todo = append(strings.Split(target, "/"), todo...)
			continue
		}
		left = next
	}
	return nil
}

func (s *scan) hashEntry(entry *Entry, info os.FileInfo) (err error) {
	p := s.planned
	used, cap := &p.source, MaxSourceBytes
	isArtifact := artifact(s.scope, entry.Path)
	if isArtifact {
		used, cap = &p.artifact, MaxArtifactBytes
	}
	if info.Size() > cap-*used {
		category := "source"
		if isArtifact {
			category = "artifact"
		}
		return streamBudget{category, *used, info.Size(), cap}
	}
	f, err := s.open(entry.Path, info)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	h := sha256.New()
	var text bytes.Buffer
	var dst io.Writer = h
	keep := s.contents && !isArtifact && p.details < MaxEntries && info.Size() <= MaxFileBytes && info.Size() <= MaxTotalBytes-p.retained
	if keep {
		dst = io.MultiWriter(h, &text)
	}
	n, err := io.Copy(dst, io.LimitReader(contextReader{s.ctx, f}, info.Size()+1))
	if err != nil {
		return err
	}
	end, err := f.Stat()
	if err != nil {
		return err
	}
	if n != info.Size() || !sameNode(info, end) {
		return ErrUnstable
	}
	if _, err = s.inspect(entry.Path); err != nil {
		return err
	}
	*used += n
	entry.SHA256 = hex.EncodeToString(h.Sum(nil))
	entry.ContentState = "hash_only"
	if keep {
		entry.Content = text.Bytes()
		entry.ContentState = "retained"
		p.retained += n
		p.details++
	}
	return nil
}
