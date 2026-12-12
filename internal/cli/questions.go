package cli

import (
	"context"
	"crypto/rand"
	"errors"
	"flag"
	"fmt"
	"io"

	"github.com/bivlabs/biv/internal/protocol"
)

func (c command) questions(ctx context.Context, args []string) error {
	if len(args) == 2 && args[0] == "list" {
		list, err := c.client.Questions(ctx, args[1])
		if err != nil {
			return err
		}
		return c.print(list)
	}
	if len(args) == 0 || args[0] != "answer" {
		return errUsage
	}
	flags := flag.NewFlagSet("questions answer", flag.ContinueOnError)
	var input protocol.QuestionAnswer
	flags.StringVar(&input.RequestID, "request-id", rand.Text(), "idempotency ID for this exact answer")
	flags.StringVar(&input.QuestionID, "question", "", "exact question ID")
	flags.Uint64Var(&input.RequestedSequence, "sequence", 0, "question_requested event sequence")
	flags.StringVar(&input.SHA256, "sha256", "", "inspected question digest")
	flags.StringVar(&input.Text, "text", "", "free text answer or addition to selected choices")
	stdin := flags.Bool("stdin", false, "read a non-secret answer from stdin")
	flags.BoolVar(&input.Skipped, "skip", false, "skip an optional question")
	flags.Func("choice", "selected option ID; repeat for a multiple-choice question", func(id string) error {
		input.Choices = append(input.Choices, id)
		return nil
	})
	if err := parse(flags, args[1:], c.io.Err); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 1 || *stdin && input.Text != "" {
		return errUsage
	}
	if *stdin {
		data, err := io.ReadAll(io.LimitReader(c.io.In, 16385))
		if err != nil {
			return fmt.Errorf("read answer: %w", err)
		}
		input.Text = string(data)
	}
	event, err := c.client.AnswerQuestion(ctx, flags.Arg(0), input)
	if err != nil {
		return err
	}
	return c.print(event)
}
