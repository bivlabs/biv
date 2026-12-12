package cli

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"

	"github.com/bivlabs/biv/core/internal/core"
)

func (c command) task(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errUsage
	}
	flags := flag.NewFlagSet("task "+args[0], flag.ContinueOnError)
	flags.SetOutput(c.io.Err)
	caller := flags.String("run-id", "", "calling parent or team-member run")
	id := flags.String("request-id", rand.Text(), "idempotency identifier")
	prompt := flags.String("prompt", "", "child task text")
	mode := flags.String("mode", "plan", "child mode: plan or work")
	write := flags.Bool("allow-write", false, "request a subset of the parent's write grant")
	exec := flags.Bool("allow-exec", false, "request a subset of the parent's exec grant")
	delegate := flags.Bool("allow-delegate", false, "allow descendants within the same root pool")
	memoryWrite := flags.Bool("allow-memory-write", false, "request a subset of the parent's memory write grant")
	turns := flags.Int("max-turns", 2, "child model/tool turns reserved from the root pool")
	tokens := flags.Int("max-tokens", 256, "child output limit, no greater than the parent's")
	timeout := flags.Int("timeout", 120, "child deadline, bounded by the parent")
	text := flags.String("text", "", "attributed agent-message text")
	stdin := flags.Bool("stdin", false, "read a team request JSON, child prompt or message from stdin")
	if err := flags.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if *caller == "" {
		return errUsage
	}
	rest := flags.Args()
	path := "/v1/runs/" + *caller
	switch args[0] {
	case "spawn":
		if len(rest) != 0 || *stdin && *prompt != "" {
			return errUsage
		}
		if *stdin {
			data, err := io.ReadAll(io.LimitReader(c.io.In, (1<<20)+1))
			if err != nil {
				return err
			}
			*prompt = string(data)
		}
		input := core.TaskRequest{RequestID: *id, Prompt: *prompt, Mode: *mode, AllowWrite: *write,
			AllowExec: *exec, AllowDelegate: *delegate, AllowMemoryWrite: *memoryWrite,
			MaxTurns: *turns, MaxTokens: *tokens, Timeout: *timeout}
		var run core.Run
		if err := c.client.Call(ctx, http.MethodPost, path+"/tasks", input, &run); err != nil {
			return err
		}
		return c.print(run)
	case "team":
		if len(rest) != 0 || !*stdin {
			return errUsage
		}
		var input core.TeamRequest
		decoder := json.NewDecoder(io.LimitReader(c.io.In, (2<<20)+1))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&input); err != nil {
			return err
		}
		if err := decoder.Decode(new(json.RawMessage)); !errors.Is(err, io.EOF) {
			return errUsage
		}
		var receipt core.TeamReceipt
		if err := c.client.Call(ctx, http.MethodPost, path+"/teams", input, &receipt); err != nil {
			return err
		}
		return c.print(receipt)
	case "list":
		if len(rest) != 0 {
			return errUsage
		}
		var list core.TaskList
		if err := c.client.Call(ctx, http.MethodGet, path+"/tasks", nil, &list); err != nil {
			return err
		}
		return c.print(list)
	case "status", "wait", "cancel":
		if len(rest) != 1 {
			return errUsage
		}
		path += "/tasks/" + rest[0]
		if args[0] == "cancel" {
			return c.client.Call(ctx, http.MethodPost, path+"/cancel", nil, nil)
		}
		if args[0] == "wait" {
			path += "?wait=true"
		}
		var result core.TaskResult
		if err := c.client.Call(ctx, http.MethodGet, path, nil, &result); err != nil {
			return err
		}
		if err := c.print(result); err != nil {
			return err
		}
		if args[0] == "wait" && result.Run.State != core.Completed {
			return fmt.Errorf("delegated run %s is %s: %s", result.Run.ID, result.Run.State, result.Run.Error)
		}
		return nil
	case "send":
		if len(rest) > 1 || *stdin && *text != "" {
			return errUsage
		}
		if *stdin {
			data, err := io.ReadAll(io.LimitReader(c.io.In, (60<<10)+1))
			if err != nil {
				return err
			}
			*text = string(data)
		}
		input := core.TaskMessageRequest{RequestID: *id, Text: *text}
		if len(rest) == 1 {
			input.To = core.RunID(rest[0])
		}
		var receipt core.InstructionReceipt
		if err := c.client.Call(ctx, http.MethodPost, path+"/task-messages", input, &receipt); err != nil {
			return err
		}
		return c.print(receipt)
	default:
		return errUsage
	}
}
