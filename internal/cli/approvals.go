package cli

import (
	"context"
	"crypto/rand"
	"errors"
	"flag"
	"strings"

	"github.com/bivlabs/biv/internal/protocol"
)

func (c command) approvals(ctx context.Context, args []string) error {
	if len(args) == 2 && args[0] == "list" {
		approvals, err := c.client.PendingApprovals(ctx, args[1])
		if err != nil {
			return err
		}
		return c.print(approvals)
	}
	if len(args) == 0 || args[0] != "decide" {
		return errUsage
	}
	flags := flag.NewFlagSet("approvals decide", flag.ContinueOnError)
	var decision protocol.ApprovalDecision
	flags.StringVar(&decision.RequestID, "request-id", rand.Text(), "idempotency ID for this exact decision")
	flags.StringVar(&decision.ApprovalID, "approval", "", "exact pending approval ID")
	flags.Uint64Var(&decision.RequestedSequence, "sequence", 0, "approval_requested event sequence")
	flags.StringVar(&decision.SHA256, "sha256", "", "inspected action digest")
	flags.StringVar(&decision.Decision, "decision", "", "approve or deny; never inferred")
	if err := parse(flags, args[1:], c.io.Err); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 1 {
		return errUsage
	}
	if strings.HasPrefix(decision.ApprovalID, "effect-") {
		return c.protectedDecision(ctx, flags.Arg(0), decision)
	}
	receipt, err := c.client.DecideApproval(ctx, flags.Arg(0), decision)
	if err != nil {
		return err
	}
	return c.print(receipt)
}
