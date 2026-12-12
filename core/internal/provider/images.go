package provider

import (
	"crypto/sha256"
	"encoding/base64"
	"fmt"

	"github.com/bivlabs/biv/core/internal/images"
)

func (input Input) ImageBase64(ref images.Ref) (string, error) {
	data, ok := input.ImageData[ref.ID]
	if !ok || ref.Validate() != nil || len(data) != ref.Bytes ||
		fmt.Sprintf("%x", sha256.Sum256(data)) != ref.ID {
		return "", fmt.Errorf("%w: missing or changed image %s", ErrInvalidInput, ref.ID)
	}
	return base64.StdEncoding.EncodeToString(data), nil
}

func (input Input) ResultImages(message Message) ([]images.Ref, string, error) {
	if len(message.ResultImages) > 0 && message.Role != ToolRole {
		return nil, "", fmt.Errorf("%w: only tool results carry result images", ErrInvalidInput)
	}
	var attached []images.Ref
	for _, ref := range message.ResultImages {
		if _, ok := input.ImageData[ref.ID]; ok {
			attached = append(attached, ref)
		}
	}
	note := ""
	if dropped := len(message.ResultImages) - len(attached); dropped > 0 {
		note = fmt.Sprintf("\n(%d earlier screenshot(s) no longer attached; take a new screenshot to see the page again)", dropped)
	}
	return attached, note, nil
}
