package tools

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

func SystemTrash() BatchTrash { return volumeTrash{find: findTrashDirectory} }

type volumeTrash struct {
	find func(*os.File) (string, error)
}

func findTrashDirectory(dir *os.File) (string, error) {
	const lookup = `ObjC.import('Foundation'); function run(args) {
const source = $.NSURL.fileURLWithPath(args[0]);
const bin = $.NSFileManager.defaultManager.URLForDirectoryInDomainAppropriateForURLCreateError($.NSTrashDirectory,$.NSUserDomainMask,source,true,null);
if (!bin || bin.isNil()) throw Error('Trash directory unavailable');
return JSON.stringify(ObjC.unwrap(bin.path)); }`
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	data, err := exec.CommandContext(ctx, "/usr/bin/osascript", "-l", "JavaScript", "-e", lookup, dir.Name()).Output()
	if err != nil {
		return "", fmt.Errorf("locate system Trash: %w", err)
	}
	var path string
	if err := json.Unmarshal(data, &path); err != nil {
		return "", err
	}
	if !filepath.IsAbs(path) {
		return "", ErrPermission
	}
	return path, nil
}

func (v volumeTrash) Trash(dir *os.File, name string) error {
	path, err := v.find(dir)
	if err != nil {
		return err
	}
	fd, err := unix.Open(path, unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	bin := os.NewFile(uintptr(fd), path)
	defer bin.Close()
	var stat unix.Stat_t
	if err = unix.Fstat(fd, &stat); err != nil {
		return err
	}
	if stat.Uid != uint32(os.Geteuid()) || stat.Mode&0022 != 0 {
		return ErrPermission
	}
	err = renameExclusive(dir, name, bin, name)
	if errors.Is(err, os.ErrExist) {
		ext := filepath.Ext(name)
		err = renameExclusive(dir, name, bin, strings.TrimSuffix(name, ext)+"-"+rand.Text()+ext)
	}
	return err
}
