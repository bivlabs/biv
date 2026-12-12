package conn

import (
	"context"
	"errors"

	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/activation"
)

var ErrPairingRequired = errors.New("This decision requires a paired management connection.")

type Review struct {
	p.ApprovalPairResult
	task        *wire
	incarnation string
}

func (c *Client) ReviewApproval(ctx context.Context, turn p.TurnID, id string) (Review, error) {
	c.mu.RLock()
	w, h := c.current, c.hello
	c.mu.RUnlock()
	r := Review{task: w, incarnation: h.Incarnation}
	if w == nil || !c.cfg.Pairing {
		return r, ErrPairingRequired
	}
	err := w.call(ctx, "approval/pair", p.ApprovalPairParams{Turn: turn, ID: id}, &r.ApprovalPairResult)
	return r, err
}

func (c *Client) openDecision(ctx context.Context, task *wire, q p.ApprovalPairResult, file string, hello p.InitializeResult) error {
	if q.Challenge == "" || q.Workspace == "" {
		return ErrPairingRequired
	}
	token, err := activation.ReadCapability(file, c.cfg.Socket)
	if err != nil {
		return err
	}
	return c.ConfirmReview(ctx, Review{q, task, hello.Incarnation}, token)
}

func (c *Client) ConfirmReview(ctx context.Context, r Review, managementToken string) error {
	if r.task == nil || r.Challenge == "" || r.Workspace == "" {
		return ErrPairingRequired
	}
	socket, err := c.cfg.Dial(ctx, "unix", c.cfg.Socket)
	if err != nil {
		return err
	}
	d := newWire(ctx, socket)
	var h p.InitializeResult
	err = d.handshake("session/initialize", p.InitializeParams{Client: c.cfg.Client, Protocol: Version, Features: p.Features, Credential: p.PairingResponse(r.Challenge, r.Workspace, managementToken)}, &h)
	if err != nil || h.Protocol != Version || h.Incarnation != r.incarnation {
		d.close()
		return errors.Join(ErrPairingRequired, err)
	}
	c.mu.Lock()
	select {
	case <-r.task.done:
		c.mu.Unlock()
		d.close()
		return ErrDisconnected
	default:
	}
	c.decision, c.decisionTask = d, r.task
	c.mu.Unlock()
	go func() { _ = c.receive(d, &p.AttachParams{}) }()
	return nil
}

func (c *Client) dropDecision(task *wire) {
	c.mu.Lock()
	d := c.decision
	if c.decisionTask != task {
		c.mu.Unlock()
		return
	}
	c.decision, c.decisionTask = nil, nil
	c.mu.Unlock()
	if d != nil {
		d.close()
		<-d.done
	}
}
