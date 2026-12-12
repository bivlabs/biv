package core_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/browser"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestBrowserCapabilityPeer(t *testing.T) {
	if len(os.Args) == 0 || os.Args[len(os.Args)-1] != "browser-capability-peer" {
		return
	}
	fmt.Print(os.Getenv("BIV_CORE_CHROMIUM"))
	os.Exit(0)
}

func TestBrowserCapabilityAndCommandEnvironmentUseOnlySelectedExecutable(t *testing.T) {
	t.Setenv("BIV_CORE_CHROMIUM", "/unselected-inherited-value")
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, selected := range []bool{false, true} {
		t.Run(fmt.Sprint(selected), func(t *testing.T) {
			adapter := backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
				if len(in.Messages) == 1 {
					_, data, found := strings.Cut(in.System, core.BrowserCapabilityHeader)
					if found != selected {
						return provider.Turn{}, fmt.Errorf("browser capability appeared without selection")
					}
					if selected {
						var capability core.BrowserCapability
						if json.NewDecoder(strings.NewReader(data)).Decode(&capability) != nil ||
							capability.Executable != executable || capability.Environment != "BIV_CORE_CHROMIUM" {
							return provider.Turn{}, fmt.Errorf("model capability differs from runtime selection")
						}
					}
					args, _ := json.Marshal(map[string]any{"argv": []string{executable, "-test.run=^TestBrowserCapabilityPeer$", "--", "browser-capability-peer"}, "timeout_seconds": 5})
					return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "inspect", Name: "run_command", Arguments: args}}}, nil
				}
				message := in.Messages[len(in.Messages)-1]
				var response struct {
					Output string `json:"output"`
				}
				want := ""
				if selected {
					want = executable
				}
				if message.IsError || json.Unmarshal([]byte(message.Content), &response) != nil || response.Output != want {
					return provider.Turn{}, fmt.Errorf("command inherited an unselected or different executable: %s", message.Content)
				}
				return provider.Turn{Text: "Observed selected capability without changing permissions."}, nil
			}}
			engine := budgetEngine(t, adapter)
			if selected {
				if err := engine.Browser.Configure(browser.Config{Executable: executable}); err != nil {
					t.Fatal(err)
				}
			}
			input := request(t)
			input.AllowExec, input.MaxTurns = true, 2
			run, err := engine.Submit(t.Context(), input)
			if err != nil {
				t.Fatal(err)
			}
			if final := completed(t, engine, run.ID); final.State != core.Completed {
				t.Fatal(final)
			}
			if selected {
				event := runEvent(t, engine, run.ID, func(e core.Event) bool { return e.BrowserCapability != nil })
				if event.BrowserCapability.Executable != executable {
					t.Fatal("selected capability was not durably recorded")
				}
			}
		})
	}
}
