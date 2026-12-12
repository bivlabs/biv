package core_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
)

type nativeEvalTestReport struct {
	ExitCode    int      `json:"exit_code"`
	FailedTests []string `json:"failed_tests"`
	Output      string   `json:"output"`
}

type nativeEvalOutput struct {
	buffer    bytes.Buffer
	truncated bool
}

func (o *nativeEvalOutput) Write(data []byte) (int, error) {
	available := max(0, (1<<20)-o.buffer.Len())
	if len(data) > available {
		o.truncated = true
	}
	_, err := o.buffer.Write(data[:min(len(data), available)])
	return len(data), err
}

func nativeEvalGoTest(ctx context.Context, directory string) (nativeEvalTestReport, error) {
	command := exec.CommandContext(ctx, "go", "test", "-json", "./...")
	command.Dir = directory
	command.Env = nativeEvalEnvironment()
	var stdout, stderr nativeEvalOutput
	command.Stdout, command.Stderr = &stdout, &stderr
	err := command.Run()
	result := nativeEvalTestReport{Output: stdout.buffer.String() + stderr.buffer.String(), FailedTests: []string{}}
	if ctx.Err() != nil {
		return result, ctx.Err()
	}
	if stdout.truncated || stderr.truncated {
		return result, fmt.Errorf("evaluation test output exceeded its 1 MiB bound")
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		result.ExitCode = exit.ExitCode()
	} else if err != nil {
		return result, err
	}
	decoder := json.NewDecoder(bytes.NewReader(stdout.buffer.Bytes()))
	for {
		var event struct {
			Action string `json:"Action"`
			Test   string `json:"Test"`
		}
		if err := decoder.Decode(&event); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return result, fmt.Errorf("decode Go test evidence: %w", err)
		}
		if event.Action == "fail" && event.Test != "" {
			result.FailedTests = append(result.FailedTests, event.Test)
		}
	}
	return result, nil
}

func nativeEvalEnvironment() []string {
	var environment []string
	for _, item := range os.Environ() {
		key, _, _ := strings.Cut(item, "=")
		switch key {
		case "GOWORK", "GOPROXY", "GOTOOLCHAIN", "OPENAI_API_KEY", "ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "BIV_CORE_CHROMIUM":
		default:
			environment = append(environment, item)
		}
	}
	if executable := os.Getenv("BIV_CORE_TEST_CHROMIUM"); executable != "" {
		environment = append(environment, "BIV_CORE_CHROMIUM="+executable)
	}
	return append(environment, "GOWORK=off", "GOPROXY=off", "GOTOOLCHAIN=local")
}
