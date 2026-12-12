package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/bivlabs/biv/internal/protocol"
)

func (c *Client) Compare(ctx context.Context, leftID, rightID string) (protocol.Comparison, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	left, err := c.Snapshot(ctx, leftID)
	if err != nil {
		return protocol.Comparison{}, err
	}
	right, err := c.Snapshot(ctx, rightID)
	if err != nil {
		return protocol.Comparison{}, err
	}
	workspace := ""
	for _, run := range []protocol.Run{left, right} {
		data, err := json.Marshal(run)
		if err != nil {
			return protocol.Comparison{}, err
		}
		var header struct {
			Request struct {
				Workspace string `json:"workspace"`
			} `json:"request"`
		}
		if err := json.Unmarshal(data, &header); err != nil {
			return protocol.Comparison{}, err
		}
		if run.Sequence == 0 || (protocol.DraftKey{Workspace: header.Request.Workspace}).Validate() != nil {
			return protocol.Comparison{}, fmt.Errorf("%w: comparison needs a committed run with a workspace", protocol.ErrProtocol)
		}
		if workspace != "" && workspace != header.Request.Workspace {
			return protocol.Comparison{}, fmt.Errorf("%w: compare runs from the same workspace", protocol.ErrInvalid)
		}
		workspace = header.Request.Workspace
	}
	first, err := c.comparisonSide(ctx, left)
	if err != nil {
		return protocol.Comparison{}, err
	}
	second, err := c.comparisonSide(ctx, right)
	if err != nil {
		return protocol.Comparison{}, err
	}
	return protocol.Comparison{Left: first, Right: second}, nil
}

func (c *Client) comparisonSide(ctx context.Context, run protocol.Run) (protocol.ComparisonSide, error) {
	result := protocol.ComparisonSide{Run: run, Through: run.Sequence, Usage: []protocol.Event{}}
	complete := errors.New("comparison prefix consumed")
	var consumed uint64
	_, err := c.Events(ctx, run.ID, 0, func(event protocol.Event) error {
		if event.Sequence != consumed+1 || event.Sequence > run.Sequence {
			return fmt.Errorf("%w: incomplete comparison event prefix", protocol.ErrProtocol)
		}
		consumed = event.Sequence
		switch event.Kind {
		case "message":
			data, err := json.Marshal(event)
			if err != nil {
				return err
			}
			var fields struct {
				Message struct {
					Role string `json:"role"`
				} `json:"message"`
			}
			if err := json.Unmarshal(data, &fields); err != nil {
				return err
			}
			if fields.Message.Role == "assistant" {
				copy := event
				result.Message = &copy
			}
		case "usage":
			result.Usage = append(result.Usage, event)
		case "review_created":
			copy := event
			result.Review = &copy
		}
		if consumed == run.Sequence {
			return complete
		}
		return nil
	})
	if errors.Is(err, complete) && consumed == run.Sequence {
		return result, nil
	}
	if err != nil {
		return protocol.ComparisonSide{}, err
	}
	return protocol.ComparisonSide{}, fmt.Errorf("%w: comparison stream ended before snapshot sequence", protocol.ErrProtocol)
}
