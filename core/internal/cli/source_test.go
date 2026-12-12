package cli_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/bivlabs/biv/core/internal/client"
	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/server"
)

func TestV1SourceFieldsSurviveRealUnixHTTPAdmission(t *testing.T) {
	h := newHarness(t, func(w http.ResponseWriter, _ *http.Request) {
		send(t, w, `{"type":"response.completed","response":{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"done"}]}]}}`)
	})
	ctx := t.Context()
	request, err := core.ParseRequest(core.Request{RequestID: "wire-origin", Provider: provider.OpenAI,
		Auth: provider.APIKey, Model: "fixture", Prompt: "source", Workspace: t.TempDir(),
		Mode: "plan", MaxTurns: 1, MaxTokens: 64, Timeout: 10})
	if err != nil {
		t.Fatal(err)
	}
	origin, err := h.engine.Submit(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	body := json.RawMessage(fmt.Sprintf(`{"request_id":"wire-build","provider":"openai","auth":"api-key","model":"fixture","prompt":"work","workspace":%q,"mode":"work","allow_write":false,"allow_exec":false,"max_turns":1,"max_tokens":64,"timeout_seconds":10,"source_run_id":%q,"source_sequence":1}`, request.Workspace, origin.ID))
	token, err := control.ReadOperatorToken(filepath.Join(h.directory, "control"))
	if err != nil {
		t.Fatal(err)
	}
	api := client.NewWithToken(server.Socket(h.directory), token)
	var receipt core.Run
	if err := api.Call(ctx, http.MethodPost, "/v1/runs", body, &receipt); err != nil {
		t.Fatal(err)
	}
	if receipt.Request.SourceRunID != origin.ID || receipt.Request.SourceSequence != 1 {
		t.Fatalf("source metadata lost at the wire boundary: %+v", receipt)
	}
	var snapshot core.Run
	if err := api.Call(ctx, http.MethodGet, "/v1/runs/"+string(receipt.ID), nil, &snapshot); err != nil {
		t.Fatal(err)
	}
	if snapshot.Request.SourceRunID != origin.ID || snapshot.Request.SourceSequence != 1 {
		t.Fatalf("source metadata lost in subsequent snapshot: %+v", snapshot)
	}
}
