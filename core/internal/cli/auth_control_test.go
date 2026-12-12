package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/access"
	"github.com/bivlabs/biv/core/internal/cli"
	"github.com/bivlabs/biv/core/internal/client"
	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/server"
)

func TestAuthMutationsRequireRevisionPreserveRetryAndDoNotExposeKeys(t *testing.T) {
	h := newHarness(t, func(http.ResponseWriter, *http.Request) {
		t.Error("credential administration contacted a provider")
	})
	invoke := func(secret string, args ...string) ([]byte, error) {
		t.Helper()
		var out, diagnostic bytes.Buffer
		err := cli.Run(t.Context(), append([]string{"--data-dir", h.directory, "auth"}, args...),
			cli.Streams{In: strings.NewReader(secret + "\n"), Out: &out, Err: &diagnostic})
		if secret != "" && strings.Contains(out.String()+diagnostic.String(), secret) {
			t.Fatal("private key entered CLI output")
		}
		return out.Bytes(), err
	}
	args := []string{"set-key", "--provider", "openai", "--request-id", "key-once", "--expected-revision", "1"}
	first, err := invoke("private-key-one", args...)
	if err != nil {
		t.Fatal(err)
	}
	var receipt access.Receipt
	if err := json.Unmarshal(first, &receipt); err != nil || receipt.Snapshot.Revision != 2 ||
		receipt.Snapshot.AuthState != access.Unverified || receipt.Snapshot.LastVerifiedAt != nil {
		t.Fatal("registration falsely verified the key or lost revision", err)
	}
	repeated, err := invoke("private-key-one", args...)
	if err != nil || !bytes.Equal(repeated, first) {
		t.Fatal("same management request changed its committed receipt", err)
	}
	_, err = invoke("different-private-key", args...)
	var failure *client.HTTPError
	if !errors.As(err, &failure) || failure.Status != 409 || failure.Code != "request_conflict" ||
		strings.Contains(err.Error(), "different-private-key") {
		t.Fatalf("changed retry was accepted or leaked input: %v", err)
	}
	args[4] = "new-stale-request"
	_, err = invoke("private-key-two", args...)
	if !errors.As(err, &failure) || failure.Code != "revision_conflict" {
		t.Fatalf("stale account revision was accepted: %v", err)
	}
	token, err := control.ReadOperatorToken(filepath.Join(h.directory, "control"))
	if err != nil {
		t.Fatal(err)
	}
	api := client.NewWithToken(server.Socket(h.directory), token)
	var recovered access.Receipt
	if err := api.Call(t.Context(), "GET", "/v1/auth/changes/key-once", nil, &recovered); err != nil ||
		recovered.Snapshot.BindingID != receipt.Snapshot.BindingID || recovered.RequestID != receipt.RequestID {
		t.Fatal("private input was required to recover a committed receipt", err)
	}
	workspace, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var agent control.Issued
	if err := api.Call(t.Context(), "POST", "/v1/client-sessions", control.Registration{
		RequestID: "reader", ClientName: "agent", Workspaces: []string{workspace}, Grants: []string{"auth.read"},
		ExpiresAt: time.Now().Add(time.Hour)}, &agent); err != nil {
		t.Fatal(err)
	}
	reader := client.NewWithToken(server.Socket(h.directory), agent.Token)
	var entries []server.AuthEntry
	if err := reader.Call(t.Context(), "GET", "/v1/auth", nil, &entries); err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.AffectedActiveWork != nil {
			t.Fatal("ordinary status exposed global operation counts")
		}
	}
	err = reader.Call(t.Context(), "GET", "/v1/auth/changes/key-once", nil, nil)
	if !errors.As(err, &failure) || failure.Status != 403 {
		t.Fatalf("ordinary reader retrieved management receipts: %v", err)
	}
	deleted, err := invoke("", "logout", "--provider", "openai", "--auth", "api-key",
		"--request-id", "logout-once", "--expected-revision", "2")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(deleted, &receipt); err != nil || receipt.Snapshot.Configured ||
		receipt.Snapshot.Revision != 3 || receipt.ProviderRevocation != "not_performed" {
		t.Fatal("logout claimed provider revocation or lost its local outcome", err)
	}
	_, err = h.run(t.Context(), "run", "--provider", "openai", "--auth", "api-key", "--model", "fixture",
		"--workspace", workspace, "--prompt", "must not use the remaining OAuth mode", "--detach")
	if !errors.As(err, &failure) || failure.Code != "auth_required" || len(h.engine.List()) != 0 {
		t.Fatalf("missing selected key fell back or admitted work: %v", err)
	}
}

func TestAuthLogoutReportsAffectedWorkAndDoesNotCancelIt(t *testing.T) {
	entered := make(chan struct{})
	h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		if err := http.NewResponseController(w).Flush(); err != nil {
			t.Error(err)
			return
		}
		close(entered)
		<-r.Context().Done()
	})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	output, err := h.run(ctx, "run", "--provider", "openai", "--auth", "api-key", "--model", "fixture",
		"--workspace", t.TempDir(), "--prompt", "hold", "--detach")
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("fixture did not enter generation")
	}
	_, err = h.run(ctx, "auth", "logout", "--provider", "openai", "--auth", "api-key", "--request-id", "blocked-logout")
	var failure *client.HTTPError
	if !errors.As(err, &failure) || failure.Status != http.StatusConflict || failure.Code != "auth_in_use" ||
		failure.AffectedActiveWork == nil || *failure.AffectedActiveWork != 1 {
		t.Fatalf("logout did not report affected admitted work: %v", err)
	}
	var run core.Run
	if err := json.Unmarshal(output, &run); err != nil {
		t.Fatal(err)
	}
	run, _, _, err = h.engine.Snapshot(run.ID, 0)
	if err != nil || run.State != core.Running || run.Request.Auth != provider.APIKey {
		t.Fatal("refused logout changed or cancelled admitted work", err)
	}
}
