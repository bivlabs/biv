package core

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"

	"github.com/bivlabs/biv/core/internal/provider"
)

func cacheAffinity(run Run, toolsSHA256 string) (string, error) {
	if run.Request.Goal == nil || run.ParentRunID != "" {
		return fmt.Sprintf("%x", sha256.Sum256([]byte("biv-core:v1:"+string(run.SessionID)))), nil
	}
	request := run.Request
	scope := struct {
		Version        string
		Goal           string
		Workspace      string
		Provider       provider.Name
		Auth           provider.AuthMode
		Model          string
		Mode           string
		Write          bool
		Exec           bool
		MemoryWrite    bool
		ApprovalPolicy string
		Purpose        string
		ToolsSHA256    string
	}{
		Version: "biv-core:goal-cache:v1", Goal: request.Goal.ID,
		Workspace: request.Workspace, Provider: request.Provider, Auth: request.Auth,
		Model: request.Model, Mode: request.Mode,
		Write: request.AllowWrite, Exec: request.AllowExec, MemoryWrite: request.AllowMemoryWrite,
		ApprovalPolicy: request.ApprovalPolicy, Purpose: request.Goal.Purpose, ToolsSHA256: toolsSHA256,
	}
	encoded, err := json.Marshal(scope)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sha256.Sum256(encoded)), nil
}
