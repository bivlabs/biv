package activation_test

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/internal/activation"
	"github.com/bivlabs/biv/internal/protocol"
)

func TestMain(m *testing.M) {
	if os.Getenv("BIV_TEST_SETUP_HELPER") == "1" {
		os.Exit(runSetupFixture())
	}
	if mode := os.Getenv("BIV_TEST_DEPS_HELPER"); mode != "" {
		os.Exit(runDepsFixture(mode))
	}
	if os.Getenv("BIV_TEST_PREPARATION_HELPER") != "1" {
		os.Exit(m.Run())
	}
	if err := runPreparationFixture(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}

func runPreparationFixture() error {
	if len(os.Args) != 5 || os.Args[1] != "--data-dir" ||
		os.Args[3] != "prepare" || os.Args[4] != "--request-stdin" {
		return fmt.Errorf("unsupported fixture invocation")
	}
	directory := os.Args[2]
	var request protocol.PreparationRequest
	if err := json.NewDecoder(os.Stdin).Decode(&request); err != nil {
		return err
	}
	if request.Version != 1 || !slices.Contains(request.RequiredFeatures, protocol.PreparationFeature) ||
		!slices.Contains(request.RequiredFeatures, protocol.ClientFeature) {
		return fmt.Errorf("unsupported preparation protocol")
	}
	marker, err := os.OpenFile(filepath.Join(directory, "preparation-calls"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	if _, err := marker.WriteString("called\n"); err != nil {
		return errors.Join(err, marker.Close())
	}
	if err := marker.Close(); err != nil {
		return err
	}
	mode := os.Getenv("BIV_TEST_PREPARATION_MODE")
	if mode == "fail" {
		return fmt.Errorf("PRIVATE_FIXTURE_VALUE must not appear in a user-facing error")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", filepath.Join(directory, "core.sock"))
		}}}
	httpRequest, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://fixture/v1/health", nil)
	if err != nil {
		return err
	}
	response, err := client.Do(httpRequest)
	if err != nil {
		return err
	}
	var info protocol.RuntimeInfo
	decodeErr := json.NewDecoder(response.Body).Decode(&info)
	closeErr := response.Body.Close()
	if decodeErr != nil {
		return decodeErr
	}
	if closeErr != nil {
		return closeErr
	}
	receipt := protocol.PreparationReceipt{Version: 1, Runtime: info}
	switch mode {
	case "directory":
		receipt.Runtime.Directory = filepath.Join(directory, "other-profile")
	case "socket":
		receipt.Runtime.Socket = filepath.Join(directory, "other.sock")
	case "version":
		receipt.Version = 2
	case "feature":
		receipt.Runtime.Features = nil
	case "oversize":
		_, err := io.CopyN(os.Stdout, &fixtureBytes{}, (64<<10)+1)
		return err
	}
	if err := json.NewEncoder(os.Stdout).Encode(receipt); err != nil {
		return err
	}
	if mode == "trailing" {
		_, err := fmt.Fprintln(os.Stdout, "{}")
		return err
	}
	return nil
}

type fixtureBytes struct{}

func (*fixtureBytes) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 'x'
	}
	return len(p), nil
}

type runtimeFixture struct {
	directory    string
	socket       string
	registration activation.Registration
	server       *httptest.Server
	health       atomic.Int32
	runs         atomic.Int32
	entered      chan struct{}
	requireToken atomic.Bool
}

func runtimeBoundary(t *testing.T, blockFirst bool) *runtimeFixture {
	t.Helper()
	directory, err := os.MkdirTemp("/tmp", "biv-activation-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(directory); err != nil {
			t.Error(err)
		}
	})
	fixture := &runtimeFixture{directory: directory, socket: filepath.Join(directory, "core.sock"),
		entered: make(chan struct{})}
	listener, err := net.Listen("unix", fixture.socket)
	if err != nil {
		t.Fatal(err)
	}
	info := protocol.RuntimeInfo{Product: "biv-core", Version: 1, InstanceID: rand.Text(), PID: os.Getpid(),
		Socket: fixture.socket, Directory: directory, GoVersion: "fixture",
		Features: []string{protocol.PreparationFeature, protocol.ClientFeature}}
	fixture.server = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/health":
			if fixture.health.Add(1) == 1 && blockFirst {
				close(fixture.entered)
				<-r.Context().Done()
				return
			}
			if err := json.NewEncoder(w).Encode(info); err != nil {
				t.Error(err)
			}
		case "/v1/runs":
			if fixture.requireToken.Load() && r.Header.Get("Authorization") != "Bearer fixture-client-token" {
				http.Error(w, "client capability required", http.StatusUnauthorized)
				return
			}
			fixture.runs.Add(1)
			if _, err := fmt.Fprintln(w, "[]"); err != nil {
				t.Error(err)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	if err := fixture.server.Listener.Close(); err != nil {
		t.Fatal(err)
	}
	fixture.server.Listener = listener
	fixture.server.Start()
	t.Cleanup(fixture.server.Close)
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(executable)
	if err != nil {
		t.Fatal(err)
	}
	fixture.registration = activation.Registration{Version: 1, Executable: executable,
		SHA256: fmt.Sprintf("%x", sha256.Sum256(data)), Directory: directory}
	t.Setenv("BIV_TEST_PREPARATION_HELPER", "1")
	t.Setenv("BIV_TEST_PREPARATION_MODE", "")
	return fixture
}

func (f *runtimeFixture) writeRegistration(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	f.registration.CapabilityFile = filepath.Join(filepath.Dir(path), "client.json")
	delivery, err := json.Marshal(struct {
		Version int    `json:"version"`
		Socket  string `json:"socket"`
		Token   string `json:"token"`
	}{1, f.socket, "fixture-client-token"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.registration.CapabilityFile, delivery, 0600); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(f.registration)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
}
