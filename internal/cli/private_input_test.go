package cli_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/internal/client"
	"github.com/bivlabs/biv/internal/protocol"
)

func TestPrivateTransferClearsValueAndUnknownOutcomeIsNotResent(t *testing.T) {
	var posts atomic.Int32
	value := []byte("synthetic-private-client")
	input := protocol.SecretSubmission{RequestID: "once", PromptID: "prompt", Sequence: 3, SHA256: strings.Repeat("a", 64)}
	receipt := `{"process_id":"process","sequence":5,"kind":"secret_input","secret":{"request_id":"once","prompt_id":"prompt","prompt_sequence":3,"prompt_sha256":"` +
		input.SHA256 + `","state":"written"},"future":{"integer":9007199254740993}}`
	h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/processes/process/secret-input":
			posts.Add(1)
			var got struct {
				protocol.SecretSubmission
				Data []byte `json:"data"`
			}
			if err := json.NewDecoder(r.Body).Decode(&got); err != nil || got.SecretSubmission != input || string(got.Data) != "synthetic-private-client" {
				t.Errorf("private transfer changed its explicit target or bytes: %v", err)
			}
			clear(got.Data)
			conn, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			if err := conn.Close(); err != nil {
				t.Error(err)
			}
		case "/v1/processes/process/secret-receipts/once":
			sendJSON(t, w, receipt)
		default:
			t.Errorf("unexpected private operation: %s", r.URL)
			w.WriteHeader(404)
		}
	})
	c := client.New(h.socket)
	if _, err := c.SendSecret(bounded(t), "process", input, value); err == nil {
		t.Fatal("lost receipt was reported as success")
	}
	if !bytes.Equal(value, make([]byte, len(value))) || posts.Load() != 1 {
		t.Fatal("private value survived or was resent")
	}
	output, err := h.run(bounded(t), "secret", "status", "process", "once")
	if err != nil {
		t.Fatal(err)
	}
	equalJSON(t, output, receipt)
	if posts.Load() != 1 || strings.Contains(string(output), "synthetic-private-client") {
		t.Fatal("receipt inspection resent or exposed a private value")
	}
}

func TestPrivateValueValidationRejectsControlsAndClearsBeforeNetwork(t *testing.T) {
	for _, text := range []string{"", "line\nbreak", "escape\x1b", "nul\x00", strings.Repeat("x", protocol.MaxSecretBytes+1)} {
		t.Run(fmt.Sprint(len(text)), func(t *testing.T) {
			data := []byte(text)
			_, err := client.New("/missing-private-fixture.sock").SendSecret(bounded(t), "process",
				protocol.SecretSubmission{RequestID: "once", PromptID: "prompt", Sequence: 3, SHA256: strings.Repeat("a", 64)}, data)
			if err == nil || !strings.Contains(err.Error(), "invalid run request") {
				t.Fatalf("invalid private input reached transport: %v", err)
			}
			if !bytes.Equal(data, make([]byte, len(data))) {
				t.Fatal("invalid private value was retained")
			}
		})
	}
}
