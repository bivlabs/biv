package diagnostics_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/diagnostics"
)

var (
	anthropicKey = "sk-" + "ant-api03-AbCdEfGhIjKlMnOpQrStUvWx"
	projectKey   = "sk-" + "proj-0123456789abcdefghij"
	awsKey       = "AKIA" + "IOSFODNN7EXAMPLE"
	githubToken  = "ghp" + "_abcdefghijklmnopqrstuvwxyz0123"
)

const prompt = "Refactor the billing module.\nKeep \"invoice_total\" unchanged and explain each step to the reviewer."

func TestMaskingRemovesSecretsAndPromptEchoes(t *testing.T) {
	secrets := []string{
		anthropicKey, projectKey,
		"eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.c2lnbmF0dXJlLXZhbHVl",
		"Zm9vYmFyYmF6cXV4cXV1eGNvcmdlZ3JhdWx0Z2FycGx5", awsKey,
		"owner.private@example.com", "s3cr3t-session-value", "hunter2-password", "plain-api-key-value",
		githubToken,
	}
	body := `{"error":{"type":"invalid_request_error","message":"rejected: ` +
		strings.ReplaceAll(strings.ReplaceAll(prompt, `"`, `\"`), "\n", `\n`) + `",` +
		`"authorization":"Bearer ` + anthropicKey + `",` +
		`"echo":"` + `Keep \"invoice_total\" unchanged and explain each step` + `",` +
		`"key":"` + projectKey + `","jwt":"eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.c2lnbmF0dXJlLXZhbHVl",` +
		`"blob":"Zm9vYmFyYmF6cXV4cXV1eGNvcmdlZ3JhdWx0Z2FycGx5","aws":"` + awsKey + `",` +
		`"contact":"owner.private@example.com","password":"hunter2-password","api_key":"plain-api-key-value",` +
		`"gh":"` + githubToken + `"},` +
		`"headers":"Cookie: session=s3cr3t-session-value; theme=dark\nx-request-id: fixture"}`
	masked, truncated, redactions, dropped := diagnostics.Mask([]byte(body), []string{"system text", prompt})
	for _, secret := range secrets {
		if strings.Contains(masked, secret) {
			t.Errorf("secret %q survived: %s", secret, masked)
		}
	}
	for _, echo := range []string{"Refactor the billing module", "invoice_total", "explain each step"} {
		if strings.Contains(masked, echo) {
			t.Errorf("prompt text %q survived: %s", echo, masked)
		}
	}
	if truncated || redactions < len(secrets)-1 || dropped < 2 || !strings.Contains(masked, "invalid_request_error") {
		t.Fatalf("masking lost the useful part or under-counted: truncated=%v redactions=%d dropped=%d %s",
			truncated, redactions, dropped, masked)
	}
}

func TestMaskingCatchesEscapedNonASCIIEchoesAndCapsTheBody(t *testing.T) {
	korean := "결제 모듈을 리팩터링하고 invoice_total 값은 바꾸지 마세요"
	escaped := `{"message":"` + `\uacb0\uc81c \ubaa8\ub4c8\uc744 \ub9ac\ud329\ud130\ub9c1\ud558\uace0 invoice_total \uac12\uc740 \ubc14\uafb8\uc9c0 \ub9c8\uc138\uc694` + `"}`
	masked, _, _, dropped := diagnostics.Mask([]byte(escaped), []string{korean})
	if dropped == 0 || strings.Contains(masked, "invoice_total") {
		t.Fatalf("an ASCII-escaped echo survived: %s", masked)
	}
	long := []byte(strings.Repeat("x ", 20<<10) + " sk-" + "ant-api03-tailsecretvalue")
	masked, truncated, _, _ := diagnostics.Mask(long, nil)
	if !truncated || len(masked) > diagnostics.MaxBody || strings.Contains(masked, "tailsecret") {
		t.Fatalf("a long body was not capped: truncated=%v len=%d", truncated, len(masked))
	}
}

func TestRecordsArePrivateMaskedAndPrunedAfterThirtyDays(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "diagnostics")
	var mu sync.Mutex
	now := time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC)
	clock := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	advance := func(by time.Duration) {
		mu.Lock()
		defer mu.Unlock()
		now = now.Add(by)
	}
	store, err := diagnostics.OpenWithClock(dir, clock)
	if err != nil {
		t.Fatal(err)
	}
	old, err := store.Put(diagnostics.Record{RunID: "run", Reason: "unknown"}, []byte(`{"key":"`+projectKey+`"}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(dir)
	if err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("store directory is not private: %v %v", info.Mode(), err)
	}
	file, err := os.Stat(filepath.Join(dir, old.ID+".json"))
	if err != nil || file.Mode().Perm() != 0o600 {
		t.Fatalf("record file is not private: %v %v", file.Mode(), err)
	}
	data, err := os.ReadFile(filepath.Join(dir, old.ID+".json"))
	if err != nil || strings.Contains(string(data), "sk-proj") {
		t.Fatalf("an unmasked secret reached the disk: %s %v", data, err)
	}
	advance(29 * 24 * time.Hour)
	fresh, err := store.Put(diagnostics.Record{RunID: "run", Reason: "bad_request"}, []byte("plain"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := store.Get(old.ID); err != nil || got.Body != old.Body {
		t.Fatalf("a 29-day-old record was lost: %+v %v", got, err)
	}
	advance(2 * 24 * time.Hour)
	if removed, err := store.Prune(); err != nil || removed != 1 {
		t.Fatalf("prune removed %d records: %v", removed, err)
	}
	if _, err := store.Get(old.ID); !errors.Is(err, diagnostics.ErrNotFound) {
		t.Fatalf("a 31-day-old record is still readable: %v", err)
	}
	if _, err := store.Get(fresh.ID); err != nil {
		t.Fatalf("a 2-day-old record was pruned: %v", err)
	}
	advance(29 * 24 * time.Hour)
	if _, err := store.Get(fresh.ID); !errors.Is(err, diagnostics.ErrNotFound) {
		t.Fatalf("an expired record was returned before pruning: %v", err)
	}
	for _, id := range []string{"../escape", "", "lowercase-not-base32-xxxxx"} {
		if _, err := store.Get(id); !errors.Is(err, diagnostics.ErrNotFound) {
			t.Fatalf("id %q was accepted: %v", id, err)
		}
	}
}
