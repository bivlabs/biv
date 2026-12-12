package vcs

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

const (
	keepPrefix  = "biv/"
	keepSlugMax = 40
)

var ErrKeep = errors.New("cannot keep this work on a branch")

type Kept struct {
	Branch  string   `json:"branch"`
	Files   []string `json:"files"`
	LeftOut []string `json:"left_out"`
	Problem string   `json:"problem,omitempty"`
	Tip     string   `json:"tip,omitempty"`
	Trial   string   `json:"trial,omitempty"`
	Goal    string   `json:"goal,omitempty"`
}

func keepSlug(name string) string {
	var b strings.Builder
	gap := false
	for _, r := range strings.ToLower(name) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			if gap && b.Len() > 0 {
				b.WriteByte('-')
			}
			b.WriteRune(r)
			gap = false
		} else {
			gap = true
		}
	}
	slug := b.String()
	return cmp.Or(strings.TrimRight(slug[:min(len(slug), keepSlugMax)], "-"), "work")
}

func (g git) refExists(ctx context.Context, ref string) (bool, error) {
	_, err := g.run(ctx, "show-ref", "--verify", "--quiet", ref)
	if exited(err, 1) {
		return false, nil
	}
	return err == nil, err
}

func (s *systemGit) Keep(parent context.Context, p Point, name string, w Writes) (Kept, error) {
	if p.Root == "" || !objectID(p.Head) {
		return Kept{}, fmt.Errorf("%w: there is no saved start commit in a Git repository", ErrKeep)
	}
	ctx, cancel := context.WithTimeout(parent, s.timeout)
	defer cancel()
	_, unlock, err := s.lock(ctx, p.Root)
	if err != nil {
		return Kept{}, err
	}
	defer unlock()
	g, err := s.executable(ctx)
	if err != nil {
		return Kept{}, err
	}
	g.dir = p.Root
	if branch, err := g.branch(ctx); err != nil || branch != p.Branch {
		return Kept{}, errors.Join(fmt.Errorf("%w: the current branch changed", ErrKeep), err)
	}
	branch, err := g.reserve(ctx, name, p.Head)
	if err != nil {
		return Kept{}, err
	}
	k := Kept{Branch: branch}
	if k.Files, k.LeftOut, err = g.keepScope(ctx, p.Head, p.LeftOut, w.Files); err != nil {
		_, undo := g.run(ctx, "update-ref", "--no-deref", "-d", "refs/heads/"+branch, p.Head)
		return Kept{}, errors.Join(err, undo)
	}
	return k, nil
}

func (g git) reserve(ctx context.Context, name, commit string) (string, error) {
	family := strings.TrimSuffix(keepPrefix, "/")
	if taken, err := g.refExists(ctx, "refs/heads/"+family); err != nil || taken {
		return "", errors.Join(fmt.Errorf("%w: a branch named %s exists", ErrKeep, family), err)
	}
	base := keepPrefix + keepSlug(name)
	for n := 1; n <= 9; n++ {
		branch := base
		if n > 1 {
			branch += "-" + strconv.Itoa(n)
		}
		if _, err := g.run(ctx, "check-ref-format", "--branch", branch); err != nil {
			return "", err
		}
		ref := "refs/heads/" + branch
		_, created := g.run(ctx, "update-ref", "--no-deref", ref, commit, "")
		if created == nil {
			return branch, nil
		}
		if taken, err := g.refExists(ctx, ref); err != nil || !taken {
			return "", errors.Join(created, err)
		}
	}
	return "", fmt.Errorf("%w: %s and its numbered names are taken", ErrKeep, base)
}

func (g git) keepScope(ctx context.Context, head string, prior []string, written map[string]Write) (files, left []string, err error) {
	sel, err := g.selectFiles(ctx, slices.Sorted(maps.Keys(written)), receiptPaths)
	if err != nil {
		return nil, nil, err
	}
	changed, err := g.run(ctx, "diff", "--name-only", "--no-renames", "--ignore-submodules=dirty", "-z", head, "--")
	if err != nil {
		return nil, nil, err
	}
	untracked, err := g.run(ctx, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return nil, nil, err
	}
	left = append(slices.Clone(prior), sel.left...)
	for _, path := range append(records(changed), records(untracked)...) {
		if !slices.Contains(sel.files, path) {
			left = append(left, path)
		}
	}
	return sel.files, unique(left), nil
}

