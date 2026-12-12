package protocol

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"strings"
	"unicode/utf8"
)

const (
	MaxImageBytes        = 6 << 20
	MaxImageContextBytes = 16 << 20
	MaxImages            = 8
)

type ImageRef struct {
	ID        string `json:"id"`
	Name      string `json:"name,omitempty"`
	MediaType string `json:"media_type"`
	Bytes     int    `json:"bytes"`
	Width     int    `json:"width"`
	Height    int    `json:"height"`
}

func ValidateImageID(id string) error {
	hash, err := hex.DecodeString(id)
	if err != nil || len(hash) != sha256.Size || id != strings.ToLower(id) {
		return fmt.Errorf("%w: image ID must be a lowercase SHA-256", ErrInvalid)
	}
	return nil
}

func (r ImageRef) Validate() error {
	if ValidateImageID(r.ID) != nil || len(r.Name) > 255 || !utf8.ValidString(r.Name) || strings.ContainsRune(r.Name, 0) ||
		(r.MediaType != "image/png" && r.MediaType != "image/jpeg") || r.Bytes < 1 || r.Bytes > MaxImageBytes ||
		r.Width < 1 || r.Height < 1 || r.Width > 8000 || r.Height > 8000 || r.Width*r.Height > 20_000_000 {
		return fmt.Errorf("%w: invalid image reference", ErrInvalid)
	}
	return nil
}

func ValidateImages(refs []ImageRef) error {
	if len(refs) > MaxImages {
		return fmt.Errorf("%w: at most eight images", ErrInvalid)
	}
	total := 0
	for _, ref := range refs {
		if err := ref.Validate(); err != nil {
			return err
		}
		total += ref.Bytes
	}
	if total > MaxImageContextBytes {
		return fmt.Errorf("%w: images exceed 16 MiB", ErrInvalid)
	}
	return nil
}

func (r ImageRef) Verify(data []byte) error {
	if r.Validate() != nil || len(data) != r.Bytes || fmt.Sprintf("%x", sha256.Sum256(data)) != r.ID {
		return fmt.Errorf("%w: image bytes differ from the reference", ErrProtocol)
	}
	config, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || "image/"+format != r.MediaType || config.Width != r.Width || config.Height != r.Height {
		return fmt.Errorf("%w: image dimensions or format differ", ErrProtocol)
	}
	return nil
}

type Image struct {
	ImageRef
	raw json.RawMessage
}

func (i *Image) UnmarshalJSON(data []byte) error {
	var ref ImageRef
	if err := json.Unmarshal(data, &ref); err != nil || ref.Validate() != nil {
		return fmt.Errorf("%w: invalid image descriptor", ErrProtocol)
	}
	i.ImageRef, i.raw = ref, append(json.RawMessage(nil), data...)
	return nil
}

func (i Image) MarshalJSON() ([]byte, error) {
	if len(i.raw) == 0 {
		return nil, fmt.Errorf("%w: missing original image descriptor", ErrProtocol)
	}
	return i.raw, nil
}

type ImageData struct {
	Image Image  `json:"image"`
	Data  []byte `json:"data"`
	raw   json.RawMessage
}

func (i *ImageData) UnmarshalJSON(data []byte) error {
	type fields ImageData
	var value fields
	if err := json.Unmarshal(data, &value); err != nil {
		return fmt.Errorf("%w: image data: %v", ErrProtocol, err)
	}
	if err := value.Image.Verify(value.Data); err != nil {
		return err
	}
	*i = ImageData(value)
	i.raw = append(json.RawMessage(nil), data...)
	return nil
}

func (i ImageData) MarshalJSON() ([]byte, error) {
	if len(i.raw) == 0 {
		return nil, fmt.Errorf("%w: missing original image response", ErrProtocol)
	}
	return i.raw, nil
}
