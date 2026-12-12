package vcs

import (
	"context"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

func objectID(id string) bool {
	if len(id) != 40 && len(id) != 64 {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil
}

type revision struct {
	id    string
	merge bool
}

func (g git) history(ctx context.Context, start, end string) ([]revision, bool, error) {
	if !objectID(end) || start != "" && !objectID(start) {
		return nil, false, errors.New("invalid save point")
	}
	args := []string{"rev-list", "--parents", "--first-parent", end}
	if start != "" {
		args = append(args, "^"+start)
	}
	out, err := g.run(ctx, append(args, "--")...)
	if err != nil {
		return nil, false, err
	}
	var ids []revision
	parent := end
	for _, line := range strings.FieldsFunc(out, func(r rune) bool { return r == '\n' }) {
		f := strings.Fields(line)
		if len(f) == 0 || f[0] != parent {
			return nil, false, nil
		}
		ids = append(ids, revision{f[0], len(f) > 2})
		parent = ""
		if len(f) > 1 {
			parent = f[1]
		}
	}
	return ids, parent == start, nil
}

func (s *systemGit) Revert(parent context.Context, c Change) (Undo, error) {
	u := Undo{Notice: "Undo covers files only."}
	if !c.Attributed {
		u.Reason = Uncertain
		u.Notice += " Ownership of this save point could not be verified."
		return u, nil
	}
	if c.Point.Root == "" || c.End == "" || c.Notice != "" || c.Commits == 0 {
		u.Notice += " No undoable save point for this turn."
		return u, nil
	}
	if !validID(c.Point.TurnID) {
		return u, errors.New("invalid turn ID")
	}
	ctx, cancel := context.WithTimeout(parent, s.timeout)
	defer cancel()
	_, unlock, err := s.lock(ctx, c.Point.Root)
	if err != nil {
		return u, err
	}
	defer unlock()
	g, err := s.executable(ctx)
	if err != nil {
		return u, err
	}
	g.dir = c.Point.Root
	branch, err := g.branch(ctx)
	if err != nil {
		return u, err
	}
	if branch != c.Point.Branch {
		u.Reason = Moved
		return u, errors.New("cannot undo on a different branch")
	}
	head, err := g.head(ctx)
	if err != nil {
		return u, err
	}
	ids, ok, err := g.history(ctx, c.Start, c.End)
	if err != nil {
		return u, err
	}
	if !ok || len(ids) != c.Commits {
		u.Reason = Uncertain
		return u, errors.New("the saved range no longer matches history")
	}
	if _, err = g.run(ctx, "merge-base", "--is-ancestor", c.End, head); err != nil {
		if exited(err, 1) {
			u.Reason = Moved
			u.Notice += " History changed; this turn cannot be undone automatically."
			return u, nil
		}
		return u, err
	}
	return s.inverse(ctx, g, head, c, ids, u)
}

func (s *systemGit) inverse(ctx context.Context, g git, head string, c Change, ids []revision, u Undo) (result Undo, err error) {
	w, done, err := s.scratch(ctx, g, "biv-undo-", head)
	if err != nil {
		return u, err
	}
	defer func() { err = errors.Join(err, done()) }()
	for _, rev := range ids {
		args := []string{"revert", "--no-commit"}
		if rev.merge {
			args = append(args, "--mainline", "1")
		}
		_, e := w.run(ctx, append(args, rev.id)...)
		if e != nil {
			out, check := w.run(ctx, "diff", "--name-only", "--diff-filter=U", "-z")
			if check != nil || out == "" {
				return u, errors.Join(e, check)
			}
			return conflict(u, records(out)), nil
		}
	}
	out, err := w.run(ctx, "diff", "--cached", "--no-renames", "--name-only", "-z")
	if err != nil {
		return u, err
	}
	files := records(out)
	if len(files) == 0 {
		u.Notice += " The files already match."
		return u, nil
	}
	if err = w.commit(ctx, "Undo: "+subject(c.Subject)+"\n\nBiv-Undo: "+c.Point.TurnID, ""); err != nil {
		return u, err
	}
	commit, err := w.head(ctx)
	if err != nil {
		return u, err
	}
	overlaps, err := g.publish(ctx, c.End, head, c.Point.Branch, commit, files)
	if errors.Is(err, errMoved) {
		u.Reason = Moved
		return u, errors.New("the branch changed during undo")
	}
	if err != nil {
		return u, err
	}
	if len(overlaps) != 0 {
		return conflict(u, overlaps), nil
	}
	u.Commit, u.Files = commit, files
	return u, nil
}

func (s *systemGit) scratch(ctx context.Context, g git, prefix, rev string) (git, func() error, error) {
	meta, err := g.run(ctx, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return git{}, nil, err
	}
	tmp, err := os.MkdirTemp(strings.TrimSuffix(meta, "\n"), prefix)
	if err != nil {
		return git{}, nil, err
	}
	w := g
	w.dir = filepath.Join(tmp, "files")
	if _, err = g.run(ctx, "worktree", "add", "--detach", w.dir, rev); err != nil {
		return git{}, nil, errors.Join(err, os.RemoveAll(tmp))
	}
	return w, func() error {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.timeout)
		defer cancel()
		_, err := g.run(cleanup, "worktree", "remove", "--force", w.dir)
		return errors.Join(err, os.RemoveAll(tmp))
	}, nil
}

var errMoved = errors.New("the branch changed")

func (g git) publish(ctx context.Context, end, head, branch, commit string, files []string) ([]string, error) {
	overlaps, err := g.overlaps(ctx, end, head, files)
	if err != nil || len(overlaps) != 0 {
		return overlaps, err
	}
	before, err := g.head(ctx)
	if err != nil {
		return nil, err
	}
	b, err := g.branch(ctx)
	if err != nil {
		return nil, err
	}
	if before != head || b != branch {
		return nil, errMoved
	}
	if _, err = g.run(ctx, "-c", "merge.autoStash=false", "merge", "--ff-only", "--no-autostash", "--no-overwrite-ignore", "--no-edit", commit); err != nil {
		overlaps, check := g.overlaps(ctx, end, head, files)
		if check == nil && len(overlaps) != 0 {
			return overlaps, nil
		}
		return nil, err
	}
	return nil, nil
}

func conflict(u Undo, paths []string) Undo {
	u.Reason, u.Conflicts = Overlap, paths
	u.Notice += " Later edits conflict; nothing was changed."
	u.Choices = []string{"Undo everything back to that point", "Undo by hand and re-check", "Leave the files as they are"}
	return u
}
