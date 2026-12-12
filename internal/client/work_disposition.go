package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"reflect"
	"time"

	"github.com/bivlabs/biv/internal/protocol"
)

func (c *Client) workCall(ctx context.Context, method, path string, body []byte, status int) (result json.RawMessage, err error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	response, err := c.request(ctx, method, path, body)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, response.Body.Close()) }()
	if err := checkResponse(response); err != nil {
		return nil, err
	}
	if response.StatusCode != status {
		return nil, fmt.Errorf("%w: unexpected work HTTP status %d", protocol.ErrProtocol, response.StatusCode)
	}
	b, err := io.ReadAll(response.Body)
	if err != nil {
		return nil, err
	}
	return b, nil
}

func checkWorkAdmission(data []byte, request protocol.Request) error {
	var receipt struct {
		Request     json.RawMessage `json:"request"`
		ParentRunID string          `json:"parent_run_id"`
		TaskRequest json.RawMessage `json:"task_request"`
	}
	if err := json.Unmarshal(data, &receipt); err != nil {
		return err
	}
	if (len(receipt.Request) == 0 || string(receipt.Request) == "null") && request.WorkDisposition.Version == 0 {
		return nil
	}
	w, err := protocol.WorkDispositionInRequest(receipt.Request)
	if err != nil || w == nil && request.WorkDisposition.Version != 0 || w != nil && !reflect.DeepEqual(*w, request.WorkDisposition) {
		return fmt.Errorf("%w: run receipt changed its work disposition request", protocol.ErrProtocol)
	}
	if w == nil {
		return nil
	}
	var r protocol.Request
	if err := json.Unmarshal(receipt.Request, &r); err != nil || !r.OrdinaryWork() || receipt.ParentRunID != "" || len(receipt.TaskRequest) != 0 ||
		r.RequestID != request.RequestID || r.Workspace != filepath.Clean(request.Workspace) || r.SessionID != request.SessionID || r.Mode != request.Mode || r.Prompt != request.Prompt || !reflect.DeepEqual(r.Fork, request.Fork) {
		return fmt.Errorf("%w: work disposition receipt differs from submitted work", protocol.ErrProtocol)
	}
	return nil
}
