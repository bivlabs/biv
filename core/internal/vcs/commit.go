package vcs

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
)

func subject(goal string) string {
	line := []rune(strings.Join(strings.Fields(goal), " "))
	if len(line) == 0 {
		return "Save file changes"
	}
	return string(line[:min(len(line), 72)])
}

func (g git) identity(ctx context.Context) ([]string, error) {
	var args []string
	for _, field := range []struct{ key, value string }{{"user.name", "Biv"}, {"user.email", "biv@localhost"}} {
		v, err := g.run(ctx, "config", "--get", field.key)
		if err != nil && !exited(err, 1) {
			return nil, err
		}
		if strings.TrimSpace(v) == "" {
			args = append(args, "-c", field.key+"="+field.value)
		}
	}
	return args, nil
}

func (g git) commit(ctx context.Context, msg, input string, flags ...string) error {
	args, err := g.identity(ctx)
	if err != nil {
		return err
	}
	args = append(args, "commit", "--no-verify", "--no-gpg-sign", "--cleanup=verbatim", "-m", msg)
	_, err = g.input(ctx, input, append(args, flags...)...)
	return err
}

func turnMessage(title, trailer string, files []string) string {
	var body strings.Builder
	for _, p := range files {
		if strings.ContainsAny(p, "\r\n\t") {
			p = strconv.Quote(p)
		}
		fmt.Fprintln(&body, "- "+p)
	}
	return title + "\n\n" + body.String() + "\n" + trailer
}

func (g git) save(ctx context.Context, title, trailer string, scope fileScope, proof map[string]Write) (string, []string, error) {
	sel, err := g.selectFiles(ctx, slices.Sorted(maps.Keys(proof)), scope)
	if err != nil || len(sel.files) == 0 {
		return "", sel.left, err
	}
	if scope == receiptPaths {
		head, err := g.head(ctx)
		if err != nil {
			return "", sel.left, err
		}
		for _, p := range sel.files {
			w := proof[p]
			if w.Mixed || !g.matchesImage(ctx, head, p, w.Before) || !g.matchesWorkingImage(p, w.After) {
				return "", sel.left, errUnproven
			}
			if _, err := g.run(ctx, "diff", "--cached", "--quiet", "--", p); err != nil {
				if exited(err, 1) {
					return "", sel.left, errUnproven
				}
				return "", sel.left, err
			}
		}
	}
	if len(sel.untracked) > 0 {
		if _, err = g.input(ctx, names(sel.untracked), "add", "-N", "--pathspec-from-file=-", "--pathspec-file-nul"); err != nil {
			return "", sel.left, err
		}
	}
	head, err := g.head(ctx)
	if err != nil {
		return "", sel.left, err
	}
	if head != "" {
		out, err := g.run(ctx, "diff", "--name-only", "--no-renames", "--ignore-submodules=dirty", "-z", head, "--")
		if err != nil {
			return "", sel.left, err
		}
		net := map[string]bool{}
		for _, p := range records(out) {
			net[p] = true
		}
		filtered := sel.files[:0]
		for _, p := range sel.files {
			if net[p] {
				filtered = append(filtered, p)
			}
		}
		sel.files = filtered
		if len(filtered) == 0 {
			return "", sel.left, nil
		}
	}
	msg := title
	if trailer != "" {
		msg = turnMessage(title, trailer, sel.files)
	}
	err = g.commit(ctx, msg, names(sel.files), "--only", "--pathspec-from-file=-", "--pathspec-file-nul")
	if err != nil {
		return "", sel.left, err
	}
	id, err := g.head(ctx)
	return id, sel.left, err
}

func (s *systemGit) CommitTurn(parent context.Context, p Point, goal string, written Writes) (Change, error) {
	c := Change{Point: p, Start: p.Head, Subject: subject(goal)}
	if p.Root == "" {
		return c, nil
	}
	ctx, cancel := context.WithTimeout(parent, s.timeout)
	defer cancel()
	r, unlock, err := s.lock(ctx, p.Root)
	if err != nil {
		return c, err
	}
	defer unlock()
	defer delete(r.active, p.TurnID)
	g, err := s.executable(ctx)
	if err != nil {
		return c, err
	}
	g.dir = p.Root
	if p.Keep != "" {
		return g.keepTurn(ctx, c, written)
	}
	branch, err := g.branch(ctx)
	if err != nil {
		return c, err
	}
	if branch != p.Branch {
		return c, errors.New("save point skipped: the branch changed")
	}
	if !validID(p.TurnID) {
		return c, errors.New("invalid turn ID")
	}
	before, err := g.head(ctx)
	if err != nil {
		return c, err
	}
	if r.active[p.TurnID] {
		c.Start = before
	}
	if !g.provenInterval(ctx, c.Start, before, written.Inverses) {
		return uncertainChange(c, before), nil
	}
	saved, left, err := g.save(ctx, c.Subject, "Biv-Turn: "+p.TurnID, receiptPaths, written.Files)
	if errors.Is(err, errUnproven) {
		return uncertainChange(c, before), nil
	}
	if err != nil {
		return c, err
	}
	c.LeftOut = unique(append(append([]string{}, p.LeftOut...), left...))
	c.End, err = g.head(ctx)
	if err != nil {
		return c, err
	}
	if saved == "" && c.End != before || saved != "" && (saved != c.End || !g.provenCommit(ctx, before, saved, written.Files)) {
		return uncertainChange(c, c.End), nil
	}
	c.Attributed = true
	c.Commits = len(written.Inverses)
	if saved != "" {
		c.Commits++
	}
	if c.Commits == 0 {
		return c, nil
	}
	base := c.Start
	if base == "" {
		base, err = g.run(ctx, "hash-object", "-t", "tree", "--stdin")
		if err != nil {
			return c, err
		}
		base = strings.TrimSpace(base)
	}
	out, err := g.run(ctx, "diff", "--name-only", "--no-renames", "-z", base, c.End, "--")
	c.Files = records(out)
	return c, err
}
