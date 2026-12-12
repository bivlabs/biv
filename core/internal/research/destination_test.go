package research

import (
	"errors"
	"net/netip"
	"testing"
)

func TestSourceDestinationsRejectLocalAndSpecialUseAddresses(t *testing.T) {
	for _, address := range []string{
		"0.0.0.0", "10.1.2.3", "100.100.100.200", "127.0.0.1", "169.254.169.254",
		"172.16.1.1", "192.168.1.1", "192.0.2.1", "198.18.0.1", "224.0.0.1",
		"255.255.255.255", "168.63.129.16", "::", "::1", "::ffff:8.8.8.8",
		"fe80::1", "fc00::1", "ff02::1", "64:ff9b::7f00:1", "2001:db8::1",
		"2002:7f00:1::", "fe80::1%en0",
	} {
		t.Run(address, func(t *testing.T) {
			if publicAddress(netip.MustParseAddr(address)) {
				t.Fatal("non-public destination accepted")
			}
		})
	}
	public := netip.MustParseAddr("8.8.8.8")
	if got, err := selectAddress([]netip.Addr{public, netip.MustParseAddr("1.1.1.1")}); err != nil || got != public {
		t.Fatalf("public answer rejected: %v %v", got, err)
	}
	if _, err := selectAddress([]netip.Addr{public, netip.MustParseAddr("127.0.0.1")}); !errors.Is(err, ErrDestination) {
		t.Fatalf("mixed DNS answer accepted: %v", err)
	}
}

func TestSourceURLRequiresExplicitUnauthenticatedHTTPS(t *testing.T) {
	for _, raw := range []string{
		"http://example.com", "file:///tmp/source", "https://user:password@example.com",
		"https://localhost", "https://host.local", "https://metadata.google.internal",
		"https://service.test", "https://127.0.0.1", "https://[::1]", "https://example.com:",
		"https://example.com:70000", "https://bad_host.example.com",
	} {
		t.Run(raw, func(t *testing.T) {
			if _, err := parseURL(raw); err == nil {
				t.Fatal("unsupported URL accepted")
			}
		})
	}
	parsed, err := parseURL("https://example.com/doc?q=go#section")
	if err != nil || parsed.String() != "https://example.com/doc?q=go" {
		t.Fatalf("public URL changed unexpectedly: %v %v", parsed, err)
	}
}
