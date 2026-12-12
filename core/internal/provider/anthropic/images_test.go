package anthropic_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"net/http"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/images"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestAScreenshotReachesTheModelInsideItsToolResult(t *testing.T) {
	shots := make([][]byte, 2)
	refs := make([]images.Ref, 2)
	for i := range shots {
		var data bytes.Buffer
		if err := png.Encode(&data, image.NewNRGBA(image.Rect(0, 0, 4, i+1))); err != nil {
			t.Fatal(err)
		}
		ref, err := images.Inspect(data.Bytes())
		if err != nil {
			t.Fatal(err)
		}
		shots[i], refs[i] = data.Bytes(), ref
	}
	for _, mode := range []provider.AuthMode{provider.APIKey} {
		t.Run(string(mode), func(t *testing.T) {
			in := input(mode)
			in.Messages = []provider.Message{{Role: provider.User, Content: "look"},
				{Role: provider.Assistant, ToolCalls: []provider.ToolCall{{ID: "shot", Name: "browser_screenshot", Arguments: json.RawMessage(`{"kind":"viewport"}`)}}},
				{Role: provider.ToolRole, ToolCallID: "shot", Content: `{"kind":"viewport"}`, ResultImages: refs}}
			in.ImageData = map[string][]byte{refs[1].ID: shots[1]}
			client := fixture(t, func(w http.ResponseWriter, r *http.Request) {
				var body struct {
					Messages []struct {
						Role    string `json:"role"`
						Content []struct {
							Type      string `json:"type"`
							ToolUseID string `json:"tool_use_id"`
							Content   []struct {
								Type   string `json:"type"`
								Text   string `json:"text"`
								Source struct {
									Type      string `json:"type"`
									MediaType string `json:"media_type"`
									Data      string `json:"data"`
								} `json:"source"`
							} `json:"content"`
						} `json:"content"`
					} `json:"messages"`
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
					return
				}
				result := body.Messages[len(body.Messages)-1]
				if len(body.Messages) != 3 || result.Role != "user" || len(result.Content) != 1 ||
					result.Content[0].Type != "tool_result" || result.Content[0].ToolUseID != "shot" || len(result.Content[0].Content) != 2 {
					t.Errorf("tool result shape changed: %+v", body)
					http.Error(w, "invalid", http.StatusBadRequest)
					return
				}
				text, picture := result.Content[0].Content[0], result.Content[0].Content[1]
				if text.Type != "text" || !strings.HasPrefix(text.Text, `{"kind":"viewport"}`) ||
					!strings.Contains(text.Text, "1 earlier screenshot(s) no longer attached") ||
					picture.Type != "image" || picture.Source.Type != "base64" || picture.Source.MediaType != "image/png" ||
					picture.Source.Data != base64.StdEncoding.EncodeToString(shots[1]) {
					t.Errorf("the screenshot did not reach the tool result: %+v", result)
					http.Error(w, "invalid", http.StatusBadRequest)
					return
				}
				events(t, w, start, end, stop)
			})
			if _, err := client.Complete(t.Context(), in, nil); err != nil {
				t.Fatal(err)
			}
			in.Messages[0].ResultImages = refs[:1]
			if _, err := client.Complete(t.Context(), in, nil); !errors.Is(err, provider.ErrInvalidInput) {
				t.Fatalf("a user message carried a tool-result image: %v", err)
			}
		})
	}
}

func TestImagesReachMessagesOnBothAuthPaths(t *testing.T) {
	var data bytes.Buffer
	if err := png.Encode(&data, image.NewNRGBA(image.Rect(0, 0, 2, 3))); err != nil {
		t.Fatal(err)
	}
	ref, err := images.Inspect(data.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []provider.AuthMode{provider.APIKey} {
		t.Run(string(mode), func(t *testing.T) {
			in := input(mode)
			in.Messages = []provider.Message{{Role: provider.User, Images: []images.Ref{ref}}}
			in.ImageData = map[string][]byte{ref.ID: data.Bytes()}
			client := fixture(t, func(w http.ResponseWriter, r *http.Request) {
				var body struct {
					Messages []struct {
						Role    string `json:"role"`
						Content []struct {
							Type   string `json:"type"`
							Source struct {
								Type      string `json:"type"`
								MediaType string `json:"media_type"`
								Data      string `json:"data"`
							} `json:"source"`
						} `json:"content"`
					} `json:"messages"`
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
					return
				}
				if len(body.Messages) != 1 || body.Messages[0].Role != "user" || len(body.Messages[0].Content) != 1 ||
					body.Messages[0].Content[0].Type != "image" || body.Messages[0].Content[0].Source.Type != "base64" ||
					body.Messages[0].Content[0].Source.MediaType != "image/png" ||
					body.Messages[0].Content[0].Source.Data != base64.StdEncoding.EncodeToString(data.Bytes()) {
					t.Errorf("image bytes or block shape changed: %+v", body)
					http.Error(w, "invalid image", http.StatusBadRequest)
					return
				}
				events(t, w, start, end, stop)
			})
			if _, err := client.Complete(t.Context(), in, nil); err != nil {
				t.Fatal(err)
			}
			in.ImageData = nil
			if _, err := client.Complete(t.Context(), in, nil); !errors.Is(err, provider.ErrInvalidInput) {
				t.Fatalf("missing image was silently sent as text: %v", err)
			}
		})
	}
}
