package client

import (
	"context"
	"fmt"

	"github.com/bivlabs/biv/internal/protocol"
)

func (c *Client) SubmitWork(ctx context.Context, request protocol.Request) (protocol.Run, error) {
	if err := request.Validate(); err != nil {
		return protocol.Run{}, err
	}
	if !request.OrdinaryWork() {
		return protocol.Run{}, fmt.Errorf("%w: ordinary work cannot replace a recorded workflow operation", protocol.ErrInvalid)
	}
	if request.Instructions == "" {
		request.Instructions = protocol.UnifiedWorkInstructions()
		if request.Mode == "plan" {
			request.Instructions = protocol.UnifiedPlanInstructions()
		}
	}
	if request.WorkDisposition.Version == 0 {
		request.WorkDisposition = protocol.WorkDispositionRequest{Version: 1}
	}
	if len(request.Instructions)+2+len(protocol.WorkDispositionInstructions) <= 64<<10 {
		request.Instructions += "\n\n" + protocol.WorkDispositionInstructions
	}
	return c.Submit(ctx, request)
}
