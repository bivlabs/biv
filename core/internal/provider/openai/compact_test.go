package openai_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/provider"
)

func TestCompactPreservesCanonicalWindowAcrossAuthRoutes(t *testing.T) {
	output := `[{"type":"message","role":"user","content":[{"type":"input_text","text":"retained"}]},{"type":"compaction","encrypted_content":"opaque","native_future":{"x":7}}]`
	for _, mode := range []provider.AuthMode{provider.APIKey, provider.OAuth} {
		t.Run(string(mode), func(t *testing.T) {
			requests := 0
			client := wireClient(t, func(w http.ResponseWriter, r *http.Request) {
				requests++
				var body map[string]json.RawMessage
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
					return
				}
				if requests == 1 {
					if strings.Contains(string(body["tools"]), provider.WorkDispositionName) {
						t.Error("compaction offered a work disposition")
					}
					path, host := "/v1/responses/compact", "api.openai.com"
					if mode == provider.OAuth {
						path, host = "/backend-api/codex/responses", "chatgpt.com"
						if r.Header.Get("ChatGPT-Account-Id") != "fixture-account" {
							t.Error("OAuth account binding lost")
						}
						var metadata map[string]string
						if err := json.Unmarshal(body["client_metadata"], &metadata); err != nil {
							t.Error(err)
							return
						}
						var kind struct {
							RequestKind string `json:"request_kind"`
						}
						if err := json.Unmarshal([]byte(metadata["x-codex-turn-metadata"]), &kind); err != nil ||
							kind.RequestKind != "compaction" || r.Header.Get("x-codex-turn-metadata") != metadata["x-codex-turn-metadata"] {
							t.Error("subscription compaction dispatch was lost")
						}
						if string(body["stream"]) != "true" || string(body["store"]) != "false" || body["max_output_tokens"] != nil {
							t.Error("subscription compaction did not use streaming stateless Responses")
						}
						var items []struct {
							Type string `json:"type"`
						}
						if err := json.Unmarshal(body["input"], &items); err != nil || len(items) != 2 || items[1].Type != "compaction_trigger" {
							t.Error("subscription compaction trigger missing or misplaced")
						}
					} else if body["stream"] != nil || body["store"] != nil || body["max_output_tokens"] != nil || body["tools"] != nil {
						t.Error("compact received create-only fields")
					}
					if r.URL.Path != path || r.Host != host || r.Header.Get("Authorization") != "Bearer synthetic-access" {
						t.Error("compact used the wrong route")
					}
					if mode == provider.OAuth {
						sendEvents(t, w, `{"type":"response.completed","response":{"status":"completed","output":[{"type":"compaction","encrypted_content":"opaque","native_future":{"x":7}}],"usage":{"input_tokens":30,"output_tokens":7,"input_tokens_details":{"cached_tokens":0,"cache_write_tokens":0}}}}`)
						return
					}
					if _, err := fmt.Fprintf(w, `{"object":"response.compaction","output":%s,"usage":{"input_tokens":30,"output_tokens":7,"input_tokens_details":{"cached_tokens":0,"cache_write_tokens":0}}}`, output); err != nil {
						t.Error(err)
					}
					return
				}
				var got, want []json.RawMessage
				if err := json.Unmarshal(body["input"], &got); err != nil {
					t.Error(err)
					return
				}
				expected := output
				if mode == provider.OAuth {
					expected = `[{"type":"message","role":"user","content":[{"type":"input_text","text":"hello"}]},{"type":"compaction","encrypted_content":"opaque","native_future":{"x":7}}]`
				}
				if err := json.Unmarshal([]byte(expected), &want); err != nil {
					t.Error(err)
					return
				}
				if len(got) != 3 || !reflect.DeepEqual(got[:2], want) {
					t.Errorf("canonical compact window was pruned or changed: %s", body["input"])
				}
				if body["client_metadata"] != nil || r.Header.Get("x-codex-turn-metadata") != "" {
					t.Error("compaction request metadata leaked into normal generation")
				}
				sendEvents(t, w, emptyComplete)
			})
			in := input(mode)
			in.WorkDisposition = true
			compacted, err := client.Compact(t.Context(), in)
			if err != nil || len(compacted.Messages) != 1 || compacted.Usage.InputTokens != 30 || compacted.Usage.OutputTokens != 7 {
				t.Fatalf("compact: %+v %v", compacted, err)
			}
			in.Messages = append(compacted.Messages, provider.Message{Role: provider.User, Content: "continue"})
			if _, err := client.Complete(t.Context(), in, nil); err != nil {
				t.Fatal(err)
			}
			if requests != 2 {
				t.Fatalf("requests = %d", requests)
			}
		})
	}
}

