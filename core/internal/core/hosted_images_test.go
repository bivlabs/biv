package core_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/jpeg"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

type imageBackend struct{ backend }

func (imageBackend) HostsImageGeneration(mode provider.AuthMode) bool { return mode == provider.OAuth }

type savedImage struct {
	Status    string `json:"status"`
	Path      string `json:"path"`
	ID        string `json:"id"`
	MediaType string `json:"media_type"`
	Bytes     int    `json:"bytes"`
	Width     int    `json:"width"`
	Height    int    `json:"height"`
	FileSaved bool   `json:"file_saved"`
	Outcome   string `json:"outcome"`
	Error     string `json:"error"`
}

func imageTurn(data []byte) provider.Turn {
	return provider.Turn{Hosted: []provider.HostedCall{{Call: provider.ToolCall{
		ID: "ig_once", Name: "image_generation", Arguments: json.RawMessage(`{"revised_prompt":"fixture"}`), Hosted: true}, Image: data}}}
}

func TestLoopHostedImageCannotWriteAheadOfPlan(t *testing.T) {
	input := existingBriefRequest(t)
	input.Unattended = true
	input.Loop, input.Auth, input.AllowWrite, input.MaxTurns = core.LoopRequest{Version: 1}, provider.OAuth, true, 4
	image := imageBytes(t)
	step := 0
	e := budgetEngine(t, imageBackend{backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		step++
		if in.ImageGeneration != (step >= 3) {
			return provider.Turn{}, fmt.Errorf("image offer at step %d: %t", step, in.ImageGeneration)
		}
		switch step {
		case 1:
			return imageTurn(image), nil
		case 2:
			if _, err := os.Stat(filepath.Join(input.Workspace, "generated-images")); !os.IsNotExist(err) {
				return provider.Turn{}, fmt.Errorf("early image left a directory: %v", err)
			}
			return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "plan", Name: "set_brief", Arguments: json.RawMessage(
				`{"kind":"change","scale":"small_change","goal":"illustrate","for_whom":"owner","done_when":["saved"],"files_estimate":1,"plan_page":"Create the image and check it."}`)}}}, nil
		case 3:
			return imageTurn(image), nil
		default:
			return provider.Turn{Text: "done"}, nil
		}
	}}})
	run := offerRun(t, e, input)
	if run.State != core.Completed || step != 4 {
		t.Fatalf("steps=%d state=%s: %s", step, run.State, run.Error)
	}
	files, err := os.ReadDir(filepath.Join(input.Workspace, "generated-images"))
	if err != nil || len(files) != 1 {
		t.Fatalf("saved files: %v, %v", files, err)
	}
}

