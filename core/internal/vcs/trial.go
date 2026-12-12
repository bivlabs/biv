package vcs

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
)

const removedPrefix = "refs/biv/removed/"

var ErrTrial = errors.New("cannot bring this trial back")

type Removed struct {
	Branch string `json:"branch"`
	Ref    string `json:"ref"`
	Tip    string `json:"tip"`
}

type TrialRefs interface {
	PutAway(ctx context.Context, root, turn string, trials []Kept) (moved []Removed, stayed []string, err error)
	Restore(ctx context.Context, root string, r Removed) (string, error)
	Prune(ctx context.Context, root string, removed []Removed) ([]string, error)
}

func (g git) savedTip(ctx context.Context, c WorkCopy) (string, error) {
	tip, ok, err := g.refAt(ctx, "refs/heads/"+c.Branch)
	if err != nil || !ok || tip == c.Base {
		return "", err
	}
	msg, err := g.run(ctx, "show", "-s", "--format=%B", tip)
	if err != nil || !slices.Contains(strings.Split(msg, "\n"), "Biv-Turn: "+c.ID) {
		return "", err
	}
	return tip, nil
}

func (g git) refAt(ctx context.Context, ref string) (string, bool, error) {
	if taken, err := g.refExists(ctx, ref); err != nil || !taken {
		return "", false, err
	}
	out, err := g.run(ctx, "rev-parse", "--verify", ref)
	return strings.TrimSpace(out), err == nil, err
}

func (s *systemGit) trialRepo(parent context.Context, root string) (context.Context, git, func(), error) {
	ctx, cancel := context.WithTimeout(parent, s.timeout)
	_, unlock, err := s.lock(ctx, root)
	if err != nil {
		cancel()
		return nil, git{}, nil, err
	}
	g, err := s.executable(ctx)
	if err != nil {
		unlock()
		cancel()
		return nil, git{}, nil, err
	}
	g.dir = root
	return ctx, g, func() { unlock(); cancel() }, nil
}

func (s *systemGit) PutAway(parent context.Context, root, turn string, trials []Kept) (moved []Removed, stayed []string, err error) {
	if root == "" || !validID(turn) {
		return nil, nil, errors.New("invalid trial request")
	}
	ctx, g, done, err := s.trialRepo(parent, root)
	if err != nil {
		return nil, nil, err
	}
	defer done()
	worktrees, err := g.run(ctx, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, nil, err
	}
	checkedOut := map[string]bool{}
	for _, line := range strings.Split(worktrees, "\n") {
		if ref, ok := strings.CutPrefix(strings.TrimSpace(line), "branch "); ok {
			checkedOut[ref] = true
		}
	}
	for _, k := range trials {
		name := strings.TrimPrefix(k.Branch, keepPrefix)
		r := Removed{Branch: k.Branch, Ref: removedPrefix + turn + "/" + name, Tip: k.Tip}
		if name == k.Branch || !objectID(k.Tip) || checkedOut["refs/heads/"+k.Branch] {
			stayed = append(stayed, k.Branch)
			continue
		}
		if _, err := g.run(ctx, "check-ref-format", r.Ref); err != nil {
			stayed = append(stayed, k.Branch)
			continue
		}
		branch := "refs/heads/" + k.Branch
		if _, err := g.input(ctx, "create "+r.Ref+" "+k.Tip+"\ndelete "+branch+" "+k.Tip+"\n", "update-ref", "--no-deref", "--stdin"); err != nil {
			if at, ok, check := g.refAt(ctx, branch); check != nil || ok && at == k.Tip {
				return moved, stayed, errors.Join(err, check)
			}
			stayed = append(stayed, k.Branch)
			continue
		}
		moved = append(moved, r)
	}
	return moved, stayed, nil
}

func (s *systemGit) Restore(parent context.Context, root string, r Removed) (string, error) {
	if !strings.HasPrefix(r.Ref, removedPrefix) || !objectID(r.Tip) {
		return "", fmt.Errorf("%w: not a trial Biv put away", ErrTrial)
	}
	ctx, g, done, err := s.trialRepo(parent, root)
	if err != nil {
		return "", err
	}
	defer done()
	at, ok, err := g.refAt(ctx, r.Ref)
	if err != nil {
		return "", err
	}
	if !ok || at != r.Tip {
		return "", fmt.Errorf("%w: %s no longer holds it", ErrTrial, r.Ref)
	}
	branch, err := g.reserve(ctx, strings.TrimPrefix(r.Branch, keepPrefix), r.Tip)
	if err != nil {
		return "", err
	}
	_, err = g.run(ctx, "update-ref", "--no-deref", "-d", r.Ref, r.Tip)
	return branch, err
}

func (s *systemGit) Prune(parent context.Context, root string, removed []Removed) ([]string, error) {
	ctx, g, done, err := s.trialRepo(parent, root)
	if err != nil {
		return nil, err
	}
	defer done()
	var deleted []string
	for _, r := range removed {
		if !strings.HasPrefix(r.Ref, removedPrefix) || !objectID(r.Tip) {
			continue
		}
		at, ok, err := g.refAt(ctx, r.Ref)
		if err != nil {
			return deleted, err
		}
		if !ok || at != r.Tip {
			continue
		}
		if _, err := g.run(ctx, "update-ref", "--no-deref", "-d", r.Ref, r.Tip); err != nil {
			return deleted, err
		}
		deleted = append(deleted, r.Ref)
	}
	return deleted, nil
}
