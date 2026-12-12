package memory_test

import (
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/memory"
)

func TestMaskSecretsReplacesEachValueOnceAndCounts(t *testing.T) {
	token := "ghp" + "_" + strings.Repeat("a1B2", 9)
	begin, end := "-----BEGIN "+"PRIVATE KEY-----", "-----END "+"PRIVATE KEY-----"
	key := begin + "\nMIIEvQIBADANBgkqhkiG9w0BAQEFAASCBKcwggSjAgEAAoIBAQC7\nq2s9xQ1ZbLk5Yk0pRnU3sS9hC4kWvA8eJm6TfG1dL2oN7pB3yH5\n" + end
	address := "https://ana" + ":" + "pa55word@example.com/repo.git"
	text := strings.Join([]string{
		"Use " + token + " for the push, then " + token + " again.",
		"Authorization: Bearer " + token,
		key,
		"clone " + address,
		"password: Tr0ub4dor&3",
	}, "\n")
	want := strings.Join([]string{
		"Use [secret] for the push, then [secret] again.",
		"Authorization: [secret]",
		"[secret]",
		"clone https://[secret]@example.com/repo.git",
		"password: [secret]",
	}, "\n")
	got, n := memory.MaskSecrets(text)
	if got != want || n != 6 {
		t.Fatalf("masked %d:\n%s", n, got)
	}
	for _, record := range []string{key, address} {
		if !memory.SecretShaped(record) {
			t.Errorf("record check accepts %q", record)
		}
	}
	plain := "Plan the menu in ~/shop/menu.md and https://example.com/menu, then ship it.\n## Run 1 · `ABCDEFGHIJKLMNOPQRSTUVWXYZ`"
	if got, n := memory.MaskSecrets(plain); got != plain || n != 0 {
		t.Fatalf("plain text changed (%d): %s", n, got)
	}
}
