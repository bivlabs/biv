package vcs

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

func (g git) overlaps(ctx context.Context, end, head string, files []string) ([]string, error) {
	var paths []string
	for _, p := range files {
		prior, err := g.run(ctx, "ls-tree", "-z", end, "--", p)
		if err != nil {
			return nil, err
		}
		current, err := g.run(ctx, "ls-tree", "-z", head, "--", p)
		if err != nil {
			return nil, err
		}
		index, err := g.run(ctx, "ls-files", "-v", "--stage", "-z", "--", p)
		if err != nil {
			return nil, err
		}
		clean, err := g.unchangedPath(ctx, p, current, index)
		if err != nil {
			return nil, err
		}
		if current != prior || !clean {
			paths = append(paths, p)
		}
	}
	return paths, nil
}

func (g git) unchangedPath(ctx context.Context, path, tree, index string) (bool, error) {
	separate, err := g.separateTree(path)
	if err != nil || separate {
		return false, err
	}
	info, err := os.Lstat(filepath.Join(g.dir, path))
	if errors.Is(err, os.ErrNotExist) {
		return tree == "" && index == "", nil
	}
	if err != nil {
		return false, err
	}
	meta, name, ok := strings.Cut(tree, "\t")
	f := strings.Fields(meta)
	if !ok || name != path+"\x00" || len(f) != 3 || f[1] != "blob" ||
		index != "H "+f[0]+" "+f[2]+" 0\t"+name || !info.Mode().IsRegular() {
		return false, nil
	}
	mode := "100644"
	if info.Mode().Perm()&0100 != 0 {
		mode = "100755"
	}
	if mode != f[0] {
		return false, nil
	}
	blob, err := g.run(ctx, "hash-object", "--no-filters", "--", path)
	return strings.TrimSpace(blob) == f[2], err
}
