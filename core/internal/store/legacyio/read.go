package legacyio

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

type File struct {
	Path   string
	Size   int64
	SHA256 string
}
type Report struct {
	Missing  bool
	TornTail *int64
	Counts   map[string]int
	Files    []File
}

func NewReport() Report { return Report{Counts: map[string]int{}} }

type Check func(os.FileInfo) error

type Path struct {
	root *os.File
	name string
}

func Named(path string) Path             { return Path{name: path} }
func At(root *os.File, name string) Path { return Path{root: root, name: name} }
func (p Path) String() string {
	if p.root == nil {
		return p.name
	}
	return filepath.Join(p.root.Name(), p.name)
}
func OpenDir(path string, check Check) (*os.File, error) { return Named(path).openDir(check) }
func (p Path) openDir(check Check) (*os.File, error) {
	const flags = unix.O_RDONLY | unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_NONBLOCK
	var f *os.File
	if p.root == nil {
		var err error
		f, err = os.OpenFile(p.name, flags, 0)
		if err != nil {
			return nil, err
		}
	} else {
		if p.name != "." && (!filepath.IsLocal(p.name) || filepath.Base(p.name) != p.name) {
			return nil, os.ErrInvalid
		}
		fd, err := unix.Openat(int(p.root.Fd()), p.name, flags|unix.O_CLOEXEC, 0)
		if err != nil {
			return nil, &os.PathError{Op: "open", Path: p.String(), Err: err}
		}
		f = os.NewFile(uintptr(fd), p.String())
	}
	if check != nil {
		st, err := f.Stat()
		if err == nil {
			err = check(st)
		}
		if err != nil {
			return nil, errors.Join(err, f.Close())
		}
	}
	return f, nil
}
func (p Path) Directory(check Check) (*os.File, error) { return p.openDir(check) }
func (p Path) Read(r *Report, limit int64, fileCheck, dirCheck Check) ([]byte, error) {
	dir, err := (Path{p.root, filepath.Dir(p.name)}).openDir(dirCheck)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	return ReadAt(dir, filepath.Base(p.name), r, limit, fileCheck)
}

var ErrSize = errors.New("legacy file exceeds owner size limit")

func ReadAt(dir *os.File, name string, r *Report, limit int64, check Check) ([]byte, error) {
	if !filepath.IsLocal(name) || filepath.Base(name) != name {
		return nil, os.ErrInvalid
	}
	fd, err := unix.Openat(int(dir.Fd()), name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: name, Err: err}
	}
	f := os.NewFile(uintptr(fd), name)
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s: not a regular file", name)
	}
	if check != nil {
		if err := check(info); err != nil {
			return nil, err
		}
	}
	var reader io.Reader = f
	if limit > 0 {
		if info.Size() > limit {
			return nil, ErrSize
		}
		reader = io.LimitReader(f, limit+1)
	}
	raw, err := io.ReadAll(reader)
	if err != nil {
		return nil, err
	}
	if limit > 0 && int64(len(raw)) > limit {
		return nil, ErrSize
	}
	r.Files = append(r.Files, File{filepath.Join(dir.Name(), name), int64(len(raw)), fmt.Sprintf("%x", sha256.Sum256(raw))})
	return raw, nil
}

func (p Path) Catalog(r *Report, markerLimit int64) (*os.File, []byte, error) {
	marker, me := (Path{p.root, p.name + ".initialized"}).Read(r, markerLimit, nil, nil)
	d, de := p.openDir(nil)
	if errors.Is(me, os.ErrNotExist) && errors.Is(de, os.ErrNotExist) {
		r.Missing = true
		return nil, nil, nil
	}
	if errors.Is(me, os.ErrNotExist) && de == nil {
		d.Close()
		return nil, nil, &os.PathError{Op: "initialize", Path: p.String(), Err: os.ErrExist}
	}
	if me != nil || de != nil {
		if d != nil {
			d.Close()
		}
		return nil, nil, errors.Join(me, de)
	}
	return d, marker, nil
}
