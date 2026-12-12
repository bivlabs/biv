package openai_test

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

func TestAScreenshotReachesTheModelAsAFunctionCallOutputImage(t *testing.T) {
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
	for _, mode := range []provider.AuthMode{provider.APIKey, provider.OAuth} {
		t.Run(string(mode), func(t *testing.T) {
			in := input(mode)
			in.Messages = []provider.Message{{Role: provider.User, Content: "look"},
				{Role: provider.Assistant, ToolCalls: []provider.ToolCall{{ID: "shot", Name: "browser_screenshot", Arguments: json.RawMessage(`{"kind":"viewport"}`)}}},
				{Role: provider.ToolRole, ToolCallID: "shot", Content: `{"kind":"viewport"}`, ResultImages: refs}}
			in.ImageData = map[string][]byte{refs[1].ID: shots[1]}
			client := wireClient(t, func(w http.ResponseWriter, r *http.Request) {
				var body struct {
					Input []struct {
						Type   string          `json:"type"`
						CallID string          `json:"call_id"`
						Output json.RawMessage `json:"output"`
					} `json:"input"`
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
					return
				}
				var output []struct {
					Type     string `json:"type"`
					Text     string `json:"text"`
					ImageURL string `json:"image_url"`
				}
				last := body.Input[len(body.Input)-1]
				if len(body.Input) != 3 || last.Type != "function_call_output" || last.CallID != "shot" ||
					json.Unmarshal(last.Output, &output) != nil || len(output) != 2 ||
					output[0].Type != "input_text" || !strings.Contains(output[0].Text, "1 earlier screenshot(s) no longer attached") ||
					output[1].Type != "input_image" || output[1].ImageURL != "data:image/png;base64,"+base64.StdEncoding.EncodeToString(shots[1]) {
					t.Errorf("the screenshot did not reach the function output: %s", last.Output)
					http.Error(w, "invalid", http.StatusBadRequest)
					return
				}
				sendEvents(t, w, emptyComplete)
			})
			if _, err := client.Complete(t.Context(), in, nil); err != nil {
				t.Fatal(err)
			}
			in.Messages[1].ResultImages = refs[1:]
			if _, err := client.Complete(t.Context(), in, nil); !errors.Is(err, provider.ErrInvalidInput) {
				t.Fatalf("an assistant message carried a tool-result image: %v", err)
			}
		})
	}
}

func TestImagesReachResponsesOnBothAuthPaths(t *testing.T) {
	var data bytes.Buffer
	if err := png.Encode(&data, image.NewNRGBA(image.Rect(0, 0, 2, 3))); err != nil {
		t.Fatal(err)
	}
	ref, err := images.Inspect(data.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []provider.AuthMode{provider.APIKey, provider.OAuth} {
		t.Run(string(mode), func(t *testing.T) {
			in := input(mode)
			in.Messages = []provider.Message{{Role: provider.User, Images: []images.Ref{ref}}}
			in.ImageData = map[string][]byte{ref.ID: data.Bytes()}
			client := wireClient(t, func(w http.ResponseWriter, r *http.Request) {
				var body struct {
					Input []struct {
						Role    string `json:"role"`
						Content []struct {
							Type     string  `json:"type"`
							Text     *string `json:"text"`
							ImageURL string  `json:"image_url"`
						} `json:"content"`
					} `json:"input"`
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
					return
				}
				want := "data:image/png;base64," + base64.StdEncoding.EncodeToString(data.Bytes())
				if len(body.Input) != 1 || body.Input[0].Role != "user" || len(body.Input[0].Content) != 1 ||
					body.Input[0].Content[0].Type != "input_image" || body.Input[0].Content[0].Text != nil ||
					body.Input[0].Content[0].ImageURL != want {
					t.Errorf("image bytes or block shape changed: %+v", body)
					http.Error(w, "invalid image", http.StatusBadRequest)
					return
				}
				sendEvents(t, w, emptyComplete)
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
