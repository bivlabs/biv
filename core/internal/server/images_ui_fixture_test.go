//go:build ui_live

package server_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/drafts"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/server"
	"github.com/bivlabs/biv/core/internal/testdata/activefixture"
)

type imageUIBackend struct {
	approvalBackend
	expected string
}

func (b imageUIBackend) Complete(_ context.Context, input provider.Input, _ func(string) error) (provider.Turn, error) {
	count := 0
	for _, message := range input.Messages {
		for _, ref := range message.Images {
			if ref.ID != b.expected || fmt.Sprintf("%x", sha256.Sum256(input.ImageData[ref.ID])) != b.expected {
				return provider.Turn{}, fmt.Errorf("fixture received changed image bytes")
			}
			count++
		}
	}
	return provider.Turn{Text: fmt.Sprintf("Local fixture received %d image(s) with verified original bytes. No external model was called.", count)}, nil
}

func TestImageUIFixture(t *testing.T) {
	root, err := os.MkdirTemp("/tmp", "biv-core-image-ui-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(root); err != nil {
			t.Error(err)
		}
	})
	profile, workspace := filepath.Join(root, "data"), filepath.Join(root, "workspace")
	if err := os.MkdirAll(workspace, 0700); err != nil {
		t.Fatal(err)
	}
	picture := image.NewNRGBA(image.Rect(0, 0, 64, 32))
	colors := []color.NRGBA{{220, 72, 72, 255}, {69, 189, 120, 255}, {80, 142, 219, 255}, {234, 196, 77, 255}}
	for y := range 32 {
		for x := range 64 {
			picture.SetNRGBA(x, y, colors[(y/16)*2+x/32])
		}
	}
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, picture); err != nil {
		t.Fatal(err)
	}
	imagePath := filepath.Join(workspace, "explicit colors.png")
	if err := os.WriteFile(imagePath, encoded.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	hash := fmt.Sprintf("%x", sha256.Sum256(encoded.Bytes()))
	ctx, deadline := context.WithTimeout(t.Context(), 15*time.Minute)
	defer deadline()
	coreCtx, stop := context.WithCancel(ctx)
	defer stop()
	listener, release, err := server.Listen(profile)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := release(); err != nil {
			t.Error(err)
		}
	}()
	engine, err := activefixture.New(t, coreCtx, core.Config{Directory: profile, Credentials: approvalCredentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: &imageUIBackend{expected: hash}}})
	if err != nil {
		if closeErr := listener.Close(); closeErr != nil {
			t.Error(closeErr)
		}
		t.Fatal(err)
	}
	defer func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	}()
	request, err := core.ParseRequest(core.Request{RequestID: "image-ui-seed", Provider: provider.OpenAI,
		Auth: provider.APIKey, Model: "image-fixture", Prompt: "Prepare the local image UI fixture",
		Workspace: workspace, Mode: "work", MaxTurns: 2, MaxTokens: 1024, Timeout: 600})
	if err != nil {
		t.Fatal(err)
	}
	seed, err := engine.Submit(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	for {
		run, _, changed, err := engine.Snapshot(seed.ID, 0)
		if err != nil {
			t.Fatal(err)
		}
		if run.State != core.Running {
			if run.State != core.Completed {
				t.Fatalf("seed failed: %+v", run)
			}
			break
		}
		select {
		case <-changed:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	service := server.Server{Engine: engine, Stop: stop}
	handler := service.Handler()
	host := &http.Server{ReadHeaderTimeout: 5 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" && r.URL.Path == "/v1/runs" {
			if _, err := fmt.Println("IMAGE_UI_CLIENT"); err != nil {
				t.Error(err)
			}
		}
		handler.ServeHTTP(w, r)
	})}
	done := make(chan error, 1)
	go func() { done <- host.Serve(listener) }()
	ready, err := json.Marshal(struct {
		Socket, Profile, Workspace, Image, Hash string
		Session                                 core.SessionID
	}{server.Socket(profile), profile, workspace, imagePath, hash, seed.SessionID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fmt.Printf("IMAGE_UI_READY %s\n", ready); err != nil {
		t.Fatal(err)
	}
	<-coreCtx.Done()
	closeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := host.Shutdown(closeCtx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != http.ErrServerClosed {
		t.Fatal(err)
	}
	if ctx.Err() != nil {
		t.Fatal("manual controller did not finish", ctx.Err())
	}
	imageRuns := 0
	for _, run := range engine.List() {
		if len(run.Request.Images) > 0 {
			imageRuns++
			if run.State != core.Completed || len(run.Request.Images) != 1 || run.Request.Images[0].ID != hash {
				t.Fatalf("image task changed or failed: %+v", run)
			}
		}
	}
	draft, err := engine.Drafts.Get(t.Context(), drafts.Key{Workspace: workspace, SessionID: string(seed.SessionID)})
	if err != nil || len(draft.Images) != 0 || imageRuns != 1 {
		t.Fatalf("removal or image execution missing: draft=%+v image_runs=%d error=%v", draft, imageRuns, err)
	}
	if _, data, err := engine.Images.Get(t.Context(), hash); err != nil || !bytes.Equal(data, encoded.Bytes()) {
		t.Fatalf("removal deleted or changed original image bytes: %v", err)
	}
	if _, err := fmt.Printf("IMAGE_UI_OK images=1 completed=1 draft_images=0 original=%s\n", hash); err != nil {
		t.Fatal(err)
	}
}
