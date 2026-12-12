package tools

import (
	"io/fs"
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

func exactFilePath(path string) bool {
	if !fs.ValidPath(path) || path == "." || strings.ContainsAny(path, "*?[]\\\x00") {
		return false
	}
	for part := range strings.SplitSeq(path, "/") {
		if strings.EqualFold(part, ".git") || strings.EqualFold(part, ".biv-staging") {
			return false
		}
	}
	return true
}

func fileAt(dir *os.File, name string, flags int) (*os.File, error) {
	fd, err := unix.Openat(int(dir.Fd()), name, flags|unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW_ANY|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, &os.PathError{Op: "openat", Path: name, Err: err}
	}
	return os.NewFile(uintptr(fd), dir.Name()+"/"+name), nil
}

func fileStat(file *os.File) (FileIdentity, error) {
	var st unix.Stat_t
	if err := unix.Fstat(int(file.Fd()), &st); err != nil {
		return FileIdentity{}, err
	}
	return FileIdentity{FileObject: FileObject{uint64(st.Dev), st.Ino}, Size: st.Size, MtimeNS: st.Mtim.Nano()}, nil
}

func identityAt(dir *os.File, name string) (FileIdentity, error) {
	f, err := fileAt(dir, name, 0)
	if err != nil {
		return FileIdentity{}, err
	}
	defer f.Close()
	return openedFileIdentity(f)
}

func InspectBatchFile(workspace, path string) (FileIdentity, error) {
	if !exactFilePath(path) {
		return FileIdentity{}, ErrArguments
	}
	root, err := os.Open(workspace)
	if err != nil {
		return FileIdentity{}, err
	}
	defer root.Close()
	return identityAt(root, path)
}
