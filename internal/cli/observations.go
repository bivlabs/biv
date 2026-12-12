package cli

import (
	"context"
	"flag"
	"os"
	"path/filepath"
)

func (c command) observations(ctx context.Context, kind string, args []string) error {
	flags := flag.NewFlagSet(kind, flag.ContinueOnError)
	workspace := flags.String("workspace", "", "absolute workspace on the selected core's machine")
	all := flags.Bool("all", false, "aggregate all retained core workspaces (usage only)")
	days := flags.Int("days", 0, "the last N local days of the core, today included: 1 to 35, default 14 (usage only)")
	if err := parse(flags, args, c.io.Err); err != nil {
		return err
	}
	daysSet := false
	flags.Visit(func(f *flag.Flag) { daysSet = daysSet || f.Name == "days" })
	if flags.NArg() != 0 || *all && (kind != "usage" || *workspace != "") ||
		daysSet && (kind != "usage" || *days < 1 || *days > 35) {
		return errUsage
	}
	if !*all {
		if *workspace == "" {
			var err error
			*workspace, err = os.Getwd()
			if err != nil {
				return err
			}
		}
		if !filepath.IsAbs(*workspace) {
			return errUsage
		}
	}
	if kind == "usage" {
		report, err := c.client.Usage(ctx, *workspace, *days)
		if err != nil {
			return err
		}
		return c.print(report)
	}
	report, err := c.client.Resources(ctx, *workspace)
	if err != nil {
		return err
	}
	return c.print(report)
}
