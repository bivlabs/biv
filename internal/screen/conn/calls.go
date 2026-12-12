package conn

import (
	"context"
	"errors"
	"io"
	"strings"

	p "github.com/bivlabs/biv/core/protocol"
)

func call[R any](ctx context.Context, c *Client, method string, params any) (R, error) {
	var result R
	w, err := c.socket()
	if err == nil {
		err = w.call(ctx, method, params, &result)
	}
	return result, err
}

func (c *Client) connected() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.current != nil
}

func (c *Client) PreviewAvailable() bool { return c.connected() }

func (c *Client) OpenPreview(ctx context.Context, item p.ItemID) error {
	_, err := call[p.Empty](ctx, c, "preview/open", p.PreviewOpenParams{Item: item})
	return err
}

func (c *Client) StartThread(ctx context.Context, v p.ThreadStartParams) (p.ThreadResult, error) {
	attend(c, &v.Attendance)
	return call[p.ThreadResult](ctx, c, "thread/start", v)
}

func attend(c *Client, a *p.Attendance) {
	if c.cfg.Pairing && *a == "" {
		*a = p.Attended
	}
}
func (c *Client) ListThreads(ctx context.Context, v p.ThreadListParams) (p.ThreadListResult, error) {
	return call[p.ThreadListResult](ctx, c, "thread/list", v)
}
func (c *Client) ReadThread(ctx context.Context, v p.ThreadReadParams) (p.ThreadReadResult, error) {
	return call[p.ThreadReadResult](ctx, c, "thread/read", v)
}
func (c *Client) ForkThread(ctx context.Context, v p.ThreadForkParams) (p.ThreadResult, error) {
	attend(c, &v.Attendance)
	return call[p.ThreadResult](ctx, c, "thread/fork", v)
}
func (c *Client) LeaveThread(ctx context.Context, v p.ThreadLeaveParams) (p.ThreadLeaveResult, error) {
	return call[p.ThreadLeaveResult](ctx, c, "thread/leave", v)
}
func (c *Client) ItemTimes(ctx context.Context, v p.ItemTimesParams) (p.ItemTimesResult, error) {
	return call[p.ItemTimesResult](ctx, c, p.ItemTimesMethod, v)
}
func (c *Client) ExportThread(ctx context.Context, v p.ThreadExportParams) (p.ThreadExportResult, error) {
	return call[p.ThreadExportResult](ctx, c, "thread/export", v)
}
func (c *Client) ThreadPaths(ctx context.Context, v p.ThreadPathsParams) (p.ThreadPathsResult, error) {
	return call[p.ThreadPathsResult](ctx, c, "thread/paths", v)
}

func (c *Client) ThreadSearchAvailable() bool { return c.connected() }

func (c *Client) SearchThreads(ctx context.Context, v p.ThreadSearchParams) (p.ThreadSearchResult, error) {
	return call[p.ThreadSearchResult](ctx, c, "thread/search", v)
}

func (c *Client) ThreadMovedAvailable() bool { return c.connected() }

func (c *Client) MovedThreads(ctx context.Context, v p.ThreadMovedParams) (p.ThreadMovedResult, error) {
	return call[p.ThreadMovedResult](ctx, c, "thread/moved", v)
}
func (c *Client) StartTurn(ctx context.Context, v p.TurnStartParams) (p.TurnResult, error) {
	v.Loop = p.LoopRequest{}
	var out p.TurnResult
	w, err := inputSocket(c, &v.InputSource)
	if err == nil {
		err = w.call(ctx, "turn/start", v, &out)
	}
	return out, err
}

func inputSocket(c *Client, source *p.InputSource) (*wire, error) {
	if !c.cfg.Pairing {
		*source = ""
	}
	return c.socket()
}
func (c *Client) SetLanguage(ctx context.Context, v p.SettingsLanguageParams) error {
	_, err := call[p.Empty](ctx, c, "settings/language", v)
	return err
}
func (c *Client) StopTurn(ctx context.Context, v p.TurnStopParams) (p.TurnResult, error) {
	return call[p.TurnResult](ctx, c, "turn/stop", v)
}

func (c *Client) ResumeTurn(ctx context.Context, v p.TurnResumeParams) (p.TurnResumeResult, error) {
	return call[p.TurnResumeResult](ctx, c, p.TurnResumeMethod, v)
}

