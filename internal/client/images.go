package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/bivlabs/biv/internal/protocol"
)

func (c *Client) UploadImage(ctx context.Context, workspace, name string, data []byte) (protocol.Image, error) {
	if len(data) == 0 || len(data) > protocol.MaxImageBytes {
		return protocol.Image{}, fmt.Errorf("%w: image must be between 1 byte and 6 MiB", protocol.ErrInvalid)
	}
	body, err := json.Marshal(struct {
		Name string `json:"name"`
		Data []byte `json:"data"`
	}{name, data})
	if err != nil {
		return protocol.Image{}, err
	}
	raw, err := c.call(ctx, http.MethodPost, "/v1/images?workspace="+url.QueryEscape(workspace), body)
	if err != nil {
		return protocol.Image{}, err
	}
	var result protocol.Image
	if err := json.Unmarshal(raw, &result); err != nil {
		return protocol.Image{}, err
	}
	if err := result.Verify(data); err != nil {
		return protocol.Image{}, err
	}
	if result.Name != name {
		return protocol.Image{}, fmt.Errorf("%w: image receipt changed its name", protocol.ErrProtocol)
	}
	return result, nil
}

func (c *Client) Image(ctx context.Context, workspace, id string) (_ protocol.ImageData, err error) {
	if err := protocol.ValidateImageID(id); err != nil {
		return protocol.ImageData{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	response, err := c.request(ctx, http.MethodGet, "/v1/images/"+id+"?workspace="+url.QueryEscape(workspace), nil)
	if err != nil {
		return protocol.ImageData{}, err
	}
	defer func() { err = errors.Join(err, response.Body.Close()) }()
	if err := checkResponse(response); err != nil {
		return protocol.ImageData{}, err
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, (10<<20)+1))
	if err != nil {
		return protocol.ImageData{}, err
	}
	if len(data) > 10<<20 {
		return protocol.ImageData{}, fmt.Errorf("%w: image response exceeds 10 MiB", protocol.ErrProtocol)
	}
	var result protocol.ImageData
	if err := json.Unmarshal(data, &result); err != nil {
		return protocol.ImageData{}, err
	}
	if result.Image.ID != id {
		return protocol.ImageData{}, fmt.Errorf("%w: image response belongs to another object", protocol.ErrProtocol)
	}
	return result, nil
}
