package main

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tailscale.com"
	"tailscale.com/hostinfo"
	"tailscale.com/ipn"
	"tailscale.com/net/tsaddr"
	"tailscale.com/tailcfg"
	"tailscale.com/tsnet"
	"tailscale.com/tstest/integration"
	"tailscale.com/tstest/integration/testcontrol"
	"tailscale.com/types/logger"
	tsversion "tailscale.com/version"
)

func TestTailscaleVersion(t *testing.T) {
	want := strings.TrimSpace(tailscaleroot.VersionDotTxt)
	if got := hostinfo.New().IPNVersion; got != want {
		t.Errorf("advertised version = %q, want %q", got, want)
	}
	if got := tsversion.Short(); got != want {
		t.Errorf("short version = %q, want %q", got, want)
	}
}

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

var target = netip.MustParseAddrPort("203.0.113.42:8080")

// Each peer owns the same test address. Only the tunnel choice changes
// which reply a client receives. No real VPN credentials are involved.
func pair(t *testing.T, name string) profile {
	a, err := ecdh.X25519().GenerateKey(rand.Reader)
	check(t, err)
	b, err := ecdh.X25519().GenerateKey(rand.Reader)
	check(t, err)
	server, err := openTunnel(profile{address: target.Addr(), private: hex.EncodeToString(a.Bytes()), public: hex.EncodeToString(b.PublicKey().Bytes())})
	check(t, err)
	t.Cleanup(server.dev.Close)
	cfg, err := server.dev.IpcGet()
	check(t, err)
	var port uint16
	for line := range strings.SplitSeq(cfg, "\n") {
		if strings.HasPrefix(line, "listen_port=") {
			_, err = fmt.Sscanf(line, "listen_port=%d", &port)
			check(t, err)
		}
	}
	if port == 0 {
		t.Fatal("missing peer port")
	}
	tcp, err := server.ListenTCPAddrPort(target)
	check(t, err)
	t.Cleanup(func() { tcp.Close() })
	go func() {
		for {
			c, err := tcp.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); io.WriteString(c, name+"\n"); io.Copy(c, c) }()
		}
	}()
	udp, err := server.ListenUDPAddrPort(target)
	check(t, err)
	t.Cleanup(func() { udp.Close() })
	go func() {
		var buf [32]byte
		for {
			_, addr, err := udp.ReadFrom(buf[:])
			if err != nil {
				return
			}
			udp.WriteTo([]byte(name+"\n"), addr)
		}
	}()
	raw := fmt.Sprintf("[Interface]\nPrivateKey = %s\nAddress = 10.0.0.2/32\n[Peer]\nPublicKey = %s\nEndpoint = 127.0.0.1:%d\nAllowedIPs = 0.0.0.0/0, ::/0\n", base64.StdEncoding.EncodeToString(b.Bytes()), base64.StdEncoding.EncodeToString(a.PublicKey().Bytes()), port)
	p, err := parseProfile(strings.NewReader(raw))
	check(t, err)
	return p
}

type testFleet struct {
	gateway       netip.Addr
	laptop, phone *tsnet.Server
	lip, pip      netip.Addr
	assign        func(netip.Addr, string)
	tunnels       pool
}

