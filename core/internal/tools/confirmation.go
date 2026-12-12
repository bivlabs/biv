package tools

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

func (a Assessment) ConfirmationHash(workspace, pageRevision string) (string, error) {
	hash, _, err := a.ConfirmationSnapshot(workspace, pageRevision)
	return hash, err
}

func (a Assessment) ConfirmationSnapshot(workspace, pageRevision string) (string, CommandPreimages, error) {
	images := make(map[string]string)
	bound := make(CommandPreimages)
	for _, action := range a.Actions {
		if !action.Dangerous() {
			continue
		}
		for _, t := range action.Targets {
			if t.Kind != "path" || workspace == "" {
				continue
			}
			path := t.Value
			switch {
			case strings.HasPrefix(path, "~/"):
				home, err := os.UserHomeDir()
				if err != nil {
					return "", nil, err
				}
				path = filepath.Join(home, path[2:])
			case !filepath.IsAbs(path):
				path = filepath.Join(workspace, path)
			}
			preimage, ok := images[path]
			if !ok {
				var err error
				preimage, err = confirmationPreimage(path)
				if err != nil {
					return "", nil, err
				}
				images[path] = preimage
			}
			bound[t] = commandPreimage{path: path, image: preimage}
		}
	}
	raw, err := json.Marshal(struct {
		Actions []Action
		Basis   []string
		Images  map[string]string
		Page    string
	}{a.Actions, a.basis, images, pageRevision})
	if err != nil {
		return "", nil, err
	}
	hash := sha256.Sum256(raw)
	return hex.EncodeToString(hash[:]), bound, nil
}

func confirmationPreimage(path string) (string, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return "absent:" + identity(filepath.Dir(path)), nil
	}
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("%w: target cannot be conditionally observed", ErrPermission)
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return "", err
	}
	defer f.Close()
	id, err := openedFileIdentity(f)
	if err != nil {
		return "", err
	}
	now, err := os.Lstat(path)
	if err != nil || !os.SameFile(info, now) || fileIdentity(now).FileObject != id.FileObject || now.Size() != id.Size || now.ModTime().UnixNano() != id.MtimeNS {
		return "", errors.Join(ErrPermission, err)
	}
	return fmt.Sprintf("%d:%d:%d:%d:%x", id.Device, id.Inode, id.Size, id.MtimeNS, id.SHA256), nil
}
