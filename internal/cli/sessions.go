package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"path/filepath"

	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/protocol"
	"github.com/bivlabs/biv/internal/screen/conn"
)

func (c command) sessions(ctx context.Context, args []string) error {
	if len(args) == 0 || args[0] != "labels" && args[0] != "label" {
		return errUsage
	}
	flags := flag.NewFlagSet("sessions "+args[0], flag.ContinueOnError)
	workspace := flags.String("workspace", ".", "workspace on the core machine")
	var input protocol.SessionLabelChange
	if args[0] == "label" {
		flags.StringVar(&input.SessionID, "session", "", "existing top-level session")
		flags.StringVar(&input.RequestID, "request-id", "", "stable mutation ID; retry the same body")
		flags.Uint64Var(&input.ExpectedRevision, "revision", 0, "observed label revision; zero means never labelled")
		flags.StringVar(&input.Label, "text", "", "single-line label; empty clears it")
	}
	if err := parse(flags, args[1:], c.io.Err); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 {
		return errUsage
	}
	absolute, err := filepath.Abs(*workspace)
	if err != nil {
		return err
	}
	if args[0] == "labels" {
		labels, err := c.client.SessionLabels(ctx, absolute)
		if err != nil {
			return err
		}
		return c.print(labels)
	}
	input.Workspace = absolute
	event, err := c.client.ChangeSessionLabel(ctx, input)
	if err != nil {
		return err
	}
	return c.print(event)
}

func sessionsList(ctx context.Context, s Streams, args []string, socket, capability, registration string) error {
	flags := flag.NewFlagSet("sessions list", flag.ContinueOnError)
	workspace := flags.String("workspace", ".", "workspace on the core machine")
	var q p.ThreadListParams
	flags.StringVar(&q.Name, "name", "", "only the runs given exactly this name")
	flags.StringVar(&q.Origin, "came-from", "", "only the runs that came from exactly this")
	if err := parse(flags, args, s.Err); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 {
		return errUsage
	}
	for _, words := range []string{q.Name, q.Origin} {
		if words != "" && !p.ValidRunWords(words) {
			return fmt.Errorf("%w: --name and --came-from are each at most 120 characters on one line, with no space at either end", protocol.ErrInvalid)
		}
	}
	var err error
	if q.Workspace, err = filepath.Abs(*workspace); err != nil {
		return err
	}
	cfg := taskEndpoint(socket)
	if socket == "" {
		if cfg, capability, err = registeredTask(ctx, registration); err != nil {
			return err
		}
	}
	cfg.NoReconnect = true
	client, err := conn.Open(ctx, cfg, capability, p.AttachParams{})
	if err != nil {
		return err
	}
	defer client.Close()
	go func() {
		for range client.Events() {
		}
	}()
	threads := []p.Thread{}
	for {
		page, err := client.ListThreads(ctx, q)
		if err != nil {
			return err
		}
		threads = append(threads, page.Threads...)
		if page.Next == "" {
			break
		}
		q.Cursor = page.Next
	}
	encoder := json.NewEncoder(s.Out)
	encoder.SetEscapeHTML(false)
	return encoder.Encode(threads)
}
