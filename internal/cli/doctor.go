package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/bivlabs/biv/internal/client"
	"github.com/bivlabs/biv/internal/protocol"
)

var errDoctorChecks = errors.New("doctor found error checks; see the diagnostic report")

func (c command) doctor(ctx context.Context, args []string, config client.DoctorConfig) error {
	flags := flag.NewFlagSet("doctor", flag.ContinueOnError)
	jsonOutput := flags.Bool("json", false, "emit the complete safe structured report")
	workspace := flags.String("workspace", config.Workspace, "exact absolute workspace on the core machine; skips local filesystem inspection")
	featureList := flags.String("features", "", "auth (default), skills, lsp, browser, all, none, or comma-separated unique names")
	if err := parse(flags, args, c.io.Err); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 {
		return errUsage
	}
	features, err := protocol.ParseDiagnosticFeatures(*featureList)
	if err != nil {
		return err
	}
	flags.Visit(func(value *flag.Flag) {
		if value.Name == "workspace" {
			config.RemoteWorkspace = true
		}
	})
	config.Workspace = *workspace
	if config.Workspace == "" && !config.RemoteWorkspace {
		config.Workspace, err = os.Getwd()
		if err != nil {
			return errors.New("cannot locate the local workspace; select an exact absolute workspace with --workspace")
		}
	}
	if path, err := findBivCore(""); err == nil {
		config.BivCore = path
	}
	report, err := client.Doctor(ctx, config, features)
	if err != nil {
		return err
	}
	if *jsonOutput {
		if err := c.print(report); err != nil {
			return err
		}
	} else {
		for _, line := range protocol.DoctorOverview(report) {
			if _, err := fmt.Fprintln(c.io.Out, line); err != nil {
				return err
			}
		}
		if _, err := fmt.Fprintf(c.io.Out, "Biv %s\nWorkspace: %s\nObserved: %s\nFeatures: %v\n",
			report.ClientVersion, report.Workspace, report.ObservedAt.Format(time.RFC3339Nano), report.SelectedFeatures); err != nil {
			return err
		}
		coreTime := "not checked"
		if report.CoreObservedAt != nil {
			coreTime = report.CoreObservedAt.Format(time.RFC3339Nano)
		}
		if _, err := fmt.Fprintf(c.io.Out, "Core observed: %s\n", coreTime); err != nil {
			return err
		}
		for _, check := range report.Checks {
			observed, err := json.Marshal(check.Observed)
			if err != nil {
				return err
			}
			if _, err := fmt.Fprintf(c.io.Out, "\n%s %s\n  Observed: %s\n  Reason: %s\n  Remedy: %s\n",
				check.Status, check.ID, observed, check.Reason, check.Remedy); err != nil {
				return err
			}
		}
	}
	for _, check := range report.Checks {
		if check.Status == "error" {
			return errDoctorChecks
		}
	}
	return nil
}
