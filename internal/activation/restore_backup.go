package activation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"time"
)

type RestoreItem struct {
	Kind           string `json:"kind"`
	Key            string `json:"key"`
	Outcome        string `json:"outcome"`
	OverFresh      bool   `json:"over_fresh,omitempty"`
	ClearedSecrets int    `json:"cleared_secrets,omitempty"`
}

type RestoreReceipt struct {
	State         string                    `json:"state"`
	Reason        string                    `json:"reason,omitempty"`
	Created       string                    `json:"backup_created,omitempty"`
	Generation    string                    `json:"generation,omitempty"`
	Previous      string                    `json:"previous_generation,omitempty"`
	Counts        map[string]map[string]int `json:"counts,omitempty"`
	Items         []RestoreItem             `json:"items,omitempty"`
	RetypeSecrets int                       `json:"retype_secrets"`
	SignedIn      bool                      `json:"signed_in"`
	Running       bool                      `json:"running"`
	ActiveWork    int                       `json:"active_work,omitempty"`
	Restart       string                    `json:"restart,omitempty"`
}

const restoreFinish = 2 * time.Minute

func RestoreBackup(ctx context.Context, registration Registration, file string, check bool) (RestoreReceipt, error) {
	var receipt RestoreReceipt
	if err := verifyExecutable(registration); err != nil {
		return receipt, err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	args := []string{"--data-dir", registration.Directory, "storage", "restore", "--from", file}
	if check {
		args = append(args, "--check")
	}
	cmd := exec.CommandContext(ctx, registration.Executable, args...)
	cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	cmd.WaitDelay = restoreFinish
	out, stderr := preparationOutput{limit: 16 << 20}, preparationOutput{}
	cmd.Stdout, cmd.Stderr = &out, &stderr
	err := cmd.Run()
	if out.exceeded || json.Unmarshal(out.Bytes(), &receipt) != nil || receipt.State == "" {
		return receipt, errors.Join(err, ctx.Err(), errors.New("unreadable restore report"))
	}
	if err != nil {
		if reason := bivCoreReason(stderr.String()); reason != "" {
			return receipt, fmt.Errorf("%s: %w", reason, err)
		}
		return receipt, errors.Join(err, ctx.Err())
	}
	return receipt, nil
}
