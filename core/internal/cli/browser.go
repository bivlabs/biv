package cli

import (
	"context"
	"flag"
	"fmt"
	"path/filepath"

	"github.com/bivlabs/biv/core/internal/browser"
)

func (c command) browser(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errUsage
	}
	manager := browser.New(filepath.Join(c.directory, "browser"))
	switch args[0] {
	case "forget":
		if len(args) != 1 {
			return errUsage
		}
		if err := manager.Forget(); err != nil {
			return err
		}
		_, err := fmt.Fprintln(c.io.Out, "Biv browser profile cleared.")
		return err
	case "status":
		if len(args) != 1 {
			return errUsage
		}
		config, err := manager.Configuration()
		if err != nil {
			return err
		}
		return c.print(config)
	case "configure":
		flags := flag.NewFlagSet("browser configure", flag.ContinueOnError)
		flags.SetOutput(c.io.Err)
		executable := flags.String("executable", "", "absolute dedicated Chromium executable path")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if len(flags.Args()) != 0 {
			return errUsage
		}
		config := browser.Config{Executable: *executable}
		if err := manager.Configure(config); err != nil {
			return err
		}
		return c.print(config)
	case "profile":
		if len(args) < 3 {
			return errUsage
		}
		name := args[2]
		switch args[1] {
		case "create":
			flags := flag.NewFlagSet("browser profile create NAME", flag.ContinueOnError)
			flags.SetOutput(c.io.Err)
			profile := browser.Profile{Name: name}
			flags.Func("origin", "allowed HTTPS origin without a path; repeatable", func(value string) error {
				profile.Origins = append(profile.Origins, value)
				return nil
			})
			if err := flags.Parse(args[3:]); err != nil {
				return err
			}
			if len(flags.Args()) != 0 {
				return errUsage
			}
			if err := manager.CreateProfile(profile); err != nil {
				return err
			}
			return c.print(profile)
		case "login":
			if len(args) != 3 {
				return errUsage
			}
			return manager.Login(ctx, name)
		case "ready":
			if len(args) != 3 {
				return errUsage
			}
			return manager.MarkReady(name)
		}
	}
	return errUsage
}
