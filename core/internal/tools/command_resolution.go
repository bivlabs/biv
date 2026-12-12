package tools

import (
	"encoding/json"
	"errors"
	"strings"

	"github.com/bivlabs/biv/core/internal/execenv"
	"github.com/bivlabs/biv/core/internal/provider"
)

var resolveCommandDefinition = provider.Tool{
	Name:        "resolve_command",
	Description: "Find an executable using the same workspace and frozen PATH as command execution. Explicit paths are checked directly; bare names search .venv/bin, venv/bin, node_modules/.bin, then the run PATH. This reads file metadata only. not_found means absent from this search scope, not uninstalled from the machine. unsafe_path requires an explicit path instead of an implicit relative PATH match. Never installs or runs a package manager.",
	Parameters:  json.RawMessage(`{"type":"object","properties":{"name":{"type":"string","minLength":1,"maxLength":4096}},"required":["name"],"additionalProperties":false}`),
}

type resolveArguments = struct {
	Name string `json:"name"`
}

func (e Executor) resolveCommand(data []byte) (string, error) {
	var args resolveArguments
	if err := decode(data, &args); err != nil {
		return "", err
	}
	if args.Name == "" || len(args.Name) > 4096 || strings.ContainsRune(args.Name, 0) {
		return "", ErrArguments
	}
	if err := e.blocked([]string{args.Name}); err != nil {
		return "", err
	}
	path := execenv.Snapshot(e.ExecutionPath)
	if err := execenv.Validate(path); err != nil {
		return "", errors.Join(ErrArguments, err)
	}
	result, err := json.Marshal(execenv.Resolve(e.Workspace, *path, args.Name))
	return string(result), err
}
