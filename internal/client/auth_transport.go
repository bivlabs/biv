package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"

	"github.com/bivlabs/biv/internal/protocol"
)

var ErrManagement = errors.New("explicit management capability required; management clients cannot submit tasks")

func NewManagementWithCapability(dial func(context.Context, string, string) (net.Conn, error),
	capability func(context.Context) (string, error)) *Client {
	c := NewWithCapability(dial, capability)
	c.management = true
	return c
}

func (c *Client) authManagement() error {
	if !c.management {
		return ErrManagement
	}
	return nil
}

func decodeAuthReceipt(data []byte, requestID string) (protocol.AuthReceipt, error) {
	var receipt protocol.AuthReceipt
	if err := json.Unmarshal(data, &receipt); err != nil || receipt.RequestID != requestID ||
		(receipt.Operation != "set" && receipt.Operation != "delete") ||
		protocol.ValidateAuthRoute(receipt.Snapshot.Provider, receipt.Snapshot.Mode) != nil ||
		receipt.ProviderRevocation != "not_performed" {
		return protocol.AuthReceipt{}, fmt.Errorf("%w: auth receipt", protocol.ErrProtocol)
	}
	return receipt, nil
}
