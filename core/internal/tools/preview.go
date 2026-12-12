package tools

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

func (e Executor) PreviewFile(name string, limit int) (_ []byte, err error) {
	if !filepath.IsLocal(name) || filepath.Clean(name) != name {
		return nil, ErrArguments
	}
	if err := e.refuseProtected(name); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(e.Workspace)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	for path := name; path != "."; path = filepath.Dir(path) {
		info, err := root.Lstat(path)
		if err != nil || info.Mode()&os.ModeSymlink != 0 || strings.EqualFold(filepath.Ext(path), ".app") {
			return nil, ErrArguments
		}
	}
	return readWorkspaceBytes(root, name, limit, true)
}