func (c *Client) TurnReceipt(ctx context.Context, v p.TurnResumeParams) (p.TurnReceipt, error) {
	return call[p.TurnReceipt](ctx, c, p.TurnReceiptMethod, v)
}
func (c *Client) StopFolder(ctx context.Context, v p.FolderStopParams) (p.FolderStopResult, error) {
	return call[p.FolderStopResult](ctx, c, p.FolderStopMethod, v)
}
func (c *Client) CleanupProcesses(ctx context.Context, v p.ProcessCleanupParams) (p.ProcessListResult, error) {
	return call[p.ProcessListResult](ctx, c, "process/cleanup", v)
}

func (c *Client) FitProcesses(ctx context.Context, v p.ProcessFitParams) error {
	_, err := call[p.Empty](ctx, c, p.ProcessFitMethod, v)
	return err
}
func (c *Client) PauseComputer(ctx context.Context, v p.ComputerPauseParams) (p.ComputerResult, error) {
	return call[p.ComputerResult](ctx, c, "computer/pause", v)
}
func (c *Client) ComputerStatus(ctx context.Context) (p.ComputerResult, error) {
	return call[p.ComputerResult](ctx, c, "computer/status", p.Empty{})
}
func (c *Client) QuotaRead(ctx context.Context) (p.QuotaResult, error) {
	return call[p.QuotaResult](ctx, c, "quota/read", p.Empty{})
}

func (c *Client) ThreadRoute(ctx context.Context, v p.ThreadRouteParams) (p.ThreadRouteResult, error) {
	return call[p.ThreadRouteResult](ctx, c, p.ThreadRouteMethod, v)
}

func (c *Client) PlanUsageAvailable() bool { return c.connected() }

func (c *Client) ReadPlanUsage(ctx context.Context, v p.UsageReadParams) (p.UsageReadResult, error) {
	return call[p.UsageReadResult](ctx, c, "quota/usage", v)
}

func (c *Client) ReminderNoteAvailable() bool { return c.connected() }

func (c *Client) ReadReminders(ctx context.Context, v p.ThreadRemindersParams) (p.ThreadRemindersResult, error) {
	return call[p.ThreadRemindersResult](ctx, c, p.ThreadRemindersMethod, v)
}
func (c *Client) SteerTurn(ctx context.Context, v p.TurnSteerParams) error {
	w, err := inputSocket(c, &v.InputSource)
	if err != nil {
		return err
	}
	return w.call(ctx, "turn/steer", v, &p.Empty{})
}
func (c *Client) DecideApproval(ctx context.Context, v p.ApprovalDecideParams) (p.ApprovalResult, error) {
	if strings.HasPrefix(v.ID, "effect-") {
		c.mu.RLock()
		d := c.decision
		live := d != nil && c.current == c.decisionTask
		c.mu.RUnlock()
		var out p.ApprovalResult
		if !live {
			return out, ErrPairingRequired
		}
		err := d.call(ctx, "approval/decideProtected", v, &out)
		return out, err
	}
	return call[p.ApprovalResult](ctx, c, "approval/decide", v)
}
func (c *Client) UploadBlobChunk(ctx context.Context, v p.BlobUploadParams) (p.BlobUploadResult, error) {
	return call[p.BlobUploadResult](ctx, c, "blob/upload", v)
}

func (c *Client) AnswerQuestion(ctx context.Context, v p.QuestionAnswerParams) (p.QuestionResult, error) {
	var out p.QuestionResult
	w, err := inputSocket(c, &v.InputSource)
	if err == nil {
		err = w.call(ctx, "question/answer", v, &out)
	}
	return out, err
}

func (c *Client) ReadBlob(ctx context.Context, ref p.BlobRef, dst io.Writer) error {
	w, err := c.socket()
	if err != nil {
		return err
	}
	req := p.BlobReadParams{Blob: ref, Length: 256 << 10}
	var size int64
	for {
		var r p.BlobReadResult
		if err := w.call(ctx, "blob/read", req, &r); err != nil {
			return err
		}
		if req.Offset == 0 {
			size = r.Size
		}
		length := int64(len(r.Data))
		if size != r.Size || size < req.Offset || length > size-req.Offset || len(r.Data) > req.Length ||
			r.EOF != (length == size-req.Offset) || (!r.EOF && length == 0) {
			return errors.New("inconsistent blob chunk")
		}
		n, err := dst.Write(r.Data)
		if err != nil {
			return err
		}
		if n != len(r.Data) {
			return io.ErrShortWrite
		}
		if r.EOF {
			return nil
		}
		req.Offset += length
	}
}
