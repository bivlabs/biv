package credentials

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"time"

	"github.com/bivlabs/biv/core/internal/provider"
)

type ProbeState string

const (
	ProbeAbsent           ProbeState = "absent"
	ProbeUsable           ProbeState = "usable"
	ProbeMigrationPending ProbeState = "migration_pending"
	ProbeUnavailable      ProbeState = "unavailable"
	ProbeUnreadable       ProbeState = "unreadable"
	ProbeLocked           ProbeState = "locked"
)

type ProbeResult struct {
	State     ProbeState
	ExpiresAt time.Time
}

func (v *Vault) Probe(ctx context.Context, name provider.Name, mode provider.AuthMode) (result ProbeResult) {
	unavailable := ProbeResult{State: ProbeUnavailable}
	file, err := recordName(name, mode)
	if err != nil || ctx.Err() != nil {
		return unavailable
	}
	root, err := v.open(false)
	if errors.Is(err, fs.ErrNotExist) {
		return ProbeResult{State: ProbeAbsent}
	}
	if err != nil {
		return unavailable
	}
	defer func() {
		if root.Close() != nil || ctx.Err() != nil {
			result = unavailable
		}
	}()
	f, err := privateFile(root, file, os.O_RDONLY)
	if errors.Is(err, fs.ErrNotExist) {
		return ProbeResult{State: ProbeAbsent}
	}
	if err != nil {
		return unavailable
	}
	defer func() {
		if f.Close() != nil {
			result = unavailable
		}
	}()
	key, err := readKeyFile(root)
	defer clear(key)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return ProbeResult{State: ProbeMigrationPending}
	case errors.Is(err, fs.ErrPermission):
		return unavailable
	case errors.Is(err, errKeyFile):
		return ProbeResult{State: ProbeUnreadable}
	case err != nil:
		return unavailable
	}
	data, err := io.ReadAll(io.LimitReader(f, maxRecordSize+1))
	if err != nil {
		return unavailable
	}
	if !validEnvelope(data) {
		return ProbeResult{State: ProbeUnreadable}
	}
	c, err := decodeRecord(key, recordBinding(root, file), data)
	if err != nil {
		return ProbeResult{State: ProbeUnreadable}
	}
	return ProbeResult{State: ProbeUsable, ExpiresAt: c.ExpiresAt}
}
