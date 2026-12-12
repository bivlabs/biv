package openai_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"math/rand/v2"
	"net/http"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/images"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestImageFramesKeepPerImageAndWholeSelectionBounds(t *testing.T) {
	picture := image.NewNRGBA(image.Rect(0, 0, 1024, 1024))
	random := rand.New(rand.NewPCG(1, 2))
	for i := range picture.Pix {
		picture.Pix[i] = byte(random.Uint32())
	}
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, picture); err != nil {
		t.Fatal(err)
	}
	large := base64.StdEncoding.EncodeToString(buffer.Bytes())
	if len(large) <= 4<<20 || buffer.Len() > images.MaxBytes {
		t.Fatal("fixture does not cross the ordinary SSE bound within the image limit")
	}
	_, small := generatedFixture(t)
	for _, tc := range []struct {
		name    string
		encoded string
		count   int
		want    bool
	}{
		{"large allowed image", large, 1, true},
		{"too many images", small, images.MaxImages + 1, false},
		{"total image bytes", large, 4, false},
		{"individual encoded bytes", strings.Repeat("A", (images.MaxBytes+2)/3*4+4), 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var items []string
			for i := range tc.count {
				items = append(items, fmt.Sprintf(`{"id":"ig_%d","type":"image_generation_call","status":"completed","result":"%s"}`, i, tc.encoded))
			}
			client := wireClient(t, func(w http.ResponseWriter, _ *http.Request) {
				sendEvents(t, w, `{"type":"response.completed","response":{"status":"completed","output":[`+strings.Join(items, ",")+`]}}`)
			})
			in := input(provider.OAuth)
			in.ImageGeneration = true
			turn, err := client.Complete(t.Context(), in, nil)
			if tc.want {
				if err != nil || len(turn.Hosted) != 1 || !bytes.Equal(turn.Hosted[0].Image, buffer.Bytes()) {
					t.Fatalf("valid image larger than a text frame was lost: %v", err)
				}
			} else if err == nil || len(turn.Hosted) != 0 {
				t.Fatalf("image bounds were exceeded: calls=%d error=%v", len(turn.Hosted), err)
			}
		})
	}
}

func TestImageCompletionAndFailureDoNotInventOrDuplicateSavedOutput(t *testing.T) {
	data, encoded := generatedFixture(t)
	complete := `{"id":"ig","type":"image_generation_call","status":"completed","result":"` + encoded + `"}`
	for _, tc := range []struct {
		name      string
		events    []string
		failed    bool
		wantError bool
	}{
		{"failed provider item", []string{`{"type":"response.completed","response":{"status":"completed","output":[{"id":"ig","type":"image_generation_call","status":"failed"}]}}`}, true, false},
		{"unfinished item", []string{
			`{"type":"response.output_item.added","output_index":0,"item":{"id":"ig","type":"image_generation_call","status":"generating"}}`,
			emptyComplete}, false, true},
		{"changed completed item", []string{
			`{"type":"response.output_item.done","output_index":0,"item":` + complete + `}`,
			`{"type":"response.output_item.done","output_index":0,"item":{"id":"ig","type":"image_generation_call","status":"failed"}}`,
			emptyComplete}, false, true},
		{"interleaved outputs", []string{
			`{"type":"response.output_item.done","output_index":1,"item":` + complete + `}`,
			`{"type":"response.output_item.done","output_index":0,"item":{"id":"message","type":"message","role":"assistant","content":[{"type":"output_text","text":"Image ready."}]}}`,
			`{"type":"response.completed","response":{"status":"completed","output":[` + complete + `]}}`}, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := wireClient(t, func(w http.ResponseWriter, _ *http.Request) { sendEvents(t, w, tc.events...) })
			in := input(provider.OAuth)
			in.ImageGeneration = true
			turn, err := client.Complete(t.Context(), in, nil)
			if tc.wantError {
				if err == nil || len(turn.Hosted) != 0 {
					t.Fatalf("incomplete image became output: %+v %v", turn, err)
				}
				return
			}
			if err != nil || len(turn.Hosted) != 1 || turn.Hosted[0].Failed != tc.failed {
				t.Fatalf("image lifecycle lost or duplicated: %+v %v", turn, err)
			}
			if tc.failed && len(turn.Hosted[0].Image) != 0 || !tc.failed && !bytes.Equal(turn.Hosted[0].Image, data) {
				t.Fatal("image outcome and bytes disagree")
			}
		})
	}
}

func TestMixedHostedCallsPreserveNativeOrder(t *testing.T) {
	_, encoded := generatedFixture(t)
	picture := `{"id":"ig","type":"image_generation_call","status":"completed","result":"` + encoded + `"}`
	search := `{"id":"ws","type":"web_search_call","status":"completed","action":{"type":"search","query":"reference"}}`
	for _, first := range []string{"image_generation", "web_search"} {
		t.Run(first, func(t *testing.T) {
			output := picture + "," + search
			if first == "web_search" {
				output = search + "," + picture
			}
			client := wireClient(t, func(w http.ResponseWriter, _ *http.Request) {
				sendEvents(t, w, `{"type":"response.completed","response":{"status":"completed","output":[`+output+`]}}`)
			})
			in := input(provider.OAuth)
			in.ImageGeneration, in.WebSearch = true, &provider.WebSearch{Limit: 1}
			turn, err := client.Complete(t.Context(), in, nil)
			if err != nil || len(turn.Hosted) != 2 || turn.Hosted[0].Call.Name != first || turn.Hosted[1].Call.Name == first {
				t.Fatalf("mixed hosted tools were reordered: %+v %v", turn.Hosted, err)
			}
		})
	}
}

func TestIncompleteImageReportsBoundedStatusWithoutAcceptingItsBytes(t *testing.T) {
	_, encoded := generatedFixture(t)
	for _, status := range []string{"", "in_progress", "generating", "cancelled", "incomplete", "complete", strings.Repeat("synthetic-secret\n", 8)} {
		rawStatus, err := json.Marshal(status)
		if err != nil {
			t.Fatal(err)
		}
		client := wireClient(t, func(w http.ResponseWriter, _ *http.Request) {
			sendEvents(t, w, `{"type":"response.completed","response":{"status":"completed","output":[{"id":"ig","type":"image_generation_call","status":`+
				string(rawStatus)+`,"result":"`+encoded+`"}]}}`)
		})
		in := input(provider.OAuth)
		in.ImageGeneration = true
		turn, err := client.Complete(t.Context(), in, nil)
		if !errors.Is(err, provider.ErrIncompleteStream) || len(turn.Hosted) != 0 || turn.Native != nil {
			t.Fatalf("nonterminal image became successful: %+v %v", turn, err)
		}
		label := fmt.Sprintf("%q", status)
		if status == "complete" || strings.Contains(status, "synthetic-secret") {
			label = fmt.Sprintf("unrecognized sha256:%x", sha256.Sum256([]byte(status)))
		}
		if !strings.Contains(err.Error(), label) ||
			!strings.Contains(err.Error(), fmt.Sprintf("encoded result bytes: %d", len(encoded))) ||
			len(err.Error()) > 256 || strings.Contains(err.Error(), encoded) || strings.Contains(err.Error(), "synthetic-secret") {
			t.Fatalf("status metadata was lost or unsafe: %v", err)
		}
	}
}