func (g git) keepTurn(ctx context.Context, c Change, written Writes) (Change, error) {
	p := c.Point
	c.Branch = p.Keep
	ref := "refs/heads/" + p.Keep
	if !strings.HasPrefix(p.Keep, keepPrefix) || !objectID(p.Head) || !validID(p.TurnID) {
		return c, errors.New("invalid kept branch")
	}
	files, left, err := g.keepScope(ctx, p.Head, p.LeftOut, written.Files)
	if err != nil {
		return c, err
	}
	c.LeftOut = left
	release := func(reason Reason, why string) (Change, error) {
		_, err := g.run(ctx, "update-ref", "--no-deref", "-d", ref, p.Head)
		c.Reason, c.LeftOut = reason, unique(append(c.LeftOut, files...))
		c.Notice = "Nothing was kept on " + p.Keep + ": " + why + "."
		return c, err
	}
	if len(files) == 0 {
		c.Branch = ""
		_, err := g.run(ctx, "update-ref", "--no-deref", "-d", ref, p.Head)
		return c, err
	}
	branch, err := g.branch(ctx)
	if err != nil {
		return c, err
	}
	head, err := g.head(ctx)
	if err != nil {
		return c, err
	}
	c.End = head
	switch {
	case branch != p.Branch:
		return release(Moved, "the current branch changed")
	case len(written.Inverses) > 0:
		return release(Uncertain, "this turn also undid an earlier turn")
	}
	if head != p.Head {
		moved, err := g.run(ctx, append([]string{"diff", "--name-only", "--no-renames", "-z", p.Head, head, "--"}, files...)...)
		if err != nil {
			return c, err
		}
		if moved != "" {
			return release(Moved, "later commits changed the same files")
		}
	}
	for _, f := range files {
		w := written.Files[f]
		if w.Mixed || !g.matchesImage(ctx, p.Head, f, w.Before) || !g.matchesWorkingImage(f, w.After) {
			return release(Uncertain, "ownership of these file changes could not be verified")
		}
	}
	commit, err := g.treeCommit(ctx, p.Head, "", turnMessage(c.Subject, "Biv-Turn: "+p.TurnID, files), files)
	if err != nil {
		return c, err
	}
	for _, f := range files {
		if !g.matchesImage(ctx, commit, f, written.Files[f].After) {
			return release(Uncertain, "the files changed while they were being kept")
		}
	}
	if _, err = g.run(ctx, "update-ref", "--no-deref", ref, commit, p.Head); err != nil {
		return release(Moved, "the reserved branch moved")
	}
	var stuck []string
	for _, f := range files {
		if g.restoreImage(ctx, p.Head, f, written.Files[f]) != nil {
			stuck = append(stuck, f)
		}
	}
	c.Files, c.Attributed = files, true
	if len(stuck) > 0 {
		c.LeftOut = unique(append(c.LeftOut, stuck...))
		c.Notice = "Kept on " + p.Keep + ", but these files still hold the kept changes in the folder: " + strings.Join(stuck, ", ") + "."
	}
	return c, nil
}

func (g git) treeCommit(ctx context.Context, parent, date, msg string, files []string) (_ string, err error) {
	meta, err := g.run(ctx, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return "", err
	}
	tmp, err := os.MkdirTemp(strings.TrimSuffix(meta, "\n"), "biv-keep-")
	if err != nil {
		return "", err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(tmp)) }()
	private := g
	private.index = filepath.Join(tmp, "index")
	if _, err = private.run(ctx, "read-tree", parent); err != nil {
		return "", err
	}
	if _, err = private.input(ctx, names(files), "update-index", "--add", "--remove", "-z", "--stdin"); err != nil {
		return "", err
	}
	tree, err := private.run(ctx, "write-tree")
	if err != nil {
		return "", err
	}
	author, err := g.identity(ctx)
	if err != nil {
		return "", err
	}
	dated := g
	if date != "" {
		dated.env = append(slices.Clone(g.env), "GIT_AUTHOR_DATE="+date, "GIT_COMMITTER_DATE="+date)
	}
	commit, err := dated.input(ctx, msg, append(author, "commit-tree", strings.TrimSpace(tree), "-p", parent)...)
	return strings.TrimSpace(commit), err
}

func (g git) restoreImage(ctx context.Context, rev, path string, w Write) error {
	name := filepath.Join(g.dir, filepath.FromSlash(path))
	if !g.matchesWorkingImage(path, w.After) {
		return errUnproven
	}
	if w.Before == (Image{}) {
		if err := os.Remove(name); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	data, err := g.run(ctx, "cat-file", "blob", rev+":"+path)
	if err != nil {
		return err
	}
	mode := os.FileMode(0644)
	if w.Before.Executable {
		mode = 0755
	}
	tmp, err := os.CreateTemp(filepath.Dir(name), ".biv-keep-*")
	if err != nil {
		return err
	}
	_, err = tmp.WriteString(data)
	if err = errors.Join(err, tmp.Chmod(mode), tmp.Close()); err == nil {
		err = os.Rename(tmp.Name(), name)
	}
	if err != nil {
		return errors.Join(err, os.Remove(tmp.Name()))
	}
	return nil
}
