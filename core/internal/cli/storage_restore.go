package cli

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"

	"github.com/bivlabs/biv/core/internal/client"
	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/server"
	"github.com/bivlabs/biv/core/internal/storagemigrate"
)

type restoreRun struct {
	s       storageCommand
	archive string
	check   func(storagemigrate.ProfileRestore) (storagemigrate.ProfileManifest, error)
	running func(context.Context) bool
	busy    func(context.Context) (int, error)
	stop    func(context.Context) error
	start   func(context.Context) error
}

type restoreReceipt struct {
	storagemigrate.RestoreResult
	Reason     string `json:"reason,omitempty"`
	Running    bool   `json:"running"`
	ActiveWork int    `json:"active_work,omitempty"`
	Restart    string `json:"restart,omitempty"`
}

var errRestoreRefused = errors.New("restore refused")

func newRestoreRun(s storageCommand, archive string) restoreRun {
	c := s.command
	if token, err := control.ReadOperatorToken(filepath.Join(s.directory, "control")); err == nil {
		c.client = client.NewWithToken(server.Socket(s.directory), token)
	}
	return restoreRun{s: s, archive: archive,
		check: storagemigrate.ProfileRestore.Check,
		running: func(ctx context.Context) bool {
			return c.client.Call(ctx, http.MethodGet, "/v1/health", nil, nil) == nil
		},
		busy: c.activeWork,
		stop: c.replaceRuntime,
		start: func(ctx context.Context) error {
			_, err := c.ensureRuntime(ctx, preparationRequest{Version: 1})
			return err
		},
	}
}

func storageRestore(ctx context.Context, r restoreRun, checkOnly bool) (err error) {
	if r.archive == "" {
		return errUsage
	}
	job := storagemigrate.ProfileRestore{Dir: r.s.directory, Archive: r.archive, Schemas: activeSchemaVersions}
	m, err := r.check(job)
	if err != nil {
		return restoreRefusal(r.s, err)
	}
	receipt := restoreReceipt{Running: r.running(ctx)}
	receipt.Created = m.Created
	if receipt.Running {
		active, busyErr := r.busy(ctx)
		if busyErr != nil {
			return busyErr
		}
		if active > 0 {
			receipt.State, receipt.Reason, receipt.ActiveWork = "refused", "busy", active
			return errors.Join(errRestoreRefused, r.s.print(receipt))
		}
	}
	if checkOnly {
		receipt.State = "ready"
		return r.s.print(receipt)
	}
	if receipt.Running {
		defer func() {
			receipt.Restart = "started"
			if startErr := r.start(context.WithoutCancel(ctx)); startErr != nil {
				receipt.Restart = "failed"
			}
			err = errors.Join(err, r.s.print(receipt))
		}()
		if err = r.stop(ctx); err != nil {
			receipt.State = "failed"
			return err
		}
	}
	release, err := storageLocks(ctx, r.s.directory, false)
	if err != nil {
		receipt.State = "failed"
		return errors.Join(err, restorePrintStopped(r, receipt))
	}
	result, err := job.Run(ctx)
	err = errors.Join(err, release())
	running := receipt.Running
	receipt.RestoreResult = result
	if err != nil {
		receipt.State, receipt.Reason = "failed", restoreReason(err)
		return errors.Join(err, restorePrintStopped(r, receipt))
	}
	if !running {
		return r.s.print(receipt)
	}
	return nil
}

func restorePrintStopped(r restoreRun, receipt restoreReceipt) error {
	if receipt.Running {
		return nil
	}
	return r.s.print(receipt)
}

func restoreRefusal(s storageCommand, err error) error {
	reason := restoreReason(err)
	if reason == "" {
		return err
	}
	return errors.Join(errRestoreRefused, err, s.print(restoreReceipt{RestoreResult: storagemigrate.RestoreResult{State: "refused"}, Reason: reason}))
}

func restoreReason(err error) string {
	switch {
	case errors.Is(err, storagemigrate.ErrBackupNewer):
		return "newer"
	case errors.Is(err, storagemigrate.ErrNoRoom):
		return "no_room"
	case errors.Is(err, storagemigrate.ErrBackupDamaged):
		return "damaged"
	}
	return ""
}
