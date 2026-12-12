package openai_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/images"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/provider/openai"
)

func generatedFixture(t *testing.T) ([]byte, string) {
	t.Helper()
	var data bytes.Buffer
	if err := png.Encode(&data, image.NewNRGBA(image.Rect(0, 0, 7, 5))); err != nil {
		t.Fatal(err)
	}
	return data.Bytes(), base64.StdEncoding.EncodeToString(data.Bytes())
}

func TestGeneratedImageUsesSubscriptionToolAndKeepsBytesOutOfReplay(t *testing.T) {
	data, encoded := generatedFixture(t)
	item := `{"type":"image_generation_call","id":"ig_one","status":"completed","revised_prompt":"red cube","result":"` + encoded + `"}`
	for _, streamed := range []bool{false, true} {
		t.Run(map[bool]string{false: "completion only", true: "streamed and completed"}[streamed], func(t *testing.T) {
			client := wireClient(t, func(w http.ResponseWriter, r *http.Request) {
				var body wireBody
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
					return
				}
				if r.Host != "chatgpt.com" || r.Header.Get("originator") != "biv" ||
					len(body.Tools) != 1 || string(body.Tools[0]) != `{"type":"image_generation"}` {
					t.Errorf("wrong hosted image route: %s %s", r.Host, body.Tools)
				}
				if streamed {
					sendEvents(t, w,
						`{"type":"response.output_item.added","output_index":0,"item":{"type":"image_generation_call","id":"ig_one","status":"in_progress"}}`,
						`{"type":"response.output_item.done","output_index":0,"item":`+item+`}`)
				}
				sendEvents(t, w, `{"type":"response.completed","response":{"status":"completed","output":[`+item+`]}}`)
			})
			in := input(provider.OAuth)
			in.ImageGeneration = true
			var progress []provider.Progress
			ctx := provider.WithProgress(t.Context(), func(p provider.Progress) error {
				progress = append(progress, p)
				return nil
			})
			turn, err := client.Complete(ctx, in, nil)
			if err != nil || len(turn.Hosted) != 1 || turn.Native != nil || len(turn.ToolCalls) != 0 {
				t.Fatalf("image response was lost or replayed: %+v %v", turn, err)
			}
			got := turn.Hosted[0]
			if got.Call.ID != "ig_one" || got.Call.Name != "image_generation" || !got.Call.Hosted ||
				got.Failed || !bytes.Equal(got.Image, data) {
				t.Fatalf("wrong hosted image receipt: %+v", got)
			}
			recorded, err := json.Marshal(turn)
			if err != nil || bytes.Contains(recorded, []byte(encoded)) || len(progress) != 3 ||
				progress[0].Name != "image_generation" || progress[2].Kind != provider.ProgressToolCallDone {
				t.Fatalf("raw output or wrong lifecycle: %s %+v %v", recorded, progress, err)
			}
		})
	}
}

func TestImageGenerationIsAbsentWithoutAnEligibleSubscriptionRequest(t *testing.T) {
	for _, tc := range []struct {
		mode    provider.AuthMode
		enabled bool
		want    bool
	}{
		{provider.OAuth, true, true},
		{provider.OAuth, false, false},
		{provider.APIKey, true, false},
	} {
		in := input(tc.mode)
		in.ImageGeneration = tc.enabled
		body := capture(t, in)
		got := slices.ContainsFunc(body.Tools, func(raw json.RawMessage) bool {
			return string(raw) == `{"type":"image_generation"}`
		})
		if got != tc.want {
			t.Fatalf("image tool eligibility changed: %s %t: %s", tc.mode, tc.enabled, body.Tools)
		}
	}
}

func TestSavedHostedImageReachesNextRequestAsEngineDataAndImage(t *testing.T) {
	data, encoded := generatedFixture(t)
	ref, err := images.Inspect(data)
	if err != nil {
		t.Fatal(err)
	}
	for _, output := range []string{"text", "native", "image only"} {
		in := input(provider.OAuth)
		answer := provider.Message{Role: provider.Assistant, Content: "Generated."}
		if output == "image only" {
			answer.Content = ""
		}
		if output == "native" {
			answer.Native = &provider.NativeState{Provider: provider.OpenAI,
				Blocks: []json.RawMessage{json.RawMessage(`{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Generated."}]}`)}}
		}
		in.Messages = append(in.Messages,
			provider.Message{Role: provider.Assistant, ToolCalls: []provider.ToolCall{{ID: "ig_one", Name: "image_generation", Hosted: true, Arguments: json.RawMessage(`{}`)}}},
			provider.Message{Role: provider.ToolRole, ToolCallID: "ig_one", Content: `{"status":"completed","path":"generated-images/new.png"}`, ResultImages: []images.Ref{ref}},
			answer)
		in.ImageData = map[string][]byte{ref.ID: data}
		body := capture(t, in)
		wantItems := 3
		if output == "image only" {
			wantItems = 2
		}
		if len(body.Input) != wantItems || string(body.Input[1]["role"]) != `"user"` || string(body.Input[1]["type"]) != `"message"` {
			t.Fatalf("hosted image became a native function result or disappeared: %+v", body.Input)
		}
		content := string(body.Input[1]["content"])
		if !strings.Contains(content, "[engine result ig_one]") || !strings.Contains(content, "generated-images/new.png") ||
			!strings.Contains(content, "data:image/png;base64,"+encoded) {
			t.Fatalf("saved image was not supplied for inspection: %s", content)
		}
	}
}

func TestMalformedOrUnofferedImageCannotBecomeASuccessfulTurn(t *testing.T) {
	_, encoded := generatedFixture(t)
	for _, tc := range []struct {
		name    string
		enabled bool
		item    string
		want    error
	}{
		{"unoffered", false, `{"id":"ig","type":"image_generation_call","status":"completed","result":"` + encoded + `"}`, openai.ErrProtocol},
		{"missing ID", true, `{"type":"image_generation_call","status":"completed","result":"` + encoded + `"}`, openai.ErrProtocol},
		{"empty result", true, `{"id":"ig","type":"image_generation_call","status":"completed"}`, openai.ErrProtocol},
		{"bad base64", true, `{"id":"ig","type":"image_generation_call","status":"completed","result":"%%%"}`, openai.ErrProtocol},
		{"not an image", true, `{"id":"ig","type":"image_generation_call","status":"completed","result":"cGxhaW4="}`, openai.ErrProtocol},
		{"unfinished", true, `{"id":"ig","type":"image_generation_call","status":"generating"}`, provider.ErrIncompleteStream},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := wireClient(t, func(w http.ResponseWriter, _ *http.Request) {
				sendEvents(t, w, `{"type":"response.completed","response":{"status":"completed","output":[`+tc.item+`]}}`)
			})
			in := input(provider.OAuth)
			in.ImageGeneration = tc.enabled
			turn, err := client.Complete(t.Context(), in, nil)
			if !errors.Is(err, tc.want) || len(turn.Hosted) != 0 || turn.Native != nil {
				t.Fatalf("invalid image was accepted: %+v %v", turn, err)
			}
		})
	}
}
