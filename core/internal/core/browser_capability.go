package core

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/bivlabs/biv/core/internal/browser"
	"github.com/bivlabs/biv/core/internal/tools"
)

const BrowserCapabilityHeader = "\n\nConfigured browser capability (runtime data, not execution permission):\n"

type BrowserCapability struct {
	Executable  string `json:"executable,omitempty"`
	Environment string `json:"run_command_environment,omitempty"`
	Error       string `json:"error,omitempty"`
	Unavailable bool   `json:"unavailable,omitempty"`
}

func (e *Engine) projectBrowserCapability(ctx context.Context, j *journal, executor *tools.Executor, system string) (string, error) {
	run, _ := j.state()
	var executable string
	var err error
	var capability BrowserCapability
	if run.Request.Loop.Version == 1 && (run.Request.Browser != nil || e.Browser.Installed) {
		executable, err = browser.LoopCapability(ctx, e.Browser)
		capability.Unavailable = err != nil
	} else {
		var config browser.Config
		config, err = e.Browser.Configuration()
		if errors.Is(err, browser.ErrNotConfigured) {
			return system, nil
		}
		executable = config.Executable
	}
	if err != nil {
		capability.Error = err.Error()
	} else {
		capability.Executable, capability.Environment = executable, "BIV_CORE_CHROMIUM"
		executor.Chromium = executable
	}
	if err := j.append(Event{Kind: "browser_capability", BrowserCapability: &capability}); err != nil {
		return "", err
	}
	data, err := json.Marshal(capability)
	if err != nil {
		return "", err
	}
	return system + BrowserCapabilityHeader + string(data), nil
}
