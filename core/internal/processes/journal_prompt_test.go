package processes

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"testing"
)

func TestPromptProjectionMatchesPTYBytesTailAndLastOutputAcrossRestart(t *testing.T) {
	first := bytes.Repeat([]byte{0, 0xff, '\r', '\n'}, 1500)
	second := []byte("Password: ")
	m, p := indexedProcess(t,
		Event{Kind: "output", Stream: "pty", Data: first},
		Event{Kind: "future", Stream: "pty", Data: []byte("ignore-future")},
		Event{Kind: "output", Stream: "stdout", Data: []byte("ignore-stdout")},
		Event{Kind: "output", Stream: "pty", Data: second},
		Event{Kind: "output", Stream: "pty"})
	expected := append(bytes.Clone(first), second...)
	sum := sha256.Sum256(expected)
	hash, tail := p.promptOutput()
	if hash != hex.EncodeToString(sum[:]) || !bytes.Equal(tail, expected[len(expected)-4096:]) || p.index.promptOutput != 6 {
		t.Fatalf("prompt projection changed: hash=%s tail=%d sequence=%d", hash, len(tail), p.index.promptOutput)
	}
	tail[0] ^= 0xff
	_, original := p.promptOutput()
	if !bytes.Equal(original, expected[len(expected)-4096:]) {
		t.Fatal("caller mutated retained private prompt bytes")
	}
	extra := []byte("new prompt")
	if err := p.appendLocked(Event{Kind: "output", Stream: "pty", Data: extra}); err != nil {
		t.Fatal(err)
	}
	expected = append(expected, extra...)
	sum = sha256.Sum256(expected)
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := New(t.Context(), m.directory)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := reopened.Close(); err != nil {
			t.Error(err)
		}
	})
	resumed, err := reopened.find(p.record.ID)
	if err != nil {
		t.Fatal(err)
	}
	hash, tail = resumed.promptOutput()
	if hash != hex.EncodeToString(sum[:]) || !bytes.Equal(tail, expected[len(expected)-4096:]) || resumed.index.promptOutput != 7 {
		t.Fatalf("reopened prompt projection changed: hash=%s tail=%d sequence=%d", hash, len(tail), resumed.index.promptOutput)
	}
}

func TestEmptyPromptProjectionHasSHA256OfEmptyOutput(t *testing.T) {
	_, p := indexedProcess(t, Event{Kind: "future", Stream: "pty", Data: []byte("not-output")})
	sum := sha256.Sum256(nil)
	hash, tail := p.promptOutput()
	if hash != hex.EncodeToString(sum[:]) || len(tail) != 0 || p.index.promptOutput != 0 {
		t.Fatalf("empty prompt projection changed: %s %q %d", hash, tail, p.index.promptOutput)
	}
}
