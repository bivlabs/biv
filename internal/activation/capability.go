package activation

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"syscall"
)

var ErrCapability = errors.New("execution service capability is unavailable or does not match the selected socket")

func ReadCapability(path, socket string) (_ string, err error) {
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", ErrCapability
	}
	defer func() {
		if closeErr := file.Close(); closeErr != nil {
			err = ErrCapability
		}
	}()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > 4096 {
		return "", ErrCapability
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Nlink != 1 || stat.Uid != uint32(os.Geteuid()) {
		return "", ErrCapability
	}
	data, err := io.ReadAll(io.LimitReader(file, 4097))
	defer clear(data)
	if err != nil || len(data) > 4096 {
		return "", ErrCapability
	}
	var delivery struct {
		Version int    `json:"version"`
		Socket  string `json:"socket"`
		Token   string `json:"token"`
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&delivery); err != nil {
		return "", ErrCapability
	}
	if err := decoder.Decode(new(json.RawMessage)); !errors.Is(err, io.EOF) ||
		delivery.Version != 1 || delivery.Socket != socket || delivery.Token == "" ||
		len(delivery.Token) > 512 || strings.IndexFunc(delivery.Token, func(r rune) bool { return r < 33 || r > 126 }) >= 0 {
		return "", ErrCapability
	}
	return delivery.Token, nil
}
