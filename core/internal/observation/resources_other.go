//go:build !darwin

package observation

import "context"

func collectOS(_ context.Context, _ string, report *Resources) {
	report.Errors["host"] = "host memory, load and disk measurements are supported on macOS only"
}
