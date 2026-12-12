package cli_test

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/internal/cli"
	"github.com/bivlabs/biv/internal/client"
	"github.com/bivlabs/biv/internal/protocol"
)

const (
	slotsDocument   = `{"slots":[{"name":"work","primary":{"provider":"openai","auth":"oauth","model":"m"},"switch_at_percent":20,"stop_at_percent":3,"future":9007199254740993}],"extra":{"kept":true}}`
	defaultDocument = `{"default":{"provider":"openai","auth":"oauth","model":"m","effort":"high","future":9007199254740993}}`
)

type modelRun struct {
	out, errOut string
	err         error
}

func runModels(t *testing.T, h harness, stdin io.Reader, args ...string) modelRun {
	t.Helper()
	var out, errOut bytes.Buffer
	err := cli.Run(bounded(t), append([]string{"--core-socket", h.socket}, args...),
		cli.Streams{In: stdin, Out: &out, Err: &errOut})
	return modelRun{out.String(), errOut.String(), err}
}

func TestModelsSetThenReadRoundTripsEngineJSON(t *testing.T) {
	for _, tc := range []struct{ name, path, document string }{
		{"slots", "/v1/models/slots", slotsDocument},
		{"default", "/v1/models/default", defaultDocument},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var stored atomic.Pointer[[]byte]
			h := newHarnessAnswering(t, []string{"/v1/models/slots"}, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != tc.path {
					t.Errorf("unexpected route %s %s", r.Method, r.URL)
				}
				switch r.Method {
				case http.MethodPut:
					body, err := io.ReadAll(r.Body)
					if err != nil {
						t.Error(err)
					}
					stored.Store(&body)
					sendJSON(t, w, string(body))
				case http.MethodGet:
					if body := stored.Load(); body != nil {
						sendJSON(t, w, string(*body))
					}
				default:
					t.Errorf("unexpected method %s", r.Method)
				}
			})
			set := runModels(t, h, strings.NewReader(tc.document), "models", tc.name, "set")
			if set.err != nil || set.out != tc.document+"\n" {
				t.Fatalf("set: out %q err %v", set.out, set.err)
			}
			if body := stored.Load(); body == nil || string(*body) != tc.document {
				t.Fatalf("engine received %v, want the document byte for byte", body)
			}
			read := runModels(t, h, nil, "models", tc.name)
			if read.err != nil || read.out != tc.document+"\n" {
				t.Fatalf("read: out %q err %v", read.out, read.err)
			}
		})
	}
}

func TestModelsSetRefusesATerminalOnStdin(t *testing.T) {
	terminal, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = terminal.Close() })
	var calls atomic.Int32
	h := newHarnessAnswering(t, []string{"/v1/models/slots"}, func(http.ResponseWriter, *http.Request) { calls.Add(1) })
	for _, name := range []string{"slots", "default"} {
		run := runModels(t, h, terminal, "models", name, "set")
		if cli.ExitCode(run.err) != cli.ExitUsage || errors.Is(run.err, protocol.ErrInvalid) || run.out != "" {
			t.Errorf("%s: exit %d out %q err %v", name, cli.ExitCode(run.err), run.out, run.err)
		}
	}
	if calls.Load() != 0 {
		t.Fatalf("a refused input reached the engine %d times", calls.Load())
	}
}

func TestModelsEngineRefusalKeepsItsKindAndExitStatus(t *testing.T) {
	h := newHarnessAnswering(t, []string{"/v1/models/slots"}, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusConflict)
		sendJSON(t, w, `{"error":"refused","code":"route_not_allowed"}`)
	})
	existing := runModels(t, h, nil, "status", "run_1")
	if existing.err == nil || cli.ExitCode(existing.err) != cli.ExitRefused {
		t.Fatalf("the existing command's refusal: exit %d err %v", cli.ExitCode(existing.err), existing.err)
	}
	for _, args := range [][]string{
		{"models", "slots"}, {"models", "slots", "set"}, {"models", "default"}, {"models", "default", "set"},
	} {
		run := runModels(t, h, strings.NewReader(`{}`), args...)
		var refusal *client.HTTPError
		if !errors.As(run.err, &refusal) || refusal.Code != "route_not_allowed" || refusal.Status != http.StatusConflict {
			t.Errorf("%v: the engine's kind was lost: %v", args, run.err)
		}
		if cli.ExitCode(run.err) != cli.ExitCode(existing.err) || run.out != "" {
			t.Errorf("%v: exit %d out %q", args, cli.ExitCode(run.err), run.out)
		}
	}
}

func TestModelsRefuseUnparseableInputWithoutEchoingIt(t *testing.T) {
	const marker = "marker-7f3a91"
	var calls atomic.Int32
	h := newHarnessAnswering(t, []string{"/v1/models/slots"}, func(http.ResponseWriter, *http.Request) { calls.Add(1) })
	for _, name := range []string{"slots", "default"} {
		run := runModels(t, h, strings.NewReader(`{"slots": [`+marker), "models", name, "set")
		if cli.ExitCode(run.err) != cli.ExitUsage || run.out != "" {
			t.Errorf("%s: exit %d out %q err %v", name, cli.ExitCode(run.err), run.out, run.err)
		}
		if strings.Contains(run.out+run.errOut+run.err.Error(), marker) {
			t.Errorf("%s: the input was echoed back", name)
		}
	}
	if calls.Load() != 0 {
		t.Fatalf("unparseable input reached the engine %d times", calls.Load())
	}
}
