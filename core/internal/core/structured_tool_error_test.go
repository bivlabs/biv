package core_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
)

func TestFailedCommandDeliversParsableOutputReferenceToTheModel(t *testing.T) {
	input := request(t)
	input.Mode, input.AllowExec, input.MaxTurns = "work", true, 3
	output := append(bytes.Repeat([]byte{0, '\n', 'x'}, 54000), []byte("FINAL_FAILURE_TOKEN\n")...)
	if err := os.WriteFile(filepath.Join(input.Workspace, "output.bin"), output, 0600); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	engine := budgetEngine(t, backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		switch calls.Add(1) {
		case 1:
			return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "command", Name: "run_command",
				Arguments: json.RawMessage(`{"argv":["/bin/sh","-c","cat output.bin; exit 7"]}`)}}}, nil
		case 2:
			last := in.Messages[len(in.Messages)-1]
			var result struct {
				Exit  int                    `json:"exit_code"`
				Error string                 `json:"tool_error"`
				Ref   tools.CommandOutputRef `json:"output_ref"`
			}
			if !last.IsError || json.Unmarshal([]byte(last.Content), &result) != nil || result.Exit != 7 ||
				!strings.Contains(result.Error, "status 7") || result.Ref.Sequence == 0 ||
				result.Ref.TotalBytes != int64(len(output)) || result.Ref.SHA256 != fmt.Sprintf("%x", sha256.Sum256(output)) {
				return provider.Turn{}, fmt.Errorf("failed command lost valid JSON or its original output reference")
			}
			args, err := json.Marshal(map[string]any{"source": "current", "sequence": result.Ref.Sequence,
				"sha256": result.Ref.SHA256, "offset_bytes": len(output) - 128, "limit_bytes": 128})
			return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "tail", Name: "read_command_output", Arguments: args}}}, err
		case 3:
			last := in.Messages[len(in.Messages)-1]
			var result struct {
				Data []byte `json:"data_base64"`
				EOF  bool   `json:"eof"`
			}
			if last.IsError || json.Unmarshal([]byte(last.Content), &result) != nil || !result.EOF ||
				!bytes.Equal(result.Data, output[len(output)-128:]) {
				return provider.Turn{}, fmt.Errorf("failed-command tail was not recovered")
			}
			return provider.Turn{Text: "The failed command output was inspected."}, nil
		default:
			return provider.Turn{}, fmt.Errorf("command unexpectedly replayed")
		}
	}})
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, run.ID); final.State != core.Completed {
		t.Fatalf("structured recovery stopped: %s %s", final.State, final.Error)
	}
	starts := 0
	for _, event := range runEvents(t, engine, run.ID) {
		if event.Kind == "tool_started" && event.ToolCall.Name == "run_command" {
			starts++
		}
	}
	if starts != 1 {
		t.Fatalf("output recovery ran the command %d times", starts)
	}
}
