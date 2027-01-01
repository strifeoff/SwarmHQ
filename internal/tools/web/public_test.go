package web

import (
	"net/netip"
	"testing"
)

func TestPublicOnly(t *testing.T) {
	for _, ip := range []string{"::1", "::ffff:127.0.0.1", "192.168.0.1", "169.254.169.254", "10.0.0.1", "100.64.0.1", "fc00::1", "198.18.0.1"} {
		if publicIP(netip.MustParseAddr(ip)) {
			t.Fatal(ip)
		}
	}
	if !publicIP(netip.MustParseAddr("8.8.8.8")) {
		t.Fatal("public")
	}
}
