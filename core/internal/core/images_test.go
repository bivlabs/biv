package core_test

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/images"
	"github.com/bivlabs/biv/core/internal/provider"
)

func imageBytes(t *testing.T) []byte {
	t.Helper()
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, image.NewNRGBA(image.Rect(0, 0, 2, 3))); err != nil {
		t.Fatal(err)
	}
	return encoded.Bytes()
}

func TestImageReferenceSurvivesRunRetryAndCoreRestart(t *testing.T) {
	data := imageBytes(t)
	seen := make(chan provider.Input, 2)
	adapter := backend{func(_ context.Context, input provider.Input) (provider.Turn, error) {
		seen <- input
		return provider.Turn{Text: "image received"}, nil
	}}
	config := core.Config{Directory: t.TempDir(), Credentials: credentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: adapter}}
	engine, err := newTestEngine(t, t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	ref, err := engine.Images.Put(t.Context(), "image.png", data)
	if err != nil {
		t.Fatal(err)
	}
	req := request(t)
	req.Prompt, req.Images = "", []images.Ref{ref}
	req, err = core.ParseRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	run, err := engine.Submit(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, run.ID); final.State != core.Completed {
		t.Fatalf("image-only input failed: %+v", final)
	}
	first := <-seen
	if len(first.Messages[0].Images) != 1 || first.Messages[0].Images[0] != ref ||
		!bytes.Equal(first.ImageData[ref.ID], data) {
		t.Fatal("image reference or bytes did not reach generation")
	}
	retry, err := engine.Submit(t.Context(), req)
	if err != nil || retry.ID != run.ID {
		t.Fatalf("image retry lost its original receipt: %+v %v", retry, err)
	}
	if err := engine.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := newTestEngine(t, t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	engine = reopened
	req.RequestID, req.SessionID, req.Prompt, req.Images = "continue", run.SessionID, "look again", nil
	next, err := engine.Submit(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, next.ID); final.State != core.Completed {
		t.Fatalf("continued image input failed: %+v", final)
	}
	second := <-seen
	if len(second.Messages[0].Images) != 1 || second.Messages[0].Images[0] != ref ||
		!bytes.Equal(second.ImageData[ref.ID], data) {
		t.Fatal("restart or continuation lost the original image")
	}
}
