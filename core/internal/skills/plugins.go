package skills

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const MaxPluginRoots = 16

type pluginRoot struct {
	ID      string `json:"id"`
	Project string `json:"project,omitempty"`
	Path    string `json:"path"`
}

func validPluginKey(id, project string) bool {
	return len(id) > 0 && len(id) <= 128 && id[0] != '-' && strings.Trim(id, "abcdefghijklmnopqrstuvwxyz0123456789-") == "" &&
		(project == "" || absolute(project))
}

func loadPluginRoots(ctx context.Context, tx *sql.Tx) ([]pluginRoot, error) {
	body, err := loadDocument(ctx, tx, "plugin")
	if err != nil || !body.Valid {
		return nil, err
	}
	var rows []pluginRoot
	dec := json.NewDecoder(strings.NewReader(body.String))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&rows); err != nil || !json.Valid([]byte(body.String)) || rows == nil || len(rows) > MaxPluginRoots {
		return nil, errors.Join(ErrConfiguration, err)
	}
	seen := map[[2]string]bool{}
	for _, r := range rows {
		key := [2]string{r.ID, r.Project}
		if !validPluginKey(r.ID, r.Project) || !absolute(r.Path) || seen[key] {
			return nil, ErrConfiguration
		}
		seen[key] = true
	}
	return rows, nil
}

func (s sqlConfig) pluginRoots() ([]pluginRoot, error) {
	return readConfigSnapshot(context.Background(), s.db, loadPluginRoots)
}

func (s sqlConfig) updatePlugins(ctx context.Context, change func(*[]pluginRoot) (bool, error)) error {
	return updateDocument(ctx, s.db, "plugin", loadPluginRoots, change, func(rows []pluginRoot) ([]byte, error) {
		return json.Marshal(rows)
	})
}

func (c Catalog) SetPluginRoot(ctx context.Context, project, id, path string) error {
	if !validPluginKey(id, project) {
		return ErrInvalid
	}
	if project != "" && path != "" {
		resolved, err := folderKey(project)
		if err != nil || resolved != project {
			return errors.Join(fmt.Errorf("%w: project must be a canonical directory", ErrInvalid), err)
		}
	}
	if path != "" {
		resolved, err := filepath.EvalSymlinks(path)
		if !absolute(path) || err != nil || resolved != path {
			return errors.Join(fmt.Errorf("%w: plugin skill root must be a canonical directory", ErrInvalid), err)
		}
		info, err := os.Stat(path)
		if err != nil || !info.IsDir() {
			return errors.Join(ErrInvalid, err)
		}
	}
	return c.storage().updatePlugins(ctx, func(rows *[]pluginRoot) (bool, error) {
		idx := slices.IndexFunc(*rows, func(r pluginRoot) bool { return r.Project == project && r.ID == id })
		switch {
		case path == "" && idx < 0:
			return false, nil
		case path == "":
			*rows = slices.Delete(*rows, idx, idx+1)
		case idx >= 0:
			if (*rows)[idx].Path == path {
				return false, nil
			}
			(*rows)[idx].Path = path
		case len(*rows) == MaxPluginRoots:
			return false, fmt.Errorf("%w: at most %d plugin skill roots", ErrConflict, MaxPluginRoots)
		default:
			*rows = append(*rows, pluginRoot{id, project, path})
		}
		return true, nil
	})
}

func (c Catalog) enabledPluginRoots(workspace string) ([]RootStatus, error) {
	rows, err := c.storage().pluginRoots()
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	project, err := filepath.EvalSymlinks(workspace)
	if err != nil {
		project = ""
	}
	local := map[string]bool{}
	for _, r := range rows {
		if r.Project != "" && r.Project == project {
			local[r.ID] = true
		}
	}
	var roots []RootStatus
	for _, r := range rows {
		if (r.Project == "" && !local[r.ID]) || (r.Project != "" && r.Project == project) {
			roots = append(roots, RootStatus{Root: Root{Scope: "plugin", Path: r.Path}})
		}
	}
	return roots, nil
}
