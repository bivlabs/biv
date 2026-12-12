package images

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"strings"
	"unicode/utf8"
)

const (
	MaxBytes      = 6 << 20
	MaxTotalBytes = 16 << 20
	MaxImages     = 8
	MaxDimension  = 8000
	MaxPixels     = 20_000_000
)

var (
	ErrInvalid  = errors.New("invalid image")
	ErrNotFound = errors.New("image not found")
	ErrCorrupt  = errors.New("stored image does not match its content hash")
)

type Ref struct {
	ID        string `json:"id"`
	Name      string `json:"name,omitempty"`
	MediaType string `json:"media_type"`
	Bytes     int    `json:"bytes"`
	Width     int    `json:"width"`
	Height    int    `json:"height"`
}

func ValidID(id string) bool {
	decoded, err := hex.DecodeString(id)
	return err == nil && len(decoded) == sha256.Size && id == strings.ToLower(id)
}

func (r Ref) Validate() error {
	if !ValidID(r.ID) || len(r.Name) > 255 || !utf8.ValidString(r.Name) || strings.ContainsRune(r.Name, 0) ||
		(r.MediaType != "image/png" && r.MediaType != "image/jpeg") || r.Bytes < 1 || r.Bytes > MaxBytes ||
		r.Width < 1 || r.Height < 1 || r.Width > MaxDimension || r.Height > MaxDimension ||
		r.Width*r.Height > MaxPixels {
		return ErrInvalid
	}
	return nil
}

func ValidateSelection(refs []Ref) error {
	if len(refs) > MaxImages {
		return fmt.Errorf("%w: at most %d images", ErrInvalid, MaxImages)
	}
	total := 0
	for _, ref := range refs {
		if err := ref.Validate(); err != nil {
			return err
		}
		total += ref.Bytes
	}
	if total > MaxTotalBytes {
		return fmt.Errorf("%w: image data exceeds 16 MiB", ErrInvalid)
	}
	return nil
}

func Inspect(data []byte) (Ref, error) {
	if len(data) == 0 || len(data) > MaxBytes {
		return Ref{}, fmt.Errorf("%w: image must be between 1 byte and 6 MiB", ErrInvalid)
	}
	config, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || (format != "png" && format != "jpeg") {
		return Ref{}, fmt.Errorf("%w: only PNG and JPEG are supported", ErrInvalid)
	}
	ref := Ref{ID: fmt.Sprintf("%x", sha256.Sum256(data)), MediaType: "image/" + format,
		Bytes: len(data), Width: config.Width, Height: config.Height}
	if err := ref.Validate(); err != nil {
		return Ref{}, fmt.Errorf("%w: image dimensions exceed the input limit", err)
	}
	if _, _, err := image.Decode(bytes.NewReader(data)); err != nil {
		return Ref{}, fmt.Errorf("%w: incomplete image: %v", ErrInvalid, err)
	}
	return ref, nil
}
