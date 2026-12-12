package server_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/execenv"
	"github.com/bivlabs/biv/core/internal/processes"
	"github.com/bivlabs/biv/core/internal/server"
)

func TestExecutionEnvironmentWireFieldsKeepGrantsAndStartupErrors(t *testing.T) {
	hold := make(chan struct{})
	f := newCapabilityFixture(t, &capabilityBackend{hold: hold})
	defer close(hold)
	var runtime server.RuntimeInfo
	if err := json.Unmarshal(f.call(t, "", "GET", "/v1/capabilities", nil, 200), &runtime); err != nil ||
		!slices.Contains(runtime.Features, server.ExecutionEnvironmentFeature) {
		t.Fatalf("execution environment capability missing: %v %v", runtime.Features, err)
	}
	workspace := canonicalTestWorkspace(t)
	client := f.register(t, workspace, "read", "submit", "control", "exec")
	empty := ""
	input := scopedRequest(workspace, "empty-path")
	input.AllowExec, input.ExecutionPath = true, &empty
	run := f.submit(t, client.Token, input)
	if run.ExecutionPath == nil || *run.ExecutionPath != "" || run.Request.ExecutionPath == nil {
		t.Fatalf("empty path was omitted or replaced: %+v", run)
	}
	var failure struct {
		Error       string               `json:"error"`
		Code        string               `json:"code"`
		LaunchError *execenv.LaunchError `json:"launch_error"`
	}
	data := f.call(t, client.Token, "POST", "/v1/runs/"+string(run.ID)+"/processes",
		processes.Start{RequestID: "missing", Argv: []string{"cloudflared"}, Timeout: 5}, 422)
	if err := json.Unmarshal(data, &failure); err != nil || failure.LaunchError == nil ||
		failure.LaunchError.Code != execenv.NotFound || failure.Code == "auth_required" ||
		!strings.Contains(failure.Error, "this execution search scope") {
		t.Fatalf("startup failure lost its cause: %s %v", data, err)
	}
	var process processes.Record
	if err := json.Unmarshal(f.call(t, client.Token, "POST", "/v1/runs/"+string(run.ID)+"/processes",
		processes.Start{RequestID: "explicit", Argv: []string{"/usr/bin/printenv", "PATH"}, Timeout: 5}, 202), &process); err != nil ||
		process.ExecutionPath == nil || *process.ExecutionPath != "" ||
		process.Owner.ExecutionPath == nil || *process.Owner.ExecutionPath != "" {
		t.Fatalf("managed process did not inherit the run: %+v %v", process, err)
	}
	f.call(t, client.Token, "POST", "/v1/runs/"+string(run.ID)+"/processes",
		map[string]any{"request_id": "override", "argv": []string{"/bin/sh"}, "execution_path": "/bin"}, 400)
	f.call(t, client.Token, "POST", "/v1/runs/"+string(run.ID)+"/processes",
		processes.Start{RequestID: "labelled", Argv: []string{"/usr/bin/true"}, Timeout: 5, Label: "dev server"}, 400)
	input.ExecutionPath = nil
	f.call(t, client.Token, "POST", "/v1/runs", input, 409)
	invalid := "bad\npath"
	f.call(t, client.Token, "POST", "/v1/shell", core.ShellRequest{RequestID: "bad",
		Workspace: workspace, Command: "true", ExecutionPath: &invalid}, 400)
	other := canonicalTestWorkspace(t)
	reader := f.register(t, other, "read", "submit", "control")
	denied := scopedRequest(other, "no-exec")
	denied.ExecutionPath, denied.AllowExec = &empty, true
	f.call(t, reader.Token, "POST", "/v1/runs", denied, 403)
	f.call(t, reader.Token, "POST", "/v1/shell", core.ShellRequest{RequestID: "no-exec",
		Workspace: other, Command: "true", ExecutionPath: &empty}, 403)
}
