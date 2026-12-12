package cli

import (
	"context"
	"errors"

	"github.com/bivlabs/biv/internal/activation"
)

type LoginStartFake struct {
	State                       string
	Statuses, Enables, Disables int
	Directories                 []string
}

func (f *LoginStartFake) loginStartStatus(_ context.Context, reg activation.Registration) (string, error) {
	f.Statuses++
	f.Directories = append(f.Directories, reg.Directory)
	if f.State == "" {
		return "", errors.New("no login-start command")
	}
	return f.State, nil
}

func (f *LoginStartFake) loginStartSet(_ context.Context, reg activation.Registration, on bool) error {
	f.Directories = append(f.Directories, reg.Directory)
	if f.State == "" {
		return errors.New("no login-start command")
	}
	if on {
		f.Enables++
		f.State = "on"
	} else {
		f.Disables++
		f.State = "off"
	}
	return nil
}

func SetupWithLoginStart(ctx context.Context, args []string, streams Streams, defaultData string, fake *LoginStartFake) error {
	paths, err := defaultPaths()
	if err != nil {
		return err
	}
	paths.bivCore = defaultData
	return command{io: streams, loginStart: fake, mac: setupTestPlace("", "ok")}.setup(ctx, args, paths)
}
