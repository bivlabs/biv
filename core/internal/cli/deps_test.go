package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/core/internal/ext/runtimes"
)

func TestDepsFetchReportsOnlyMissingDependencies(t *testing.T) {
	cache := map[string]bool{"browser": true}
	ensure := func(_ context.Context, name string) (string, *runtimes.Download, error) {
		if cache[name] {
			return name, nil, nil
		}
		cache[name] = true
		return name, &runtimes.Download{Name: name, Version: "fixture"}, nil
	}
	resolve := func(ctx context.Context) (string, *runtimes.Download, error) { return ensure(ctx, "browser") }
	for _, want := range []string{"Downloaded bun fixture.\nDownloaded uv fixture.\n", "", "Downloaded browser fixture.\n"} {
		if want == "Downloaded browser fixture.\n" {
			delete(cache, "browser")
		}
		var out bytes.Buffer
		if _, err := fetchDeps(t.Context(), &out, resolve, ensure); err != nil || out.String() != want {
			t.Fatalf("output %q, error %v; want %q", out.String(), err, want)
		}
	}
	var out bytes.Buffer
	if err := Run(t.Context(), []string{"--data-dir", t.TempDir(), "deps", "fetch", "unexpected"}, Streams{Out: &out, Err: &out}); !errors.Is(err, errUsage) {
		t.Fatalf("unexpected argument not rejected: %v", err)
	}
}

func TestFetchDepsKeepsIndependentResults(t *testing.T) {
	fault := errors.New("fixture")
	state, err := fetchDeps(t.Context(), io.Discard,
		func(context.Context) (string, *runtimes.Download, error) { return "", nil, fault },
		func(_ context.Context, name string) (string, *runtimes.Download, error) {
			if name == "bun" {
				return "", nil, fault
			}
			return name, nil, nil
		})
	if !errors.Is(err, fault) || !maps.Equal(state, map[string]string{
		"browser": "unavailable", "bun": "unavailable", "uv": "ready",
	}) {
		t.Fatal(state, err)
	}
}

func TestDepsFetchRefusesAnUnknownArgument(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("PATH", t.TempDir())
	dir := t.TempDir()
	var out bytes.Buffer
	if err := Run(t.Context(), []string{"--data-dir", dir, "deps", "fetch", "--json", "extra"}, Streams{Out: &out, Err: &out}); !errors.Is(err, errUsage) {
		t.Fatal("an unknown argument after --json was not a usage error", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 0 {
		t.Fatal(entries, err)
	}
}

func depsFixture(t *testing.T, cache map[string]bool) (resolve func(context.Context) (string, *runtimes.Download, error),
	ensure func(context.Context, string) (string, *runtimes.Download, error), requests *atomic.Int32) {
	t.Helper()
	requests = &atomic.Int32{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		io.WriteString(w, "archive")
	}))
	t.Cleanup(server.Close)
	sum := sha256.Sum256([]byte("archive"))
	ensure = func(ctx context.Context, name string) (string, *runtimes.Download, error) {
		if cache[name] {
			return name, nil, nil
		}
		stage, err := os.MkdirTemp(t.TempDir(), name)
		if err != nil {
			return "", nil, err
		}
		if err := runtimes.DownloadVerified(ctx, server.Client(), server.URL+"/"+name, hex.EncodeToString(sum[:]), 64, stage+"/archive"); err != nil {
			return "", nil, err
		}
		cache[name] = true
		return name, &runtimes.Download{Name: name, Version: "fixture"}, nil
	}
	resolve = func(ctx context.Context) (string, *runtimes.Download, error) { return ensure(ctx, "browser") }
	return resolve, ensure, requests
}

func TestDepsCheckAgreesWithTheFetch(t *testing.T) {
	for _, have := range [][]string{nil, {"browser"}, {"bun", "uv"}, {"browser", "bun", "uv"}} {
		cache := map[string]bool{}
		for _, name := range have {
			cache[name] = true
		}
		resolve, ensure, requests := depsFixture(t, cache)
		var out bytes.Buffer
		if err := depsRun(t.Context(), &out, true, true, resolve, ensure); err != nil {
			t.Fatal(have, err)
		}
		var checked map[string]string
		if err := json.Unmarshal(out.Bytes(), &checked); err != nil || requests.Load() != 0 || len(cache) != len(have) {
			t.Fatalf("%v: the check downloaded (%d requests) or did not report: %q %v", have, requests.Load(), out.String(), err)
		}
		var missing []string
		for _, name := range []string{"browser", "bun", "uv"} {
			if checked[name] == "missing" {
				missing = append(missing, name)
			} else if checked[name] != "ready" {
				t.Fatal(have, checked)
			}
		}
		out.Reset()
		if err := depsRun(t.Context(), &out, true, false, resolve, ensure); err != nil {
			t.Fatal(have, err)
		}
		var fetched map[string]string
		if err := json.Unmarshal(out.Bytes(), &fetched); err != nil {
			t.Fatal(err)
		}
		downloaded, listed := fetched["downloaded"]
		if downloaded != strings.Join(missing, ",") || listed != (len(missing) > 0) || int(requests.Load()) != len(missing) {
			t.Fatalf("%v: check said %v missing, fetch downloaded %q (listed %t) with %d requests", have, missing, downloaded, listed, requests.Load())
		}
	}
	resolve, ensure, _ := depsFixture(t, map[string]bool{"browser": true})
	var out bytes.Buffer
	if err := depsRun(t.Context(), &out, false, false, resolve, ensure); err != nil ||
		out.String() != "Downloaded bun fixture.\nDownloaded uv fixture.\n" {
		t.Fatalf("text output %q, %v", out.String(), err)
	}
}