func TestCompactRejectsIncompleteOutputAndPreservesReportedUsage(t *testing.T) {
	for _, output := range []string{`[]`, `[{"type":"message","role":"assistant"}]`, `[{"type":"compaction","encrypted_content":""}]`} {
		t.Run(output, func(t *testing.T) {
			client := wireClient(t, func(w http.ResponseWriter, _ *http.Request) {
				if _, err := fmt.Fprintf(w, `{"object":"response.compaction","output":%s,"usage":{"input_tokens":3,"output_tokens":2}}`, output); err != nil {
					t.Error(err)
				}
			})
			got, err := client.Compact(t.Context(), input(provider.APIKey))
			if !errors.Is(err, provider.ErrCompaction) || len(got.Messages) != 0 || got.Usage.InputTokens != 3 {
				t.Fatalf("invalid checkpoint or lost billable usage: %+v %v", got, err)
			}
		})
	}
}

func TestSubscriptionCompactRequiresExactlyOneEncryptedCheckpoint(t *testing.T) {
	for _, output := range []string{
		`[]`,
		`[{"type":"message","content":[{"type":"output_text","text":"ordinary reply"}]}]`,
		`[{"type":"compaction","encrypted_content":""}]`,
		`[{"type":"compaction","encrypted_content":"one"},{"type":"compaction","encrypted_content":"two"}]`,
	} {
		t.Run(output, func(t *testing.T) {
			client := wireClient(t, func(w http.ResponseWriter, _ *http.Request) {
				sendEvents(t, w, `{"type":"response.completed","response":{"status":"completed","output":`+output+`,"usage":{"input_tokens":3,"output_tokens":2}}}`)
			})
			got, err := client.Compact(t.Context(), input(provider.OAuth))
			if !errors.Is(err, provider.ErrCompaction) || len(got.Messages) != 0 || got.Usage.InputTokens != 3 {
				t.Fatalf("ordinary or invalid output became a checkpoint: %+v %v", got, err)
			}
		})
	}
}

func TestCompactCancellationAndHTTPFailureDoNotFallback(t *testing.T) {
	t.Run("HTTP", func(t *testing.T) {
		calls := 0
		client := wireClient(t, func(w http.ResponseWriter, _ *http.Request) {
			calls++
			w.WriteHeader(http.StatusUnauthorized)
			if _, err := fmt.Fprint(w, "fixture-secret"); err != nil {
				t.Error(err)
			}
		})
		_, err := client.Compact(t.Context(), input(provider.OAuth))
		if !errors.Is(err, provider.ErrAuthentication) || calls != 1 || strings.Contains(err.Error(), "fixture-secret") {
			t.Fatalf("failure changed billing or leaked: %v, calls %d", err, calls)
		}
	})
	t.Run("cancel", func(t *testing.T) {
		ready := make(chan struct{})
		client := wireClient(t, func(w http.ResponseWriter, r *http.Request) {
			if _, err := io.Copy(io.Discard, r.Body); err != nil {
				t.Error(err)
				return
			}
			close(ready)
			<-r.Context().Done()
		})
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		done := make(chan error, 1)
		go func() { _, err := client.Compact(ctx, input(provider.OAuth)); done <- err }()
		select {
		case <-ready:
			cancel()
		case <-ctx.Done():
			t.Fatal("request not received")
		}
		select {
		case err := <-done:
			if !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("compact did not stop")
		}
	})
}
