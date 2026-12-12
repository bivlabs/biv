package policy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPolicyPeer(t *testing.T) {
	if len(os.Args) < 2 || os.Args[len(os.Args)-2] != "policy-peer" {
		return
	}
	input, err := io.ReadAll(os.Stdin)
	if err != nil {
		os.Exit(2)
	}
	switch os.Args[len(os.Args)-1] {
	case "echo":
		if _, err := os.Stdout.Write(input); err != nil {
			os.Exit(3)
		}
	case "environment":
		_, secret := os.LookupEnv("BIV_CORE_POLICY_TEST_SECRET")
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"secret_present": secret, "home": os.Getenv("HOME"), "gorace": os.Getenv("GORACE")})
	case "race":
		var value int
		started, done := make(chan struct{}), make(chan struct{}, 2)
		for range 2 {
			go func() {
				<-started
				value++
				done <- struct{}{}
			}()
		}
		close(started)
		<-done
		<-done
		_ = json.NewEncoder(os.Stdout).Encode(value)
	case "fail":
		_, _ = os.Stdout.WriteString("partial decision")
		_, _ = os.Stderr.WriteString("fixture failure")
		os.Exit(7)
	case "overflow":
		_, _ = os.Stdout.Write(bytes.Repeat([]byte("x"), MaxOutputBytes+1))
	case "wait":
		var address struct {
			Address string `json:"address"`
		}
		if json.Unmarshal(input, &address) != nil {
			os.Exit(4)
		}
		connection, err := net.Dial("tcp", address.Address)
		if err != nil {
			os.Exit(5)
		}
		if _, err := connection.Write([]byte{1}); err != nil {
			os.Exit(6)
		}
		_, _ = connection.Read(make([]byte, 1))
		_ = connection.Close()
	default:
		os.Exit(8)
	}
	os.Exit(0)
}

func installedPeer(t *testing.T) (*Registry, Artifact) {
	t.Helper()
	registry, err := Open(filepath.Join(t.TempDir(), "artifacts"))
	if err != nil {
		t.Fatalf("open private policy registry: %v", err)
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	artifact, err := registry.Install(executable)
	if err != nil {
		t.Fatalf("install policy peer: %v", err)
	}
	return registry, artifact
}

func TestPolicyRegistryRejectsSharedDirectory(t *testing.T) {
	directory := t.TempDir()
	if err := os.Chmod(directory, 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(directory); !errors.Is(err, ErrInvalid) {
		t.Fatalf("shared registry directory was accepted: %v", err)
	}
}

func peerSelection(artifact Artifact, mode string) Selection {
	return Selection{SHA256: artifact.SHA256, Args: []string{"-test.run=^TestPolicyPeer$", "--", "policy-peer", mode}}
}

func TestInstalledPolicyExecutesExactBytesAndDropsAmbientSecrets(t *testing.T) {
	registry, artifact := installedPeer(t)
	input := []byte(`{"revision":3,"native":9007199254740993,"checkpoint":{"stage":"plan"}}`)
	result, err := registry.Invoke(t.Context(), peerSelection(artifact, "echo"), input)
	if err != nil || result.Outcome != "exited" || result.ExitCode == nil || *result.ExitCode != 0 ||
		!bytes.Equal(result.Output, input) || result.Truncated {
		t.Fatalf("policy invocation changed original JSON or outcome: %+v %v", result, err)
	}
	t.Setenv("BIV_CORE_POLICY_TEST_SECRET", "must not enter the policy process")
	result, err = registry.Invoke(t.Context(), peerSelection(artifact, "environment"), nil)
	if err != nil {
		t.Fatal(err)
	}
	var environment struct {
		Secret bool   `json:"secret_present"`
		Home   string `json:"home"`
	}
	if json.Unmarshal(result.Output, &environment) != nil || environment.Secret || environment.Home == os.Getenv("HOME") {
		t.Fatalf("policy inherited the parent environment: %s", result.Output)
	}
	if _, err := os.Stat(environment.Home); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("invocation directory was not removed: %v", err)
	}
}

func TestPolicyFailuresAndOutputLimitRemainFailures(t *testing.T) {
	registry, artifact := installedPeer(t)
	failed, err := registry.Invoke(t.Context(), peerSelection(artifact, "fail"), nil)
	if err == nil || failed.Outcome != "failed" || failed.ExitCode == nil || *failed.ExitCode != 7 ||
		string(failed.Output) != "partial decision" || string(failed.Stderr) != "fixture failure" {
		t.Fatalf("failed policy became a valid decision: %+v %v", failed, err)
	}
	overflow, err := registry.Invoke(t.Context(), peerSelection(artifact, "overflow"), nil)
	if !errors.Is(err, ErrOutputLimit) || overflow.Outcome != "output_limit" ||
		!overflow.Truncated || len(overflow.Output) != MaxOutputBytes {
		t.Fatalf("policy overflow was not bounded: outcome=%s bytes=%d truncated=%t err=%v",
			overflow.Outcome, len(overflow.Output), overflow.Truncated, err)
	}
}

func TestPolicyRaceExitDelayIsExplicitAndDoesNotInheritOptions(t *testing.T) {
	registry, artifact := installedPeer(t)
	t.Setenv("GORACE", "halt_on_error=1 exitcode=9")
	zero, positive, negative := time.Duration(0), 7*time.Millisecond, -time.Millisecond
	for _, tc := range []struct {
		name  string
		delay *time.Duration
		want  string
	}{
		{"default", nil, ""},
		{"zero", &zero, "atexit_sleep_ms=0"},
		{"positive", &positive, "atexit_sleep_ms=7"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result, err := registry.InvokeWithCapability(t.Context(), peerSelection(artifact, "environment"), nil, "fixture-capability", tc.delay)
			var environment struct {
				Race string `json:"gorace"`
			}
			if err != nil || result.ExitCode == nil || *result.ExitCode != 0 || json.Unmarshal(result.Output, &environment) != nil || environment.Race != tc.want {
				t.Fatalf("child race options = %s, want %q: %v", result.Output, tc.want, err)
			}
		})
	}
	result, err := registry.InvokeWithCapability(t.Context(), peerSelection(artifact, "echo"), nil, "fixture-capability", &negative)
	if !errors.Is(err, ErrInvalid) || result.Outcome != "not_started" || !result.StartedAt.IsZero() {
		t.Fatalf("negative race exit delay launched a child: %+v %v", result, err)
	}
}

