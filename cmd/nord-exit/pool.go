package main

import (
	"context"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"
)

// While a destination starts, only its own clients wait. A failed
// destination has no fallback to another country or the host network.
type destination struct {
	ready  chan struct{}
	cancel context.CancelFunc
	tunnel *tunnel
}

func (d *destination) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-d.ready:
		return d.tunnel.DialContext(ctx, network, addr)
	}
}

func connect(ctx context.Context, p profile) (*tunnel, error) {
	if p.country.ID != 0 {
		var err error
		p, err = nord.recommend(ctx, p)
		if err != nil {
			return nil, err
		}
	}
	return openTunnel(p)
}

func startDestination(parent context.Context, name string, p profile) *destination {
	ctx, cancel := context.WithCancel(parent)
	d := &destination{ready: make(chan struct{}), cancel: cancel}
	go func() {
		for ctx.Err() == nil {
			t, err := connect(ctx, p)
			if err == nil {
				d.tunnel = t
				close(d.ready)
				<-ctx.Done()
				t.dev.Close()
				return
			}
			log.Printf("%s: %v", name, err)
			select {
			case <-ctx.Done():
				return
			case <-time.After(15 * time.Second):
			}
		}
	}()
	return d
}

type pool map[string]*destination

func (p pool) sync(ctx context.Context, g *ingress, m map[netip.Addr]string, ps map[string]profile) {
	active := map[string]dialer{}
	for _, name := range m {
		spec, ok := ps[name]
		if !ok {
			continue
		}
		if p[name] == nil {
			p[name] = startDestination(ctx, name, spec)
		}
		active[name] = p[name]
	}
	g.assign(m, active)
	for name, d := range p {
		if active[name] == nil {
			d.cancel()
			delete(p, name)
		}
	}
}

func probe(ctx context.Context, p profile) error {
	t, err := connect(ctx, p)
	if err != nil {
		return err
	}
	defer t.dev.Close()
	ip, loc, err := trace(ctx, t.DialContext)
	if err != nil {
		return err
	}
	fmt.Println(ip, loc)
	if p.country.ID != 0 && loc != p.country.Code {
		return fmt.Errorf("expected %s", p.country.Code)
	}
	return nil
}

func trace(ctx context.Context, dial func(context.Context, string, string) (net.Conn, error)) (netip.Addr, string, error) {
	tr := &http.Transport{DialContext: dial, DisableKeepAlives: true}
	client := http.Client{Transport: tr, Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequestWithContext(ctx, "GET", "https://1.1.1.1/cdn-cgi/trace", nil)
	if err != nil {
		return netip.Addr{}, "", err
	}
	resp, err := client.Do(req)
	if err != nil {
		return netip.Addr{}, "", err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8192))
	if err != nil {
		return netip.Addr{}, "", err
	}
	fields := map[string]string{}
	for line := range strings.SplitSeq(string(body), "\n") {
		k, v, _ := strings.Cut(line, "=")
		fields[k] = v
	}
	ip, err := netip.ParseAddr(fields["ip"])
	if resp.StatusCode != 200 || err != nil || len(fields["loc"]) != 2 {
		return netip.Addr{}, "", fmt.Errorf("invalid Cloudflare trace response (HTTP %d)", resp.StatusCode)
	}
	return ip, fields["loc"], nil
}
