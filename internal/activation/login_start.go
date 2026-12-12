package activation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"time"
)

func LoginStart(ctx context.Context, registration Registration, action string) (string, error) {
	if err := verifyExecutable(registration); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, registration.Executable, "--data-dir", registration.Directory, "login-start", action, "--json")
	var out, stderr preparationOutput
	cmd.Stdout, cmd.Stderr = &out, &stderr
	if err := cmd.Run(); err != nil {
		if reason := bivCoreReason(stderr.String()); reason != "" {
			return "", fmt.Errorf("%s: %w", reason, err)
		}
		return "", errors.Join(err, ctx.Err())
	}
	var report struct {
		State string `json:"state"`
	}
	if out.exceeded || json.Unmarshal(out.Bytes(), &report) != nil {
		return "", errors.New("unreadable login start report")
	}
	switch report.State {
	case "on", "off", "stale":
		return report.State, nil
	}
	return "", errors.New("unknown login start state")
}
