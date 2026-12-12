package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"text/tabwriter"

	"github.com/bivlabs/biv/internal/protocol"
)

func (c command) proposals(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errUsage
	}
	switch args[0] {
	case "list", "collect":
		if len(args) != 2 {
			return fmt.Errorf("%w: usage: proposals list|collect RUN", errUsage)
		}
		if args[0] == "list" {
			events, err := c.client.ProposalReports(ctx, args[1])
			if err != nil {
				return err
			}
			return c.print(events)
		}
		result, err := c.client.CollectProposals(ctx, args[1])
		if err != nil {
			return err
		}
		return c.print(result)
	case "inbox":
		return c.proposalInbox(ctx, args[1:])
	case "choose", "leave":
		if len(args) != 2 {
			return fmt.Errorf("%w: usage: proposals choose|leave KEY", errUsage)
		}
		if err := protocol.ValidateProposalKey(args[1]); err != nil {
			return err
		}
		to := protocol.ProposalChosen
		if args[0] == "leave" {
			to = protocol.ProposalLeft
		}
		return c.decideProposal(ctx, args[1], to)
	default:
		return errUsage
	}
}

func (c command) proposalInbox(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("proposals inbox", flag.ContinueOnError)
	output := flags.String("output", "text", "text (state, count, title, key per line) or json (the engine's inbox)")
	if err := parse(flags, args, c.io.Err); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 || *output != "text" && *output != "json" {
		return errUsage
	}
	workspace, err := currentWorkspace()
	if err != nil {
		return err
	}
	inbox, err := c.client.ProposalInbox(ctx, workspace)
	if err != nil {
		return err
	}
	if *output == "json" {
		return c.print(inbox)
	}
	if len(inbox.Entries) == 0 {
		_, err := fmt.Fprintf(c.io.Out, "no proposals in %s\n", workspace)
		return err
	}
	table := tabwriter.NewWriter(c.io.Out, 0, 0, 2, ' ', 0)
	for _, entry := range inbox.Entries {
		if _, err := fmt.Fprintf(table, "%s\t%d\t%s\t%s\n", entry.State, entry.Count, entry.Title, entry.Key); err != nil {
			return err
		}
	}
	return table.Flush()
}

func (c command) decideProposal(ctx context.Context, key, to string) error {
	workspace, err := currentWorkspace()
	if err != nil {
		return err
	}
	inbox, err := c.client.ProposalInbox(ctx, workspace)
	if err != nil {
		return err
	}
	for _, entry := range inbox.Entries {
		if entry.Key == key {
			receipt, err := c.client.ChangeProposalState(ctx, protocol.NewProposalStateChange(workspace, key, entry.State, to))
			if err != nil {
				return err
			}
			return c.print(receipt)
		}
	}
	return fmt.Errorf("%w: no proposal %s in %s", protocol.ErrInvalid, key, workspace)
}

func currentWorkspace() (string, error) {
	directory, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("locate workspace: %w", err)
	}
	return filepath.Abs(directory)
}
