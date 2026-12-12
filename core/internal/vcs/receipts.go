package vcs

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type Image struct {
	SHA256     string
	Executable bool
}

type Write struct {
	Before, After Image
	Mixed         bool
}

type Writes struct {
	Files    map[string]Write
	Inverses []string
}

var errUnproven = errors.New("file does not match its write receipt")

func (g git) matchesWorkingImage(path string, image Image) bool {
	name := filepath.Join(g.dir, path)
	info, err := os.Lstat(name)
	if err != nil {
		return errors.Is(err, os.ErrNotExist) && image == (Image{})
	}
	if !info.Mode().IsRegular() || info.Size() > fileLimit || (info.Mode().Perm()&0100 != 0) != image.Executable {
		return false
	}
	f, err := os.Open(name)
	if err != nil {
		return false
	}
	defer f.Close()
	h := sha256.New()
	_, err = io.Copy(h, io.LimitReader(f, fileLimit+1))
	return err == nil && fmt.Sprintf("%x", h.Sum(nil)) == image.SHA256
}

func uncertainChange(c Change, end string) Change {
	c.End, c.Reason = end, Uncertain
	c.Notice = "Ownership of these file changes could not be verified."
	return c
}

func (g git) provenInterval(ctx context.Context, start, end string, inverses []string) bool {
	if start == end {
		return len(inverses) == 0
	}
	ids, ok, err := g.history(ctx, start, end)
	if err != nil || !ok || len(ids) != len(inverses) {
		return false
	}
	for i, id := range ids {
		if id.merge || id.id != inverses[len(inverses)-1-i] {
			return false
		}
	}
	return true
}

func (g git) provenCommit(ctx context.Context, before, saved string, writes map[string]Write) bool {
	ids, ok, err := g.history(ctx, before, saved)
	if err != nil || !ok || len(ids) != 1 || ids[0].merge {
		return false
	}
	out, err := g.run(ctx, "diff-tree", "--root", "--no-commit-id", "-r", "--no-renames", "--name-only", "-z", saved, "--")
	if err != nil || out == "" {
		return false
	}
	for _, p := range records(out) {
		write, ok := writes[p]
		if !ok || write.Mixed || !g.matchesImage(ctx, before, p, write.Before) || !g.matchesImage(ctx, saved, p, write.After) {
			return false
		}
	}
	return true
}

func (g git) matchesImage(ctx context.Context, rev, path string, image Image) bool {
	if rev == "" {
		return image == (Image{})
	}
	out, err := g.run(ctx, "ls-tree", "-l", "-z", rev, "--", path)
	if err != nil || out == "" {
		return err == nil && image == (Image{})
	}
	meta, name, ok := strings.Cut(out, "\t")
	f := strings.Fields(meta)
	if !ok || name != path+"\x00" || len(f) != 4 || (f[0] != "100644" && f[0] != "100755") ||
		(f[0] == "100755") != image.Executable || f[1] != "blob" {
		return false
	}
	size, err := strconv.ParseInt(f[3], 10, 64)
	if err != nil || size < 0 || size > fileLimit {
		return false
	}
	data, err := g.run(ctx, "cat-file", "blob", f[2])
	return err == nil && fmt.Sprintf("%x", sha256.Sum256([]byte(data))) == image.SHA256
}
