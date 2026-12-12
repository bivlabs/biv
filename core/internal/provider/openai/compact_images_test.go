package openai_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/images"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestCompactedImageKeepsReferenceAndOpaqueStateWithoutDurableBase64(t *testing.T) {
	data, encoded := generatedFixture(t)
	ref, err := images.Inspect(data)
	if err != nil {
		t.Fatal(err)
	}
	ref.Name = "original.png"
	for _, tc := range []struct {
		name   string
		mode   provider.AuthMode
		result bool
	}{
		{"subscription attachment", provider.OAuth, false},
		{"API attachment", provider.APIKey, false},
		{"subscription result", provider.OAuth, true},
		{"API result", provider.APIKey, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			const opaque = `{"type":"compaction","encrypted_content":"opaque-image-state","native_future":{"x":7}}`
			client := wireClient(t, func(w http.ResponseWriter, r *http.Request) {
				calls++
				var body wireBody
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
					return
				}
				if calls == 1 {
					for _, tool := range body.Tools {
						if strings.Contains(string(tool), "image_generation") {
							t.Error("compaction can generate an image")
						}
					}
					if tc.mode == provider.OAuth {
						sendEvents(t, w, `{"type":"response.completed","response":{"status":"completed","output":[`+opaque+`]}}`)
					} else {
						retained, err := json.Marshal(body.Input[0])
						if err != nil {
							t.Error(err)
							return
						}
						if _, err := w.Write([]byte(`{"object":"response.compaction","output":[` + string(retained) + `,` + opaque + `]}`)); err != nil {
							t.Error(err)
						}
					}
					return
				}
				if len(body.Input) != 3 || !bytes.Equal(bytes.TrimSpace(body.Input[1]["native_future"]), []byte(`{"x":7}`)) ||
					!strings.Contains(string(body.Input[0]["content"]), "data:image/png;base64,"+encoded) ||
					!strings.Contains(string(body.Input[0]["content"]), "original wording") {
					t.Errorf("compaction lost reference data or native ordering: %+v", body.Input)
				}
				sendEvents(t, w, emptyComplete)
			})
			in := input(tc.mode)
			in.ImageGeneration = true
			in.Messages = []provider.Message{{Role: provider.User, Content: "original wording", Images: []images.Ref{ref}}}
			if tc.result {
				in.Messages = []provider.Message{{Role: provider.ToolRole, ToolCallID: "saved",
					Content: "original wording", ResultImages: []images.Ref{ref}}}
			}
			in.ImageData = map[string][]byte{ref.ID: data}
			compacted, err := client.Compact(t.Context(), in)
			if err != nil || len(compacted.Messages) != 2 ||
				compacted.Messages[1].Native == nil || len(compacted.Messages[1].Native.Blocks) != 1 ||
				string(compacted.Messages[1].Native.Blocks[0]) != opaque {
				t.Fatalf("invalid compacted image reference: %+v %v", compacted, err)
			}
			first := compacted.Messages[0]
			if tc.result {
				if first.Role != provider.ToolRole || first.ToolCallID != "saved" || len(first.Images) != 0 ||
					len(first.ResultImages) != 1 || first.ResultImages[0] != ref {
					t.Fatalf("compaction promoted a bounded result image into a permanent user attachment: %+v", first)
				}
			} else if first.Role != provider.User || len(first.Images) != 1 || first.Images[0] != ref {
				t.Fatalf("compaction lost the user attachment: %+v", first)
			}
			record, err := json.Marshal(compacted)
			if err != nil || strings.Contains(string(record), encoded) || strings.Contains(string(record), "data:image/") {
				t.Fatalf("image bytes entered durable compacted history: %v", err)
			}
			in.Messages = append(compacted.Messages, provider.Message{Role: provider.User, Content: "edit that image"})
			if _, err := client.Complete(t.Context(), in, nil); err != nil || calls != 2 {
				t.Fatalf("compacted reference cannot be used: %v calls=%d", err, calls)
			}
		})
	}
}
