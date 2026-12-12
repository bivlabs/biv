package activation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"syscall"
	"time"
)

func FetchSetupDeps(ctx context.Context, registration Registration) (map[string]string, error) {
	states, err := runDeps(ctx, registration, "fetch", "--json")
	if states == nil {
		return nil, err
	}
	for _, name := range []string{"browser", "bun", "uv"} {
		switch states[name] {
		case "ready", "unavailable", "unchecked":
		default:
			return nil, errors.New("incomplete dependency report")
		}
	}
	return states, err
}

func CheckSetupDeps(ctx context.Context, registration Registration) (map[string]string, error) {
	states, err := runDeps(ctx, registration, "fetch", "--json", "--check")
	if states == nil {
		return nil, err
	}
	for _, name := range []string{"browser", "bun", "uv"} {
		switch states[name] {
		case "ready", "missing", "unavailable":
		default:
			return nil, errors.New("incomplete dependency report")
		}
	}
	return states, err
}

func runDeps(ctx context.Context, registration Registration, args ...string) (map[string]string, error) {
	return runCore(ctx, registration, append([]string{"deps"}, args...)...)
}

const coreStopWait = 30 * time.Second

func runCore(ctx context.Context, registration Registration, args ...string) (map[string]string, error) {
	return runCoreStopping(ctx, registration, coreStopWait, args...)
}

func runCoreStopping(ctx context.Context, registration Registration, stop time.Duration, args ...string) (map[string]string, error) {
	if err := verifyExecutable(registration); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, registration.Executable, append([]string{"--data-dir", registration.Directory}, args...)...)
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = stop
	var out, stderr preparationOutput
	cmd.Stdout, cmd.Stderr = &out, &stderr
	err := cmd.Run()
	var states map[string]string
	if out.exceeded || json.Unmarshal(out.Bytes(), &states) != nil {
		return nil, errors.Join(err, errors.New("unreadable dependency report"))
	}
	if err != nil {
		if reason := bivCoreReason(stderr.String()); reason != "" {
			return states, fmt.Errorf("%s: %w", reason, err)
		}
		return states, errors.Join(err, ctx.Err())
	}
	return states, nil
}
