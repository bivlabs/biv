package client

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/bivlabs/biv/internal/protocol"
)

func (c *Client) Steer(ctx context.Context, id string, instruction protocol.Instruction) (protocol.InstructionReceipt, error) {
	if err := protocol.ValidateID(id); err != nil {
		return protocol.InstructionReceipt{}, err
	}
	if err := instruction.Validate(); err != nil {
		return protocol.InstructionReceipt{}, err
	}
	body, err := json.Marshal(instruction)
	if err != nil {
		return protocol.InstructionReceipt{}, fmt.Errorf("encode instruction: %w", err)
	}
	data, err := c.call(ctx, http.MethodPost, "/v1/runs/"+id+"/instructions", body)
	if err != nil {
		return protocol.InstructionReceipt{}, err
	}
	var receipt protocol.InstructionReceipt
	if err := json.Unmarshal(data, &receipt); err != nil {
		return protocol.InstructionReceipt{}, err
	}
	if receipt.RunID != id || receipt.RequestID != instruction.RequestID {
		return protocol.InstructionReceipt{}, fmt.Errorf("%w: instruction receipt identity differs", protocol.ErrProtocol)
	}
	return receipt, nil
}
