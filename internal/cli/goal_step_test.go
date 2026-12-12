package cli_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/bivlabs/biv/internal/cli"
)

func TestGoalStepDispatchUsesOnlyExplicitInputSocketAndGET(t *testing.T) {
	document := `{"version":1,"original":{"text":"Inspect the bounded task"},"caller":{"kind":"agent","id":"caller"}}`
	record := fmt.Sprintf(`{"sequence":1,"revision":1,"time":"2026-11-08T00:00:00Z","sha256":"%x","change":{"id":"intent","workspace":"/work","request_id":"intake","expected_revision":0,"document":%s}}`, sha256.Sum256([]byte(document)), document)
	h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer private-goal-fixture" {
			t.Error("policy request omitted its inherited capability")
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if r.Method != http.MethodGet || r.URL.Path != "/v1/intents/intent" {
			t.Errorf("unexpected policy request: %s %s", r.Method, r.URL.Path)
			http.Error(w, "unexpected", 400)
			return
		}
		sendJSON(t, w, record)
	})
	input := fmt.Sprintf(`{"version":1,"core_socket":%q,"goal":{"id":"goal","sequence":1,"state":"active","intent":%s,"policy":{"sha256":%q},"spec":{"template":{"request_id":"original","provider":"openai","auth":"oauth","model":"fixture","prompt":"Original","workspace":"/work","mode":"plan","max_turns":12,"max_tokens":4096,"timeout_seconds":900}}}}`, h.socket, record, strings.Repeat("a", 64))
	token := "private-goal-fixture"
	output, stderr, err := runGoalStepProcess(t, input, &token)
	if err != nil {
		t.Fatalf("goal-step failed: %v %s", err, stderr)
	}
	var decision struct {
		Kind     string `json:"kind"`
		Sequence uint64 `json:"sequence"`
	}
	if json.Unmarshal(output, &decision) != nil || decision.Kind != "submit" || decision.Sequence != 1 {
		t.Fatalf("unexpected policy output: %s", output)
	}
	if bytes.Contains(output, []byte(token)) || bytes.Contains(stderr, []byte(token)) {
		t.Fatal("capability escaped the private descriptor")
	}
	for _, bad := range []string{input + "\n{}", strings.Repeat(" ", (2<<20)+1), `{"version":1,"core_socket":"relative"}`} {
		output, _, err := runGoalStepProcess(t, bad, &token)
		if err == nil || len(output) != 0 {
			t.Fatal("malformed input produced a decision")
		}
	}
}

func TestGoalStepRequiresPrivateCapabilityBeforeHTTP(t *testing.T) {
	h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
		t.Error("invalid private capability reached HTTP")
		http.Error(w, "unexpected", http.StatusInternalServerError)
	})
	input := fmt.Sprintf(`{"version":1,"core_socket":%q,"goal":{}}`, h.socket)
	for _, token := range []string{"", strings.Repeat("x", 257), "private\nvalue", "private\x00value"} {
		output, stderr, err := runGoalStepProcess(t, input, &token)
		if err == nil || len(output) != 0 || !bytes.Contains(stderr, []byte("private policy capability descriptor")) {
			t.Fatalf("invalid capability did not fail closed: %v", err)
		}
		if token != "" && bytes.Contains(stderr, []byte(token)) {
			t.Fatal("invalid capability appeared in diagnostic output")
		}
	}
	output, _, err := runGoalStepProcess(t, input, nil)
	if err == nil || len(output) != 0 {
		t.Fatal("direct goal-step invocation did not fail closed")
	}
}

func TestGoalStepProcess(t *testing.T) {
	if len(os.Args) == 0 || os.Args[len(os.Args)-1] != "goal-step-peer" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := cli.Run(ctx, []string{"goal-step"}, cli.Streams{In: os.Stdin, Out: os.Stdout, Err: io.Discard})
	if os.Getenv("BIV_CORE_POLICY_CAPABILITY_FD") != "" {
		var stat syscall.Stat_t
		if syscall.Fstat(3, &stat) != syscall.EBADF {
			_, _ = fmt.Fprintln(os.Stderr, "private descriptor was not closed")
			os.Exit(3)
		}
	}
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	os.Exit(0)
}

func runGoalStepProcess(t *testing.T, input string, token *string) ([]byte, []byte, error) {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(bounded(t), executable, "-test.run=^TestGoalStepProcess$", "--", "goal-step-peer")
	cmd.Env = []string{"PATH=/usr/bin:/bin"}
	cmd.Stdin = strings.NewReader(input)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if token != nil {
		reader, writer, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		defer reader.Close()
		if _, err := writer.WriteString(*token); err != nil {
			_ = writer.Close()
			t.Fatal(err)
		}
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
		cmd.ExtraFiles = []*os.File{reader}
		cmd.Env = append(cmd.Env, "BIV_CORE_POLICY_CAPABILITY_FD=3")
	}
	err = cmd.Run()
	return stdout.Bytes(), stderr.Bytes(), err
}
