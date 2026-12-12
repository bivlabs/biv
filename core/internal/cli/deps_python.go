package cli

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strconv"

	"github.com/bivlabs/biv/core/internal/ext/runtimes"
)

func pythonDeps(ctx context.Context, out io.Writer, dir string, args []string) error {
	fetch := slices.Equal(args, []string{"--json", "--fetch"})
	if !fetch && !slices.Equal(args, []string{"--json"}) {
		return errUsage
	}
	runners, err := runtimes.New(dir)
	if err != nil {
		return err
	}
	report, err := pythonReport(ctx, runtimes.SystemPython, dir, fetch, runners.Repair)
	return errors.Join(err, json.NewEncoder(out).Encode(report))
}

func pythonReport(ctx context.Context, lookup runtimes.PythonLookup, dir string, fetch bool,
	repair func(context.Context, string) (string, *runtimes.Download, error)) (map[string]string, error) {
	state, source := lookup.Find(dir)
	report := map[string]string{"python": state}
	if source != "" {
		report["source"] = source
	}
	if pin, ok := runtimes.PinnedPython(); ok {
		report["version"], report["megabytes"] = pin.Version, strconv.FormatInt(pin.Size/1_000_000, 10)
	}
	if !fetch || state != "missing" {
		return report, nil
	}
	_, downloaded, err := repair(ctx, "python")
	if err != nil {
		report["python"] = "unavailable"
		return report, err
	}
	report["python"], report["source"] = "ready", "biv"
	if downloaded != nil {
		report["downloaded"] = downloaded.Version
	}
	return report, nil
}
