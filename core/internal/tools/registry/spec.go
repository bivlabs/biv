package registry

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/protocol"
)

type Effects uint8

const (
	Read Effects = 1 << iota
	Write
	Outbound
	Irreversible
)

type SourceKind string

const (
	Builtin SourceKind = "builtin"
	MCP     SourceKind = "mcp"
	Plugin  SourceKind = "plugin"
)

type Source struct {
	Kind        SourceKind
	ID          string
	Version     string
	Fingerprint string
}

type Assessment[A any] struct {
	Facts   A
	Effects Effects
}

type Assessor[I, A any] func(context.Context, I, provider.ToolCall) Assessment[A]

type Grant uint8

const (
	NoGrant Grant = iota
	WriteGrant
	ExecGrant
)

func (g Grant) Allows(write, exec bool) bool {
	return g == NoGrant || g == WriteGrant && write || g == ExecGrant && exec
}

type Operation struct {
	Tool           provider.Tool
	Run            func(context.Context, provider.ToolCall) (string, error)
	Validate       func(provider.ToolCall) error
	RequireGrant   func() error
	WorkspaceClaim bool
	Grant          Grant
}

type Factory[I any] func(I) (Operation, bool)

type Spec[I, A any] struct {
	Name    string
	Factory Factory[I]
	Effects Effects
	Opaque  bool
	Assess  Assessor[I, A]
	Item    protocol.ItemKind
	Source  Source
}

func (op Operation) check(name string, declaration bool) error {
	switch {
	case op.Tool.Name != name:
		return errors.New("factory changed tool name")
	case strings.TrimSpace(op.Tool.Description) == "":
		return errors.New("missing description")
	case op.Run == nil:
		return errors.New("missing handler")
	case op.Validate == nil:
		return errors.New("missing validator")
	}
	if !declaration && len(op.Tool.Parameters) == 0 {
		return nil
	}
	raw := bytes.Trim(op.Tool.Parameters, " \t\r\n")
	if !json.Valid(raw) || !(raw[0] == '{' || bytes.Equal(raw, []byte("true")) || bytes.Equal(raw, []byte("false"))) {
		return errors.New("input schema must be a JSON object or boolean")
	}
	return nil
}
