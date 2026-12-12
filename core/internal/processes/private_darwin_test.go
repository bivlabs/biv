package processes_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/processes"
)

func TestPrivateInputUsesKernelNoEchoAndNeverEntersJournals(t *testing.T) {
	for _, value := range []string{"synthetic-private-한글-42", strings.Repeat("z", processes.MaxSecretBytes)} {
		directory := t.TempDir()
		m, err := processes.New(t.Context(), directory)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if m != nil {
				if err := m.Close(); err != nil {
					t.Error(err)
				}
			}
		})
		listener := terminalListener(t)
		owner, request := terminalRequest(t, listener)
		record, err := m.Start(t.Context(), owner, request)
		if err != nil {
			t.Fatal(err)
		}
		conn, decoder, _ := acceptTerminal(t, listener)
		if _, err := m.SecretPrompt(t.Context(), record.ID); !errors.Is(err, processes.ErrConflict) {
			t.Fatalf("raw terminal accepted a canonical private line: %v", err)
		}
		terminalCommand(t, conn, terminalMessage{Command: "secret-mode"})
		terminalReply(t, decoder)
		observe(t, m, record.ID, func(v processes.View) bool {
			return bytes.HasSuffix(output(v), []byte("Password: "))
		})
		prompt, err := m.SecretPrompt(t.Context(), record.ID)
		if err != nil || prompt.Owner != owner || prompt.ProcessID != record.ID {
			t.Fatalf("private occurrence: %+v %v", prompt, err)
		}
		if _, err := m.Write(t.Context(), record.ID, processes.Input{RequestID: "ordinary", Data: []byte(value)}); !errors.Is(err, processes.ErrInvalid) {
			t.Fatalf("password entered the durable ordinary queue: %v", err)
		}
		input := processes.SecretInput{RequestID: "private-once", PromptID: prompt.ID,
			Sequence: prompt.Sequence, SHA256: prompt.SHA256, Data: []byte(value)}
		receipt, err := m.SendSecret(t.Context(), record.ID, input)
		if err != nil || receipt.Secret == nil || receipt.Secret.State != "written" {
			t.Fatalf("private input not written: %+v %v", receipt, err)
		}
		if !bytes.Equal(input.Data, make([]byte, len(input.Data))) {
			t.Fatal("private transfer bytes were not cleared")
		}
		if _, err := m.SecretPrompt(t.Context(), record.ID); !errors.Is(err, processes.ErrConflict) {
			t.Fatalf("old prompt accepted another private value before new output: %v", err)
		}
		terminalCommand(t, conn, terminalMessage{Command: "private-read"})
		if got := terminalReply(t, decoder); string(got.Data) != value+"\n" {
			t.Fatalf("private input changed: got %d bytes, want %d", len(got.Data), len(value)+1)
		}
		input.Data = []byte(value)
		if _, err := m.SendSecret(t.Context(), record.ID, input); !errors.Is(err, processes.ErrConflict) {
			t.Fatalf("private input was resent: %v", err)
		}
		terminalCommand(t, conn, terminalMessage{Command: "exit"})
		view := observe(t, m, record.ID, func(v processes.View) bool { return v.Process.State != processes.Running })
		if view.Process.State != processes.Completed || string(output(view)) != "Password: " {
			t.Fatalf("terminal echoed input or failed: %+v", view.Process)
		}
		states := []string{}
		for _, event := range view.Events {
			if event.Input != nil {
				t.Fatal("private input entered an ordinary input event")
			}
			if event.Secret != nil {
				states = append(states, event.Secret.State)
			}
		}
		if strings.Join(states, ",") != "attempted,written" {
			t.Fatalf("private receipt lifecycle changed: %v", states)
		}
		data, err := os.ReadFile(filepath.Join(directory, record.ID+".jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(data, []byte(value)) || bytes.Contains(data, []byte(base64.StdEncoding.EncodeToString([]byte(value)))) {
			t.Fatal("private value leaked into the process journal")
		}
		if err := m.Close(); err != nil {
			t.Fatal(err)
		}
		m = nil
		reopened, err := processes.New(t.Context(), directory)
		if err != nil {
			t.Fatal(err)
		}
		m = reopened
		observed, err := m.SecretReceipt(record.ID, input.RequestID)
		before, beforeErr := json.Marshal(receipt)
		after, afterErr := json.Marshal(observed)
		if err != nil || beforeErr != nil || afterErr != nil || !bytes.Equal(before, after) {
			t.Fatalf("restart changed the metadata receipt: %v %v %v", err, beforeErr, afterErr)
		}
		if _, err := m.SecretPrompt(t.Context(), record.ID); !errors.Is(err, processes.ErrConflict) {
			t.Fatalf("restarted terminal accepted secret input: %v", err)
		}
	}
}

