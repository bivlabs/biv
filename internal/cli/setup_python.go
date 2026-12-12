package cli

import (
	"fmt"
	"strings"

	"github.com/bivlabs/biv/internal/activation"
)

func setupPython(env setupEnv) error {
	if env.signInOnly {
		return nil
	}
	states, err := activation.SetupPython(env.ctx, env.reg, false)
	if err == nil && states["python"] == "missing" {
		version := pythonMajorMinor(states["version"])
		if err := talkTellText(env.talk, setupSaysStarting, pythonDownloadLine(env.talk.lang, states)); err != nil {
			return err
		}
		states, err = activation.SetupPython(env.ctx, env.reg, true)
		if states["downloaded"] != "" {
			env.report.Details["python"] = "downloaded " + states["downloaded"]
		}
		if err == nil && states["python"] == "ready" {
			if err := talkTell(env.talk, setupPythonReady, version); err != nil {
				return err
			}
		}
	}
	state := states["python"]
	switch state {
	case "ready", "unsupported":
		env.report.set("python", state, "")
		return nil
	case "":
		state = "unchecked"
	case "missing":
		state = "unavailable"
	}
	if err != nil {
		env.report.Details["python"] = err.Error()
	} else {
		err = errSetupDependencies
	}
	env.report.set("python", state, "biv setup --repair")
	return err
}

func pythonDownloadLine(lang string, states map[string]string) string {
	return fmt.Sprintf(setupSay(lang, setupPythonFetching), pythonMajorMinor(states["version"]), states["megabytes"])
}

func pythonMajorMinor(version string) string {
	if major, rest, ok := strings.Cut(version, "."); ok {
		minor, _, _ := strings.Cut(rest, ".")
		return major + "." + minor
	}
	return version
}
