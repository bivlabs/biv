package printturn

import (
	"context"
	"crypto/rand"
	"errors"

	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/conn"
)

func Resume(ctx context.Context, cfg conn.Config, capability, workspace string, id p.TurnID, mode p.ResumeMode) (p.TurnResumeResult, error) {
	var out p.TurnResumeResult
	cfg.Pairing, cfg.DecisionFile = false, ""
	c, err := conn.Open(ctx, cfg, capability, p.AttachParams{})
	if err != nil {
		return out, err
	}
	defer c.Close()
	if _, ok := <-c.Events(); !ok {
		return out, conn.ErrDisconnected
	}
	if id == "" {
		id, err = latestTurn(ctx, c, workspace)
		if err != nil {
			return out, err
		}
	}
	q := p.TurnResumeParams{Turn: id, Mode: mode}
	if mode == p.ResumeContinue {
		q.RequestKey = rand.Text()
	}
	attached := drain(c, nil)
	for {
		out, err = c.ResumeTurn(ctx, q)
		if !errors.Is(err, conn.ErrDisconnected) {
			if err == nil && (out.Turn != id || out.Thread == "" || out.Cut == 0) {
				return p.TurnResumeResult{}, errors.New("invalid resume receipt")
			}
			return out, err
		}
		select {
		case _, ok := <-attached:
			if !ok {
				return out, conn.ErrDisconnected
			}
		case <-ctx.Done():
			return out, ctx.Err()
		}
	}
}

func ContinueReceipt(ctx context.Context, cfg conn.Config, capability, workspace string, id p.TurnID) (p.TurnReceipt, error) {
	cfg.Pairing, cfg.DecisionFile = false, ""
	c, err := conn.Open(ctx, cfg, capability, p.AttachParams{})
	if err != nil {
		return p.TurnReceipt{}, err
	}
	defer c.Close()
	attached := drain(c, nil)
	if id == "" {
		id, err = latestTurn(ctx, c, workspace)
		if err != nil {
			return p.TurnReceipt{}, err
		}
	}
	return followReceipt(ctx, c, attached, p.TurnResumeParams{Turn: id, Mode: p.ResumeContinue, RequestKey: rand.Text()})
}

func latestTurn(ctx context.Context, c *conn.Client, workspace string) (p.TurnID, error) {
	th, err := latestThread(ctx, c, workspace)
	if err != nil {
		return "", err
	}
	t, err := threadTip(ctx, c, th)
	return t.ID, err
}

func latestThread(ctx context.Context, c *conn.Client, workspace string) (p.Thread, error) {
	if workspace == "" {
		return p.Thread{}, errors.New("workspace is required")
	}
	var latest p.Thread
	for cursor := ""; ; {
		page, err := c.ListThreads(ctx, p.ThreadListParams{Workspace: workspace, Cursor: cursor})
		if err != nil {
			return p.Thread{}, err
		}
		for _, th := range page.Threads {
			if th.Workspace == workspace && th.Turns > 0 && (latest.ID == "" || th.UpdatedAt.After(latest.UpdatedAt) ||
				th.UpdatedAt.Equal(latest.UpdatedAt) && th.ID < latest.ID) {
				latest = th
			}
		}
		if page.Next == "" {
			break
		}
		cursor = page.Next
	}
	if latest.ID == "" {
		return p.Thread{}, errors.New("no previous run in this folder")
	}
	return latest, nil
}
func threadTip(ctx context.Context, c *conn.Client, latest p.Thread) (p.Turn, error) {
	page, err := c.ReadThread(ctx, p.ThreadReadParams{Thread: latest.ID, Limit: 1})
	if err != nil {
		return p.Turn{}, err
	}
	if page.Thread.ID != latest.ID || page.Thread.Workspace != latest.Workspace || len(page.Turns) != 1 || page.Turns[0].Thread != latest.ID || page.Turns[0].ID == "" {
		return p.Turn{}, errors.New("missing latest turn")
	}
	return page.Turns[0], nil
}

func latestHeld(ctx context.Context, c *conn.Client, workspace string) (p.TurnID, error) {
	var latest p.Thread
	var id p.TurnID
	for cursor := ""; ; {
		page, err := c.ListThreads(ctx, p.ThreadListParams{Workspace: workspace, Cursor: cursor})
		if err != nil {
			return "", err
		}
		for _, th := range page.Threads {
			if th.Workspace != workspace || th.Turns == 0 || th.LastState == p.TurnCompleted || th.LastState == p.TurnFailed ||
				id != "" && (th.UpdatedAt.Before(latest.UpdatedAt) || th.UpdatedAt.Equal(latest.UpdatedAt) && th.ID >= latest.ID) {
				continue
			}
			t, err := threadTip(ctx, c, th)
			if err != nil {
				return "", err
			}
			r, err := c.ResumeTurn(ctx, p.TurnResumeParams{Turn: t.ID, Mode: p.ResumeObserve})
			if err != nil {
				var fault *p.Error
				if errors.As(err, &fault) && fault.Code == p.CodeBiv && fault.Data != nil && fault.Data.Kind == p.ErrNotFound {
					continue
				}
				return "", err
			}
			if r.Turn == t.ID && r.Thread == th.ID && r.Hold != nil && r.Receipt == nil {
				latest, id = th, t.ID
			}
		}
		if page.Next == "" {
			break
		}
		cursor = page.Next
	}
	if id == "" {
		return "", errors.New("no held run in this folder")
	}
	return id, nil
}

func Stop(ctx context.Context, cfg conn.Config, capability string, id p.TurnID) (p.TurnResumeResult, error) {
	cfg.Pairing, cfg.DecisionFile = false, ""
	c, err := conn.Open(ctx, cfg, capability, p.AttachParams{})
	if err != nil {
		return p.TurnResumeResult{}, err
	}
	defer c.Close()
	go func() {
		for range c.Events() {
		}
	}()
	if _, err := c.StopTurn(ctx, p.TurnStopParams{Turn: id, RequestKey: rand.Text()}); err != nil {
		return p.TurnResumeResult{}, err
	}
	return c.ResumeTurn(ctx, p.TurnResumeParams{Turn: id, Mode: p.ResumeObserve})
}
