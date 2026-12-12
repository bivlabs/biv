package skills

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"time"
)

const maxConfigurationBytes = 1 << 20

type ReloadRequest struct {
	Workspace        string `json:"workspace"`
	RequestID        string `json:"request_id"`
	ExpectedRevision uint64 `json:"expected_revision"`
	ApprovedRoots    []Root `json:"approved_roots"`
}

type ReloadReceipt struct {
	Workspace string    `json:"workspace"`
	RequestID string    `json:"request_id"`
	Revision  uint64    `json:"revision"`
	UpdatedAt time.Time `json:"updated_at"`
}

type savedReceipt struct {
	ReloadReceipt
	Digest string `json:"digest"`
}

type rootConfig struct {
	Revision uint64         `json:"revision"`
	Roots    []Root         `json:"roots"`
	Receipts []savedReceipt `json:"receipts"`
}

type configuration struct {
	Version    int                   `json:"version"`
	Workspaces map[string]rootConfig `json:"workspaces"`
	Packs      []string              `json:"packs,omitempty"`
}

type configStore interface {
	configuration() (configuration, error)
	update(context.Context, func(*configuration) (bool, error)) error
	folderDecisions() (folderDecisions, error)
	updateFolders(context.Context, func(*folderDecisions) (bool, error)) error
	pluginRoots() ([]pluginRoot, error)
	updatePlugins(context.Context, func(*[]pluginRoot) (bool, error)) error
}

type emptyConfig struct{}

func (c Catalog) storage() configStore {
	if c.store == nil {
		return emptyConfig{}
	}
	return c.store
}
func (emptyConfig) configuration() (configuration, error) {
	return configuration{Version: 1, Workspaces: map[string]rootConfig{}}, nil
}
func (emptyConfig) folderDecisions() (folderDecisions, error) {
	return folderDecisions{Version: 1, Folders: map[string]string{}}, nil
}
func (emptyConfig) update(context.Context, func(*configuration) (bool, error)) error {
	return ErrConfiguration
}
func (emptyConfig) updateFolders(context.Context, func(*folderDecisions) (bool, error)) error {
	return ErrConfiguration
}
func (emptyConfig) pluginRoots() ([]pluginRoot, error) { return nil, nil }
func (emptyConfig) updatePlugins(context.Context, func(*[]pluginRoot) (bool, error)) error {
	return ErrConfiguration
}

func decodeConfiguration(data []byte) (configuration, error) {
	var state configuration
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&state); err != nil {
		return configuration{}, errors.Join(ErrConfiguration, err)
	}
	if decoder.Decode(new(json.RawMessage)) != io.EOF || state.Version != 1 || state.Workspaces == nil || len(state.Workspaces) > 128 ||
		len(state.Packs) > MaxPackRoots {
		return configuration{}, ErrConfiguration
	}
	for i, path := range state.Packs {
		if !absolute(path) || slices.Contains(state.Packs[:i], path) {
			return configuration{}, ErrConfiguration
		}
	}
	for workspace, cfg := range state.Workspaces {
		if !absolute(workspace) || cfg.Revision == 0 || cfg.Roots == nil || len(cfg.Roots) > 8 ||
			len(cfg.Receipts) == 0 || len(cfg.Receipts) > 32 || cfg.Revision < uint64(len(cfg.Receipts)) {
			return configuration{}, ErrConfiguration
		}
		seen := make(map[Root]bool)
		for _, root := range cfg.Roots {
			if !validRoot(workspace, root) || seen[root] {
				return configuration{}, ErrConfiguration
			}
			seen[root] = true
		}
		ids := make(map[string]bool)
		for i, receipt := range cfg.Receipts {
			if receipt.Workspace != workspace || !namePattern.MatchString(receipt.RequestID) ||
				ids[receipt.RequestID] || receipt.UpdatedAt.IsZero() ||
				receipt.Revision != cfg.Revision-uint64(len(cfg.Receipts)-1-i) ||
				(Ref{Scope: "user", ID: "receipt", SHA256: receipt.Digest}).Validate() != nil {
				return configuration{}, ErrConfiguration
			}
			ids[receipt.RequestID] = true
		}
	}
	return state, nil
}

func (c Catalog) Reload(ctx context.Context, request ReloadRequest) (ReloadReceipt, error) {
	if !absolute(request.Workspace) || !namePattern.MatchString(request.RequestID) || request.ApprovedRoots == nil || len(request.ApprovedRoots) > 8 {
		return ReloadReceipt{}, ErrInvalid
	}
	var receipt ReloadReceipt
	err := c.storage().update(ctx, func(state *configuration) (bool, error) {
		data, err := json.Marshal(request)
		if err != nil {
			return false, err
		}
		hash := digest(string(data))
		current := state.Workspaces[request.Workspace]
		for _, saved := range current.Receipts {
			if saved.RequestID == request.RequestID {
				if saved.Digest != hash {
					return false, fmt.Errorf("%w: request ID reused with changed input", ErrConflict)
				}
				receipt = saved.ReloadReceipt
				return false, nil
			}
		}
		if current.Revision != request.ExpectedRevision || current.Revision == ^uint64(0) {
			return false, fmt.Errorf("%w: root configuration revision", ErrConflict)
		}
		if err := c.validateRoots(request); err != nil {
			return false, err
		}
		if current.Revision == 0 && len(state.Workspaces) >= 128 {
			return false, fmt.Errorf("%w: at most 128 configured workspaces", ErrConflict)
		}
		receipt = ReloadReceipt{Workspace: request.Workspace, RequestID: request.RequestID, Revision: current.Revision + 1, UpdatedAt: time.Now().UTC()}
		current.Revision, current.Roots = receipt.Revision, request.ApprovedRoots
		current.Receipts = append(current.Receipts, savedReceipt{ReloadReceipt: receipt, Digest: hash})
		if len(current.Receipts) > 32 {
			current.Receipts = current.Receipts[len(current.Receipts)-32:]
		}
		state.Workspaces[request.Workspace] = current
		return true, nil
	})
	if err != nil {
		return ReloadReceipt{}, err
	}
	return receipt, nil
}

func encodeConfiguration(state configuration) ([]byte, error) {
	data, err := json.Marshal(state)
	if len(data) > maxConfigurationBytes {
		return nil, fmt.Errorf("%w: root configuration size limit", ErrConflict)
	}
	return data, err
}
