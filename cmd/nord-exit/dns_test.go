package main

import (
	"context"
	"encoding/base64"
	"net/netip"
	"testing"
)

func TestDNSPolicy(t *testing.T) {
	g, err := newIngress()
	check(t, err)
	defer g.Close()
	q, err := base64.RawURLEncoding.DecodeString("AAABAAABAAAAAAAAB2V4YW1wbGUDY29tAAABAAE")
	check(t, err)
	src := netip.MustParseAddrPort("100.64.1.1:1234")
	allow := func(string) bool { return true }
	if _, err := g.HandlePeerDNSQuery(t.Context(), q, src, allow); err == nil {
		t.Fatal("unassigned query accepted")
	}
	g.routes[src.Addr()] = route{ctx: t.Context(), cancel: func() {}}
	defer delete(g.routes, src.Addr())
	if _, err := g.HandlePeerDNSQuery(t.Context(), q, src, func(name string) bool { return name != "example.com." }); err == nil {
		t.Fatal("denied name accepted")
	}
	if _, err := g.HandlePeerDNSQuery(context.Background(), nil, src, allow); err == nil {
		t.Fatal("invalid query accepted")
	}
}
