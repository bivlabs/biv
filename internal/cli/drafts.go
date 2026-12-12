package cli

import (
	"context"
	"crypto/rand"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"

	"github.com/bivlabs/biv/internal/protocol"
)

func (c command) draft(ctx context.Context, args []string) error {
	if len(args) == 0 || (args[0] != "get" && args[0] != "save" && args[0] != "clear") {
		return fmt.Errorf("usage: draft get|save|clear [--workspace PATH] [--session ID] [--revision N] [--text TEXT|--stdin]")
	}
	mode := args[0]
	flags := flag.NewFlagSet("draft "+mode, flag.ContinueOnError)
	workspace := flags.String("workspace", ".", "draft workspace")
	session := flags.String("session", "", "draft session; empty selects the new-session draft")
	var change protocol.DraftChange
	var intent protocol.IntentReference
	var stdin, textSet bool
	if mode != "get" {
		flags.StringVar(&change.RequestID, "request-id", rand.Text(), "idempotency ID; reuse after an uncertain response")
		flags.Uint64Var(&change.ExpectedRevision, "revision", 0, "expected current revision; 0 only for a never-saved scope")
		flags.StringVar(&intent.ID, "intent", "", "select this exact intent together with revision and SHA-256")
		flags.Uint64Var(&intent.Revision, "intent-revision", 0, "selected intent revision")
		flags.StringVar(&intent.SHA256, "intent-sha256", "", "selected intent document SHA-256")
		flags.BoolVar(&change.ClearIntent, "clear-intent", false, "explicitly remove the saved intent selection")
	}
	if mode == "save" {
		flags.StringVar(&change.Text, "text", "", "draft text")
		flags.BoolVar(&stdin, "stdin", false, "read draft text from stdin")
	}
	if err := parse(flags, args[1:], c.io.Err); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	flags.Visit(func(f *flag.Flag) {
		if f.Name == "text" {
			textSet = true
		}
	})
	if flags.NArg() != 0 || stdin && textSet || mode == "save" && !stdin && !textSet {
		return errUsage
	}
	absolute, err := filepath.Abs(*workspace)
	if err != nil {
		return err
	}
	key := protocol.DraftKey{Workspace: absolute, SessionID: *session}
	if mode == "get" {
		record, err := c.client.Draft(ctx, key)
		if err != nil {
			return err
		}
		return c.print(record)
	}
	if stdin {
		data, err := io.ReadAll(io.LimitReader(c.io.In, (1<<20)+1))
		if err != nil {
			return err
		}
		change.Text = string(data)
	}
	change.DraftKey = key
	if intent.ID != "" || intent.Revision != 0 || intent.SHA256 != "" {
		change.Intent = &intent
	}
	if mode == "clear" {
		if err := change.Validate(); err != nil {
			return err
		}
		current, err := c.client.Draft(ctx, key)
		if err != nil {
			return err
		}
		if current.ImagesKnown {
			empty := []protocol.ImageRef{}
			change.Images = &empty
		}
	}
	receipt, err := c.client.SaveDraft(ctx, change)
	if err != nil {
		return err
	}
	return c.print(receipt)
}