func TestRunningPolicyCancellationWaitsForTheOwnedProcess(t *testing.T) {
	registry, artifact := installedPeer(t)
	listener, err := net.ListenTCP("tcp", &net.TCPAddr{IP: net.ParseIP("127.0.0.1")})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	if err := listener.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	type outcome struct {
		result Result
		err    error
	}
	done := make(chan outcome, 1)
	input, _ := json.Marshal(map[string]string{"address": listener.Addr().String()})
	go func() {
		result, err := registry.Invoke(ctx, peerSelection(artifact, "wait"), input)
		done <- outcome{result, err}
	}()
	connection, err := listener.AcceptTCP()
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	if err := connection.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(connection, make([]byte, 1)); err != nil {
		t.Fatal(err)
	}
	cancel()
	select {
	case finished := <-done:
		if !errors.Is(finished.err, context.Canceled) || finished.result.Outcome != "cancelled" ||
			finished.result.ExitCode != nil && *finished.result.ExitCode == 0 {
			t.Fatalf("cancelled policy became success: %+v %v", finished.result, finished.err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("owned policy process did not terminate")
	}
}

func TestChangedArtifactAndInvalidSelectionsNeverLaunch(t *testing.T) {
	registry, artifact := installedPeer(t)
	path := filepath.Join(registry.directory, artifact.SHA256)
	if err := os.Chmod(path, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("changed artifact"), 0500); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0500); err != nil {
		t.Fatal(err)
	}
	result, err := registry.Invoke(t.Context(), peerSelection(artifact, "echo"), nil)
	if !errors.Is(err, ErrChanged) || result.Outcome != "not_started" || !result.StartedAt.IsZero() {
		t.Fatalf("changed artifact launched: %+v %v", result, err)
	}
	for _, selection := range []Selection{
		{SHA256: "../outside"},
		{SHA256: artifact.SHA256, Args: make([]string, 17)},
		{SHA256: artifact.SHA256, Args: []string{"bad\x00argument"}},
	} {
		if _, err := registry.Invoke(t.Context(), selection, nil); !errors.Is(err, ErrInvalid) {
			t.Fatalf("invalid selection accepted: %+v %v", selection, err)
		}
	}
}
