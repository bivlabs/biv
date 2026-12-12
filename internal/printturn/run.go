package printturn

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"time"

	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/attachments"
	"github.com/bivlabs/biv/internal/screen/conn"
)

func Run(ctx context.Context, cfg conn.Config, capability, workspace, text string) (p.TurnReceipt, error) {
	return execute(ctx, cfg, capability, Request{Workspace: workspace, Text: text}, nil, true)
}

type Request struct {
	Workspace, Text  string
	Options          *p.TurnOptions
	Turn             p.TurnID
	Continue, Resume bool
	NoKeep           bool
	Images           []attachments.File
	Progress         io.Writer
	Warn             io.Writer
	RequestKey       string
}

func runNameKey(req Request) string {
	if req.RequestKey != "" {
		return req.RequestKey
	}
	return rand.Text()
}

func Execute(ctx context.Context, cfg conn.Config, capability string, req Request, interrupt <-chan struct{}) (p.TurnReceipt, error) {
	return execute(ctx, cfg, capability, req, interrupt, false)
}

func execute(ctx context.Context, cfg conn.Config, capability string, req Request, interrupt <-chan struct{}, reconnect bool) (out p.TurnReceipt, err error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if interrupt != nil {
		go func() {
			select {
			case <-interrupt:
				timer := time.NewTimer(10 * time.Second)
				defer timer.Stop()
				select {
				case <-timer.C:
					cancel()
				case <-ctx.Done():
				}
			case <-ctx.Done():
			}
		}()
	}
	cfg.NoReconnect = !reconnect
	cfg.Pairing, cfg.DecisionFile = false, ""
	c, err := conn.Open(ctx, cfg, capability, p.AttachParams{})
	if err != nil {
		return out, err
	}
	defer c.Close()
	progress := startProgress(req.Progress)
	defer func() {
		settled := out.Hold == nil && out.Outcome != p.RunNeedsAnswer && out.Outcome != p.RunNeedsOwner
		if perr := progress.finish(ctx, err == nil && settled); err == nil && perr != nil {
			out, err = p.TurnReceipt{}, perr
		}
	}()
	attached := drain(c, progress)
	if req.Resume {
		id := req.Turn
		if id == "" {
			id, err = latestHeld(ctx, c, req.Workspace)
			if err != nil {
				return out, err
			}
		}
		if interrupt != nil {
			observed, err := c.ResumeTurn(ctx, p.TurnResumeParams{Turn: id, Mode: p.ResumeObserve})
			if err != nil {
				return out, err
			}
			if observed.Turn != id || observed.Thread == "" || observed.Cut == 0 {
				return out, errors.New("invalid resume target")
			}
		}
		progress.bind("", id)
		return settle(ctx, c, p.TurnResumeParams{Turn: id, Mode: p.ResumeContinue, RequestKey: rand.Text()}, interrupt)
	}
	var th p.ThreadResult
	if req.Continue {
		source, err := latestThread(ctx, c, req.Workspace)
		if err != nil {
			return out, err
		}
		last, err := threadTip(ctx, c, source)
		if err != nil {
			return out, err
		}
		if last.State == p.TurnWaiting || last.State == p.TurnRunning {
			return out, &Busy{last.ID}
		}
		th, err = c.ForkThread(ctx, p.ThreadForkParams{Thread: source.ID, AfterTurn: last.ID, RequestKey: runNameKey(req), Attendance: p.Unattended, RemoveOnLeave: req.NoKeep})
		if err != nil {
			var f *p.Error
			if errors.As(err, &f) && f.Data != nil && f.Data.Kind == p.ErrConflict {
				return out, &Busy{last.ID}
			}
			return out, err
		}
	} else {
		th, err = c.StartThread(ctx, p.ThreadStartParams{RequestKey: runNameKey(req), Workspace: req.Workspace, Attendance: p.Unattended, RemoveOnLeave: req.NoKeep})
	}
	if err != nil {
		return out, err
	}
	if th.Thread.ID == "" || th.Thread.Workspace != req.Workspace {
		return out, errors.New("unexpected thread reservation")
	}
	start := turnStart(th.Thread.ID, req)
	for _, file := range req.Images {
		ref, err := conn.UploadImage(ctx, c, rand.Text(), th.Thread.ID, file.Ref.MediaType, file.Data)
		if err != nil {
			return out, err
		}
		start.Attachments = append(start.Attachments, ref)
	}
	select {
	case <-interrupt:
		return out, context.Canceled
	default:
	}
	r, err := c.StartTurn(ctx, start)
	if err != nil {
		var fault *p.Error
		if errors.As(err, &fault) {
			if refused, ok := p.AdmissionReceipt(fault, th.Thread.ID); ok {
				return refused, nil
			}
		}
		return out, err
	}
	if r.Turn.ID == "" || r.Turn.Thread != th.Thread.ID {
		return out, errors.New("unexpected turn admission")
	}
	progress.bind(th.Thread.ID, r.Turn.ID)
	q := p.TurnResumeParams{Turn: r.Turn.ID, Mode: p.ResumeObserve}
	if reconnect {
		out, err = followReceipt(ctx, c, attached, q)
	} else {
		out, err = settle(ctx, c, q, interrupt)
	}
	if err == nil && out.Thread != th.Thread.ID {
		return p.TurnReceipt{}, errors.New("receipt is for a different thread")
	}
	if err == nil && (req.NoKeep || th.Thread.RemoveOnLeave) {
		if _, leaveErr := c.LeaveThread(ctx, p.ThreadLeaveParams{Thread: th.Thread.ID}); leaveErr != nil && req.Warn != nil {
			fmt.Fprintf(req.Warn, "biv: couldn't remove this conversation right away (%v). Biv will try again about a minute after this run ends.\n", leaveErr)
		}
	}
	return out, err
}

