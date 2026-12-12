package loginstart

import (
	"context"
	"errors"
)

const Label = "dev.biv.core"

const LogName = "login-start.log"

var ErrUnsupported = errors.New("starting at login is not supported on this system")

type State string

const (
	On    State = "on"
	Off   State = "off"
	Stale State = "stale"
)

type Job struct {
	Executable string
	Directory  string
}

type Registrar interface {
	State(ctx context.Context, job Job) (State, error)
	Install(ctx context.Context, job Job) (changed bool, err error)
	Remove(ctx context.Context) (changed bool, err error)
}
