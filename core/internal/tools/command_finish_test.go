package tools

import (
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
)

func TestIncompletePipeDrainKeepsBytesWithoutClaimingCompleteOutput(t *testing.T) {
	cmd := exec.Command("/usr/bin/true")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	receipt := finishReceipt(CommandReceipt{}, cmd, nil, exec.ErrWaitDelay, []byte("retained"), false, 0)
	if receipt.ExitCode == nil || *receipt.ExitCode != 0 || string(receipt.Output) != "retained" ||
		receipt.OutputState != CommandOutputUnavailable {
		t.Fatalf("incomplete pipe drain became complete: %+v", receipt)
	}
}

func TestStartedReceiptHasNoInventedFinishTime(t *testing.T) {
	raw, err := json.Marshal(CommandReceipt{Outcome: CommandOutcomeStarted})
	if err != nil || strings.Contains(string(raw), "finished_at") {
		t.Fatalf("started command has a finish time: %s %v", raw, err)
	}
}
