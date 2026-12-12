package skills

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const (
	FolderAllowed   = "allowed"
	FolderDeclined  = "declined"
	FolderUndecided = "undecided"
	FolderUserRoot  = "user_root"

	foldersFile        = "folders.json"
	maxFolderDecisions = 4096
)

type FolderSkill struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type FolderStatus struct {
	Workspace string        `json:"workspace"`
	Folder    string        `json:"folder"`
	Decision  string        `json:"decision"`
	Count     int           `json:"count"`
	Skills    []FolderSkill `json:"skills"`
}

type folderDecisions struct {
	Version int               `json:"version"`
	Folders map[string]string `json:"folders"`
}

func (c Catalog) FolderSkills(ctx context.Context, workspace string) (FolderStatus, error) {
	folder, err := folderKey(workspace)
	if err != nil {
		return FolderStatus{}, err
	}
	decision, err := c.folderDecision(folder)
	if err != nil {
		return FolderStatus{}, err
	}
	everything := c
	everything.everyFolder = true
	report, _, _, err := everything.scan(ctx, workspace, "workspace")
	if err != nil {
		return FolderStatus{}, err
	}
	own := filepath.Join(workspace, ".agents", "skills") + string(filepath.Separator)
	status := FolderStatus{Workspace: workspace, Folder: folder, Decision: decision, Skills: []FolderSkill{}}
	for _, entry := range report.Entries {
		if len(entry.Sources) > 0 && strings.HasPrefix(entry.Sources[0], own) {
			status.Skills = append(status.Skills, FolderSkill{ID: entry.Descriptor.ID, Name: entry.Descriptor.Name})
		}
	}
	status.Count = len(status.Skills)
	return status, nil
}

func (c Catalog) DecideFolderSkills(ctx context.Context, workspace, decision string) (FolderStatus, error) {
	if decision != FolderAllowed && decision != FolderDeclined {
		return FolderStatus{}, fmt.Errorf("%w: decision is allowed or declined", ErrInvalid)
	}
	folder, err := folderKey(workspace)
	if err != nil {
		return FolderStatus{}, err
	}
	if c.userRootFolder(folder) {
		return FolderStatus{}, fmt.Errorf("%w: this folder's skills are the user skills", ErrInvalid)
	}
	err = c.storage().updateFolders(ctx, func(state *folderDecisions) (bool, error) {
		if state.Folders[folder] == decision {
			return false, nil
		}
		if _, known := state.Folders[folder]; !known && len(state.Folders) >= maxFolderDecisions {
			return false, fmt.Errorf("%w: at most %d folder decisions", ErrConflict, maxFolderDecisions)
		}
		state.Folders[folder] = decision
		return true, nil
	})
	if err != nil {
		return FolderStatus{}, err
	}
	return c.FolderSkills(ctx, workspace)
}

func folderKey(workspace string) (string, error) {
	if !absolute(workspace) {
		return "", ErrInvalid
	}
	folder, err := filepath.EvalSymlinks(workspace)
	if err != nil {
		return "", errors.Join(fmt.Errorf("%w: folder must exist", ErrInvalid), err)
	}
	info, err := os.Stat(folder)
	if err != nil || !info.IsDir() {
		return "", errors.Join(fmt.Errorf("%w: folder must be a directory", ErrInvalid), err)
	}
	return folder, nil
}

func (c Catalog) folderProblem(workspace string) (string, error) {
	if c.everyFolder {
		return "", nil
	}
	folder, err := filepath.EvalSymlinks(workspace)
	if err != nil {
		return "not found", nil
	}
	decision, err := c.folderDecision(folder)
	if err != nil || decision == FolderAllowed || decision == FolderUserRoot {
		return "", err
	}
	return "folder skills " + decision, nil
}

func (c Catalog) folderDecision(folder string) (string, error) {
	if c.userRootFolder(folder) {
		return FolderUserRoot, nil
	}
	state, err := c.storage().folderDecisions()
	if err != nil {
		return "", err
	}
	if decision, ok := state.Folders[folder]; ok {
		return decision, nil
	}
	return FolderUndecided, nil
}

func (c Catalog) userRootFolder(folder string) bool {
	own := filepath.Join(folder, ".agents", "skills")
	user, err := filepath.EvalSymlinks(c.UserRoot)
	if err != nil {
		user = c.UserRoot
	}
	if resolved, err := filepath.EvalSymlinks(own); err == nil {
		own = resolved
	}
	return own == user
}

func decodeFolderDecisions(data []byte) (folderDecisions, error) {
	var state folderDecisions
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&state); err != nil {
		return folderDecisions{}, errors.Join(ErrConfiguration, err)
	}
	if decoder.Decode(new(json.RawMessage)) != io.EOF || state.Version != 1 || state.Folders == nil ||
		len(state.Folders) > maxFolderDecisions {
		return folderDecisions{}, ErrConfiguration
	}
	for folder, decision := range state.Folders {
		if !absolute(folder) || decision != FolderAllowed && decision != FolderDeclined {
			return folderDecisions{}, ErrConfiguration
		}
	}
	return state, nil
}
