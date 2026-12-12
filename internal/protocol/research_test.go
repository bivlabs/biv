package protocol

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestSourceObservationKeepsPartialAndFailedReadsDistinct(t *testing.T) {
	text := "Retained source text."
	hash := fmt.Sprintf("%x", sha256.Sum256([]byte(text)))
	for _, tc := range []struct {
		name                string
		complete, truncated bool
		failure             string
	}{
		{"complete", true, false, ""},
		{"truncated", false, true, ""},
		{"failed after a prefix", false, false, "connection interrupted"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := fmt.Sprintf(`{"sequence":7,"run_id":"run","kind":"source_read","source_read":{"tool_call_id":"call","result":{"requested_url":"https://example.com/doc","final_url":"https://example.com/doc","fetched_at":"2026-11-08T00:00:00Z","status_code":200,"content_type":"text/plain","text":%q,"sha256":%q,"complete":%t,"truncated":%t},"error":%q},"native":9007199254740993}`,
				text, hash, tc.complete, tc.truncated, tc.failure)
			var event Event
			if err := json.Unmarshal([]byte(raw), &event); err != nil {
				t.Fatal(err)
			}
			source, err := DecodeSourceRead(event)
			if err != nil || source.Result.Complete != tc.complete || source.Result.Truncated != tc.truncated ||
				source.Result.Text != text || source.Error != tc.failure {
				t.Fatalf("source state changed: %+v %v", source, err)
			}
			encoded, err := json.Marshal(event)
			if err != nil || !strings.Contains(string(encoded), "9007199254740993") {
				t.Fatalf("native event value lost: %s %v", encoded, err)
			}
		})
	}
}

func TestSourceObservationRejectsChangedBytesAndFalseCompletion(t *testing.T) {
	hash := fmt.Sprintf("%x", sha256.Sum256([]byte("text")))
	valid := `{"sequence":7,"run_id":"run","kind":"source_read","source_read":{"tool_call_id":"call","result":{"requested_url":"https://example.com","final_url":"https://example.com","fetched_at":"2026-11-08T00:00:00Z","status_code":200,"text":"text","sha256":"` +
		hash + `","complete":true,"truncated":false}}}`
	for _, raw := range []string{
		strings.Replace(valid, `"text":"text"`, `"text":"changed"`, 1),
		strings.Replace(valid, `"truncated":false`, `"truncated":true`, 1),
		strings.Replace(valid, `"status_code":200`, `"status_code":206`, 1),
		strings.Replace(valid, `"status_code":200`, `"status_code":404`, 1),
		strings.Replace(valid, `"tool_call_id":"call"`, `"tool_call_id":"call","error":"read failed"`, 1),
	} {
		var event Event
		if err := json.Unmarshal([]byte(raw), &event); err != nil {
			t.Fatal(err)
		}
		if _, err := DecodeSourceRead(event); err == nil {
			t.Fatal("inconsistent source observation accepted")
		}
	}
}
