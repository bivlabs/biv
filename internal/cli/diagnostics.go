package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/activation"
	"github.com/bivlabs/biv/internal/protocol"
	"github.com/bivlabs/biv/internal/screen/conn"
)

func (c command) diagnostics(ctx context.Context, args []string, endpoint func(context.Context) (conn.Config, string, error)) error {
	flags := flag.NewFlagSet("diagnostics", flag.ContinueOnError)
	out := flags.String("out", "", "folder to save the bundle in (default: the folder /export saves to)")
	jsonOutput := flags.Bool("json", false, "print the saved bundle as one JSON value and nothing else")
	turn, err := parseRun(flags, args, c)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if err := protocol.ValidateID(turn); err != nil {
		return err
	}
	folder := *out
	if folder == "" {
		cwd, err := os.Getwd()
		if err != nil {
			return fmt.Errorf("locate workspace: %w", err)
		}
		if folder, _, err = defaultWorkspace(cwd); err != nil {
			return err
		}
	}
	cfg, file, err := endpoint(ctx)
	if err != nil {
		return err
	}
	d, err := conn.OpenDiagnostics(ctx, cfg, file)
	if err != nil {
		return openFault(err, cfg.Socket)
	}
	defer d.Close()
	bundle, err := d.Read(ctx, p.TurnID(turn))
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(bundle, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(folder, "biv-diagnostics-"+turn+"-*.json")
	if err != nil {
		return err
	}
	if _, err := f.Write(append(data, '\n')); err != nil {
		return errors.Join(err, f.Close(), os.Remove(f.Name()))
	}
	if err := f.Close(); err != nil {
		return errors.Join(err, os.Remove(f.Name()))
	}
	if *jsonOutput {
		return c.print(bundle)
	}
	_, err = fmt.Fprintf(c.io.Out, "Saved %s (%d secrets and %d home folder paths masked). Biv sent it nowhere.\n",
		f.Name(), bundle.Masked.Secrets, bundle.Masked.HomePaths)
	return err
}

func diagnosticsEndpoint(ctx context.Context, registration, socket, managementFile string, explicit bool) (conn.Config, string, error) {
	if explicit {
		if managementFile == "" {
			return conn.Config{}, "", errUsage
		}
		return taskEndpoint(socket), managementFile, nil
	}
	reg, err := activation.ReadRegistration(registration)
	if err != nil {
		return conn.Config{}, "", registrationFault(err, registration)
	}
	if reg == nil || reg.RPCManagementCapabilityFile == "" {
		return conn.Config{}, "", activation.ErrNotSetUp
	}
	if err := activation.Prepare(ctx, *reg); err != nil {
		return conn.Config{}, "", err
	}
	return taskEndpoint(filepath.Join(reg.Directory, "core-rpc.sock")), reg.RPCManagementCapabilityFile, nil
}
