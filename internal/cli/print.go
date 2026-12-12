package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/activation"
	"github.com/bivlabs/biv/internal/attachments"
	"github.com/bivlabs/biv/internal/printturn"
	"github.com/bivlabs/biv/internal/protocol"
	"github.com/bivlabs/biv/internal/screen/conn"
	"github.com/bivlabs/biv/internal/skillsoff"
)

type printError struct {
	code  int
	cause error
}

func (e *printError) Error() string { return e.cause.Error() }
func (e *printError) Unwrap() error { return e.cause }

func taskEndpoint(socket string) conn.Config {
	return conn.Config{Socket: socket, Client: p.ClientInfo{Name: "biv", Version: protocol.ClientVersion()}}
}

func registeredTask(ctx context.Context, path string) (conn.Config, string, error) {
	reg, err := activation.ReadRegistration(path)
	if err != nil {
		return conn.Config{}, "", err
	}
	if reg == nil || reg.RPCCapabilityFile == "" {
		return conn.Config{}, "", activation.ErrNotSetUp
	}
	if err := activation.Prepare(ctx, *reg); err != nil {
		return conn.Config{}, "", err
	}
	return taskEndpoint(filepath.Join(reg.Directory, "core-rpc.sock")), reg.RPCCapabilityFile, nil
}

const maxPrintInput = 1 << 20

type printFlags struct {
	cont, resume, json, stream bool
	images                     []string
	name, cameFrom, requestID  string
	tools                      []string
	toolsSet, noTools          bool
	noKeep                     bool
}

func printCommand(ctx context.Context, s Streams, args []string, socket, capability string, f printFlags, interrupt <-chan struct{}) error {
	if len(args) > 1 {
		return errUsage
	}
	req := printturn.Request{Continue: f.cont, Resume: f.resume, NoKeep: f.noKeep, Warn: s.Err}
	if f.resume {
		if len(args) == 1 {
			if err := protocol.ValidateID(args[0]); err != nil {
				return errUsage
			}
			req.Turn = p.TurnID(args[0])
		}
	} else {
		if len(args) == 1 {
			req.Text = args[0]
		} else {
			if s.In == nil {
				return errUsage
			}
			if f, ok := s.In.(*os.File); ok && isTerminal(f) {
				return errUsage
			}
			b, err := io.ReadAll(io.LimitReader(s.In, maxPrintInput+1))
			if err != nil {
				return err
			}
			req.Text = string(b)
		}
		if len(req.Text) > maxPrintInput || strings.TrimSpace(req.Text) == "" {
			return errUsage
		}
	}
	if len(f.images) > protocol.MaxImages {
		return fmt.Errorf("%w: at most eight images", protocol.ErrInvalid)
	}
	for _, words := range []string{f.name, f.cameFrom} {
		if words != "" && !p.ValidRunWords(words) {
			return fmt.Errorf("%w: --name and --came-from are each at most 120 characters on one line, with no space at either end", protocol.ErrInvalid)
		}
	}
	if err := printTools(f.tools); err != nil {
		return err
	}
	if f.requestID != "" {
		if err := protocol.ValidateID(f.requestID); err != nil {
			return err
		}
	}
	req.RequestKey = f.requestID
	for _, path := range f.images {
		file, err := attachments.Read(ctx, path)
		if err != nil {
			return fmt.Errorf("read image %q: %w", path, err)
		}
		req.Images = append(req.Images, file)
	}
	if f.stream {
		req.Progress = s.Out
	}
	var err error
	req.Workspace, err = os.Getwd()
	if err == nil {
		req.Workspace, err = filepath.EvalSymlinks(req.Workspace)
	}
	if err != nil {
		return err
	}
	if !f.resume {
		req.Options = printOptions(s)
		if f.name != "" || f.cameFrom != "" {
			if req.Options == nil {
				req.Options = &p.TurnOptions{}
			}
			req.Options.Name, req.Options.Origin = f.name, f.cameFrom
		}
		if f.toolsSet || f.noTools {
			if req.Options == nil {
				req.Options = &p.TurnOptions{}
			}
			req.Options.Tools, req.Options.NoTools = f.tools, f.noTools
		}
	}
	cfg := taskEndpoint(socket)
	if socket == "" {
		paths, err := defaultPaths()
		if err != nil {
			return &printError{1, err}
		}
		cfg, capability, err = registeredTask(ctx, paths.registration)
		if err != nil {
			return &printError{1, err}
		}
	}
	if interrupt != nil && interrupt == ctx.Done() {
		if err := ctx.Err(); err != nil {
			return &printError{1, err}
		}
		ctx = context.WithoutCancel(ctx)
	}
	r, err := printturn.Execute(ctx, cfg, capability, req, interrupt)
	if err != nil {
		return &printError{1, err}
	}
	if f.json || f.stream {
		err = printturn.JSON(s.Out, r)
	} else {
		err = printturn.Text(s.Out, r)
	}
	if err != nil {
		return &printError{1, err}
	}
	if code := p.ReceiptExit(r.Outcome); code != 0 {
		return &printError{code, fmt.Errorf("run outcome: %s", r.Outcome)}
	}
	return nil
}

