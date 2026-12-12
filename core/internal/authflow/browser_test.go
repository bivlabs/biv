package authflow

import (
	"context"
	"errors"
	"testing"

	"github.com/bivlabs/biv/core/internal/provider"
)

func TestStartOpensTheAuthorizationPageOnceWhenAsked(t *testing.T) {
	f := newFixture(t, map[provider.Name]provider.Backend{provider.OpenAI: &fakeBackend{}})
	opened := make(chan string, 2)
	f.m.openURL = func(_ context.Context, url string) error {
		opened <- url
		return nil
	}
	request := StartRequest{RequestID: "browser", Provider: provider.OpenAI, OpenBrowser: true}
	info, err := f.m.Start(t.Context(), "operator", request)
	if err != nil || info.State != AwaitingAuthorization || info.Browser != BrowserOpened {
		t.Fatalf("first start: %+v %v", info, err)
	}
	if got := <-opened; got != info.AuthorizationURL {
		t.Fatalf("opened %q, want the authorization URL", got)
	}
	for _, again := range []StartRequest{request, {RequestID: "browser", Provider: provider.OpenAI}} {
		replay, err := f.m.Start(t.Context(), "operator", again)
		if err != nil || replay.LoginID != info.LoginID || replay.Browser != "" || len(opened) != 0 {
			t.Fatalf("replay opened the page again or lost the login: %+v %v", replay, err)
		}
	}
}

func TestLoginWaitsWithItsURLWhenTheBrowserCannotBeOpened(t *testing.T) {
	for name, opener := range map[string]func(context.Context, string) error{
		"opener fails": func(context.Context, string) error { return errors.New("no desktop session") },
		"no opener":    nil,
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, map[provider.Name]provider.Backend{provider.OpenAI: &fakeBackend{}})
			f.m.openURL = opener
			info, err := f.m.Start(t.Context(), "operator",
				StartRequest{RequestID: "browser", Provider: provider.OpenAI, OpenBrowser: true})
			if err != nil || info.State != AwaitingAuthorization || info.AuthorizationURL == "" || info.Browser != BrowserFailed {
				t.Fatalf("login did not stay usable: %+v %v", info, err)
			}
		})
	}
}

func TestStartLeavesTheBrowserAloneUnlessAsked(t *testing.T) {
	f := newFixture(t, map[provider.Name]provider.Backend{provider.OpenAI: &fakeBackend{}})
	f.m.openURL = func(context.Context, string) error {
		t.Error("browser opened without a request")
		return nil
	}
	if info := start(t, f, provider.OpenAI); info.Browser != "" {
		t.Fatalf("unrequested browser result: %+v", info)
	}
}

func TestStartCurrentSharesBrowserAttempt(t *testing.T) {
	for _, tc := range []struct {
		name            string
		httpFirst, fail bool
	}{{"connection", false, false}, {"failed opener", false, true}, {"HTTP without browser", true, false}} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, map[provider.Name]provider.Backend{provider.OpenAI: &fakeBackend{}})
			const key = "shared"
			request := StartRequest{RequestID: key, Provider: provider.OpenAI}
			if tc.httpFirst {
				if _, err := f.m.Start(t.Context(), "operator", request); err != nil {
					t.Fatal(err)
				}
			}
			var urls []string
			f.m.openURL = func(ctx context.Context, url string) error {
				if _, ok := ctx.Deadline(); !ok {
					t.Fatal("unbounded open")
				}
				urls = append(urls, url)
				if tc.fail {
					return errors.New("no browser")
				}
				return nil
			}
			info, err := f.m.StartCurrent(t.Context(), "operator", key)
			want := BrowserOpened
			if tc.fail {
				want = BrowserFailed
			}
			if err != nil || info.State != AwaitingAuthorization || info.Browser != want ||
				len(urls) != 1 || urls[0] == "" || urls[0] != info.AuthorizationURL {
				t.Fatalf("state=%s browser=%s attempts=%d err=%v", info.State, info.Browser, len(urls), err)
			}
			replay, err := f.m.StartCurrent(t.Context(), "operator", key)
			if err != nil || replay.LoginID != info.LoginID || replay.Browser != "" || len(urls) != 1 {
				t.Fatal("connection replay changed the handoff")
			}
			request.OpenBrowser = true
			replay, err = f.m.Start(t.Context(), "operator", request)
			if err != nil || replay.Browser != "" || len(urls) != 1 {
				t.Fatal("HTTP replay retried the browser")
			}
		})
	}
}
