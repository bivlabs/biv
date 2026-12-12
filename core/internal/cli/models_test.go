package cli_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/server"
)

func TestCLIEditsTheModelRosterThroughTheOperatorAPI(t *testing.T) {
	h := newHarness(t, func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "roster edits must not reach a provider", http.StatusBadRequest)
	})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	step := func(want []string, args ...string) {
		t.Helper()
		data, err := h.run(ctx, append([]string{"models", "roster"}, args...)...)
		var printed modelroster.Document
		if err != nil || json.Unmarshal(data, &printed) != nil || !slices.Equal(printed.Providers["openai"], want) {
			t.Fatalf("%v: %s %v", args, data, err)
		}
		stored, err := h.engine.Roster.Models("openai")
		if err != nil || !slices.Equal(stored, want) {
			t.Fatalf("%v stored %v %v", args, stored, err)
		}
	}
	step([]string{}, "list")
	step([]string{"gpt-6.1-sol"}, "add", "openai", "gpt-6.1-sol")
	step([]string{"gpt-6.1-sol", "gpt-6-luna"}, "add", "openai", "gpt-6-luna")
	step([]string{"gpt-6.1-sol", "gpt-6-luna"}, "add", "openai", "gpt-6.1-sol")
	step([]string{"gpt-6-luna"}, "remove", "openai", "gpt-6.1-sol")
	step([]string{"gpt-6-luna"}, "remove", "openai", "absent")
	for _, args := range [][]string{{}, {"list", "extra"}, {"add", "openai"}, {"rename", "openai", "x"},
		{"add", "gemini", "x"}, {"add", "openai", "bad id"}} {
		if _, err := h.run(ctx, append([]string{"models", "roster"}, args...)...); err == nil {
			t.Fatalf("%v accepted", args)
		}
	}
	step([]string{"gpt-6-luna"}, "list")
}

func TestCLISetsAndShowsTheModelSlotsThroughTheOperatorAPI(t *testing.T) {
	h := newHarness(t, func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "slot edits must not reach a provider", http.StatusBadRequest)
	})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	slots := func(data []byte) []modelroster.Slot {
		t.Helper()
		var set struct {
			Slots []modelroster.Slot `json:"slots"`
		}
		if err := json.Unmarshal(data, &set); err != nil {
			t.Fatalf("%s: %v", data, err)
		}
		return set.Slots
	}
	want := []modelroster.Slot{{Name: "build", Primary: modelroster.Choice{Provider: "openai", Auth: "oauth", Model: "gpt-6.1-sol"},
		Fallback: &modelroster.Choice{Provider: "anthropic", Auth: "oauth", Model: "claude-sonnet-5-5"}, SwitchAt: 20, StopAt: 3}}
	document, err := json.Marshal(map[string]any{"slots": want})
	if err != nil {
		t.Fatal(err)
	}
	data, err := h.runInput(ctx, string(document), "models", "slots", "set")
	if err != nil || !reflect.DeepEqual(slots(data), want) {
		t.Fatalf("set printed %s: %v", data, err)
	}
	if data, err := h.run(ctx, "models", "slots"); err != nil || !reflect.DeepEqual(slots(data), want) {
		t.Fatalf("the slots were not kept: %s %v", data, err)
	}
	for name, input := range map[string]string{
		"API-key route":  `{"slots":[{"name":"build","primary":{"provider":"openai","auth":"api-key","model":"gpt-6.1-sol"},"switch_at_percent":20,"stop_at_percent":3}]}`,
		"unknown field":  `{"slots":[],"default":{}}`,
		"not JSON":       `build openai gpt-6.1-sol`,
		"lines reversed": `{"slots":[{"name":"build","primary":{"provider":"openai","auth":"oauth","model":"gpt-6.1-sol"},"switch_at_percent":3,"stop_at_percent":20}]}`,
	} {
		if _, err := h.runInput(ctx, input, "models", "slots", "set"); err == nil {
			t.Fatalf("%s was accepted", name)
		}
	}
	if _, err := h.run(ctx, "models", "slots", "list"); err == nil {
		t.Fatal("an unknown slots action was accepted")
	}
	if data, err := h.run(ctx, "models", "slots"); err != nil || !reflect.DeepEqual(slots(data), want) {
		t.Fatalf("a refused set changed the slots: %s %v", data, err)
	}
}

