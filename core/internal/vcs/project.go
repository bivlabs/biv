package vcs

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
)

type project struct {
	root, prefix string
	ok           bool
}

func (s *systemGit) Project(parent context.Context, workspace string) (root, prefix string, ok bool) {
	s.mu.Lock()
	known, cached := s.projects[workspace]
	s.mu.Unlock()
	if cached {
		return known.root, known.prefix, known.ok
	}
	found, err := s.lookProject(parent, workspace)
	if !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
		s.mu.Lock()
		s.projects[workspace] = found
		s.mu.Unlock()
	}
	return found.root, found.prefix, found.ok
}

func (s *systemGit) lookProject(parent context.Context, workspace string) (project, error) {
	ctx, cancel := context.WithTimeout(parent, s.timeout)
	defer cancel()
	g, err := s.executable(ctx)
	if err != nil {
		return project{}, err
	}
	if g.dir, err = filepath.EvalSymlinks(workspace); err != nil {
		return project{}, err
	}
	out, err := g.run(ctx, "rev-parse", "--is-shallow-repository", "--show-prefix", "HEAD")
	if err != nil {
		return project{}, err
	}
	facts := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if len(facts) != 3 || facts[0] != "false" {
		return project{}, nil
	}
	out, err = g.run(ctx, "rev-list", "--first-parent", "--max-parents=0", "HEAD")
	roots := strings.Fields(out)
	if err != nil || len(roots) == 0 {
		return project{}, err
	}
	return project{root: roots[len(roots)-1], prefix: facts[1], ok: true}, nil
}

func (s *systemGit) forgetMissingProject(workspace string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if known, cached := s.projects[workspace]; cached && !known.ok {
		delete(s.projects, workspace)
	}
}
