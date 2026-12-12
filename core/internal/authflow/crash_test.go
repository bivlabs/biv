package authflow

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/provider"
)

func TestCrashWorker(t *testing.T) {
	root := os.Getenv("BIV_CORE_AUTHFLOW_CRASH_FIXTURE")
	if root == "" {
		return
	}
	backend := &fakeBackend{started: make(chan struct{}), release: make(chan struct{})}
	f := newFixtureAt(t, root, map[provider.Name]provider.Backend{provider.OpenAI: backend})
	info := start(t, f, provider.OpenAI)
	if err := json.NewEncoder(os.Stdout).Encode(info); err != nil {
		t.Fatal(err)
	}
	select {
	case <-backend.started:
		fmt.Fprintln(os.Stdout, "EXCHANGING")
	case <-t.Context().Done():
		return
	}
	<-t.Context().Done()
}

func TestProcessCrashNeverRepeatsPendingOrExchangingOAuth(t *testing.T) {
	for _, exchange := range []bool{false, true} {
		t.Run(map[bool]string{false: "awaiting", true: "exchanging"}[exchange], func(t *testing.T) {
			root := t.TempDir()
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestCrashWorker$")
			cmd.Env = append(os.Environ(), "BIV_CORE_AUTHFLOW_CRASH_FIXTURE="+root)
			stdout, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			cmd.Stderr = os.Stderr
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if cmd.ProcessState == nil {
					cmd.Process.Kill()
					cmd.Wait()
				}
			})
			scanner := bufio.NewScanner(stdout)
			if !scanner.Scan() {
				t.Fatalf("child did not publish login: %v", scanner.Err())
			}
			var info Info
			if err := json.Unmarshal(scanner.Bytes(), &info); err != nil {
				t.Fatal(err)
			}
			if exchange {
				address, state := callbackAddress(t, info)
				client := &http.Client{Timeout: 5 * time.Second}
				response, err := client.Get(address + "?state=" + state + "&code=fixture")
				if err != nil {
					t.Fatal(err)
				}
				response.Body.Close()
				if !scanner.Scan() || scanner.Text() != "EXCHANGING" {
					t.Fatal("child did not cross exchange boundary")
				}
				client.CloseIdleConnections()
			}
			if err := cmd.Process.Kill(); err != nil {
				t.Fatal(err)
			}
			if err := cmd.Wait(); err == nil {
				t.Fatal("crash worker unexpectedly exited normally")
			}
			backend := &fakeBackend{}
			f := newFixtureAt(t, root, map[provider.Name]provider.Backend{provider.OpenAI: backend})
			result, err := f.m.Info(t.Context(), info.LoginID)
			if err != nil || result.State != Interrupted || result.SanitizedError != "unconfirmed" ||
				result.AuthorizationURL != "" || backend.exchanges.Load() != 0 || backend.begins.Load() != 0 {
				t.Fatalf("restart repeated or resumed OAuth: %+v %v", result, err)
			}
			retry, err := f.m.Start(t.Context(), "operator", StartRequest{RequestID: "request-openai", Provider: provider.OpenAI})
			if err != nil || retry.LoginID != info.LoginID || retry.State != Interrupted {
				t.Fatalf("restart lost transaction identity: %+v %v", retry, err)
			}
		})
	}
}
