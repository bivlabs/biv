package vcs

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const excludes = `
.DS_Store
Thumbs.db
node_modules/
vendor/
dist/
build/
target/
__pycache__/
.venv/
venv/
*.log
.env*
`

func (g git) discover(ctx context.Context) (string, bool, error) {
	out, err := g.run(ctx, "rev-parse", "--show-toplevel")
	if err == nil {
		return strings.TrimSuffix(out, "\n"), false, nil
	}
	if exited(err, 128) && strings.Contains(err.Error(), "not a git repository") {
		for dir := g.dir; ; dir = filepath.Dir(dir) {
			_, e := os.Lstat(filepath.Join(dir, ".git"))
			if !errors.Is(e, os.ErrNotExist) {
				return "", false, err
			}
			if dir == filepath.Dir(dir) {
				break
			}
		}
		return g.dir, true, nil
	}
	return "", false, err
}

func (g git) branch(ctx context.Context) (string, error) {
	out, err := g.run(ctx, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return "", err
	}
	for _, name := range []string{"MERGE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD", "rebase-apply", "rebase-merge", "sequencer", "BISECT_START"} {
		_, err := os.Lstat(filepath.Join(strings.TrimSuffix(out, "\n"), name))
		if err == nil {
			return "", fmt.Errorf("save points paused: Git operation in progress (%s)", name)
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
	}
	out, err = g.run(ctx, "symbolic-ref", "--quiet", "--short", "HEAD")
	if exited(err, 1) {
		return "", errors.New("save points paused: HEAD is detached")
	}
	return strings.TrimSuffix(out, "\n"), err
}

func (g git) head(ctx context.Context) (string, error) {
	out, err := g.run(ctx, "rev-parse", "--verify", "--quiet", "HEAD")
	if exited(err, 1) {
		return "", nil
	}
	return strings.TrimSpace(out), err
}

func validID(id string) bool {
	return id != "" && !strings.ContainsAny(id, "\n\r\x00") && strings.TrimSpace(id) == id
}

func (s *systemGit) Start(parent context.Context, workspace string, turn Turn) (Point, error) {
	s.forgetMissingProject(workspace)
	if turn.ParentID != "" {
		return Point{}, nil
	}
	if !validID(turn.ID) || workspace == "" {
		return Point{}, errors.New("missing workspace or invalid turn ID")
	}
	ctx, cancel := context.WithTimeout(parent, s.timeout)
	defer cancel()
	g, err := s.executable(ctx)
	if err != nil {
		return Point{}, err
	}
	dir, err := filepath.Abs(workspace)
	if err != nil {
		return Point{}, err
	}
	g.dir, err = filepath.EvalSymlinks(dir)
	if err != nil {
		return Point{}, err
	}
	root, fresh, err := g.discover(ctx)
	if err != nil {
		return Point{}, err
	}
	r, unlock, err := s.lock(ctx, root)
	if err != nil {
		return Point{}, err
	}
	defer unlock()
	g.dir = root
	p := Point{Root: root, TurnID: turn.ID}
	if _, ok := r.active[turn.ID]; ok {
		return Point{}, errors.New("turn already started")
	}
	if fresh {
		_, fresh, err = g.discover(ctx)
		if err != nil {
			return Point{}, err
		}
		if fresh {
			if _, err = g.run(ctx, "init", "--template=", "-b", "main"); err != nil {
				return Point{}, err
			}
			info := filepath.Join(root, ".git", "info")
			if err = os.MkdirAll(info, 0755); err != nil {
				return Point{}, err
			}
			if err = os.WriteFile(filepath.Join(info, "exclude"), []byte(excludes), 0644); err != nil {
				return Point{}, err
			}
			p.Created = true
		}
	}
	if err = s.sweepCopies(ctx, g); err != nil {
		return Point{}, err
	}
	p.Branch, err = g.branch(ctx)
	if err != nil {
		return Point{}, err
	}
	overlap := len(r.active) > 0
	if !overlap {
		msg := "Your changes before Biv started (" + time.Now().UTC().Format(time.RFC3339) + ")"
		p.UserCommit, p.LeftOut, err = g.save(ctx, msg, "", personSnapshot, nil)
		if err != nil {
			return Point{}, err
		}
	}
	p.Head, err = g.head(ctx)
	if err != nil {
		return Point{}, err
	}
	for id := range r.active {
		r.active[id] = true
	}
	r.active[turn.ID] = overlap
	return p, nil
}
