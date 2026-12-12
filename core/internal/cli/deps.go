package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"

	"github.com/bivlabs/biv/core/internal/browser"
	"github.com/bivlabs/biv/core/internal/ext/runtimes"
)

func (c command) deps(ctx context.Context, args []string) error {
	if len(args) > 0 && args[0] == "python" {
		return pythonDeps(ctx, c.io.Out, c.directory, args[1:])
	}
	check := slices.Equal(args, []string{"fetch", "--json", "--check"})
	structured := check || slices.Equal(args, []string{"fetch", "--json"})
	if !structured && !slices.Equal(args, []string{"fetch"}) {
		return errUsage
	}
	b := browser.New(filepath.Join(c.directory, "browser"))
	defer b.Close()
	runners, err := runtimes.New(c.directory)
	if err != nil {
		return err
	}
	ensure := runners.Ensure
	resolve := b.ResolveLoopExecutable
	if structured {
		ensure = runners.Repair
		resolve = b.RepairExecutable
	}
	return depsRun(ctx, c.io.Out, structured, check, resolve, ensure)
}

func depsRun(ctx context.Context, out io.Writer, structured, check bool,
	resolve func(context.Context) (string, *runtimes.Download, error),
	ensure func(context.Context, string) (string, *runtimes.Download, error)) error {
	said := out
	if structured {
		said = io.Discard
	}
	if check {
		ctx = runtimes.WithoutDownload(ctx)
	}
	state, err := fetchDeps(ctx, said, resolve, ensure)
	if structured {
		err = errors.Join(err, json.NewEncoder(out).Encode(state))
	}
	return err
}

func fetchDeps(ctx context.Context, out io.Writer,
	resolve func(context.Context) (string, *runtimes.Download, error),
	ensure func(context.Context, string) (string, *runtimes.Download, error)) (map[string]string, error) {
	state := map[string]string{"browser": "unchecked", "bun": "unchecked", "uv": "unchecked"}
	var errs []error
	var downloaded []string
	report := func(name string, download *runtimes.Download, err error) {
		switch {
		case errors.Is(err, runtimes.ErrWouldDownload):
			state[name] = "missing"
		case err != nil:
			state[name] = "unavailable"
			errs = append(errs, err)
		default:
			state[name] = "ready"
			if download == nil {
				return
			}
			downloaded = append(downloaded, name)
			if _, err := fmt.Fprintf(out, "Downloaded %s %s.\n", download.Name, download.Version); err != nil {
				errs = append(errs, err)
			}
		}
	}
	defer func() {
		if len(downloaded) > 0 {
			state["downloaded"] = strings.Join(downloaded, ",")
		}
	}()
	_, browserDownload, err := resolve(ctx)
	report("browser", browserDownload, err)
	for _, name := range []string{"bun", "uv"} {
		if err := ctx.Err(); err != nil {
			return state, errors.Join(append(errs, err)...)
		}
		_, download, err := ensure(ctx, name)
		report(name, download, err)
	}
	return state, errors.Join(errs...)
}
