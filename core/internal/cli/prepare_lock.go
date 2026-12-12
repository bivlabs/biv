package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"syscall"
	"time"

	"github.com/bivlabs/biv/core/internal/instancelock"
	"github.com/bivlabs/biv/core/internal/server"
)

func preparationLock(ctx context.Context, directory string) (_ *os.File, err error) {
	return takePreparationLock(ctx, directory, true, true)
}

func takePreparationLock(ctx context.Context, directory string, create, wait bool) (_ *os.File, err error) {
	file, err := instancelock.Open(directory, "prepare.lock", create)
	if err != nil {
		return nil, fmt.Errorf("open preparation lock: %w", err)
	}
	owned := false
	defer func() {
		if !owned {
			err = errors.Join(err, file.Close())
		}
	}()
	tick := time.NewTicker(25 * time.Millisecond)
	defer tick.Stop()
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			owned = true
			return file, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EAGAIN) {
			return nil, fmt.Errorf("acquire preparation lock: %w", err)
		}
		if !wait {
			return nil, fmt.Errorf("prepare.lock held by another preparation: %w", err)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-tick.C:
		}
	}
}

func storageLocks(ctx context.Context, directory string, readOnly bool) (func() error, error) {
	var held []*os.File
	closeAll := func() error {
		var err error
		for i := len(held) - 1; i >= 0; i-- {
			err = errors.Join(err, held[i].Close())
		}
		return err
	}
	if readOnly {
		guard, err := instancelock.Guard(directory, syscall.LOCK_EX)
		if err != nil {
			return nil, fmt.Errorf("profile lock unavailable: %w", err)
		}
		held = append(held, guard)
	}
	f, err := takePreparationLock(ctx, directory, !readOnly, false)
	if err == nil {
		held = append(held, f)
	} else if !readOnly || !errors.Is(err, os.ErrNotExist) {
		return nil, errors.Join(err, closeAll())
	}
	if !readOnly {
		release, err := server.LockInstance(directory)
		if err != nil {
			return nil, errors.Join(err, closeAll())
		}
		return func() error { return errors.Join(release(), closeAll()) }, nil
	}
	f, err = instancelock.Open(directory, "core.lock", false)
	if errors.Is(err, os.ErrNotExist) {
		return closeAll, nil
	}
	if err == nil {
		held = append(held, f)
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	}
	if err != nil {
		return nil, errors.Join(fmt.Errorf("cannot acquire core.lock; engine may be running: %w", err), closeAll())
	}
	return closeAll, nil
}

func runtimeLockHeld(directory string) (_ bool, err error) {
	file, err := instancelock.Open(directory, "core.lock", false)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	err = syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
		return true, nil
	}
	return false, err
}
