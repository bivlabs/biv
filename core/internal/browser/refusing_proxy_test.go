package browser

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"strings"
	"testing"
	"time"
)

type proxyFixture struct{ net.Listener }

func (proxyFixture) Addr() net.Addr { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 32123} }

func useProxyFixture(t *testing.T, m *Manager) {
	t.Helper()
	t.Chdir(t.TempDir())
	m.proxy.listen = func(network, address string) (net.Listener, error) {
		if network != "tcp4" || address != "127.0.0.1:0" {
			return nil, fmt.Errorf("unexpected proxy bind: %s %s", network, address)
		}
		ln, err := net.ListenUnix("unix", &net.UnixAddr{Net: "unix", Name: "proxy.sock"})
		if err != nil {
			return nil, err
		}
		ln.SetUnlinkOnClose(false)
		return proxyFixture{ln}, nil
	}
}

func TestManagerRefusesProxyConnectionsUntilClose(t *testing.T) {
	m := New(t.TempDir())
	useProxyFixture(t, m)
	t.Cleanup(func() {
		if err := m.Close(); err != nil {
			t.Error(err)
		}
	})
	if _, err := m.proxy.address(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	dialer := net.Dialer{}
	for range 2 {
		conn, err := dialer.DialContext(ctx, "unix", "proxy.sock")
		if err != nil {
			t.Fatal(err)
		}
		deadline, _ := ctx.Deadline()
		if err := conn.SetReadDeadline(deadline); err != nil {
			conn.Close()
			t.Fatal(err)
		}
		var b [1]byte
		n, readErr := conn.Read(b[:])
		conn.Close()
		if n != 0 || !errors.Is(readErr, io.EOF) {
			t.Fatalf("refusing proxy read: got %d bytes, %v; want EOF", n, readErr)
		}
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	if conn, err := dialer.DialContext(ctx, "unix", "proxy.sock"); err == nil {
		conn.Close()
		t.Fatal("proxy still accepting connections after Manager.Close")
	} else if ctx.Err() != nil {
		t.Fatal(ctx.Err())
	}
}

func TestPageLaunchRouting(t *testing.T) {
	m, peers, ctx := resourceBrowser(t)
	useProxyFixture(t, m)
	t.Setenv("TMPDIR", t.TempDir())
	window := []string{"--proxy-server=http://127.0.0.1:32123", "--proxy-bypass-list=<-loopback>;localhost;127.0.0.1", "--disable-smooth-scrolling"}
	for _, tc := range []struct {
		name    string
		request OpenRequest
		want    []string
	}{
		{"headless dev", OpenRequest{Dev: true, URL: "http://localhost:8765/"}, []string{"--no-proxy-server", devResolverRules, "--disable-smooth-scrolling"}},
		{"headless local", OpenRequest{HTML: "<p>local</p>"}, []string{"--no-proxy-server", "--host-resolver-rules=MAP * ~NOTFOUND"}},
		{"masked window", OpenRequest{Visible: true, Masked: true, URL: "https://fixture.example"}, []string{"--no-proxy-server"}},
		{"dev window", OpenRequest{Visible: true, Dev: true, URL: "http://localhost:8765/"}, window},
		{"local window", OpenRequest{Visible: true, HTML: "<p>preview</p>"}, window},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opening, cancel := context.WithCancel(ctx)
			defer cancel()
			done := make(chan error, 1)
			go func() {
				_, err := m.Open(opening, tc.request)
				done <- err
			}()
			peer := acceptResourcePeer(t, peers)
			cancel()
			awaitBrowserFailure(t, ctx, done)
			var got []string
			for _, arg := range peer.Args {
				key, _, _ := strings.Cut(arg, "=")
				switch key {
				case "--proxy-server", "--proxy-bypass-list", "--no-proxy-server", "--host-resolver-rules", "--disable-smooth-scrolling":
					got = append(got, arg)
				}
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("routing flags: got %q, want %q", got, tc.want)
			}
		})
	}
}
