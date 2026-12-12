package turnvcs

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/vcs"
)

func Bind(config *core.Config, driver vcs.Driver) {
	config.TurnStart = func(ctx context.Context, run core.Run) (core.SavePoint, error) {
		p, err := driver.Start(ctx, run.Request.Workspace, vcs.Turn{ID: string(run.ID), ParentID: string(run.ParentRunID)})
		return core.SavePoint{Root: p.Root, Branch: p.Branch, Head: p.Head, Created: p.Created,
			UserCommit: p.UserCommit, LeftOut: p.LeftOut}, err
	}
	config.TurnEnd = func(ctx context.Context, run core.Run, p core.SavePoint, goal string, written vcs.Writes) (core.TurnRange, error) {
		paths, pathErr := repositoryPaths(p.Root, run.Request.Workspace, written)
		c, err := driver.CommitTurn(ctx, point(run.ID, p), goal, paths)
		return core.TurnRange{Start: c.Start, End: c.End, Commits: c.Commits, Subject: c.Subject, Branch: c.Branch,
			Files: c.Files, LeftOut: c.LeftOut, Notice: c.Notice, TrailerMatches: c.TrailerMatches,
			Attributed: c.Attributed, Reason: c.Reason}, errors.Join(pathErr, err)
	}
	config.TurnUndo = func(ctx context.Context, target core.RunID, p core.SavePoint, r core.TurnRange) (core.TurnUndo, error) {
		u, err := driver.Revert(ctx, change(target, p, r))
		return core.TurnUndo{Target: target, Commit: u.Commit, Files: u.Files, Conflicts: u.Conflicts,
			Choices: u.Choices, Notice: u.Notice, Reason: u.Reason}, err
	}
	if differ, ok := driver.(interface {
		Diff(context.Context, vcs.Change, int) (vcs.Diff, error)
	}); ok {
		config.TurnDiff = func(ctx context.Context, p core.SavePoint, r core.TurnRange, budget int) (vcs.Diff, error) {
			return differ.Diff(ctx, change("", p, r), budget)
		}
	}
	if keeper, ok := driver.(interface {
		Keep(context.Context, vcs.Point, string, vcs.Writes) (vcs.Kept, error)
	}); ok {
		config.TurnKeep = func(ctx context.Context, run core.Run, p core.SavePoint, name string, written vcs.Writes) (vcs.Kept, error) {
			paths, err := repositoryPaths(p.Root, run.Request.Workspace, written)
			if err != nil {
				return vcs.Kept{}, err
			}
			k, err := keeper.Keep(ctx, point(run.ID, p), name, paths)
			folderPaths(p.Root, run.Request.Workspace, k.Files, k.LeftOut)
			return k, err
		}
	}
	if copier, ok := driver.(interface {
		Copy(context.Context, vcs.Point, string, string, string, vcs.Writes) (vcs.WorkCopy, error)
		EndCopy(context.Context, vcs.WorkCopy, string) (vcs.Kept, error)
		Combine(context.Context, vcs.Point, []string) (vcs.Combined, error)
	}); ok {
		bindCopies(config, copier.Copy, copier.EndCopy, copier.Combine)
		if trials, ok := driver.(vcs.TrialRefs); ok {
			config.TrialRefs = trials
		}
	}
	if projects, ok := driver.(interface {
		Project(context.Context, string) (string, string, bool)
	}); ok {
		config.MemoryProject = func(ctx context.Context, workspace string) string {
			if root, prefix, found := projects.Project(ctx, workspace); found {
				return memory.ProjectID(root, prefix)
			}
			return ""
		}
	}
	if mover, ok := driver.(interface {
		Moved(context.Context, string, []vcs.Recorded) []string
	}); ok {
		config.ProjectHolds = mover.Moved
	}
}

func point(id core.RunID, p core.SavePoint) vcs.Point {
	return vcs.Point{Root: p.Root, Branch: p.Branch, Head: p.Head, TurnID: string(id), Keep: p.Keep,
		UserCommit: p.UserCommit, Created: p.Created, LeftOut: p.LeftOut}
}

func change(id core.RunID, p core.SavePoint, r core.TurnRange) vcs.Change {
	return vcs.Change{Point: point(id, p), Start: r.Start, End: r.End, Subject: r.Subject, Commits: r.Commits,
		Files: r.Files, LeftOut: r.LeftOut, Notice: r.Notice, TrailerMatches: r.TrailerMatches,
		Attributed: r.Attributed, Reason: r.Reason}
}

func bindCopies(config *core.Config, start func(context.Context, vcs.Point, string, string, string, vcs.Writes) (vcs.WorkCopy, error),
	end func(context.Context, vcs.WorkCopy, string) (vcs.Kept, error), combine func(context.Context, vcs.Point, []string) (vcs.Combined, error)) {
	config.TurnCopy = func(ctx context.Context, lead core.Run, p core.SavePoint, helper core.RunID, name string, written vcs.Writes) (vcs.WorkCopy, error) {
		prefix, err := workspacePrefix(p.Root, lead.Request.Workspace)
		if err != nil {
			return vcs.WorkCopy{}, err
		}
		paths, err := repositoryPaths(p.Root, lead.Request.Workspace, written)
		if err != nil {
			return vcs.WorkCopy{}, err
		}
		c, err := start(ctx, point(lead.ID, p), string(helper), name, prefix, paths)
		folderPaths(p.Root, lead.Request.Workspace, c.LeftOut)
		return c, err
	}
	config.CopyEnd = func(ctx context.Context, lead core.Run, p core.SavePoint, c vcs.WorkCopy, goal string) (vcs.Kept, error) {
		k, err := end(ctx, c, goal)
		folderPaths(p.Root, lead.Request.Workspace, k.Files)
		return k, err
	}
	config.TurnCombine = func(ctx context.Context, run core.Run, p core.SavePoint, branches []string) (vcs.Combined, error) {
		out, err := combine(ctx, point(run.ID, p), branches)
		folderPaths(p.Root, run.Request.Workspace, out.Files, out.Folder)
		for _, c := range out.Conflicted {
			folderPaths(p.Root, run.Request.Workspace, c.Files)
		}
		return out, err
	}
}

func folderPaths(root, workspace string, lists ...[]string) {
	for _, list := range lists {
		for i, file := range list {
			list[i] = vcs.FolderPath(root, workspace, file)
		}
	}
}

func workspacePrefix(root, workspace string) (string, error) {
	dir, err := filepath.EvalSymlinks(workspace)
	if err != nil {
		return "", err
	}
	prefix, err := filepath.Rel(root, dir)
	if err != nil || !filepath.IsLocal(prefix) {
		return "", fmt.Errorf("workspace is no longer in the saved repository: %s", workspace)
	}
	return prefix, nil
}

func repositoryPaths(root, workspace string, written vcs.Writes) (vcs.Writes, error) {
	if len(written.Files) == 0 {
		return written, nil
	}
	prefix, err := workspacePrefix(root, workspace)
	if err != nil {
		return vcs.Writes{}, err
	}
	paths := vcs.Writes{Files: make(map[string]vcs.Write, len(written.Files)), Inverses: written.Inverses}
	for p, write := range written.Files {
		if !filepath.IsLocal(p) {
			return vcs.Writes{}, fmt.Errorf("non-workspace write receipt: %q", p)
		}
		paths.Files[filepath.ToSlash(filepath.Join(prefix, p))] = write
	}
	return paths, nil
}
