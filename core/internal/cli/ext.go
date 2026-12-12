package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"github.com/bivlabs/biv/core/internal/credentials"
	"github.com/bivlabs/biv/core/internal/ext/extbind"
	"github.com/bivlabs/biv/core/internal/ext/extport"
	"github.com/bivlabs/biv/core/internal/ext/trust"
	"github.com/bivlabs/biv/core/internal/storagemigrate"
	"github.com/bivlabs/biv/core/protocol"
)

func (c command) ext(ctx context.Context, args []string) (err error) {
	if !(len(args) == 1 && args[0] == "list" || len(args) == 2 && (args[0] == "enable" || args[0] == "disable")) {
		return errUsage
	}
	lock, err := preparationLock(ctx, c.directory)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, lock.Close()) }()
	p, present, err := storagemigrate.ReadPointer(c.directory)
	if err != nil {
		return err
	}
	if !present {
		return errors.New("start the runtime once to initialize extension storage")
	}
	db, err := openActiveDB(ctx, filepath.Join(c.directory, "storage", p.Generation, "state.sqlite"))
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	b, err := openExtensions(ctx, db, c.directory, credentials.New(filepath.Join(c.directory, "credentials")))
	if err != nil {
		return err
	}
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	scope := extport.Scope{DataDir: c.directory, Workspace: cwd, Notice: func(_ protocol.ExtensionNotice, text string) error {
		_, err := fmt.Fprintln(c.io.Err, text)
		return err
	}}
	items, err := b.AdminItems(ctx, scope)
	if err != nil {
		return err
	}
	if args[0] == "list" {
		if len(items) == 0 {
			_, err := fmt.Fprintln(c.io.Out, "No extensions configured.")
			return err
		}
		for _, item := range items {
			state := "undecided"
			switch item.State {
			case trust.Allowed:
				state = "on"
			case trust.Declined:
				state = "off"
			}
			if _, err := fmt.Fprintf(c.io.Out, "%s\t%s\t%s\t%q\n", state, item.Origin, item.Kind, item.ID); err != nil {
				return err
			}
		}
		return nil
	}
	for _, item := range items {
		if item.ID != args[1] {
			continue
		}
		d := trust.Declined
		if args[0] == "enable" {
			if item.Requires != "" {
				return fmt.Errorf("enable %q first", item.Requires)
			}
			if err := explainExtension(c.io.Out, item); err != nil {
				return err
			}
			d = trust.Allowed
		}
		if err := b.SetAdminDecision(ctx, scope, item, d); err != nil {
			return err
		}
		if d == trust.Allowed {
			if _, err := fmt.Fprintf(c.io.Out, "Enabled %q.\n", item.ID); err != nil {
				return err
			}
			ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
			defer cancel()
			if err := b.FirstRemoteListing(ctx, scope, item); err != nil {
				return fmt.Errorf("%q is enabled, but its first tool listing failed", item.ID)
			}
			return nil
		}
		_, err = fmt.Fprintf(c.io.Out, "Disabled %q.\n", item.ID)
		return err
	}
	return fmt.Errorf("no configured extension with ID %q", args[1])
}

func explainExtension(w io.Writer, item extbind.AdminItem) error {
	for _, h := range item.Hooks {
		if _, err := fmt.Fprintf(w, "Runs on %s: %q\n", h.Event, h.Command); err != nil {
			return err
		}
	}
	if len(item.Hooks) > 0 && item.Kind != trust.KindPlugin {
		if _, err := fmt.Fprintln(w, "These hooks can skip confirmations."); err != nil {
			return err
		}
	}
	for _, s := range item.Servers {
		cfg := s.Config
		if cfg.Transport == "stdio" {
			if _, err := fmt.Fprintf(w, "Starts %q: %q\n", cfg.Name, append([]string{cfg.Command}, cfg.Args...)); err != nil {
				return err
			}
		} else {
			u, err := url.Parse(cfg.URL)
			if err != nil {
				return err
			}
			if _, err := fmt.Fprintf(w, "Connects to %q for %q.\n", u.Host, cfg.Name); err != nil {
				return err
			}
		}
	}
	if len(item.Servers)+len(item.Hooks) == 0 {
		_, err := fmt.Fprintln(w, "Provides skills; runs no program.")
		return err
	}
	return nil
}
