package goalfile

import (
	"bufio"
	"errors"
	"io"
	"os"
	"path/filepath"
)

type InvalidFile struct{ Stat, Close error }

func (e *InvalidFile) Error() string { return e.Unwrap().Error() }
func (e *InvalidFile) Unwrap() error { return errors.Join(os.ErrInvalid, e.Stat, e.Close) }

func Open(path string, byteLimit int64, visitCommittedLine func([]byte) error) (_ *os.File, err error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > byteLimit {
		return nil, &InvalidFile{Stat: err, Close: file.Close()}
	}
	ready := false
	defer func() {
		if !ready {
			err = errors.Join(err, file.Close())
		}
	}()
	var committed int64
	reader := bufio.NewReader(file)
	for {
		line, readErr := reader.ReadBytes('\n')
		if errors.Is(readErr, io.EOF) {
			if len(line) != 0 {
				if err := file.Truncate(committed); err != nil {
					return nil, err
				}
			}
			break
		}
		if readErr != nil {
			return nil, readErr
		}
		if err := visitCommittedLine(line); err != nil {
			return nil, err
		}
		committed += int64(len(line))
	}
	if _, err := file.Seek(0, io.SeekEnd); err != nil {
		return nil, err
	}
	ready = true
	return file, nil
}

func Append(file *os.File, encodedLine []byte, first bool) error {
	var err error
	if _, err = file.Write(encodedLine); err == nil {
		err = file.Sync()
	}
	if err == nil && first {
		parent, openErr := os.Open(filepath.Dir(file.Name()))
		err = openErr
		if err == nil {
			err = errors.Join(parent.Sync(), parent.Close())
		}
	}
	return err
}