func printTools(names []string) error {
	if len(names) > p.MaxTurnTools {
		return fmt.Errorf("%w: --tools names at most %d tools", protocol.ErrInvalid, p.MaxTurnTools)
	}
	for i, name := range names {
		if !p.ValidToolName(name) || slices.Contains(names[:i], name) {
			return fmt.Errorf("%w: --tools names each tool once, in letters, digits, _ and -, separated by commas", protocol.ErrInvalid)
		}
	}
	return nil
}

func printOptions(s Streams) *p.TurnOptions {
	options, err := skillsoff.Options()
	if err != nil {
		fmt.Fprintf(s.Err, "skills: the skills switched off could not be read: %v · none is off\n", err)
	}
	return options
}

func (c command) answerRPC(ctx context.Context, id string, a protocol.QuestionAnswer) (bool, error) {
	if c.answerEndpoint == nil {
		return false, nil
	}
	cfg, file, err := c.answerEndpoint()
	if errors.Is(err, activation.ErrNotSetUp) {
		return false, nil
	}
	if err != nil {
		return true, err
	}
	cfg.NoReconnect = true
	client, err := conn.Open(ctx, cfg, file, p.AttachParams{})
	if err != nil {
		return true, err
	}
	defer client.Close()
	go func() {
		for range client.Events() {
		}
	}()
	r, err := client.ResumeTurn(ctx, p.TurnResumeParams{Turn: p.TurnID(id), Mode: p.ResumeObserve})
	if err != nil {
		var f *p.Error
		if errors.As(err, &f) && f.Code == p.CodeBiv && f.Data != nil && f.Data.Kind == p.ErrNotFound {
			return false, nil
		}
		return true, err
	}
	h := r.Hold
	if r.Turn != p.TurnID(id) || h == nil || h.ID != a.QuestionID || h.Kind != "required_question" || h.Revision == 0 || h.SHA256 == "" || a.Skipped {
		return true, errors.New("no matching held question for this run")
	}
	a.RequestedSequence, a.SHA256 = h.Revision, h.SHA256
	if err := answerKey(id, &a); err != nil {
		return true, err
	}
	out, err := client.AnswerQuestion(ctx, p.QuestionAnswerParams{ID: h.ID, Revision: h.Revision, SHA256: h.SHA256, RequestKey: a.RequestID, Answer: p.Answer{Text: a.Text, Choices: a.Choices}})
	if err != nil {
		return true, err
	}
	if out.Question.ID != h.ID || out.Question.Turn != r.Turn || out.Question.Revision != h.Revision || out.Question.SHA256 != h.SHA256 || out.Question.Answer == nil {
		return true, errors.New("unexpected question answer receipt")
	}
	return true, c.print(out)
}