func startFleet(t *testing.T, ctx context.Context, ps map[string]profile) testFleet {
	t.Setenv("TS_AUTHKEY", "")
	t.Setenv("TS_NO_LOGS_NO_SUPPORT", "true")

	control := &testcontrol.Server{DERPMap: integration.RunDERPAndSTUN(t, logger.Discard, "127.0.0.1"), DNSConfig: &tailcfg.DNSConfig{Proxied: true}, MagicDNSDomain: "test.ts.net"}
	control.HTTPTestServer = httptest.NewUnstartedServer(control)
	control.HTTPTestServer.Start()
	t.Cleanup(control.HTTPTestServer.Close)
	newServer := func(name string) *tsnet.Server {
		s := &tsnet.Server{Dir: t.TempDir(), Hostname: name, ControlURL: control.HTTPTestServer.URL, Ephemeral: true}
		t.Cleanup(func() { s.Close() })
		return s
	}

	g, err := newIngress()
	check(t, err)
	exit := newServer("gateway")
	exit.Tun = g
	st, err := exit.Up(ctx)
	check(t, err)
	check(t, advertise(ctx, exit))
	pub := st.Self.PublicKey
	control.SetSubnetRoutes(pub, tsaddr.ExitRoutes())
	client := func(name string) (*tsnet.Server, netip.Addr) {
		s := newServer(name)
		info, err := s.Up(ctx)
		check(t, err)
		lc, err := s.LocalClient()
		check(t, err)
		_, err = lc.Ping(ctx, st.TailscaleIPs[0], tailcfg.PingTSMP)
		check(t, err)
		_, err = lc.EditPrefs(ctx, &ipn.MaskedPrefs{Prefs: ipn.Prefs{ExitNodeID: control.Node(pub).StableID}, ExitNodeIDSet: true})
		check(t, err)
		s.Sys().Dialer.Get().SetSystemDialerForTest(func(context.Context, string, string) (net.Conn, error) {
			return nil, fmt.Errorf("host fallback forbidden")
		})
		return s, info.TailscaleIPs[0]
	}
	laptop, lip := client("laptop")
	phone, pip := client("phone")
	dir := t.TempDir()
	tunnels := pool{}
	assign := func(ip netip.Addr, name string) {
		check(t, set(dir, ip.String(), name, ps))
		m, err := clients(dir)
		check(t, err)
		tunnels.sync(ctx, g, m, ps)
	}
	return testFleet{st.TailscaleIPs[0], laptop, phone, lip, pip, assign, tunnels}
}

func TestSharedExit(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	f := startFleet(t, ctx, map[string]profile{"DE": pair(t, "DE"), "JP": pair(t, "JP")})
	laptop, phone, lip, pip, assign, tunnels := f.laptop, f.phone, f.lip, f.pip, f.assign, f.tunnels
	probe := func(s *tsnet.Server, proto, want string) net.Conn {
		t.Helper()
		c, err := s.Dial(ctx, proto, target.String())
		check(t, err)
		t.Cleanup(func() { c.Close() })
		check(t, c.SetDeadline(time.Now().Add(5*time.Second)))
		if proto == "udp" {
			_, err = c.Write([]byte("where"))
			check(t, err)
		}
		b := make([]byte, 3)
		_, err = io.ReadFull(c, b)
		check(t, err)
		if string(b) != want+"\n" {
			t.Fatalf("got %q want %q", b, want)
		}
		if proto == "tcp" {
			_, err = io.WriteString(c, "echo")
			check(t, err)
			reply := make([]byte, 4)
			_, err = io.ReadFull(c, reply)
			check(t, err)
			if string(reply) != "echo" {
				t.Fatal("TCP echo mismatch")
			}
		}
		return c
	}
	assign(lip, "JP")
	assign(pip, "DE")
	active := probe(laptop, "tcp", "JP")
	probe(phone, "udp", "DE")
	assign(lip, "DE")
	if len(tunnels) != 1 {
		t.Fatal("did not share one tunnel")
	}
	if _, err := active.Read(make([]byte, 1)); err == nil || os.IsTimeout(err) {
		t.Fatal("previous route stayed open")
	}
	probe(laptop, "udp", "DE")
	probe(phone, "tcp", "DE")
	assign(lip, "off")
	if _, err := laptop.Dial(ctx, "tcp", target.String()); err == nil {
		t.Fatal("unassigned client got through")
	}
	probe(phone, "tcp", "DE")
}

func TestInput(t *testing.T) {
	d := t.TempDir()
	for _, s := range []string{"[Interface]\nPostUp = secret", "[Interface]\nPrivateKey=secret", "[Peer]\nEndpoint=secret", ""} {
		if _, err := parseProfile(strings.NewReader(s)); err == nil || strings.Contains(err.Error(), "secret") {
			t.Fatal("bad profile accepted or disclosed")
		}
	}
	if set(d, "192.168.0.1", "off", nil) == nil || set(d, "100.64.0.1", "unknown", nil) == nil {
		t.Fatal("bad assignment accepted")
	}
	check(t, os.Mkdir(filepath.Join(d, "profiles"), 0700))
	check(t, os.WriteFile(filepath.Join(d, "profiles", "example.conf"), nil, 0644))
	if _, err := profiles(d); err == nil {
		t.Fatal("readable secret accepted")
	}
}
