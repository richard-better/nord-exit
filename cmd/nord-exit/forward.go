package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"sync"
	"time"

	"github.com/tailscale/wireguard-go/tun"
	"gvisor.dev/gvisor/pkg/buffer"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/header"
	"gvisor.dev/gvisor/pkg/tcpip/link/channel"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
	"gvisor.dev/gvisor/pkg/tcpip/transport/tcp"
	"gvisor.dev/gvisor/pkg/tcpip/transport/udp"
	"gvisor.dev/gvisor/pkg/waiter"
)

type dialer interface {
	DialContext(context.Context, string, string) (net.Conn, error)
}

type route struct {
	name string
	dns  *http.Transport
	dialer
	ctx    context.Context
	cancel context.CancelFunc
}

// The only downstream dials are through the assigned WireGuard stack.
// Returning packets travel back to tsnet through the TUN read queue.
type ingress struct {
	link   *channel.Endpoint
	stack  *stack.Stack
	events chan tun.Event
	once   sync.Once
	mu     sync.RWMutex
	routes map[netip.Addr]route
	slots  chan struct{}
}

func newIngress() (*ingress, error) {
	s := stack.New(stack.Options{
		NetworkProtocols:   []stack.NetworkProtocolFactory{ipv4.NewProtocol},
		TransportProtocols: []stack.TransportProtocolFactory{tcp.NewProtocol, udp.NewProtocol},
	})
	g := &ingress{
		link: channel.New(512, 1280, ""), stack: s,
		events: make(chan tun.Event, 1),
		routes: make(map[netip.Addr]route),
		slots:  make(chan struct{}, 1024),
	}
	if err := s.CreateNIC(1, g.link); err != nil {
		return nil, fmt.Errorf("NIC: %v", err)
	}
	if err := s.SetPromiscuousMode(1, true); err != nil {
		return nil, fmt.Errorf("promiscuous: %v", err)
	}
	if err := s.SetSpoofing(1, true); err != nil {
		return nil, fmt.Errorf("spoofing: %v", err)
	}
	s.AddRoute(tcpip.Route{Destination: header.IPv4EmptySubnet, NIC: 1})
	s.SetTransportProtocolHandler(tcp.ProtocolNumber, tcp.NewForwarder(s, 0, 256, g.tcp).HandlePacket)
	s.SetTransportProtocolHandler(udp.ProtocolNumber, udp.NewForwarder(s, g.udp).HandlePacket)
	g.events <- tun.EventUp
	return g, nil
}

func (g *ingress) assign(clients map[netip.Addr]string, tunnels map[string]dialer) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for ip, r := range g.routes {
		if clients[ip] != r.name {
			r.cancel()
			r.dns.CloseIdleConnections()
			delete(g.routes, ip)
		}
	}
	for ip, name := range clients {
		if _, ok := g.routes[ip]; ok || tunnels[name] == nil {
			continue
		}
		ctx, cancel := context.WithCancel(context.Background())
		g.routes[ip] = route{
			name: name, dialer: tunnels[name], ctx: ctx, cancel: cancel,
			dns: &http.Transport{DialContext: tunnels[name].DialContext, ForceAttemptHTTP2: true, MaxConnsPerHost: 8, IdleConnTimeout: time.Minute},
		}
	}
}

func (g *ingress) lookup(id stack.TransportEndpointID) (route, string, bool) {
	src := netip.AddrFrom4(id.RemoteAddress.As4())
	dst := netip.AddrFrom4(id.LocalAddress.As4())
	g.mu.RLock()
	r, ok := g.routes[src]
	g.mu.RUnlock()
	if !ok || !dst.IsGlobalUnicast() || dst.IsPrivate() || tailnet.Contains(dst) {
		return route{}, "", false
	}
	select {
	case g.slots <- struct{}{}:
		return r, netip.AddrPortFrom(dst, id.LocalPort).String(), true
	default:
		return route{}, "", false
	}
}

func (g *ingress) tcp(req *tcp.ForwarderRequest) {
	r, dst, ok := g.lookup(req.ID())
	if !ok {
		req.Complete(true)
		return
	}
	var q waiter.Queue
	ep, err := req.CreateEndpoint(&q)
	req.Complete(err != nil)
	if err != nil {
		<-g.slots
		return
	}
	go g.relay(r, gonet.NewTCPConn(&q, ep), "tcp", dst)
}

func (g *ingress) udp(req *udp.ForwarderRequest) bool {
	r, dst, ok := g.lookup(req.ID())
	if !ok {
		return false
	}
	var q waiter.Queue
	ep, err := req.CreateEndpoint(&q)
	if err != nil {
		<-g.slots
		return false
	}
	go g.relay(r, gonet.NewUDPConn(&q, ep), "udp", dst)
	return true
}

func (g *ingress) relay(r route, in net.Conn, proto, dst string) {
	defer func() { <-g.slots }()
	defer in.Close()
	ctx, cancel := context.WithTimeout(r.ctx, 12*time.Second)
	out, err := r.DialContext(ctx, proto, dst)
	cancel()
	if err != nil {
		return
	}
	defer out.Close()
	stop := context.AfterFunc(r.ctx, func() { in.Close(); out.Close() })
	defer stop()
	done := make(chan struct{}, 2)
	pump := func(to, from net.Conn) {
		defer func() { done <- struct{}{} }()
		if proto == "tcp" {
			_, err := io.Copy(to, from)
			if half, ok := to.(interface{ CloseWrite() error }); ok && err == nil {
				half.CloseWrite()
				return
			}
			to.Close()
			return
		}
		buf := make([]byte, 65535)
		for {
			from.SetReadDeadline(time.Now().Add(time.Minute))
			n, err := from.Read(buf)
			if err != nil {
				return
			}
			if _, err = to.Write(buf[:n]); err != nil {
				return
			}
		}
	}
	go pump(out, in)
	go pump(in, out)
	<-done
	end := time.Now()
	if proto == "tcp" {
		end = end.Add(30 * time.Second)
	}
	in.SetDeadline(end)
	out.SetDeadline(end)
	<-done
}

func (g *ingress) Name() (string, error)    { return "nord-exit", nil }
func (g *ingress) File() *os.File           { return nil }
func (g *ingress) Events() <-chan tun.Event { return g.events }
func (g *ingress) MTU() (int, error)        { return 1280, nil }
func (g *ingress) BatchSize() int           { return 1 }
func (g *ingress) Close() error {
	g.once.Do(func() { g.assign(nil, nil); close(g.events); g.link.Close(); g.stack.Close() })
	return nil
}

func (g *ingress) Read(slab []byte, packets []tun.ReadPacket) (int, error) {
	pkt := g.link.ReadContext(context.Background())
	if pkt == nil {
		return 0, os.ErrClosed
	}
	defer pkt.DecRef()
	v := pkt.ToView()
	defer v.Release()
	if v.Size()+2*tun.ReadPacketSpacing > len(slab) {
		return 0, io.ErrShortBuffer
	}
	packets[0] = tun.ReadPacket{Offset: tun.ReadPacketSpacing, Size: copy(slab[tun.ReadPacketSpacing:], v.AsSlice())}
	return 1, nil
}

func (g *ingress) Write(bufs [][]byte, off int) (int, error) {
	for _, b := range bufs {
		if len(b) <= off || b[off]>>4 != 4 {
			continue
		}
		pkt := stack.NewPacketBuffer(stack.PacketBufferOptions{Payload: buffer.MakeWithData(append([]byte(nil), b[off:]...))})
		g.link.InjectInbound(ipv4.ProtocolNumber, pkt)
		pkt.DecRef()
	}
	return len(bufs), nil
}
