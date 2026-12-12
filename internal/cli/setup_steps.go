package cli

import (
	"context"
	"errors"
	"slices"

	"github.com/bivlabs/biv/internal/activation"
)

type setupEnv struct {
	ctx                   context.Context
	reg                   activation.Registration
	release               setupRelease
	signInOnly            bool
	talk                  *setupTalk
	report                *setupReceipt
	paths                 localPaths
	mac                   setupMacPlace
	shellHintsBeforeCheck func()
}

type setupStep func(setupEnv) error

var setupSteps = []setupStep{setupComputer, setupDependencies, setupPython, setupCodeChecks, setupShellHints}

func runSetupSteps(env setupEnv) error {
	var errs []error
	for _, step := range setupSteps {
		if err := step(env); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func setupDependencies(env setupEnv) error {
	deps := []string{"browser", "bun", "uv"}
	if status, _ := activation.CheckSetupDeps(env.ctx, env.reg); slices.ContainsFunc(deps, func(id string) bool { return status[id] == "missing" }) {
		if err := talkTell(env.talk, setupDepsFetching); err != nil {
			return err
		}
	}
	states, err := activation.FetchSetupDeps(env.ctx, env.reg)
	if err != nil {
		env.report.Details["dependencies"] = err.Error()
	}
	for _, id := range deps {
		state := states[id]
		if state == "" {
			state = "unchecked"
		}
		env.report.set(id, state, "biv setup --repair")
		if state != "ready" && err == nil {
			err = errSetupDependencies
		}
	}
	if err != nil {
		return err
	}
	if states["downloaded"] != "" {
		return talkTell(env.talk, setupDepsDownloaded)
	}
	return talkTell(env.talk, setupDepsHere)
}
