package cli

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"path/filepath"
	"strings"
	"time"

	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/activation"
	"github.com/bivlabs/biv/internal/client"
	"github.com/bivlabs/biv/internal/protocol"
	"github.com/bivlabs/biv/internal/screen"
)

func memoryLearner(reg activation.Registration) screen.MemoryLearner {
	learn := headlessClient(reg)
	return screen.MemoryLearner{Idle: client.MemoryExtractionIdle, Extract: func(ctx context.Context, workspace string, thread p.ThreadID) error {
		_, err := learn.ExtractMemory(ctx, workspace, string(thread))
		return err
	}}
}

func headlessClient(reg activation.Registration) *client.Client {
	socket := filepath.Join(reg.Directory, "core.sock")
	return client.NewWithCapability(func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "unix", socket)
	}, func(context.Context) (string, error) { return activation.ReadCapability(reg.CapabilityFile, socket) })
}

func (c command) memoryExtract(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("memory extract", flag.ContinueOnError)
	session := flags.String("session", "", "session ID (default: the workspace's newest session)")
	workspace := flags.String("workspace", ".", "workspace on the core machine")
	output := flags.String("output", "text", "text (a notice line and one line per decided change) or json")
	if err := parse(flags, args, c.io.Err); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 || *output != "text" && *output != "json" {
		return errUsage
	}
	path, err := filepath.Abs(*workspace)
	if err != nil {
		return err
	}
	if *session == "" {
		if *session, err = c.client.LatestSession(ctx, path); err != nil {
			return err
		}
		if *session == "" {
			return fmt.Errorf("%w: %s has no session to extract", protocol.ErrInvalid, path)
		}
	}
	result, err := c.client.ExtractMemory(ctx, path, *session)
	var ended *client.MemoryExtractionError
	if errors.As(err, &ended) {
		return &RunError{ID: ended.RunID, State: ended.State, Cause: ended.Cause}
	}
	if err != nil {
		return err
	}
	if *output == "json" {
		return c.print(result)
	}
	line := result.Memory.Line()
	switch {
	case result.RunID == "":
		line = "memory: nothing new in session " + result.SessionID
	case line == "":
		line = "memory: no change"
	}
	if _, err := fmt.Fprintln(c.io.Out, line); err != nil {
		return err
	}
	if result.Decision == nil {
		return nil
	}
	for _, item := range result.Decision.Items {
		name := item.Op
		if item.Key != nil {
			name = item.Key.ID
		}
		text := item.Status + " " + name
		if item.Reason != "" {
			text += ": " + item.Reason
			if item.Rule != "" {
				text += " (" + item.Rule + ")"
			}
			if item.Detail != "" {
				text += " " + item.Detail
			}
		}
		if _, err := fmt.Fprintln(c.io.Out, text); err != nil {
			return err
		}
	}
	return nil
}

func (c command) memoryForget(ctx context.Context, op string, args []string) error {
	flags := flag.NewFlagSet("memory "+op, flag.ContinueOnError)
	workspace := flags.String("workspace", ".", "workspace on the core machine")
	if err := parse(flags, args, c.io.Err); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 2 {
		return errUsage
	}
	path, err := filepath.Abs(*workspace)
	if err != nil {
		return err
	}
	key := protocol.MemoryKey{Scope: flags.Arg(0), ID: flags.Arg(1)}
	if key.Scope == "workspace" {
		key.Workspace = path
	}
	if err := key.Validate(); err != nil {
		return err
	}
	if op != protocol.MemoryErase {
		result, err := c.client.ForgetMemory(ctx, key, op == protocol.MemoryRestore)
		if err != nil {
			return err
		}
		return c.print(result)
	}
	scope, err := c.client.EraseScope(ctx, path, []protocol.MemoryKey{key})
	if err != nil {
		return err
	}
	if err := c.print(scope); err != nil {
		return err
	}
	_, err = fmt.Fprintln(c.io.Err, "memory erase: nothing was erased; only the Biv screen confirms a full erasure")
	return err
}

