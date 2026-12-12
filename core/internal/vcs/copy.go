package vcs

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const copiesDir = "biv-copies"

const copyRecord = "copy.json"

var ErrCopy = errors.New("cannot use a working copy")

type WorkCopy struct {
	ID        string   `json:"id"`
	Root      string   `json:"root"`
	Dir       string   `json:"dir"`
	Workspace string   `json:"workspace"`
	Base      string   `json:"base"`
	Branch    string   `json:"branch"`
	LeftOut   []string `json:"left_out,omitempty"`
}

func (g git) copiesHome(ctx context.Context) (string, error) {
	out, err := g.run(ctx, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return "", err
	}
	return filepath.Join(strings.TrimSuffix(out, "\n"), copiesDir), nil
}

func (s *systemGit) Copy(parent context.Context, p Point, id, name, prefix string, w Writes) (WorkCopy, error) {
	prefix = cmp.Or(prefix, ".")
	if p.Root == "" || !validID(p.TurnID) || !validID(id) || strings.ContainsAny(id, "/\\") || !filepath.IsLocal(id) || !filepath.IsLocal(prefix) {
		return WorkCopy{}, fmt.Errorf("%w: invalid request", ErrCopy)
	}
	ctx, cancel := context.WithTimeout(parent, s.timeout)
	defer cancel()
	_, unlock, err := s.lock(ctx, p.Root)
	if err != nil {
		return WorkCopy{}, err
	}
	defer unlock()
	g, err := s.executable(ctx)
	if err != nil {
		return WorkCopy{}, err
	}
	g.dir = p.Root
	head, err := g.head(ctx)
	if err != nil {
		return WorkCopy{}, err
	}
	if !objectID(head) {
		return WorkCopy{}, fmt.Errorf("%w: the repository has no commit to copy", ErrCopy)
	}
	files, left, err := g.keepScope(ctx, head, p.LeftOut, w.Files)
	if err != nil {
		return WorkCopy{}, err
	}
	var proven []string
	for _, f := range files {
		if g.matchesWorkingImage(f, w.Files[f].After) {
			proven = append(proven, f)
		} else {
			left = append(left, f)
		}
	}
	base := head
	if len(proven) > 0 {
		date, err := g.run(ctx, "show", "-s", "--format=%cd", "--date=raw", head)
		if err != nil {
			return WorkCopy{}, err
		}
		msg := turnMessage("Biv's changes so far", "Biv-Turn: "+p.TurnID, proven)
		if base, err = g.treeCommit(ctx, head, strings.TrimSpace(date), msg, proven); err != nil {
			return WorkCopy{}, err
		}
	}
	home, err := g.copiesHome(ctx)
	if err != nil {
		return WorkCopy{}, err
	}
	holder := filepath.Join(home, id)
	if err = os.MkdirAll(home, 0700); err != nil {
		return WorkCopy{}, err
	}
	if err = os.Mkdir(holder, 0700); err != nil {
		return WorkCopy{}, err
	}
	branch, err := g.reserve(ctx, name, base)
	if err != nil {
		return WorkCopy{}, errors.Join(err, os.RemoveAll(holder))
	}
	c := WorkCopy{ID: id, Root: p.Root, Dir: filepath.Join(holder, "files"), Base: base, Branch: branch, LeftOut: unique(left)}
	c.Workspace = filepath.Join(c.Dir, prefix)
	record, err := json.Marshal(c)
	if err == nil {
		err = os.WriteFile(filepath.Join(holder, copyRecord), record, 0600)
	}
	if err == nil {
		_, err = g.run(ctx, "worktree", "add", "--detach", c.Dir, base)
	}
	if err != nil {
		_, undo := g.run(ctx, "update-ref", "--no-deref", "-d", "refs/heads/"+branch, base)
		return WorkCopy{}, errors.Join(err, undo, g.dropCopy(ctx, holder))
	}
	s.mu.Lock()
	s.copies[holder] = true
	s.mu.Unlock()
	return c, nil
}

func (s *systemGit) EndCopy(parent context.Context, c WorkCopy, goal string) (Kept, error) {
	if c.Root == "" {
		return Kept{}, fmt.Errorf("%w: not one of Biv's working copies", ErrCopy)
	}
	ctx, cancel := context.WithTimeout(parent, s.timeout)
	defer cancel()
	_, unlock, err := s.lock(ctx, c.Root)
	if err != nil {
		return Kept{}, err
	}
	defer unlock()
	g, err := s.executable(ctx)
	if err != nil {
		return Kept{}, err
	}
	g.dir = c.Root
	return s.endCopy(ctx, g, c, goal)
}

