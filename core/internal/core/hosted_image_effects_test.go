package core_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestImageStoreFailurePreservesPublishedFileFailureAndProviderUsage(t *testing.T) {
	data, directory := imageBytes(t), t.TempDir()
	if err := os.Mkdir(filepath.Join(directory, "images"), 0700); err != nil {
		t.Fatal(err)
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(data))
	if err := os.WriteFile(filepath.Join(directory, "images", digest+".image"), []byte("corrupt"), 0600); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	adapter := imageBackend{backend{func(context.Context, provider.Input) (provider.Turn, error) {
		calls.Add(1)
		turn := imageTurn(data)
		turn.Usage = provider.Usage{Known: true, InputTokens: 7, OutputTokens: 3}
		return turn, nil
	}}}
	engine, err := newTestEngine(t, t.Context(), core.Config{Directory: directory, Credentials: credentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: adapter}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	input := request(t)
	input.Auth, input.AllowWrite = provider.OAuth, true
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	final := completed(t, engine, run.ID)
	if final.State != core.Failed || calls.Load() != 1 {
		t.Fatalf("partial storage failure became success or regeneration: %+v", final)
	}
	if final.Failure == nil || final.Failure.RetrySafe {
		t.Fatalf("published image was incorrectly safe to repeat: %+v", final.Failure)
	}
	_, events, _, err := engine.Snapshot(run.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	results, effects, usage := 0, 0, 0
	for _, event := range events {
		switch {
		case event.Kind == "file_write_finished":
			if event.File == nil || event.File.Outcome != "applied" || event.File.After == nil || event.File.After.SHA256 != digest {
				t.Fatalf("published effect was lost: %+v", event.File)
			}
			effects++
		case event.Message != nil && event.Message.Role == provider.ToolRole:
			var result savedImage
			if err := json.Unmarshal([]byte(event.Message.Content), &result); err != nil {
				t.Fatal(err)
			}
			actual, err := os.ReadFile(filepath.Join(input.Workspace, result.Path))
			if err != nil || !bytes.Equal(actual, data) || result.Status != "failed" || !result.FileSaved ||
				result.Outcome != "applied" || result.Error == "" || !event.Message.IsError || len(event.Message.ResultImages) != 0 {
				t.Fatalf("partial file was hidden or claimed fully successful: %+v %v", result, err)
			}
			results++
		case event.Kind == "usage":
			if event.Usage == nil || !event.Usage.Known || event.Usage.InputTokens != 7 || event.Usage.OutputTokens != 3 {
				t.Fatalf("provider usage changed after storage failure: %+v", event.Usage)
			}
			usage++
		}
	}
	if results != 1 || effects != 1 || usage != 1 {
		t.Fatalf("incomplete partial-effect accounting: results=%d effects=%d usage=%d", results, effects, usage)
	}
}

func TestGeneratedImageRemainsSavedWhenInspectionExceedsTurnBudget(t *testing.T) {
	engine := budgetEngine(t, imageBackend{backend{func(context.Context, provider.Input) (provider.Turn, error) {
		return imageTurn(imageBytes(t)), nil
	}}})
	input := request(t)
	input.Auth, input.AllowWrite, input.MaxTurns = provider.OAuth, true, 1
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, run.ID); final.State != core.Failed {
		t.Fatalf("image generation bypassed required final inspection: %+v", final)
	}
	entries, err := os.ReadDir(filepath.Join(input.Workspace, "generated-images"))
	if err != nil || len(entries) != 1 {
		t.Fatalf("completed file effect was discarded: %v %v", entries, err)
	}
}
