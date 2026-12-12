package desktop

import (
	"context"
	"errors"

	"github.com/bivlabs/biv/core/protocol"
)

const (
	DragResolveMethod = "drag/resolve"
	DragMethod        = "window/drag"
)

type Drag struct {
	App string `json:"app"`
	X   int    `json:"x"`
	Y   int    `json:"y"`
	ToX int    `json:"to_x"`
	ToY int    `json:"to_y"`
}

type DragTarget struct {
	From Target `json:"from"`
	To   Target `json:"to"`
}

var ErrDragUnsupported = errors.New("Biv can't drag on this Mac yet, so nothing moved.")

const stoppedByPerson = "Stopped by you. Start a new task to resume."

func (c *Client) ResolveDrag(ctx context.Context, d Drag) (DragTarget, error) {
	var result struct {
		From, To struct {
			Target
			Secure *bool `json:"secure_field"`
		}
	}
	if err := dragCall(c.call(ctx, DragResolveMethod, d, &result)); err != nil {
		return DragTarget{}, err
	}
	if result.From.BundleID == "" || result.To.BundleID == "" || result.From.Secure == nil || result.To.Secure == nil {
		return DragTarget{}, errors.New("helper did not identify both drag targets or their field security")
	}
	result.From.Target.SecureField, result.To.Target.SecureField = *result.From.Secure, *result.To.Secure
	return DragTarget{From: result.From.Target, To: result.To.Target}, nil
}

func (c *Client) Drag(ctx context.Context, d Drag) (ActResult, error) {
	var result ActResult
	return result, dragCall(c.call(ctx, DragMethod, d, &result))
}

func dragCall(err error) error {
	var reply *protocol.Error
	switch {
	case !errors.As(err, &reply):
		return err
	case reply.Code == protocol.CodeMethodNotFound:
		return ErrDragUnsupported
	case reply.Code == protocol.CodeBiv && reply.Message == stoppedByPerson:
		return errStopped
	}
	return err
}
