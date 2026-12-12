package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/activation"
	"github.com/bivlabs/biv/internal/protocol"
	"github.com/bivlabs/biv/internal/screen/conn"
)

type approvalEndpoint struct {
	config         conn.Config
	taskFile       string
	loadManagement func() (string, error)
}

func approvalFiles(cfg conn.Config, taskFile, managementFile string) approvalEndpoint {
	return approvalEndpoint{cfg, taskFile, func() (string, error) {
		if managementFile == "" {
			return "", conn.ErrPairingRequired
		}
		return activation.ReadCapability(managementFile, cfg.Socket)
	}}
}

func approvalTerminal(in io.Reader) (io.ReadWriteCloser, error) {
	f, ok := in.(*os.File)
	if !ok || !isTerminal(f) {
		return nil, errNoTerminal
	}
	return os.OpenFile("/dev/tty", os.O_RDWR, 0)
}

func confirmApproval(in io.Reader, r p.ApprovalPairResult, decision string, terminal func(io.Reader) (io.ReadWriteCloser, error), commit func() error) error {
	tty, err := terminal(in)
	if err != nil {
		return err
	}
	defer tty.Close()
	if len(r.Targets) == 0 {
		return errors.New("No decoded targets to confirm.")
	}
	if _, err = fmt.Fprintf(tty, "%s %q in %q:\n", decision, r.Class, r.Workspace); err != nil {
		return err
	}
	for _, t := range r.Targets {
		if _, err = fmt.Fprintf(tty, "  %q: %+q (%d)\n", t.Kind, t.Value, t.Count); err != nil {
			return err
		}
	}
	if _, err = fmt.Fprint(tty, "Type yes to confirm: "); err != nil {
		return err
	}
	answer, err := bufio.NewReader(io.LimitReader(tty, 32)).ReadString('\n')
	if err != nil || strings.TrimRight(answer, "\r\n") != "yes" {
		return errors.New("Decision not confirmed.")
	}
	return commit()
}

func (c command) protectedDecision(ctx context.Context, id string, d protocol.ApprovalDecision) error {
	if err := d.Validate(); err != nil {
		return err
	}
	if err := protocol.ValidateID(id); err != nil {
		return err
	}
	endpoint, err := c.approvalEndpoint()
	if err != nil {
		return err
	}
	if endpoint.taskFile == "" {
		return conn.ErrPairingRequired
	}
	client, err := conn.Open(ctx, endpoint.config, endpoint.taskFile, p.AttachParams{})
	if err != nil {
		return err
	}
	defer client.Close()
	review, err := client.ReviewApproval(ctx, p.TurnID(id), d.ApprovalID)
	if err != nil {
		return err
	}
	if review.Revision != d.RequestedSequence || review.SHA256 != d.SHA256 {
		return protocol.ErrProtocol
	}
	terminal := c.reviewTerminal
	if terminal == nil {
		terminal = approvalTerminal
	}
	return confirmApproval(c.io.In, review.ApprovalPairResult, d.Decision, terminal, func() error {
		management, err := endpoint.loadManagement()
		if err != nil {
			return err
		}
		if err := client.ConfirmReview(ctx, review, management); err != nil {
			return err
		}
		result, err := client.DecideApproval(ctx, p.ApprovalDecideParams{ID: d.ApprovalID, RequestKey: d.RequestID, Revision: d.RequestedSequence, SHA256: d.SHA256, Decision: p.Decision(d.Decision)})
		if err != nil {
			return err
		}
		return c.print(result)
	})
}
