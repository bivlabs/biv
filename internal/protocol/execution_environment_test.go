package protocol

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestExecutionPathKeepsOmittedAndEmptyDistinct(t *testing.T) {
	empty := ""
	for _, value := range []*string{nil, &empty} {
		request := Request{ExecutionPath: value}
		body, err := json.Marshal(request)
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(body, &fields); err != nil {
			t.Fatal(err)
		}
		raw, present := fields["execution_path"]
		if present != (value != nil) || present && string(raw) != `""` {
			t.Fatalf("execution path presence changed: %s", body)
		}
	}
	for _, path := range []string{"/caller/bin:/tools/bin", "", strings.Repeat("x", 32<<10)} {
		if err := validateExecutionPath(&path); err != nil {
			t.Errorf("valid path rejected: %v", err)
		}
	}
	for _, path := range []string{"a\x00b", "a\nb", "a\rb", strings.Repeat("x", (32<<10)+1)} {
		request := Request{ExecutionPath: &path}
		shell := ShellRequest{RequestID: "shell", Workspace: "/work", Command: "pwd", ExecutionPath: &path}
		if err := request.Validate(); err == nil || !strings.Contains(err.Error(), "execution_path") {
			t.Errorf("request accepted invalid execution path: %v", err)
		}
		if err := shell.Validate(); err == nil || !strings.Contains(err.Error(), "execution_path") {
			t.Errorf("shell accepted invalid execution path: %v", err)
		}
	}
}

func TestExecutionPathMetadataKeepsOriginalReceipts(t *testing.T) {
	const runBody = `{"id":"run","state":"running","sequence":1,"execution_path":"","native":9007199254740993}`
	var run Run
	if err := json.Unmarshal([]byte(runBody), &run); err != nil || run.ExecutionPath == nil || *run.ExecutionPath != "" {
		t.Fatalf("effective empty run path was lost: %+v %v", run.ExecutionPath, err)
	}
	if body, err := json.Marshal(run); err != nil || string(body) != runBody {
		t.Fatalf("original run changed: %s %v", body, err)
	}
	const processBody = `{"id":"process","state":"running","sequence":1,"owner":{"run_id":"run","session_id":"session","workspace":"/work","execution_path":"/caller/bin"},"request":{"request_id":"start","argv":["tool"],"timeout_seconds":0},"execution_path":"/caller/bin","native":9007199254740993}`
	var process Process
	if err := json.Unmarshal([]byte(processBody), &process); err != nil || process.ExecutionPath == nil ||
		process.Owner.ExecutionPath == nil || *process.ExecutionPath != "/caller/bin" || *process.Owner.ExecutionPath != "/caller/bin" {
		t.Fatalf("process path metadata was lost: %+v %v", process, err)
	}
	if body, err := json.Marshal(process); err != nil || string(body) != processBody {
		t.Fatalf("original process changed: %s %v", body, err)
	}
	for _, path := range []string{"bad\x00path", "bad\npath", strings.Repeat("x", (32<<10)+1)} {
		encoded, err := json.Marshal(path)
		if err != nil {
			t.Fatal(err)
		}
		badRun := strings.Replace(runBody, `"execution_path":""`, `"execution_path":`+string(encoded), 1)
		if err := json.Unmarshal([]byte(badRun), &run); err == nil {
			t.Error("invalid effective run path was accepted")
		}
		const original = `"execution_path":"/caller/bin"`
		replacement := `"execution_path":` + string(encoded)
		badOwner := strings.Replace(processBody, original, replacement, 1)
		at := strings.LastIndex(processBody, original)
		badEffective := processBody[:at] + replacement + processBody[at+len(original):]
		for _, body := range []string{badOwner, badEffective} {
			if err := json.Unmarshal([]byte(body), &process); err == nil {
				t.Error("invalid process execution path was accepted")
			}
		}
	}
}
