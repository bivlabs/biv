package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/bivlabs/biv/internal/activation"
	"github.com/bivlabs/biv/internal/client"
	"github.com/bivlabs/biv/internal/protocol"
	"github.com/bivlabs/biv/internal/screen"
)

func packSkills(reg activation.Registration) func(context.Context, string) ([]screen.PackSkill, error) {
	c := headlessClient(reg)
	return func(ctx context.Context, workspace string) ([]screen.PackSkill, error) {
		entries, err := c.Skills(ctx, workspace, "pack")
		if err != nil {
			return nil, err
		}
		var out []screen.PackSkill
		for _, entry := range entries {
			if entry.Available {
				out = append(out, screen.PackSkill{ID: entry.ID, Name: entry.Name})
			}
		}
		return out, nil
	}
}

func (c command) skills(ctx context.Context, args []string) error {
	if len(args) == 1 && (args[0] == "-h" || args[0] == "--help") {
		_, err := fmt.Fprintln(c.io.Out, `Usage: biv [connection flags] skills COMMAND
  list --workspace PATH [--scope all|workspace|user]
  get --workspace PATH --scope workspace|user ID
  check --workspace PATH [--scope all|workspace|user] [--selected scope/id@sha256 ...]
  reload --workspace PATH [--scope all|workspace|user] [--selected scope/id@sha256 ...]
  reload --workspace PATH (--root scope:/absolute/path ... | --clear-roots)
         --expected-revision N --request-id ID

Check and ordinary reload read the fresh catalog using the task capability.
Explicit root replacement requires management delivery and replaces all additional
approved roots for this exact workspace; defaults remain. Roots must already be
canonical absolute paths on the core machine. Scope and selection filters apply
only to reads. No scripts, installs, updates or migrations are executed.
Writes are never retried automatically; retain the same request ID and input
after an uncertain response.`)
		return err
	}
	if len(args) > 0 && (args[0] == "check" || args[0] == "reload") {
		return c.skillCatalog(ctx, args)
	}
	if len(args) == 0 || args[0] != "list" && args[0] != "get" {
		return errUsage
	}
	flags := flag.NewFlagSet("skills "+args[0], flag.ContinueOnError)
	workspace := flags.String("workspace", ".", "workspace whose catalog to read")
	scope := flags.String("scope", "all", "user, workspace, pack or all (list only)")
	if err := parse(flags, args[1:], c.io.Err); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	absolute, err := filepath.Abs(*workspace)
	if err != nil {
		return err
	}
	if args[0] == "list" && flags.NArg() == 0 {
		entries, err := c.client.Skills(ctx, absolute, *scope)
		if err != nil {
			return err
		}
		return c.print(entries)
	}
	if args[0] == "get" && flags.NArg() == 1 {
		document, err := c.client.Skill(ctx, absolute, *scope, flags.Arg(0))
		if err != nil {
			return err
		}
		return c.print(document)
	}
	return errUsage
}

func (c command) skillCatalog(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("skills "+args[0], flag.ContinueOnError)
	workspace := flags.String("workspace", ".", "exact workspace on the core machine")
	scope := flags.String("scope", "all", "read filter: all, workspace, pack or user")
	selected := []protocol.SkillRef{}
	flags.Func("selected", "read check for scope/id@sha256 (repeatable, at most eight)", func(value string) error {
		ref, err := protocol.ParseSkillRef(value)
		if err != nil || len(selected) >= 8 {
			return fmt.Errorf("%w: --selected requires scope/id@sha256, at most eight", protocol.ErrInvalid)
		}
		selected = append(selected, ref)
		return nil
	})
	roots := []protocol.SkillRoot{}
	var clearRoots bool
	var revision, requestID string
	if args[0] == "reload" {
		flags.Func("root", "replace approved roots with scope:/absolute/core/path (repeatable)", func(value string) error {
			scope, path, ok := strings.Cut(value, ":")
			root := protocol.SkillRoot{Scope: scope, Path: path}
			if !ok || root.Validate() != nil || len(roots) >= 8 {
				return fmt.Errorf("%w: --root requires scope:/absolute/canonical/core/path, at most eight", protocol.ErrInvalid)
			}
			roots = append(roots, root)
			return nil
		})
		flags.BoolVar(&clearRoots, "clear-roots", false, "explicitly clear additional approved roots; defaults remain")
		flags.StringVar(&revision, "expected-revision", "", "observed revision; mandatory for explicit root replacement")
		flags.StringVar(&requestID, "request-id", "", "stable request ID; mandatory for explicit root replacement")
	}
	flags.Usage = func() {
		fmt.Fprintf(c.io.Err, "Usage: biv skills %s [flags]\nRead the fresh catalog; only explicit root replacement uses management authority.\n", args[0])
		flags.PrintDefaults()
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
	if err := protocol.ValidateSkillCheck(absolute, *scope, selected); err != nil {
		return err
	}
	supplied := make(map[string]bool)
	flags.Visit(func(value *flag.Flag) { supplied[value.Name] = true })
	mutate := len(roots) > 0 || clearRoots
	if !mutate {
		if supplied["expected-revision"] || supplied["request-id"] {
			return fmt.Errorf("%w: revision and request ID require --root or --clear-roots", protocol.ErrInvalid)
		}
		report, err := c.client.CheckSkills(ctx, absolute, *scope, selected)
		if err != nil {
			return err
		}
		return c.print(report)
	}
	if clearRoots && len(roots) > 0 || supplied["scope"] || supplied["selected"] {
		return fmt.Errorf("%w: --root and --clear-roots are exclusive; read filters cannot accompany root replacement", protocol.ErrInvalid)
	}
	expected, err := strconv.ParseUint(revision, 10, 64)
	if err != nil || !supplied["expected-revision"] || !supplied["request-id"] {
		return fmt.Errorf("%w: root replacement requires --expected-revision N and --request-id ID", protocol.ErrInvalid)
	}
	input := protocol.SkillReloadRequest{Workspace: absolute, RequestID: requestID, ExpectedRevision: expected, ApprovedRoots: roots}
	if err := input.Validate(); err != nil {
		return err
	}
	if c.management == nil {
		return client.ErrManagement
	}
	receipt, err := c.management.ReloadSkills(ctx, input)
	if err != nil {
		var response *client.HTTPError
		if errors.As(err, &response) && response.Status >= http.StatusBadRequest && response.Status < http.StatusInternalServerError ||
			errors.Is(err, protocol.ErrInvalid) || errors.Is(err, client.ErrManagement) {
			return fmt.Errorf("skills reload request %s rejected: %w", requestID, err)
		}
		return fmt.Errorf("skills reload request %s was not confirmed; retain the same request ID and input: %w", requestID, err)
	}
	return c.print(receipt)
}