func TestCLIInspectsAndAppliesProviderModelLimitsBeforeGeneration(t *testing.T) {
	var models, counts, generations atomic.Int32
	h := newHarnessWith(t, func(w http.ResponseWriter, r *http.Request) {
		if _, err := io.Copy(io.Discard, r.Body); err != nil {
			t.Error(err)
			return
		}
		switch r.URL.Path {
		case "/v1/models/fixture":
			models.Add(1)
			if _, err := fmt.Fprint(w, `{"id":"fixture","type":"model","max_input_tokens":512,"max_tokens":128,"capabilities":{"future":{"supported":true}}}`); err != nil {
				t.Error(err)
			}
		case "/v1/messages/count_tokens":
			counts.Add(1)
			if _, err := fmt.Fprint(w, `{"input_tokens":42}`); err != nil {
				t.Error(err)
			}
		case "/v1/messages":
			generations.Add(1)
			send(t, w, `{"type":"message_start","message":{"usage":{"input_tokens":42,"output_tokens":0}}}`,
				`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":"done"}}`,
				`{"type":"content_block_stop","index":0}`,
				`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":1}}`,
				`{"type":"message_stop"}`)
		default:
			http.Error(w, "unexpected metadata route", http.StatusBadRequest)
		}
	}, func(*server.Server) {})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	data, err := h.run(ctx, "models", "inspect", "--provider", "anthropic", "--auth", "api-key", "--model", "fixture")
	if err != nil {
		t.Fatal(err)
	}
	var info provider.ModelInfo
	if err := json.Unmarshal(data, &info); err != nil || info.ContextWindowTokens == nil || *info.ContextWindowTokens != 512 {
		t.Fatalf("CLI metadata projection failed: %+v %v", info, err)
	}
	_, err = h.run(ctx, "run", "--provider", "anthropic", "--auth", "api-key", "--model", "fixture",
		"--workspace", t.TempDir(), "--prompt", "work", "--max-tokens", "32", "--model-limits", "--context-margin-tokens", "16")
	if err != nil || models.Load() != 2 || counts.Load() != 1 || generations.Load() != 1 {
		t.Fatalf("model limits were not applied before generation: %v model=%d count=%d generation=%d", err, models.Load(), counts.Load(), generations.Load())
	}
}

func TestCLIPinsAndClearsTheDefaultRouteThroughTheAPI(t *testing.T) {
	h := newHarness(t, func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "pinning a default must not reach a provider", http.StatusBadRequest)
	})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	step := func(want *modelroster.Default, args ...string) {
		t.Helper()
		data, err := h.run(ctx, append([]string{"models", "default"}, args...)...)
		var printed struct {
			Default *modelroster.Default `json:"default"`
		}
		if err != nil || json.Unmarshal(data, &printed) != nil || !reflect.DeepEqual(printed.Default, want) {
			t.Fatalf("%v: %s %v", args, data, err)
		}
		stored, err := h.engine.Roster.Default()
		if err != nil || !reflect.DeepEqual(stored, want) {
			t.Fatalf("%v stored %+v %v", args, stored, err)
		}
	}
	step(nil)
	pinned := &modelroster.Default{Provider: "openai", Auth: "oauth", Model: "gpt-6.1-sol", Effort: "high"}
	step(pinned, "set", "openai", "gpt-6.1-sol", "high")
	for _, args := range [][]string{{"set", "openai"}, {"set", "gemini", "x"}, {"set", "openai", "bad id"}, {"clear", "extra"}, {"show"}} {
		if _, err := h.run(ctx, append([]string{"models", "default"}, args...)...); err == nil {
			t.Fatalf("%v accepted", args)
		}
	}
	step(pinned)
	step(&modelroster.Default{Provider: "anthropic", Auth: "oauth", Model: "claude-sonnet-5-5"}, "set", "anthropic", "claude-sonnet-5-5")
	step(nil, "clear")
}