func TestGeneratedImageIsSavedBeforeModelInspectionAndSurvivesRestartEditing(t *testing.T) {
	original := imageBytes(t)
	var replacement bytes.Buffer
	if err := jpeg.Encode(&replacement, image.NewNRGBA(image.Rect(0, 0, 3, 2)), nil); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	var saved []savedImage
	input := request(t)
	input.Auth, input.AllowWrite = provider.OAuth, true
	adapter := imageBackend{backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		step := calls.Add(1)
		if !in.ImageGeneration {
			return provider.Turn{}, fmt.Errorf("eligible image tool missing at call %d", step)
		}
		switch step {
		case 1:
			return imageTurn(original), nil
		case 3:
			if len(saved) != 1 || !bytes.Equal(in.ImageData[saved[0].ID], original) {
				return provider.Turn{}, fmt.Errorf("restart lost the original image reference")
			}
			return imageTurn(replacement.Bytes()), nil
		case 2, 4:
			want := original
			width, height := 2, 3
			mediaType, extension := "image/png", ".png"
			if step == 4 {
				want, width, height = replacement.Bytes(), 3, 2
				mediaType, extension = "image/jpeg", ".jpg"
			}
			for i := len(in.Messages) - 1; i >= 0; i-- {
				message := in.Messages[i]
				if message.Role != provider.ToolRole || message.ToolCallID != "ig_once" {
					continue
				}
				var result savedImage
				if json.Unmarshal([]byte(message.Content), &result) != nil || result.Status != "completed" ||
					!result.FileSaved || result.Outcome != "applied" || result.Width != width || result.Height != height ||
					result.Bytes != len(want) || result.MediaType != mediaType || filepath.Ext(result.Path) != extension ||
					result.ID != fmt.Sprintf("%x", sha256.Sum256(want)) || message.IsError || len(message.ResultImages) != 1 {
					return provider.Turn{}, fmt.Errorf("invalid saved image receipt: %s", message.Content)
				}
				data, err := os.ReadFile(filepath.Join(input.Workspace, result.Path))
				if err != nil || !bytes.Equal(data, want) || !bytes.Equal(in.ImageData[result.ID], want) {
					return provider.Turn{}, fmt.Errorf("model saw an unsaved image: %v", err)
				}
				saved = append(saved, result)
				return provider.Turn{Text: "Saved and inspected " + result.Path}, nil
			}
			return provider.Turn{}, fmt.Errorf("saved image result missing from follow-up")
		default:
			return provider.Turn{}, fmt.Errorf("unexpected extra model call %d", step)
		}
	}}}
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
	first, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, first.ID); final.State != core.Completed || calls.Load() != 2 {
		t.Fatalf("generation settled before inspection: %+v calls=%d", final, calls.Load())
	}
	repeated, err := engine.Submit(t.Context(), input)
	if err != nil || repeated.ID != first.ID || calls.Load() != 2 {
		t.Fatalf("submission retry regenerated the image: %+v %v", repeated, err)
	}
	if err := engine.Close(); err != nil {
		t.Fatal(err)
	}
	engine, err = newTestEngine(t, t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	input.RequestID, input.SessionID, input.Prompt = "edit", first.SessionID, "Edit the saved image; keep its original."
	second, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, second.ID); final.State != core.Completed || calls.Load() != 4 {
		t.Fatalf("reference editing failed: %+v calls=%d", final, calls.Load())
	}
	if len(saved) != 2 || saved[0].Path == saved[1].Path {
		t.Fatalf("editing reused an output path: %+v", saved)
	}
	for i, run := range []core.Run{first, second} {
		want := original
		if i == 1 {
			want = replacement.Bytes()
		}
		data, err := os.ReadFile(filepath.Join(input.Workspace, saved[i].Path))
		if err != nil || !bytes.Equal(data, want) {
			t.Fatalf("generated file or original changed: %v", err)
		}
		if owned, err := engine.Images.Owns(t.Context(), input.Workspace, saved[i].ID); err != nil || !owned {
			t.Fatalf("workspace image claim missing: %t %v", owned, err)
		}
		other := request(t).Workspace
		if owned, err := engine.Images.Owns(t.Context(), other, saved[i].ID); err != nil || owned {
			t.Fatalf("image escaped its workspace: %t %v", owned, err)
		}
		_, events, _, err := engine.Snapshot(run.ID, 0)
		if err != nil {
			t.Fatal(err)
		}
		journal, err := json.Marshal(events)
		if err != nil || strings.Contains(string(journal), base64.StdEncoding.EncodeToString(want)) {
			t.Fatalf("raw generated bytes entered the journal: %v", err)
		}
		effects := 0
		for _, event := range events {
			if event.Kind == "file_write_finished" {
				if event.File == nil || event.File.Path != saved[i].Path || event.File.Before != nil ||
					event.File.After == nil || event.File.After.SHA256 != saved[i].ID || event.File.Outcome != "applied" {
					t.Fatalf("generated file lost its effect evidence: %+v", event.File)
				}
				effects++
			}
		}
		if effects != 1 {
			t.Fatalf("generation recorded %d effects", effects)
		}
	}
}
