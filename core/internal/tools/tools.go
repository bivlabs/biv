package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/bivlabs/biv/core/internal/documents"
	"github.com/bivlabs/biv/core/internal/processes"
	"github.com/bivlabs/biv/core/internal/tools/registry"
	"github.com/bivlabs/biv/core/internal/videolook"
)

var (
	ErrPermission = errors.New("tool permission not granted")
	ErrArguments  = registry.ErrArguments
)

type Policy struct {
	Write      bool
	Exec       bool
	WriteScope []string
}

type FileWriteHooks struct {
	Check  func() error
	Finish func(replaced bool, writeErr error) error
}

type Executor struct {
	Workspace         string
	CreationDir       string
	ExecutionPath     *string
	Policy            Policy
	Processes         *processes.Manager
	ProcessOwner      processes.Owner
	NewCommandCapture func(string) CommandCapture

	Secrets            []string
	Protected          []string
	Chromium           string
	CommandStarted     func(CommandReceipt) error
	CommandFinished    func(CommandReceipt) error
	CommandOutput      func(callID string, tail []byte, total int64) error
	OutputInterval     time.Duration
	Pictures           func(callID string, pictures []documents.Picture) error
	VideoReader        videolook.Reader
	Replacing          func(callID, before string)
	BaselineFile       func(context.Context, string) ([]byte, json.RawMessage, error)
	FileStarted        func(*os.Root, string, string, string) (FileWriteHooks, error)
	CommandObservation bool
	RecordGitRevert    bool
	LoopTools          bool
}

func BindWorkspace(e Executor) (*registry.Bound[Assessment], error) {
	r := registry.New[Executor, Assessment]()
	if err := r.Register(Executor{}, WorkspaceSpecs(func(e Executor) Executor { return e })...); err != nil {
		return nil, err
	}
	return r.Snapshot().Bind(e)
}

type pathArguments struct {
	Path string `json:"path"`
}

func decode[T any](data []byte, target *T) error {
	if err := CheckArgumentNames(data, target); err != nil {
		return fmt.Errorf("%w: %v", ErrArguments, err)
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return fmt.Errorf("%w: %v", ErrArguments, err)
	}
	if err := decoder.Decode(new(json.RawMessage)); !errors.Is(err, io.EOF) {
		return fmt.Errorf("%w: expected one JSON object", ErrArguments)
	}
	return nil
}
