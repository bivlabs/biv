package vcs

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
)

var ErrCombine = errors.New("cannot combine these branches")

type Combined struct {
	Commit     string           `json:"commit,omitempty"`
	Combined   []string         `json:"combined,omitempty"`
	Unchanged  []string         `json:"unchanged,omitempty"`
	Conflicted []BranchConflict `json:"conflicted,omitempty"`
	Folder     []string         `json:"folder_changes,omitempty"`
	Files      []string         `json:"files,omitempty"`
	Notice     string           `json:"notice,omitempty"`
	Reason     Reason           `json:"reason,omitempty"`
}

type BranchConflict struct {
	Branch string   `json:"branch"`
	Files  []string `json:"files"`
}

func (s *systemGit) Combine(parent context.Context, p Point, branches []string) (out Combined, err error) {
	if p.Root == "" || !validID(p.TurnID) || len(branches) == 0 {
		return out, fmt.Errorf("%w: no branches to combine", ErrCombine)
	}
	ctx, cancel := context.WithTimeout(parent, s.timeout)
	defer cancel()
	_, unlock, err := s.lock(ctx, p.Root)
	if err != nil {
		return out, err
	}
	defer unlock()
	g, err := s.executable(ctx)
	if err != nil {
		return out, err
	}
	g.dir = p.Root
	for i, b := range branches {
		if !strings.HasPrefix(b, keepPrefix) || slices.Contains(branches[:i], b) {
			return out, fmt.Errorf("%w: %q is not one of Biv's kept branches", ErrCombine, b)
		}
		if _, err := g.run(ctx, "check-ref-format", "--branch", b); err != nil {
			return out, errors.Join(fmt.Errorf("%w: %q is not a branch name", ErrCombine, b), err)
		}
		if taken, err := g.refExists(ctx, "refs/heads/"+b); err != nil || !taken {
			return out, errors.Join(fmt.Errorf("%w: there is no branch %s", ErrCombine, b), err)
		}
	}
	branch, err := g.branch(ctx)
	if err != nil {
		return out, err
	}
	if branch != p.Branch {
		out.Reason = Moved
		return out, errors.New("cannot combine on a different branch")
	}
	head, err := g.head(ctx)
	if err != nil {
		return out, err
	}
	if !objectID(head) {
		return out, fmt.Errorf("%w: the current branch has no commit", ErrCombine)
	}
	w, done, err := s.scratch(ctx, g, "biv-combine-", head)
	if err != nil {
		return out, err
	}
	defer func() { err = errors.Join(err, done()) }()
	for _, b := range branches {
		if err = squash(ctx, w, b, &out); err != nil {
			return out, err
		}
	}
	if len(out.Conflicted) > 0 {
		out.Reason = Overlap
		var names []string
		for _, c := range out.Conflicted {
			names = append(names, c.Branch)
		}
		out.Notice = "These branches conflict with the current branch and were left as they are: " + strings.Join(names, ", ") + "."
	}
	if len(out.Combined) == 0 {
		return out, nil
	}
	if _, err = w.run(ctx, "reset", "--soft", head); err != nil {
		return out, err
	}
	msg := "Combine " + strings.Join(out.Combined, ", ") + "\n\nBiv-Combine: " + p.TurnID
	if err = w.commit(ctx, msg, ""); err != nil {
		return out, err
	}
	commit, err := w.head(ctx)
	if err != nil {
		return out, err
	}
	changed, err := g.run(ctx, "diff", "--name-only", "--no-renames", "-z", head, commit, "--")
	if err != nil {
		return out, err
	}
	files := records(changed)
	overlaps, err := g.publish(ctx, head, head, p.Branch, commit, files)
	if errors.Is(err, errMoved) {
		out.Reason = Moved
		return out, errors.New("the branch changed while combining")
	}
	if err != nil {
		return out, err
	}
	if len(overlaps) != 0 {
		out.Combined, out.Folder, out.Reason = nil, overlaps, Overlap
		out.Notice = "Nothing was combined: the folder has its own changes to these files. Save or undo them first."
		return out, nil
	}
	out.Commit, out.Files = commit, files
	return out, nil
}

func squash(ctx context.Context, w git, b string, out *Combined) error {
	if _, err := w.run(ctx, "merge", "--squash", "refs/heads/"+b); err != nil {
		conflicts, check := w.run(ctx, "diff", "--name-only", "--diff-filter=U", "-z")
		if check != nil || conflicts == "" {
			return errors.Join(err, check)
		}
		out.Conflicted = append(out.Conflicted, BranchConflict{Branch: b, Files: records(conflicts)})
		if _, err := w.run(ctx, "reset", "--hard", "--quiet"); err != nil {
			return err
		}
		_, err = w.run(ctx, "clean", "-f", "-d", "-q")
		return err
	}
	if _, err := w.run(ctx, "diff", "--cached", "--quiet"); err == nil {
		out.Unchanged = append(out.Unchanged, b)
		return nil
	} else if !exited(err, 1) {
		return err
	}
	if err := w.commit(ctx, "Combine "+b, ""); err != nil {
		return err
	}
	out.Combined = append(out.Combined, b)
	return nil
}
