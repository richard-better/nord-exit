package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/netip"

	"golang.org/x/net/dns/dnsmessage"
)

// HandlePeerDNSQuery uses the authenticated peer's route, including when
// the peer connected to the exit's PeerAPI over tailnet IPv6.
func (g *ingress) HandlePeerDNSQuery(ctx context.Context, q []byte, from netip.AddrPort, allow func(string) bool) ([]byte, error) {
	var msg dnsmessage.Message
	if err := msg.Unpack(q); err != nil || msg.Response || msg.OpCode != 0 || len(msg.Questions) != 1 || !allow(msg.Questions[0].Name.String()) {
		return nil, errors.New("invalid or denied DNS query")
	}
	g.mu.RLock()
	r, ok := g.routes[from.Addr()]
	g.mu.RUnlock()
	if !ok {
		return nil, errors.New("no DNS route for peer")
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(r.ctx, cancel)
	defer stop()
	req, err := http.NewRequestWithContext(ctx, "POST", "https://1.1.1.1/dns-query", bytes.NewReader(q))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/dns-message")
	req.Header.Set("Accept", "application/dns-message")
	resp, err := r.dns.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, errors.New("VPN DNS request failed")
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 65536))
	if err != nil {
		return nil, err
	}
	var answer dnsmessage.Message
	if len(body) > 65535 || answer.Unpack(body) != nil || !answer.Response || answer.ID != msg.ID || len(answer.Questions) != 1 || answer.Questions[0] != msg.Questions[0] {
		return nil, errors.New("invalid VPN DNS response")
	}
	return body, nil
}
