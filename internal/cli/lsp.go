package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"

	"github.com/bivlabs/biv/internal/protocol"
)

func (c command) lsp(ctx context.Context, args []string) error {
	if len(args) == 1 && args[0] == "list" {
		servers, err := c.client.LSPServers(ctx)
		if err != nil {
			return err
		}
		return c.print(servers)
	}
	if len(args) == 2 && args[0] == "status" {
		server, err := c.client.LSPServer(ctx, args[1])
		if err != nil {
			return err
		}
		return c.print(server)
	}
	if len(args) > 0 && args[0] == "decide" {
		return c.decideLSPEdit(ctx, args[1:])
	}
	if len(args) == 0 || args[0] != "query" && args[0] != "review" {
		return errUsage
	}
	flags := flag.NewFlagSet("lsp "+args[0], flag.ContinueOnError)
	var query protocol.LSPQueryRequest
	flags.StringVar(&query.Method, "method", "", "definition, references, diagnostics, rename, code_action, formatting or completion")
	flags.StringVar(&query.Path, "path", "", "workspace-relative file")
	flags.IntVar(&query.Line, "line", 0, "zero-based line")
	flags.IntVar(&query.Character, "character", 0, "zero-based UTF-16 character")
	flags.BoolVar(&query.IncludeDeclaration, "include-declaration", false, "include declaration in references")
	flags.StringVar(&query.NewName, "new-name", "", "rename target")
	endLine := flags.Int("end-line", 0, "optional code-action range end line; requires --end-character")
	endCharacter := flags.Int("end-character", 0, "optional code-action range end UTF-16 character; requires --end-line")
	flags.IntVar(&query.TabSize, "tab-size", 0, "formatting tab width; default 4")
	spaces := flags.Bool("insert-spaces", true, "formatting uses spaces")
	flags.Func("document", "explicit extra relative file captured before the query; repeatable", func(value string) error {
		query.Documents = append(query.Documents, value)
		return nil
	})
	flags.Func("only", "code-action kind filter; repeatable", func(value string) error {
		query.Only = append(query.Only, value)
		return nil
	})
	var runID, requestID string
	if args[0] == "review" {
		flags.StringVar(&runID, "run", "", "owner run whose workspace and grants bind the review")
		flags.StringVar(&requestID, "request-id", "", "stable review ID; identical retries return the saved result")
	}
	if err := parse(flags, args[1:], c.io.Err); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 1 {
		return errUsage
	}
	flags.Visit(func(flag *flag.Flag) {
		switch flag.Name {
		case "end-line":
			query.EndLine = endLine
		case "end-character":
			query.EndCharacter = endCharacter
		case "insert-spaces":
			query.InsertSpaces = spaces
		}
	})
	if args[0] == "review" {
		event, err := c.client.ReviewLSPEdit(ctx, runID, protocol.LSPEditRequest{
			RequestID: requestID, ServerID: flags.Arg(0), Query: query})
		if err != nil {
			return err
		}
		if err := c.print(event); err != nil {
			return err
		}
		review, err := protocol.DecodeLSPEditReview(event)
		if err != nil {
			return err
		}
		if review.Reply.Error != "" {
			return fmt.Errorf("language server review: %s", review.Reply.Error)
		}
		return nil
	}
	reply, err := c.client.QueryLSP(ctx, flags.Arg(0), query)
	if err != nil {
		return err
	}
	if err := c.print(reply); err != nil {
		return err
	}
	if reply.Error != "" {
		return fmt.Errorf("language server query: %s", reply.Error)
	}
	return nil
}

func (c command) decideLSPEdit(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("lsp decide", flag.ContinueOnError)
	runID := flags.String("run", "", "exact owner run")
	var input protocol.LSPEditDecision
	flags.StringVar(&input.RequestID, "request-id", "", "stable decision ID; never change the body on retry")
	flags.Uint64Var(&input.ReviewSequence, "review-sequence", 0, "recorded lsp_edit_reviewed event")
	flags.IntVar(&input.CandidateIndex, "candidate", -1, "explicit selected candidate index")
	flags.StringVar(&input.SHA256, "sha256", "", "exact selected preview hash")
	flags.StringVar(&input.Decision, "decision", "", "approve or deny; approve also requires the run's write grant")
	if err := parse(flags, args, c.io.Err); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 {
		return errUsage
	}
	event, err := c.client.DecideLSPEdit(ctx, *runID, input)
	if err != nil {
		return err
	}
	if err := c.print(event); err != nil {
		return err
	}
	receipt, err := protocol.DecodeLSPEditReceipt(event)
	if err != nil {
		return err
	}
	if receipt.State != "applied" && receipt.State != "denied" {
		return fmt.Errorf("LSP edit outcome %s: %s", receipt.State, receipt.Error)
	}
	if receipt.SynchronizationError != "" {
		return fmt.Errorf("LSP file outcome %s; %s", receipt.State, receipt.SynchronizationError)
	}
	return nil
}
