package core_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/browser"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

type imageSearchBackend struct{ imageBackend }

func (imageSearchBackend) HostsWebSearch(mode provider.AuthMode) bool { return mode == provider.OAuth }

func TestHostedImageDoesNotSpendTheWebSearchAllowance(t *testing.T) {
	var calls atomic.Int32
	data := imageBytes(t)
	engine := budgetEngine(t, imageSearchBackend{imageBackend{backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		if in.WebSearch == nil || in.WebSearch.Limit != 1 {
			return provider.Turn{}, fmt.Errorf("image call consumed the remaining search allowance")
		}
		if calls.Add(1) == 1 {
			return imageTurn(data), nil
		}
		return provider.Turn{Text: "The saved image and search were inspected.",
			Hosted: []provider.HostedCall{hostedCall("ws_after_image", false)}}, nil
	}}}})
	input := request(t)
	input.Auth, input.AllowWrite = provider.OAuth, true
	input.Browser = &browser.Policy{Caller: "work", Modes: []string{"search"}, MaxReads: 1, Priority: "interactive"}
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, run.ID); final.State != core.Completed || calls.Load() != 2 {
		t.Fatalf("image generation changed the web-search budget: %+v calls=%d", final, calls.Load())
	}
}

func TestHostedImageEligibilityPreservesRouteModeWriteAndApprovalBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name     string
		mode     string
		auth     provider.AuthMode
		write    bool
		approval string
		hosts    bool
		want     bool
	}{
		{"work subscription", "work", provider.OAuth, true, "", true, true},
		{"read only work", "work", provider.OAuth, false, "", true, false},
		{"plan only", "plan", provider.OAuth, false, "", true, false},
		{"API key", "work", provider.APIKey, true, "", true, false},
		{"exact action approval", "work", provider.OAuth, true, "ask", true, false},
		{"guarded actions", "work", provider.OAuth, true, "guarded", true, true},
		{"backend without tool", "work", provider.OAuth, true, "", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var seen atomic.Bool
			plain := backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
				seen.Store(in.ImageGeneration)
				return provider.Turn{Text: "no image requested"}, nil
			}}
			var adapter provider.Backend = plain
			if tc.hosts {
				adapter = imageBackend{plain}
			}
			engine := budgetEngine(t, adapter)
			input := request(t)
			input.Mode, input.Auth, input.AllowWrite, input.ApprovalPolicy = tc.mode, tc.auth, tc.write, tc.approval
			run, err := engine.Submit(t.Context(), input)
			if err != nil {
				t.Fatal(err)
			}
			if final := completed(t, engine, run.ID); final.State != core.Completed || seen.Load() != tc.want {
				t.Fatalf("wrong native image authority: %+v offered=%t", final, seen.Load())
			}
			entries, err := os.ReadDir(input.Workspace)
			if err != nil || len(entries) != 0 {
				t.Fatalf("merely offering a tool created output: %v %v", entries, err)
			}
		})
	}
}

