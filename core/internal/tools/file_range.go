package tools

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"syscall"
	"unicode/utf8"

	"github.com/bivlabs/biv/core/internal/documents"
)

type ReadArguments struct {
	Path   string  `json:"path"`
	Pages  *string `json:"pages"`
	Images *bool   `json:"images"`
	Offset *int    `json:"offset_bytes"`
	Limit  *int    `json:"limit_bytes"`
	Source *string `json:"source_sha256"`
}

func (a ReadArguments) Ranged() bool { return a.Offset != nil || a.Limit != nil || a.Source != nil }
func (a ReadArguments) PageSelection() string {
	if a.Pages != nil {
		return *a.Pages
	}
	return ""
}

var errNotRegular = fmt.Errorf("%w: not_regular", ErrArguments)
var errSourceLarge = fmt.Errorf("%w: %w: source_too_large: files up to 64 MiB", ErrArguments, documents.ErrRequest)
var errInvalidRange = fmt.Errorf("%w: invalid_range", ErrArguments)
var errStaleSource = errors.New("stale_source: restart the read")

var errScanBudget = errors.New("search page byte budget reached")

func workspaceBytes(root *os.Root, path string, budget int) (_ []byte, err error) {
	return readWorkspaceBytes(root, path, budget, false)
}

func readWorkspaceBytes(root *os.Root, path string, budget int, preview bool) (_ []byte, err error) {
	info, err := root.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errNotRegular
	}
	flags := os.O_RDONLY | syscall.O_NONBLOCK
	if preview {
		flags |= syscall.O_NOFOLLOW
	}
	f, err := root.OpenFile(path, flags, 0)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	info, err = f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || preview && info.Mode().Perm()&0111 != 0 {
		return nil, errNotRegular
	}
	if info.Size() > documents.MaxBytes {
		return nil, errSourceLarge
	}
	if info.Size() > int64(budget) {
		return nil, errScanBudget
	}
	raw, err := io.ReadAll(io.LimitReader(f, int64(budget)+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > documents.MaxBytes {
		return nil, errSourceLarge
	}
	if len(raw) > budget {
		return nil, errScanBudget
	}
	return raw, nil
}
func digest(raw []byte) string { return fmt.Sprintf("%x", sha256.Sum256(raw)) }
func runeFloor(s string, end int) int {
	for end > 0 && end < len(s) && !utf8.RuneStart(s[end]) {
		end--
	}
	return end
}
func readRange(a ReadArguments, raw []byte) (string, error) {
	offset, limit := 0, 64<<10
	if a.Offset != nil {
		offset = *a.Offset
	}
	if a.Limit != nil {
		limit = *a.Limit
	}
	if offset < 0 || limit < 4 || limit > documents.MaxTextBytes {
		return "", errInvalidRange
	}
	hash := digest(raw)
	if a.Source != nil {
		bin, err := hex.DecodeString(*a.Source)
		if err != nil || len(bin) != sha256.Size || hex.EncodeToString(bin) != *a.Source {
			return "", fmt.Errorf("%w: invalid source_sha256", ErrArguments)
		}
		if *a.Source != hash {
			return "", errStaleSource
		}
	}
	text, encoding, err := documents.PlainText(a.Path, raw)
	if err != nil {
		return "", err
	}
	if offset > len(text) || runeFloor(text, offset) != offset {
		return "", errInvalidRange
	}
	end := runeFloor(text, offset+min(len(text)-offset, limit))
	for {
		result := struct {
			Path     string `json:"path"`
			Source   string `json:"source_sha256"`
			Encoding string `json:"encoding"`
			Offset   int    `json:"offset_bytes"`
			End      int    `json:"end_bytes"`
			Total    int    `json:"total_bytes"`
			Text     string `json:"text"`
			EOF      bool   `json:"eof"`
		}{a.Path, hash, encoding, offset, end, len(text), text[offset:end], end == len(text)}
		data, err := json.Marshal(result)
		if err != nil || len(data) <= documents.MaxTextBytes {
			return string(data), err
		}
		end = runeFloor(text, offset+(end-offset)/2)
	}
}
