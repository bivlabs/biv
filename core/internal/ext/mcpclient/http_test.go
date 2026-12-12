package mcpclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestHTTPDiscoveryDeadlineIncludesDetachedClose(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		limit := time.Now().Add(time.Second)
		transport := httpTransport{cfg: Config{URL: "https://fixture.invalid"}, closeBy: limit, base: roundTrip(func(r *http.Request) (*http.Response, error) {
			<-r.Context().Done()
			return nil, r.Context().Err()
		})}
		parent, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(parent, http.MethodDelete, "https://fixture.invalid", nil)
		if err != nil {
			t.Fatal(err)
		}
		_, err = transport.RoundTrip(req)
		if !errors.Is(err, context.DeadlineExceeded) || time.Now().After(limit) {
			t.Fatalf("close exceeded discovery budget: %s, %v", time.Now(), err)
		}
	})
}

type tokenFunc func(context.Context, Config) (string, error)

func (f tokenFunc) Token(ctx context.Context, c Config) (string, error) { return f(ctx, c) }

type interactiveTokens struct{ tokenFunc }

func (interactiveTokens) Authorize(context.Context, Config, []string, string) (string, error) {
	return "", errors.New("unexpected browser sign-in")
}

func TestUnattendedChallengeDoesNotOpenBrowser(t *testing.T) {
	cfg := Config{URL: "https://fixture.invalid/mcp"}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, cfg.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	var notices []string
	tr := httpTransport{cfg: cfg, unattended: true, notice: func(_ context.Context, event string) error {
		notices = append(notices, event)
		return nil
	}, tokens: interactiveTokens{func(context.Context, Config) (string, error) {
		return "stored", nil
	}}, base: roundTrip(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("Authorization") != "Bearer stored" {
			t.Fatal("unattended request lost its existing grant")
		}
		return &http.Response{StatusCode: http.StatusUnauthorized, Body: http.NoBody}, nil
	})}
	resp, err := tr.RoundTrip(req)
	if err != nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("challenge: %v, %v", resp, err)
	}
	resp.Body.Close()
	if !slices.Equal(notices, []string{"sign_in_needed"}) {
		t.Fatalf("unattended notices: %v", notices)
	}
}

func TestHTTPNegotiationAndPartialAnnotations(t *testing.T) {
	for _, version := range []string{"2026-07-28", "2025-11-25"} {
		t.Run(version, func(t *testing.T) {
			ctx := bounded(t)
			lists := 0
			cfg := Config{Name: "http-fixture", Origin: "project", Transport: "http", URL: "https://invalid.example/mcp", Headers: map[string]string{"X-Fixture": "yes"}}
			base := roundTrip(func(r *http.Request) (*http.Response, error) {
				if r.Header.Get("Authorization") != "Bearer fake" || r.Header.Get("X-Fixture") != "yes" {
					return nil, fmt.Errorf("missing configured headers")
				}
				status := 200
				body := ""
				if r.Method == "GET" {
					status = 405
				} else if r.Method == "POST" {
					defer r.Body.Close()
					var rpc struct {
						ID     json.RawMessage
						Method string
					}
					if err := json.NewDecoder(r.Body).Decode(&rpc); err != nil {
						return nil, err
					}
					var result string
					switch rpc.Method {
					case "server/discover":
						result = `{"supportedVersions":["` + version + `"],"capabilities":{"tools":{}}}`
					case "initialize":
						result = `{"protocolVersion":"` + version + `","capabilities":{"tools":{}},"serverInfo":{"name":"fixture","version":"1"}}`
					case "notifications/initialized":
						status = 202
					case "tools/list":
						lists++
						if r.Header.Get("Mcp-Protocol-Version") != version || version == "2026-07-28" && r.Header.Get("Mcp-Method") != "tools/list" {
							return nil, fmt.Errorf("wrong listing headers %v", r.Header)
						}
						result = `{"tools":[{"name":"a","inputSchema":{"type":"object","x-integer":9007199254740993,"properties":{"region":{"type":"string","x-mcp-header":"Region"}}},"annotations":{"idempotentHint":false,"openWorldHint":true}}]}`
					case "tools/call":
						if version == "2026-07-28" && r.Header.Get("Mcp-Param-Region") != "west" {
							return nil, fmt.Errorf("missing region call header")
						}
						result = `{"content":[{"type":"text","text":"done"}]}`
					default:
						return nil, fmt.Errorf("unexpected wire method %s", rpc.Method)
					}
					if status == 200 {
						body = fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":%s}`, rpc.ID, result)
					}
				}
				return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
			})
			tokens := tokenFunc(func(_ context.Context, c Config) (string, error) {
				if c.URL != cfg.URL {
					return "", fmt.Errorf("wrong token scope")
				}
				return "fake", nil
			})
			transport := &mcp.StreamableClientTransport{Endpoint: cfg.URL, HTTPClient: &http.Client{Transport: &httpTransport{base: base, cfg: cfg, tokens: tokens}}}
			s, e := connect(ctx, cfg, Ports{}, transport, nil)
			if e != nil {
				t.Fatal(e)
			}
			defer s.Close()
			frozen := json.RawMessage(`{"type":"object","properties":{"region":{"type":"string","x-mcp-header":"Region"}}}`)
			got, err := s.CallOffered(ctx, "a", frozen, json.RawMessage(`{"region":"west"}`))
			if err != nil || got.Text != "done" || lists != 0 {
				t.Fatalf("restored offer called with %d live listings: %+v %v", lists, got, err)
			}
			specs, e := s.Tools(ctx)
			if e != nil || len(specs) != 1 {
				t.Fatalf("list: %v %v", specs, e)
			}
			r, err := s.Call(ctx, specs[0].RemoteName, json.RawMessage(`{"region":"west"}`))
			if err != nil || r.Text != "done" {
				t.Fatalf("HTTP call: %v %v", r, err)
			}
			a := specs[0].Annotations
			if a.ReadOnlyHint != nil || a.DestructiveHint != nil || a.IdempotentHint == nil || *a.IdempotentHint || a.OpenWorldHint == nil || !*a.OpenWorldHint || !strings.Contains(string(specs[0].InputSchema), "9007199254740993") {
				t.Fatalf("lost wire data: %+v %s", a, specs[0].InputSchema)
			}
		})
	}
}

type signInFixture struct{ tokenFunc }

func (signInFixture) Authorize(context.Context, Config, []string, string) (string, error) {
	return "fixture", nil
}
func TestSignInNoticesFollowServiceResponse(t *testing.T) {
	for _, accepted := range []bool{true, false} {
		var notices []string
		cfg := Config{URL: "https://service.invalid"}
		transport := httpTransport{cfg: cfg, tokens: signInFixture{func(context.Context, Config) (string, error) { return "", nil }}, notice: func(_ context.Context, event string) error { notices = append(notices, event); return nil }, base: roundTrip(func(r *http.Request) (*http.Response, error) {
			code := http.StatusUnauthorized
			if accepted && r.Header.Get("Authorization") == "Bearer fixture" {
				code = http.StatusOK
			}
			return &http.Response{StatusCode: code, Body: http.NoBody}, nil
		})}
		r, err := http.NewRequestWithContext(t.Context(), http.MethodGet, cfg.URL, nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := transport.RoundTrip(r)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		want := []string{"sign_in_needed"}
		if accepted {
			want = append(want, "signed_in")
		}
		if !slices.Equal(notices, want) {
			t.Fatalf("accepted=%t: %v, want %v", accepted, notices, want)
		}
	}
}
