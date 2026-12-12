package cli_test

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/cli"
)

var diagnosticsBundle = p.TurnDiagnostics{Turn: "run_1", Thread: "thread_1", State: "failed",
	Failure: &p.DiagnosticsFailure{Category: "rate_limit", FailureReason: "rate_limit_unknown", HTTPStatus: 429},
	Log:     []p.DiagnosticsLine{{Sequence: 1, Time: time.Unix(1, 0).UTC(), Kind: "state", Detail: "state=failed"}},
	Bodies:  []p.DiagnosticsBody{{ID: "body_1", FailureReason: "rate_limit_unknown", Body: "[secret]", BodyBytes: 40}},
	Masked:  p.ExportMasked{Secrets: 2, HomePaths: 1}}

type diagnosticsPeer struct {
	mu    sync.Mutex
	calls []string
}

func serveDiagnostics(t *testing.T, socket string) *diagnosticsPeer {
	t.Helper()
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	peer := &diagnosticsPeer{}
	var workers sync.WaitGroup
	workers.Go(func() {
		for {
			c, err := listener.Accept()
			if err != nil {
				if !errors.Is(err, net.ErrClosed) {
					t.Error(err)
				}
				return
			}
			workers.Go(func() {
				defer c.Close()
				if err := c.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
					t.Error(err)
					return
				}
				if err := peer.serve(c); err != nil {
					t.Error(err)
				}
			})
		}
	})
	t.Cleanup(func() { listener.Close(); workers.Wait() })
	return peer
}

func (s *diagnosticsPeer) serve(c net.Conn) error {
	r := bufio.NewReader(c)
	for {
		line, err := r.ReadBytes('\n')
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		req, fault := p.Decode(line)
		if fault != nil {
			return fault
		}
		s.mu.Lock()
		s.calls = append(s.calls, req.Method)
		s.mu.Unlock()
		var result any
		switch req.Method {
		case "session/initialize":
			var q p.InitializeParams
			if err := json.Unmarshal(req.Params, &q); err != nil {
				return err
			}
			if q.Credential != "fixture-manage" || q.Features == nil || len(q.Features) != 0 {
				return errors.New("not a diagnostics management handshake")
			}
			result = p.InitializeResult{Protocol: p.Version, Incarnation: "test", Features: p.Features}
		case p.TurnDiagnosticsMethod:
			var q p.TurnDiagnosticsParams
			if err := json.Unmarshal(req.Params, &q); err != nil || q.Turn != "run_1" {
				return errors.New("wrong turn")
			}
			result = diagnosticsBundle
		default:
			return errors.New("unexpected method " + req.Method)
		}
		raw, err := json.Marshal(result)
		if err != nil {
			return err
		}
		reply, err := p.Encode(p.Message{ID: req.ID, Result: raw})
		if err != nil {
			return err
		}
		if _, err := c.Write(reply); err != nil {
			return err
		}
	}
}

func (s *diagnosticsPeer) seen() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.calls)
}

func diagnosticsRun(t *testing.T, args ...string) (*diagnosticsPeer, string, error) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dir := t.TempDir()
	socket := filepath.Join(dir, "rpc.sock")
	capability := filepath.Join(dir, "manage.json")
	raw, err := json.Marshal(map[string]any{"version": 1, "socket": socket, "token": "fixture-manage"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(capability, raw, 0600); err != nil {
		t.Fatal(err)
	}
	peer := serveDiagnostics(t, socket)
	var out bytes.Buffer
	err = cli.Run(bounded(t), append([]string{"--core-socket", socket, "--management-capability-file", capability, "diagnostics"}, args...),
		cli.Streams{In: strings.NewReader(""), Out: &out, Err: io.Discard})
	return peer, out.String(), err
}

func diagnosticsSaved(t *testing.T, folder, out string) {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(folder, "biv-diagnostics-run_1-*.json"))
	if err != nil || len(files) != 1 {
		t.Fatalf("saved files %v: %v", files, err)
	}
	info, err := os.Stat(files[0])
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("file mode %v: %v", info, err)
	}
	data, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	var got p.TurnDiagnostics
	if err := json.Unmarshal(data, &got); err != nil || !reflect.DeepEqual(got, diagnosticsBundle) {
		t.Fatalf("saved bundle %s: %v", data, err)
	}
	if !strings.Contains(out, files[0]) {
		t.Fatalf("output does not name %s: %q", files[0], out)
	}
}

func TestDiagnosticsSavesThePrivateBundle(t *testing.T) {
	t.Setenv("TMPDIR", "/tmp")
	folder := t.TempDir()
	peer, out, err := diagnosticsRun(t, "run_1", "--out", folder)
	if err != nil {
		t.Fatal(err)
	}
	diagnosticsSaved(t, folder, out)
	if calls := peer.seen(); !slices.Equal(calls, []string{"session/initialize", p.TurnDiagnosticsMethod}) {
		t.Fatal(calls)
	}
}

func TestDiagnosticsDefaultsToTheExportFolder(t *testing.T) {
	t.Setenv("TMPDIR", "/tmp")
	work, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(work)
	_, out, err := diagnosticsRun(t, "run_1")
	if err != nil {
		t.Fatal(err)
	}
	diagnosticsSaved(t, work, out)
}

func TestDiagnosticsJSONPrintsTheSavedBundle(t *testing.T) {
	t.Setenv("TMPDIR", "/tmp")
	folder := t.TempDir()
	_, out, err := diagnosticsRun(t, "run_1", "--out", folder, "--json")
	if err != nil {
		t.Fatal(err)
	}
	decoder := json.NewDecoder(strings.NewReader(out))
	decoder.DisallowUnknownFields()
	var printed p.TurnDiagnostics
	if err := decoder.Decode(&printed); err != nil {
		t.Fatalf("stdout %q: %v", out, err)
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		t.Fatalf("more than one JSON value on stdout: %q", out)
	}
	files, err := filepath.Glob(filepath.Join(folder, "biv-diagnostics-run_1-*.json"))
	if err != nil || len(files) != 1 {
		t.Fatalf("saved files %v: %v", files, err)
	}
	data, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	var saved p.TurnDiagnostics
	if err := json.Unmarshal(data, &saved); err != nil || !reflect.DeepEqual(printed, saved) || !reflect.DeepEqual(printed, diagnosticsBundle) {
		t.Fatalf("printed %+v, saved %s: %v", printed, data, err)
	}
}
