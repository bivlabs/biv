package core

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/jpeg"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/videolook"
)

func videoPicturesJPEG(t *testing.T, shade uint8) []byte {
	t.Helper()
	img := image.NewGray(image.Rect(0, 0, 12, 8))
	for i := range img.Pix {
		img.Pix[i] = shade + uint8(i)
	}
	var out bytes.Buffer
	if err := jpeg.Encode(&out, img, nil); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func TestVideoLookFramesStayOnThisComputerWhenPicturesAreKept(t *testing.T) {
	for _, keep := range []bool{true, false} {
		workspace := projectLimitsWorkspace(t)
		if err := os.WriteFile(filepath.Join(workspace, "clip.mov"), []byte("movie"), 0o600); err != nil {
			t.Fatal(err)
		}
		sheets := [][]byte{videoPicturesJPEG(t, 10), videoPicturesJPEG(t, 90)}
		local := new(atomic.Bool)
		local.Store(keep)
		b := &picturesBackend{script: func(n int, _ provider.Input) provider.Turn {
			if n == 0 {
				return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "look", Name: "look_at_video", Arguments: json.RawMessage(`{"path":"clip.mov"}`)}}}
			}
			return provider.Turn{Text: "Done."}
		}}
		e, _ := picturesEngine(t, b, local)
		looked := 0
		e.config.VideoReader = func(_ context.Context, r videolook.Request) (videolook.Look, error) {
			looked++
			return videolook.Look{Kind: videolook.OK, Duration: 20, Times: []float64{1, 3, 5, 7, 9, 11, 13, 15, 17, 19}, Sheets: sheets}, nil
		}
		run, events := picturesTurn(t, e, Request{RequestID: "video", Provider: provider.OpenAI, Auth: provider.APIKey, Model: "fixture",
			Prompt: "What happens in clip.mov?", Mode: "work", Workspace: workspace, MaxTokens: 100, MaxTurns: 3, Timeout: 10,
			Loop: LoopRequest{Version: 1}})
		inputs := b.seen()
		if run.State != Completed || len(inputs) < 2 || looked != 1 {
			t.Fatalf("keep %t: run %s after %d calls, %d looks: %+v", keep, run.State, len(inputs), looked, run.Failure)
		}
		after := inputs[1]
		timesSent := false
		for _, m := range after.Messages {
			if m.ToolCallID == "look" && strings.Contains(m.Content, `"moments"`) {
				timesSent = true
			}
		}
		sent, err := json.Marshal(after)
		if err != nil {
			t.Fatal(err)
		}
		pictures := 0
		for _, sheet := range sheets {
			for _, data := range after.ImageData {
				if bytes.Equal(data, sheet) {
					pictures++
				}
			}
			if keep && bytes.Contains(sent, []byte(base64.StdEncoding.EncodeToString(sheet))) {
				t.Fatal("a frame sheet was in the model request")
			}
		}
		switch {
		case !timesSent:
			t.Fatalf("keep %t: the times did not reach the model", keep)
		case keep && (len(after.ImageData) != 0 || picturesKeptCount(events) != 2):
			t.Fatalf("pictures kept: %d pictures sent, %d counted as kept", len(after.ImageData), picturesKeptCount(events))
		case !keep && pictures != 2:
			t.Fatalf("pictures sent: %d of the 2 sheets went with the request", pictures)
		}
	}
}