func (s *systemGit) endCopy(ctx context.Context, g git, c WorkCopy, goal string) (Kept, error) {
	home, err := g.copiesHome(ctx)
	if err != nil {
		return Kept{}, err
	}
	holder := filepath.Join(home, c.ID)
	if !validID(c.ID) || c.Dir != filepath.Join(holder, "files") || !objectID(c.Base) || !strings.HasPrefix(c.Branch, keepPrefix) {
		return Kept{}, fmt.Errorf("%w: not one of Biv's working copies", ErrCopy)
	}
	if _, err = os.Lstat(filepath.Join(c.Dir, ".git")); err == nil {
		if c.Branch, err = g.saveCopy(ctx, c, goal); err != nil {
			return Kept{}, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return Kept{}, err
	} else if _, err = g.run(ctx, "update-ref", "--no-deref", "-d", "refs/heads/"+c.Branch, c.Base); err != nil {
		if taken, check := g.refExists(ctx, "refs/heads/"+c.Branch); check != nil || !taken {
			return Kept{}, errors.Join(err, check)
		}
	}
	if err = g.dropCopy(ctx, holder); err != nil {
		return Kept{}, err
	}
	s.mu.Lock()
	delete(s.copies, holder)
	s.mu.Unlock()
	k := Kept{LeftOut: c.LeftOut}
	if taken, err := g.refExists(ctx, "refs/heads/"+c.Branch); err != nil || !taken {
		return k, err
	}
	if k.Tip, err = g.savedTip(ctx, c); err != nil {
		return k, err
	}
	out, err := g.run(ctx, "diff", "--name-only", "--no-renames", "-z", c.Base, "refs/heads/"+c.Branch, "--")
	k.Branch, k.Files = c.Branch, records(out)
	return k, err
}

func (g git) saveCopy(ctx context.Context, c WorkCopy, goal string) (string, error) {
	w := g
	w.dir = c.Dir
	if _, err := w.run(ctx, "add", "-A"); err != nil {
		return "", err
	}
	if err := leaveOutReports(ctx, w); err != nil {
		return "", err
	}
	tree, err := w.run(ctx, "write-tree")
	if err != nil {
		return "", err
	}
	tree = strings.TrimSpace(tree)
	parent, err := w.head(ctx)
	if err != nil {
		return "", err
	}
	if parent != c.Base {
		if _, err := g.run(ctx, "merge-base", "--is-ancestor", c.Base, parent); err != nil {
			if !exited(err, 1) {
				return "", err
			}
			parent = c.Base
		}
	}
	commit := parent
	if top, err := g.run(ctx, "rev-parse", parent+"^{tree}"); err != nil {
		return "", err
	} else if strings.TrimSpace(top) != tree {
		changed, err := w.run(ctx, "diff", "--name-only", "--no-renames", "-z", parent, tree, "--")
		if err != nil {
			return "", err
		}
		author, err := g.identity(ctx)
		if err != nil {
			return "", err
		}
		msg := turnMessage(subject(goal), "Biv-Turn: "+c.ID, records(changed))
		if commit, err = g.input(ctx, msg, append(author, "commit-tree", tree, "-p", parent)...); err != nil {
			return "", err
		}
		commit = strings.TrimSpace(commit)
	}
	ref := "refs/heads/" + c.Branch
	if commit == c.Base {
		if _, err := g.run(ctx, "update-ref", "--no-deref", "-d", ref, c.Base); err != nil {
			if taken, check := g.refExists(ctx, ref); check != nil || !taken {
				return "", errors.Join(err, check)
			}
		}
		return c.Branch, nil
	}
	if _, err := g.run(ctx, "update-ref", "--no-deref", ref, commit, c.Base); err == nil {
		return c.Branch, nil
	}
	return g.reserve(ctx, strings.TrimPrefix(c.Branch, keepPrefix), commit)
}

func (g git) dropCopy(ctx context.Context, holder string) error {
	dir := filepath.Join(holder, "files")
	if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
		if _, err := g.run(ctx, "worktree", "remove", "--force", dir); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	entries := filepath.Join(filepath.Dir(filepath.Dir(holder)), "worktrees")
	list, err := os.ReadDir(entries)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for _, e := range list {
		gitdir, err := os.ReadFile(filepath.Join(entries, e.Name(), "gitdir"))
		if err == nil && filepath.Dir(strings.TrimSpace(string(gitdir))) == dir {
			if err = os.RemoveAll(filepath.Join(entries, e.Name())); err != nil {
				return err
			}
		}
	}
	return os.RemoveAll(holder)
}

func (s *systemGit) sweepCopies(ctx context.Context, g git) error {
	home, err := g.copiesHome(ctx)
	if err != nil {
		return err
	}
	list, err := os.ReadDir(home)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var errs error
	for _, e := range list {
		holder := filepath.Join(home, e.Name())
		s.mu.Lock()
		live := s.copies[holder]
		s.mu.Unlock()
		if live {
			continue
		}
		var c WorkCopy
		data, err := os.ReadFile(filepath.Join(holder, copyRecord))
		if err == nil {
			err = json.Unmarshal(data, &c)
		}
		if err != nil || c.ID != e.Name() {
			errs = errors.Join(errs, g.dropCopy(ctx, holder))
			continue
		}
		c.Root, c.Dir = g.dir, filepath.Join(holder, "files")
		_, err = s.endCopy(ctx, g, c, "Work saved after Biv stopped")
		errs = errors.Join(errs, err)
	}
	return errs
}
