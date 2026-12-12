package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/cli"
	"github.com/bivlabs/biv/core/internal/client"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/server"
)

func TestRecoveryCommandIsReadOnlyAndRequiresOperator(t *testing.T) {
	h := newHarness(t, func(http.ResponseWriter, *http.Request) {
		t.Error("recovery diagnostic called a provider")
	})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	data, err := h.run(ctx, "recovery")
	if err != nil {
		t.Fatal(err)
	}
	var report server.RecoveryReport
	if err := json.Unmarshal(data, &report); err != nil || report.Problems == nil || len(report.Problems) != 0 {
		t.Fatalf("empty recovery report: %s, %v", data, err)
	}
	var anonymous server.RecoveryReport
	if err := client.New(server.Socket(h.directory)).Call(ctx, http.MethodGet, "/v1/recovery", nil, &anonymous); err == nil {
		t.Fatalf("a client without the operator key obtained operator diagnostics: %+v", anonymous)
	}
	if _, err := h.run(ctx, "recovery", "repair"); err == nil {
		t.Fatal("diagnostic accepted an implicit repair operation")
	}
}

func TestPreparationPreservesActiveInstanceAndExplicitStopStillCancels(t *testing.T) {
	started, stopped := make(chan struct{}), make(chan struct{})
	h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		if err := http.NewResponseController(w).Flush(); err != nil {
			t.Error(err)
		}
		close(started)
		<-r.Context().Done()
		close(stopped)
	})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	data, err := h.run(ctx, "run", "--provider", "openai", "--auth", "oauth", "--model", "fixture",
		"--workspace", t.TempDir(), "--prompt", "Wait.", "--detach")
	if err != nil {
		t.Fatal(err)
	}
	var run core.Run
	if err := json.Unmarshal(data, &run); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("provider fixture did not start")
	}
	data, err = h.run(ctx, "start")
	if err != nil {
		t.Fatal(err)
	}
	var initial server.RuntimeInfo
	if err := json.Unmarshal(data, &initial); err != nil || initial.InstanceID == "" {
		t.Fatalf("serving identity: %s, %v", data, err)
	}
	data, err = h.run(ctx, "prepare")
	if err != nil {
		t.Fatal(err)
	}
	var prepared struct {
		Started bool               `json:"started"`
		Runtime server.RuntimeInfo `json:"runtime"`
	}
	if err := json.Unmarshal(data, &prepared); err != nil || prepared.Started ||
		prepared.Runtime.InstanceID != initial.InstanceID {
		t.Fatalf("prepare replaced an active instance: %s, %v", data, err)
	}
	var out, diagnostic bytes.Buffer
	err = cli.Run(ctx, []string{"--data-dir", h.directory, "prepare", "--request-stdin"},
		cli.Streams{In: strings.NewReader(`{"version":1,"required_features":["runtime.unavailable.v99"]}`),
			Out: &out, Err: &diagnostic})
	if err == nil || !strings.Contains(err.Error(), "left running") || out.Len() != 0 {
		t.Fatalf("incompatible preparation did not preserve the owner: %q, %v", out.String(), err)
	}
	actual, _, err := h.engine.Status(run.ID)
	if err != nil || actual.State != core.Running {
		t.Fatalf("preparation interrupted work: %+v, %v", actual, err)
	}
	if _, err := h.run(ctx, "stop"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-stopped:
	case <-ctx.Done():
		t.Fatal("explicit operator stop lost its documented cancellation behavior")
	}
}
