package cli

import (
	"context"
	"encoding/json"
	"errors"
	"os"

	"github.com/bivlabs/biv/internal/computerhost"
)

type computerFake struct {
	placement  string
	coreBeside *bool
}

func (computerFake) Start(computerhost.Spec) (computerhost.Process, error) {
	return nil, errors.New("computerFake starts no program")
}

func (f computerFake) Output(context.Context, string, ...string) ([]byte, error) {
	if f.placement == "" {
		return nil, errors.New("computerFake: no answer")
	}
	return json.Marshal(computerhost.Where{Placement: f.placement, CoreBeside: f.coreBeside})
}

func setupTestPlace(program, placement string) *setupMacPlace {
	mac := &setupMacPlace{program: program, starter: computerFake{placement: placement}}
	if program == "" {
		mac.program, _ = os.Executable()
		mac.anyCore = true
	}
	return mac
}

func RunSetup(ctx context.Context, args []string, streams Streams) error {
	return RunSetupWithComputer(ctx, args, streams, "", "ok")
}

func RunSetupWithComputer(ctx context.Context, args []string, streams Streams, program, placement string) error {
	if len(args) == 0 || args[0] != "setup" {
		return errUsage
	}
	paths, err := defaultPaths()
	if err != nil {
		return err
	}
	return command{io: streams, mac: setupTestPlace(program, placement)}.setup(ctx, args[1:], paths)
}
