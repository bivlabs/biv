package authflow

import (
	"net"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/provider"
)

func TestBusyCallbackDoesNotClaimTheProviderFlowIsUnsupported(t *testing.T) {
	backend := &fakeBackend{}
	f := newFixture(t, map[provider.Name]provider.Backend{provider.OpenAI: backend})
	if err := f.m.Close(); err != nil {
		t.Fatal(err)
	}
	occupied, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := occupied.Close(); err != nil {
			t.Error(err)
		}
	}()
	f.config.Redirects[provider.OpenAI] = "http://" + occupied.Addr().String() + "/auth/callback"
	f.m, err = openLogin(t, t.Context(), f.config)
	if err != nil {
		t.Fatal(err)
	}
	request := StartRequest{RequestID: "occupied", Provider: provider.OpenAI}
	info, err := f.m.Start(t.Context(), "operator", request)
	if err != nil || info.State != Failed || info.SanitizedError != "callback_unavailable" ||
		info.AuthorizationURL != "" || backend.begins.Load() != 0 || backend.exchanges.Load() != 0 {
		t.Fatalf("occupied local callback was misclassified: state=%s error=%s err=%v", info.State, info.SanitizedError, err)
	}
	retry, err := f.m.Start(t.Context(), "operator", request)
	if err != nil || retry.LoginID != info.LoginID || retry.Sequence != info.Sequence {
		t.Fatal("callback setup retry created another login", err)
	}
	connection, err := net.DialTimeout("tcp4", occupied.Addr().String(), time.Second)
	if err != nil {
		t.Fatal("login setup disrupted another listener", err)
	}
	if err := connection.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.m.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := openLogin(t, t.Context(), f.config)
	if err != nil {
		t.Fatal("recorded callback failure could not be reopened", err)
	}
	f.m = reopened
	retry, err = f.m.Start(t.Context(), "operator", request)
	if err != nil || retry.LoginID != info.LoginID || retry.SanitizedError != "callback_unavailable" ||
		backend.begins.Load() != 0 {
		t.Fatal("restart changed or replayed a failed callback setup", err)
	}
}
