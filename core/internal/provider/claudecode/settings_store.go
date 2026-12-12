package claudecode

import (
	"context"
	"errors"
)

type SettingsStore interface {
	Read(context.Context) (Settings, error)
	Write(context.Context, Settings) error
}

var errUnreadableSetting = errors.New("unreadable Claude Code route setting")
