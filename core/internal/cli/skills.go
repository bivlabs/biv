package cli

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"path/filepath"
)

func (c command) skills(ctx context.Context, args []string) error {
	if len(args) == 3 && args[0] == "folders" {
		return c.folderSkills(ctx, args[1], args[2])
	}
	if len(args) == 0 || args[0] != "packs" {
		return errUsage
	}
	var result json.RawMessage
	switch {
	case len(args) == 2 && args[1] == "list":
		if err := c.client.Call(ctx, http.MethodGet, "/v1/skills/packs", nil, &result); err != nil {
			return err
		}
	case len(args) == 3 && (args[1] == "add" || args[1] == "remove"):
		path, err := filepath.Abs(args[2])
		if err != nil {
			return err
		}
		change := struct {
			Action string `json:"action"`
			Path   string `json:"path"`
		}{args[1], path}
		if err := c.client.Call(ctx, http.MethodPost, "/v1/skills/packs", change, &result); err != nil {
			return err
		}
	default:
		return errUsage
	}
	return c.print(result)
}

func (c command) folderSkills(ctx context.Context, action, folder string) error {
	path, err := filepath.Abs(folder)
	if err != nil {
		return err
	}
	var result json.RawMessage
	switch action {
	case "show":
		err = c.client.Call(ctx, http.MethodGet, "/v1/skills/folders?workspace="+url.QueryEscape(path), nil, &result)
	case "allow", "decline":
		decision := map[string]string{"allow": "allowed", "decline": "declined"}[action]
		err = c.client.Call(ctx, http.MethodPost, "/v1/skills/folders", struct {
			Workspace string `json:"workspace"`
			Decision  string `json:"decision"`
		}{path, decision}, &result)
	default:
		return errUsage
	}
	if err != nil {
		return err
	}
	return c.print(result)
}
