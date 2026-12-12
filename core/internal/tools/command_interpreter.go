package tools

import (
	"path/filepath"

	"github.com/bivlabs/biv/core/internal/execenv"
)

func commandInterpreter(resolved execenv.Resolution, argv0 string) string {
	var name string
	switch resolved.Status {
	case execenv.Found:
		target, err := filepath.EvalSymlinks(resolved.Executable)
		if err != nil {
			target = resolved.Executable
		}
		name = filepath.Base(target)
	case execenv.NotFound:
		name = filepath.Base(argv0)
	}
	if !interpreters[interpreter(name)] {
		return ""
	}
	return name
}
