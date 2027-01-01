package web

import (
	"agentum/internal/core"
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"time"
)

// Resolve and dial the same public address, including after redirects.
func publicIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
		return false
	}
	for _, cidr := range []string{"0.0.0.0/8", "100.64.0.0/10", "198.18.0.0/15", "192.0.0.0/24", "240.0.0.0/4", "64:ff9b::/96", "2002::/16", "::/96"} {
		if netip.MustParsePrefix(cidr).Contains(ip) {
			return false
		}
	}
	return true
}
func publicDial(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, e := net.SplitHostPort(addr)
	if e != nil || port != "443" && port != "80" {
		return nil, errors.New("Разрешены только HTTP и HTTPS")
	}
	ips, e := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if e != nil {
		return nil, e
	}
	d := net.Dialer{Timeout: 6 * time.Second}
	for _, ip := range ips {
		if publicIP(ip) {
			if c, e := d.DialContext(ctx, network, net.JoinHostPort(ip.String(), port)); e == nil {
				return c, nil
			}
		}
	}
	return nil, errors.New("Публичная страница недоступна")
}
func PublicTools() []core.Tool {
	c := &http.Client{Timeout: 20 * time.Second, Transport: &http.Transport{DialContext: publicDial, IdleConnTimeout: 30 * time.Second}}
	s, f := NewSearch(), NewFetch()
	s.client = c
	f.client = c
	return []core.Tool{s, f}
}
