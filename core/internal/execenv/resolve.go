package execenv

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

type Status string

const (
	Found         Status = "found"
	NotFound      Status = "not_found"
	NotExecutable Status = "not_executable"
	UnsafePath    Status = "unsafe_path"
	LaunchFailed  Status = "launch_failed"
)

type Resolution struct {
	Status     Status `json:"status"`
	Command    string `json:"command"`
	Executable string `json:"executable,omitempty"`
	Source     string `json:"source,omitempty"`
	Workspace  string `json:"workspace"`
	SearchPath string `json:"search_path"`
	cause      error
}

type LaunchError struct {
	Code       Status `json:"code"`
	Command    string `json:"command"`
	Executable string `json:"executable,omitempty"`
	Source     string `json:"source,omitempty"`
	cause      error
}

func (e *LaunchError) Error() string {
	switch e.Code {
	case NotFound:
		return fmt.Sprintf("command %q was not found in this execution search scope", e.Command)
	case NotExecutable:
		return fmt.Sprintf("command %q is not executable in this execution search scope: %v", e.Command, e.cause)
	case UnsafePath:
		return fmt.Sprintf("command %q matched a relative PATH component; use an explicit path: %v", e.Command, e.cause)
	default:
		return fmt.Sprintf("resolved command %q could not launch: %v", e.Command, e.cause)
	}
}

func (e *LaunchError) Unwrap() error { return e.cause }

func (r Resolution) Err() error {
	if r.Status == Found {
		return nil
	}
	return &LaunchError{Code: r.Status, Command: r.Command, Executable: r.Executable, Source: r.Source, cause: r.cause}
}

func (r Resolution) LaunchFailure(cause error) *LaunchError {
	return &LaunchError{Code: LaunchFailed, Command: r.Command, Executable: r.Executable, Source: r.Source, cause: cause}
}

func Resolve(workspace, base, name string) Resolution {
	result := Resolution{Status: NotFound, Command: name, Workspace: workspace,
		SearchPath: SearchPath(workspace, base), cause: exec.ErrNotFound}
	if strings.ContainsRune(name, filepath.Separator) {
		path := name
		if !filepath.IsAbs(path) {
			path = filepath.Join(workspace, path)
		}
		result.Source = "explicit"
		resolved, err := exec.LookPath(path)
		switch {
		case err == nil:
			result.Status, result.Executable, result.cause = Found, resolved, nil
		case errors.Is(err, os.ErrNotExist):
			result.cause = err
		default:
			result.Status, result.cause = NotExecutable, err
		}
		return result
	}
	directories := projectPaths(workspace)
	localCount := len(directories)
	directories = append(directories, filepath.SplitList(base)...)
	for i, directory := range directories {
		path := filepath.Join(directory, name)
		if !filepath.IsAbs(path) {
			path = filepath.Join(workspace, path)
		}
		resolved, err := exec.LookPath(path)
		source := "path"
		if i < localCount {
			source = "project"
		}
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) && result.Status == NotFound {
				result.Status, result.Source, result.cause = NotExecutable, source, err
			}
			continue
		}
		if i >= localCount && !filepath.IsAbs(directory) {
			result.Status, result.Executable, result.Source, result.cause = UnsafePath, "", source, exec.ErrDot
			return result
		}
		result.Status, result.Executable, result.Source, result.cause = Found, resolved, source, nil
		return result
	}
	return result
}
