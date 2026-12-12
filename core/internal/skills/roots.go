package skills

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func absolute(path string) bool {
	return filepath.IsAbs(path) && filepath.Clean(path) == path && len(path) <= 4096 && !strings.ContainsRune(path, 0)
}

func validRoot(workspace string, root Root) bool {
	if !absolute(root.Path) {
		return false
	}
	switch root.Scope {
	case "user":
		return true
	case "workspace":
		relative, err := filepath.Rel(workspace, root.Path)
		return err == nil && filepath.IsLocal(relative)
	default:
		return false
	}
}

func (c Catalog) validateRoots(request ReloadRequest) error {
	resolved, err := filepath.EvalSymlinks(request.Workspace)
	if err != nil || resolved != request.Workspace {
		return fmt.Errorf("%w: workspace must be an existing canonical directory", ErrInvalid)
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.IsDir() {
		return fmt.Errorf("%w: workspace must be a directory", ErrInvalid)
	}
	seen := map[Root]bool{
		{Scope: "workspace", Path: filepath.Join(request.Workspace, ".agents", "skills")}: true,
		{Scope: "user", Path: c.UserRoot}:                                                 true,
	}
	for root := range seen {
		if resolved, err := filepath.EvalSymlinks(root.Path); err == nil {
			seen[Root{Scope: root.Scope, Path: resolved}] = true
		}
	}
	for _, root := range request.ApprovedRoots {
		if !validRoot(request.Workspace, root) || seen[root] {
			return fmt.Errorf("%w: invalid or duplicate root", ErrInvalid)
		}
		resolved, err := filepath.EvalSymlinks(root.Path)
		if err != nil || resolved != root.Path {
			return fmt.Errorf("%w: root must already be canonical", ErrInvalid)
		}
		handle, err := openLocation(request.Workspace, root)
		if err != nil {
			return errors.Join(ErrInvalid, err)
		}
		if err := handle.Close(); err != nil {
			return err
		}
		seen[root] = true
	}
	return nil
}

func (c Catalog) locations(workspace, scope string) ([]RootStatus, uint64, error) {
	if !absolute(workspace) || (scope != "" && scope != "all" && !validScope(scope)) {
		return nil, 0, ErrInvalid
	}
	state, err := c.storage().configuration()
	if err != nil {
		return nil, 0, err
	}
	cfg := state.Workspaces[workspace]
	roots := []RootStatus{}
	for _, selected := range scopes {
		if scope != "" && scope != "all" && scope != selected {
			continue
		}
		if selected == "pack" {
			for _, path := range state.Packs {
				roots = append(roots, RootStatus{Root: Root{Scope: selected, Path: path}})
			}
			continue
		}
		if selected == "plugin" {
			enabled, err := c.enabledPluginRoots(workspace)
			if err != nil {
				return nil, 0, err
			}
			roots = append(roots, enabled...)
			continue
		}
		directory, err := c.directory(workspace, selected)
		if err != nil {
			return nil, 0, err
		}
		location := RootStatus{Root: Root{Scope: selected, Path: directory}, Default: true}
		if selected == "workspace" {
			if location.Problem, err = c.folderProblem(workspace); err != nil {
				return nil, 0, err
			}
		}
		roots = append(roots, location)
		for _, root := range cfg.Roots {
			if root.Scope == selected {
				roots = append(roots, RootStatus{Root: root})
			}
		}
	}
	return roots, cfg.Revision, nil
}

func openLocation(workspace string, location Root) (*os.Root, error) {
	if location.Scope == "user" || location.Scope == "pack" || location.Scope == "plugin" {
		return os.OpenRoot(location.Path)
	}
	base, err := os.OpenRoot(workspace)
	if err != nil {
		return nil, err
	}
	relative, err := filepath.Rel(workspace, location.Path)
	if err != nil || !filepath.IsLocal(relative) {
		return nil, errors.Join(ErrInvalid, err, base.Close())
	}
	root, openErr := base.OpenRoot(relative)
	if err := errors.Join(openErr, base.Close()); err != nil {
		if root != nil {
			err = errors.Join(err, root.Close())
		}
		return nil, err
	}
	return root, nil
}