func (c command) memory(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errUsage
	}
	if args[0] == "mode" {
		return c.memoryMode(ctx, args[1:])
	}
	if args[0] == "change" {
		flags := flag.NewFlagSet("memory change", flag.ContinueOnError)
		raw := flags.String("json", "", "complete scoped memory change with request ID and expected revision")
		stdin := flags.Bool("stdin", false, "read change JSON from stdin")
		if err := parse(flags, args[1:], c.io.Err); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil
			}
			return err
		}
		if flags.NArg() != 0 || (*raw == "") == !*stdin {
			return errUsage
		}
		var reader io.Reader = strings.NewReader(*raw)
		if *stdin {
			reader = c.io.In
		}
		data, err := io.ReadAll(io.LimitReader(reader, (128<<10)+1))
		if err != nil || len(data) > 128<<10 {
			return errors.Join(protocol.ErrInvalid, err)
		}
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.DisallowUnknownFields()
		var change protocol.MemoryChange
		if err := decoder.Decode(&change); err != nil {
			return err
		}
		if err := decoder.Decode(new(json.RawMessage)); !errors.Is(err, io.EOF) {
			return protocol.ErrInvalid
		}
		entry, err := c.client.ChangeMemory(ctx, change)
		if err != nil {
			return err
		}
		return c.print(entry)
	}
	if args[0] == "extract" {
		return c.memoryExtract(ctx, args[1:])
	}
	if args[0] == protocol.MemoryForget || args[0] == protocol.MemoryRestore || args[0] == protocol.MemoryErase {
		return c.memoryForget(ctx, args[0], args[1:])
	}
	if args[0] != "list" && args[0] != "get" && args[0] != "history" && args[0] != "source" {
		return errUsage
	}
	flags := flag.NewFlagSet("memory "+args[0], flag.ContinueOnError)
	scope := flags.String("scope", "workspace", "user, workspace, or all for list")
	workspace := flags.String("workspace", ".", "workspace on the core machine")
	query := flags.String("query", "", "case-insensitive search text")
	related := flags.Bool("related", false, "bounded related recall with eligible short profile entries")
	inactive := flags.Bool("include-inactive", false, "include expired, unresolved or unavailable-source notes for inspection")
	retracted := flags.Bool("include-retracted", false, "include retained tombstones")
	revision := flags.Uint64("revision", 0, "exact note revision for source; zero selects and pins current")
	index := flags.Int("index", 0, "zero-based original source index")
	if err := parse(flags, args[1:], c.io.Err); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	path := ""
	if *scope != "user" {
		var err error
		path, err = filepath.Abs(*workspace)
		if err != nil {
			return err
		}
	}
	if args[0] == "list" {
		if flags.NArg() != 0 || *revision != 0 || *index != 0 {
			return errUsage
		}
		snapshot, err := c.client.Memory(ctx, protocol.MemoryQuery{Scope: *scope, Workspace: path, Text: *query,
			IncludeInactive: *inactive, IncludeRetracted: *retracted, Related: *related})
		if err != nil {
			return err
		}
		return c.print(snapshot)
	}
	if flags.NArg() != 1 || *query != "" || *related || *inactive || *retracted || args[0] != "source" && (*revision != 0 || *index != 0) {
		return errUsage
	}
	key := protocol.MemoryKey{Scope: *scope, Workspace: path, ID: flags.Arg(0)}
	switch args[0] {
	case "get":
		entry, err := c.client.MemoryNote(ctx, key)
		if err != nil {
			return err
		}
		return c.print(entry)
	case "history":
		history, err := c.client.MemoryHistory(ctx, key)
		if err != nil {
			return err
		}
		return c.print(history)
	case "source":
		source, err := c.client.MemorySource(ctx, key, *revision, *index)
		if err != nil {
			return err
		}
		return c.print(source)
	default:
		return errUsage
	}
}

func (c command) memoryMode(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("memory mode", flag.ContinueOnError)
	workspace := flags.String("workspace", ".", "workspace on the core machine")
	session := flags.String("session", "", "conversation session ID")
	requestID := flags.String("request-id", "", "reuse with --expected-revision to resolve an uncertain change")
	revision := flags.Uint64("expected-revision", 0, "revision from the original uncertain change")
	if err := parse(flags, args, c.io.Err); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	revisionSet := false
	flags.Visit(func(f *flag.Flag) {
		if f.Name == "expected-revision" {
			revisionSet = true
		}
	})
	if *session == "" || flags.NArg() > 1 || (*requestID != "") != revisionSet ||
		flags.NArg() == 0 && *requestID != "" {
		return errUsage
	}
	path, err := filepath.Abs(*workspace)
	if err != nil {
		return err
	}
	mode := protocol.MemoryMode(flags.Arg(0))
	if flags.NArg() == 1 && !mode.Valid() {
		return fmt.Errorf("%w: memory mode must be on, recall-only or off", protocol.ErrInvalid)
	}
	var control protocol.MemoryControl
	if !revisionSet {
		control, err = c.client.MemoryControls(ctx, path, *session)
		if err != nil {
			return err
		}
		*revision = control.Revision
	}
	if flags.NArg() == 1 {
		if *requestID == "" {
			*requestID = rand.Text()
		}
		control, err = c.client.ChangeMemoryControls(ctx, protocol.MemoryControlChange{
			Workspace: path, SessionID: *session, Mode: mode, RequestID: *requestID, ExpectedRevision: *revision,
		})
		if err != nil {
			return fmt.Errorf("memory change not confirmed; resolve the same request with --request-id %s --expected-revision %d and the same workspace, session and mode: %w", *requestID, *revision, err)
		}
		if _, err := fmt.Fprintf(c.io.Out, "Recorded memory change: %s.\n", control.Mode); err != nil {
			return err
		}
		control, err = c.client.MemoryControls(ctx, path, *session)
		if err != nil {
			return fmt.Errorf("memory change recorded; current mode could not be read: %w", err)
		}
	}
	_, err = fmt.Fprintf(c.io.Out, "Memory %s · recall scope %s. Existing records are kept; context already sent to a model cannot be withdrawn.\n", control.Mode, control.MemoryScope)
	return err
}
