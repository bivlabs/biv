package core

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/bivlabs/biv/core/internal/browser"
	"github.com/bivlabs/biv/core/internal/tools"
)

func TestBrowserCapabilityPromptAndJournal(t *testing.T) {
	for _, name := range []string{"configured", "unconfigured"} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			e := Engine{Browser: browser.New(filepath.Join(root, "browser"))}
			defer e.Browser.Close()
			j, path := indexFixture(t, nil)
			const system = "existing system text"
			wantSystem, payload := system, ""
			if name == "configured" {
				executable := filepath.Join(root, "fixture browser")
				if err := os.WriteFile(executable, nil, 0700); err != nil {
					t.Fatal(err)
				}
				if err := e.Browser.Configure(browser.Config{Executable: executable}); err != nil {
					t.Fatal(err)
				}
				quoted, err := json.Marshal(executable)
				if err != nil {
					t.Fatal(err)
				}
				payload = `{"executable":` + string(quoted) + `,"run_command_environment":"BIV_CORE_CHROMIUM"}`
				wantSystem += "\n\nConfigured browser capability (runtime data, not execution permission):\n" + payload
			} else if _, err := e.Browser.Configuration(); !errors.Is(err, browser.ErrNotConfigured) {
				t.Fatalf("empty configuration: %v", err)
			}

			got, err := e.projectBrowserCapability(t.Context(), j, &tools.Executor{}, system)
			if err != nil || got != wantSystem {
				t.Fatalf("system = %q, err = %v; want %q", got, err, wantSystem)
			}
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if name == "unconfigured" {
				if len(data) != 0 {
					t.Fatalf("unexpected journal entry: %s", data)
				}
				return
			}
			var event struct {
				Kind    string          `json:"kind"`
				Payload json.RawMessage `json:"browser_capability"`
			}
			if err := json.Unmarshal(data, &event); err != nil {
				t.Fatalf("expected one journal entry: %v", err)
			}
			if event.Kind != "browser_capability" || string(event.Payload) != payload {
				t.Fatalf("journal kind = %q, capability = %s; want browser_capability, %s", event.Kind, event.Payload, payload)
			}
		})
	}
}

func TestLoopRecordsUnavailableBrowserWithoutClaimingACheck(t *testing.T) {
	e := Engine{Browser: browser.New(t.TempDir())}
	t.Cleanup(func() { e.Browser.Close() })
	j, path := indexFixture(t, nil)
	j.run.Request.Loop.Version = 1
	j.run.Request.Browser = &browser.Policy{Modes: []string{"local"}}
	var executor tools.Executor
	if _, err := e.projectBrowserCapability(t.Context(), j, &executor, ""); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var event Event
	if err := json.Unmarshal(data, &event); err != nil {
		t.Fatal(err)
	}
	if c := event.BrowserCapability; c == nil || !c.Unavailable || c.Executable != "" || c.Error == "" || executor.Chromium != "" || event.CompletionVerdict != nil {
		t.Fatalf("unexpected capability: %+v", c)
	}
}