func TestStartedHostedImageIsNeverAutomaticallyGeneratedAgain(t *testing.T) {
	var calls atomic.Int32
	adapter := imageBackend{backend{func(ctx context.Context, in provider.Input) (provider.Turn, error) {
		calls.Add(1)
		if err := provider.ReportProgress(ctx, provider.Progress{
			Kind: provider.ProgressToolCall, CallID: "ig_started", Name: "image_generation",
		}); err != nil {
			return provider.Turn{}, err
		}
		return provider.Turn{}, errors.Join(provider.ErrIncompleteStream, provider.ErrStreamIdle)
	}}}
	config := core.Config{Directory: t.TempDir(), Credentials: credentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: adapter}, RetryBaseDelay: time.Millisecond}
	engine, err := newTestEngine(t, t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	input := request(t)
	input.Auth, input.AllowWrite, input.MaxRetries = provider.OAuth, true, 3
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	final := completed(t, engine, run.ID)
	if final.State != core.Failed || calls.Load() != 1 || final.Failure == nil || final.Failure.Action != "stop" {
		t.Fatalf("an ambiguous hosted effect was retried: %+v calls=%d", final, calls.Load())
	}
	if final.Failure.RetrySafe || final.Failure.Effects != (core.RunEffects{}) {
		t.Fatalf("hosted image retry safety was lost or a local write was invented: %+v", final.Failure)
	}
	if err := engine.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := newTestEngine(t, t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	engine = reopened
	replayed, _, _, err := engine.Snapshot(run.ID, 0)
	if err != nil || replayed.Failure == nil || replayed.Failure.RetrySafe || calls.Load() != 1 {
		t.Fatalf("restart lost the unsafe interrupted-image outcome: %+v %v", replayed.Failure, err)
	}
}

func TestFailedImagePersistenceCannotSettleAsSuccess(t *testing.T) {
	for _, kind := range []string{"provider failure", "invalid image", "blocked directory", "ungranted output"} {
		t.Run(kind, func(t *testing.T) {
			input := request(t)
			input.Auth, input.AllowWrite = provider.OAuth, kind != "ungranted output"
			var calls atomic.Int32
			engine := budgetEngine(t, imageBackend{backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
				calls.Add(1)
				turn := imageTurn(imageBytes(t))
				switch kind {
				case "provider failure":
					turn.Hosted[0].Failed = true
				case "invalid image":
					turn.Hosted[0].Image = []byte("not an image")
				case "blocked directory":
					if err := os.WriteFile(filepath.Join(input.Workspace, "generated-images"), []byte("keep"), 0600); err != nil {
						return provider.Turn{}, err
					}
				}
				turn.Text = "Image generation succeeded."
				return turn, nil
			}}})
			run, err := engine.Submit(t.Context(), input)
			if err != nil {
				t.Fatal(err)
			}
			if final := completed(t, engine, run.ID); final.State != core.Failed || calls.Load() != 1 {
				t.Fatalf("image failure became success or automatic regeneration: %+v", final)
			}
			_, events, _, err := engine.Snapshot(run.ID, 0)
			if err != nil {
				t.Fatal(err)
			}
			results := 0
			for _, event := range events {
				if event.Message != nil && event.Message.Role == provider.ToolRole {
					var result savedImage
					if json.Unmarshal([]byte(event.Message.Content), &result) != nil || result.Status != "failed" ||
						result.Error == "" || result.FileSaved || !event.Message.IsError || len(event.Message.ResultImages) != 0 {
						t.Fatalf("failed output claimed a saved image: %+v", event.Message)
					}
					results++
				}
			}
			if results != 1 {
				t.Fatalf("failed image produced %d tool results", results)
			}
		})
	}
}

func TestImageInspectionRetryDoesNotRepeatCompletedImageEffect(t *testing.T) {
	var calls atomic.Int32
	engine := budgetEngine(t, imageBackend{backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		switch calls.Add(1) {
		case 1:
			return imageTurn(imageBytes(t)), nil
		case 2:
			return provider.Turn{}, &provider.HTTPError{Status: 503, HasRetryAfter: true}
		default:
			for _, message := range in.Messages {
				if message.Role == provider.ToolRole && len(message.ResultImages) == 1 &&
					len(in.ImageData[message.ResultImages[0].ID]) > 0 {
					return provider.Turn{Text: "The saved image was inspected."}, nil
				}
			}
			return provider.Turn{}, fmt.Errorf("inspection retry lost the image")
		}
	}}})
	input := request(t)
	input.Auth, input.AllowWrite, input.MaxRetries = provider.OAuth, true, 1
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, run.ID); final.State != core.Completed || calls.Load() != 3 {
		t.Fatalf("image receipt retry failed: %+v calls=%d", final, calls.Load())
	}
	entries, err := os.ReadDir(filepath.Join(input.Workspace, "generated-images"))
	if err != nil || len(entries) != 1 {
		t.Fatalf("inspection retry regenerated an image: %v %v", entries, err)
	}
}