func TestPrivateInputRefusesChangedEchoOrPromptWithoutKeepingValue(t *testing.T) {
	for _, change := range []string{"echo-on", "prompt"} {
		t.Run(change, func(t *testing.T) {
			m := manager(t)
			listener := terminalListener(t)
			owner, request := terminalRequest(t, listener)
			record, err := m.Start(t.Context(), owner, request)
			if err != nil {
				t.Fatal(err)
			}
			conn, decoder, _ := acceptTerminal(t, listener)
			terminalCommand(t, conn, terminalMessage{Command: "secret-mode"})
			terminalReply(t, decoder)
			observe(t, m, record.ID, func(v processes.View) bool {
				return bytes.HasSuffix(output(v), []byte("Password: "))
			})
			prompt, err := m.SecretPrompt(t.Context(), record.ID)
			if err != nil {
				t.Fatal(err)
			}
			terminalCommand(t, conn, terminalMessage{Command: change, Data: []byte("New password: ")})
			terminalReply(t, decoder)
			if change == "prompt" {
				observe(t, m, record.ID, func(v processes.View) bool {
					return bytes.HasSuffix(output(v), []byte("New password: "))
				})
			}
			input := processes.SecretInput{RequestID: "refused", PromptID: prompt.ID,
				Sequence: prompt.Sequence, SHA256: prompt.SHA256, Data: []byte("synthetic-not-sent")}
			if _, err := m.SendSecret(t.Context(), record.ID, input); !errors.Is(err, processes.ErrConflict) {
				t.Fatalf("changed target accepted private input: %v", err)
			}
			if !bytes.Equal(input.Data, make([]byte, len(input.Data))) {
				t.Fatal("refused private input was retained")
			}
			if _, err := m.SecretReceipt(record.ID, input.RequestID); !errors.Is(err, processes.ErrNotFound) {
				t.Fatalf("refusal was reported as an attempted delivery: %v", err)
			}
			terminalCommand(t, conn, terminalMessage{Command: "exit"})
			observe(t, m, record.ID, func(v processes.View) bool { return v.Process.State != processes.Running })
		})
	}
}

func TestRawPasswordPromptCannotFallBackToDurableInput(t *testing.T) {
	m := manager(t)
	listener := terminalListener(t)
	owner, request := terminalRequest(t, listener)
	record, err := m.Start(t.Context(), owner, request)
	if err != nil {
		t.Fatal(err)
	}
	conn, decoder, _ := acceptTerminal(t, listener)
	terminalCommand(t, conn, terminalMessage{Command: "prompt", Data: []byte("Password: ")})
	terminalReply(t, decoder)
	observe(t, m, record.ID, func(v processes.View) bool {
		return bytes.HasSuffix(output(v), []byte("Password: "))
	})
	if _, err := m.SecretPrompt(t.Context(), record.ID); !errors.Is(err, processes.ErrConflict) {
		t.Fatalf("raw password prompt was called canonical: %v", err)
	}
	if _, err := m.Write(t.Context(), record.ID, processes.Input{RequestID: "raw-password", Data: []byte("synthetic")}); !errors.Is(err, processes.ErrInvalid) {
		t.Fatalf("unsupported private mode fell back to journalling the password: %v", err)
	}
	terminalCommand(t, conn, terminalMessage{Command: "exit"})
	view := observe(t, m, record.ID, func(v processes.View) bool { return v.Process.State != processes.Running })
	for _, event := range view.Events {
		if event.Input != nil {
			t.Fatal("raw private input was retained in the ordinary journal")
		}
	}
}
