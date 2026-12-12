package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"github.com/bivlabs/biv/internal/activation"
)

const loginStartMarker = "login-start"

type loginStartService interface {
	loginStartStatus(ctx context.Context, reg activation.Registration) (string, error)
	loginStartSet(ctx context.Context, reg activation.Registration, on bool) error
}

type loginStartEngine struct{}

func (loginStartEngine) loginStartStatus(ctx context.Context, reg activation.Registration) (string, error) {
	return activation.LoginStart(ctx, reg, "status")
}

func (loginStartEngine) loginStartSet(ctx context.Context, reg activation.Registration, on bool) error {
	action := "off"
	if on {
		action = "on"
	}
	_, err := activation.LoginStart(ctx, reg, action)
	return err
}

func loginStartSetup(ctx context.Context, talk *setupTalk, service loginStartService, paths localPaths, reg activation.Registration,
	choice string, report setupReceipt) {
	if reg.Directory != paths.bivCore {
		return
	}
	if service == nil {
		service = loginStartEngine{}
	}
	state, err := loginStartApply(ctx, service, filepath.Join(paths.config, loginStartMarker), reg, choice)
	switch {
	case err != nil:
		state = "unavailable"
		report.Details["login_start_error"] = err.Error()
	case state == "enabled":
		state = "on"
		_ = talkTell(talk, setupLoginStartOn)
	case choice == "off":
		_ = talkTell(talk, setupLoginStartOff)
	}
	report.Details["login_start"] = state
}

func loginStartApply(ctx context.Context, service loginStartService, marker string, reg activation.Registration, choice string) (string, error) {
	switch choice {
	case "off":
		if err := os.WriteFile(marker, []byte("off\n"), 0o600); err != nil {
			return "", err
		}
		return "off", service.loginStartSet(ctx, reg, false)
	case "on":
		if err := os.Remove(marker); err != nil && !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
	default:
		if _, err := os.Lstat(marker); err == nil {
			return "off", nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
	}
	state, err := service.loginStartStatus(ctx, reg)
	if err != nil || state == "on" {
		return state, err
	}
	return "enabled", service.loginStartSet(ctx, reg, true)
}