func turnStart(thread p.ThreadID, req Request) p.TurnStartParams {
	return p.TurnStartParams{RequestKey: runNameKey(req), Thread: thread, Text: req.Text, Attendance: p.Unattended, Options: req.Options}
}

type Busy struct{ Turn p.TurnID }

func (b *Busy) Error() string {
	return fmt.Sprintf("Run %s is not settled; use biv -p --resume %s.", b.Turn, b.Turn)
}

func settle(ctx context.Context, c *conn.Client, q p.TurnResumeParams, interrupt <-chan struct{}) (p.TurnReceipt, error) {
	type reply struct {
		receipt p.TurnReceipt
		err     error
	}
	result := make(chan reply, 1)
	read := func(ctx context.Context, q p.TurnResumeParams) (p.TurnReceipt, error) {
		r, err := c.TurnReceipt(ctx, q)
		if err == nil && (r.Turn != q.Turn || r.Thread == "" || r.Cut == 0 || r.Outcome == "") {
			return p.TurnReceipt{}, errors.New("invalid run receipt")
		}
		return r, err
	}
	if interrupt == nil {
		return read(ctx, q)
	}
	observe, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() { r, err := read(observe, q); result <- reply{r, err} }()
	select {
	case r := <-result:
		return r.receipt, r.err
	case <-interrupt:
		cancel()
		stop, done := context.WithTimeout(ctx, 10*time.Second)
		defer done()
		if _, err := c.StopTurn(stop, p.TurnStopParams{Turn: q.Turn, RequestKey: rand.Text()}); err != nil {
			return p.TurnReceipt{}, err
		}
		return read(stop, p.TurnResumeParams{Turn: q.Turn, Mode: p.ResumeObserve})
	}
}

func drain(c *conn.Client, progress *progressStream) <-chan struct{} {
	attached := make(chan struct{}, 1)
	go func() {
		defer close(attached)
		for ev := range c.Events() {
			if progress != nil {
				progress.add(ev)
			}
			if ev.Attach != nil {
				select {
				case attached <- struct{}{}:
				default:
				}
			}
		}
	}()
	return attached
}

func followReceipt(ctx context.Context, c *conn.Client, attached <-chan struct{}, q p.TurnResumeParams) (p.TurnReceipt, error) {
	for {
		out, err := c.TurnReceipt(ctx, q)
		if !errors.Is(err, conn.ErrDisconnected) {
			if err == nil && (out.Turn != q.Turn || out.Thread == "" || out.Cut == 0 || out.Outcome == "") {
				return p.TurnReceipt{}, errors.New("invalid run receipt")
			}
			return out, err
		}
		select {
		case _, open := <-attached:
			if !open {
				return p.TurnReceipt{}, err
			}
		case <-ctx.Done():
			return p.TurnReceipt{}, ctx.Err()
		}
	}
}
