package vcs

import (
	"context"
	"os"
	"path/filepath"
	"strings"
)

type Recorded struct {
	Folder, Prefix, Commit string
}

const MovedLimit = 20

func (s *systemGit) Moved(parent context.Context, workspace string, recorded []Recorded) []string {
	_, prefix, ok := s.Project(parent, workspace)
	if !ok {
		return nil
	}
	var same []Recorded
	for _, r := range recorded {
		if r.Prefix == prefix && r.Folder != workspace && movedCommitID(r.Commit) {
			same = append(same, r)
		}
	}
	if len(same) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(parent, s.timeout)
	defer cancel()
	g, err := s.executable(ctx)
	if err != nil {
		return nil
	}
	if g.dir, err = filepath.EvalSymlinks(workspace); err != nil {
		return nil
	}
	found := movedPresent(ctx, g, same)
	var moved []string
	checked := 0
	for _, r := range same {
		if !found[r.Commit] {
			continue
		}
		if checked++; checked > MovedLimit {
			break
		}
		if _, err := g.run(ctx, "merge-base", "--is-ancestor", r.Commit, "HEAD"); err != nil || movedHeld(ctx, g, r) {
			continue
		}
		moved = append(moved, r.Folder)
	}
	return moved
}

func movedPresent(ctx context.Context, g git, recorded []Recorded) map[string]bool {
	var input strings.Builder
	for _, r := range recorded {
		input.WriteString(r.Commit + "\n")
	}
	out, err := g.input(ctx, input.String(), "cat-file", "--batch-check=%(objectname) %(objecttype)")
	found := map[string]bool{}
	if err != nil {
		return found
	}
	for _, line := range strings.Split(out, "\n") {
		if name, kind, ok := strings.Cut(line, " "); ok && kind == "commit" {
			found[name] = true
		}
	}
	return found
}

func movedHeld(ctx context.Context, g git, r Recorded) bool {
	dir, err := filepath.EvalSymlinks(r.Folder)
	if err != nil {
		return false
	}
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return false
	}
	g.dir = dir
	_, err = g.run(ctx, "cat-file", "-e", r.Commit+"^{commit}")
	return err == nil
}

func movedCommitID(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	return strings.IndexFunc(s, func(r rune) bool { return !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f') }) < 0
}
