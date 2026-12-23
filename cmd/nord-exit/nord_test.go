package main

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"
	"tailscale.com/tsnet"
)

func TestNord(t *testing.T) {
	root := t.TempDir()
	key := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("x", 32)))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, password, auth := r.BasicAuth()
		if r.URL.Path == "/users/services/credentials" {
			if !auth || user != "token" {
				t.Error("wrong credentials scheme")
			}
			switch password {
			case "good":
				fmt.Fprintf(w, `{"nordlynx_private_key":%q,"password":"do-not-save"}`, key)
			case "redirect":
				http.Redirect(w, r, "/other", 302)
			default:
				http.Error(w, "do-not-log", 401)
			}
			return
		}
		if auth {
			t.Error("credentials on public request")
		}
		switch r.URL.Path {
		case "/servers/countries":
			fmt.Fprint(w, `[{"id":81,"code":"DE","name":"Germany"}]`)
		case "/servers/recommendations":
			if r.URL.Query().Get("filters[country_id]") != "81" || r.URL.Query().Get("filters[servers_technologies][identifier]") != "wireguard_udp" {
				t.Error("wrong filters")
			}
			for _, code := range []string{"JP", "DE"} {
				if code == "JP" {
					fmt.Fprint(w, "[")
				} else {
					fmt.Fprint(w, ",")
				}
				fmt.Fprintf(w, `{"status":"online","station":"203.0.113.%d","locations":[{"country":{"id":81,"code":%q}}],"technologies":[{"identifier":"wireguard_udp","pivot":{"status":"online"},"metadata":[{"name":"public_key","value":%q}]}]}`, code[0], code, key)
			}
			fmt.Fprint(w, "]")
		default:
			t.Error("unexpected request")
		}
	}))
	defer srv.Close()
	a := nordAPI{srv.URL}
	check(t, a.login(t.Context(), root, "good"))
	for _, bad := range []string{"bad", "redirect"} {
		if err := a.login(t.Context(), root, bad); err == nil || strings.Contains(err.Error(), "do-not-log") {
			t.Fatal("failed exchange not handled safely")
		}
	}
	path := filepath.Join(root, "nord.key")
	info, err := os.Stat(path)
	check(t, err)
	b, err := os.ReadFile(path)
	check(t, err)
	if string(b) != key+"\n" || info.Mode().Perm() != 0600 {
		t.Fatal("unexpected credential storage")
	}
	ps, err := a.load(t.Context(), root)
	check(t, err)
	p, err := a.recommend(t.Context(), ps["Germany"])
	check(t, err)
	if p.endpoint.String() != "203.0.113.68:51820" || p.address.String() != "10.5.0.2" || p.private == "" || p.public == "" {
		t.Fatal("bad profile selection")
	}
}

func TestLiveRecommendations(t *testing.T) {
	if os.Getenv("NORD_LIVE") != "1" {
		t.Skip("set NORD_LIVE=1 to contact NordVPN")
	}
	countries, err := nord.countries(t.Context())
	check(t, err)
	for _, name := range []string{"Germany", "Japan", "Switzerland"} {
		t.Run(name, func(t *testing.T) {
			for _, c := range countries {
				if c.Name != name {
					continue
				}
				p, err := nord.recommend(t.Context(), profile{country: c})
				check(t, err)
				t.Log(name, p.endpoint)
				return
			}
			t.Fatal("missing country")
		})
	}
}

// Exercise the entire forwarding path against live servers without
// registering test devices on the owner's tailnet or changing host routes.
func TestLiveExits(t *testing.T) {
	root := os.Getenv("NORD_LIVE_DIR")
	if root == "" {
		t.Skip("set NORD_LIVE_DIR to a logged-in data directory")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	ps, err := nord.load(ctx, root)
	check(t, err)
	for _, name := range []string{"Germany", "Japan", "Switzerland"} {
		if ps[name].country.ID == 0 {
			t.Fatal("missing NordVPN country", name)
		}
	}
	f := startFleet(t, ctx, ps)
	f.assign(f.lip, "Japan")
	f.assign(f.pip, "Germany")
	verify := func(s *tsnet.Server, want string) {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, "GET", fmt.Sprintf("http://%s:1/dns-query?dns=AAABAAABAAAAAAAAB2V4YW1wbGUDY29tAAABAAE", f.gateway), nil)
		check(t, err)
		resp, err := s.HTTPClient().Do(req)
		check(t, err)
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		check(t, err)
		var reply dnsmessage.Message
		if resp.StatusCode != 200 || reply.Unpack(body) != nil || len(reply.Answers) == 0 {
			t.Fatalf("exit DNS failed: HTTP %d", resp.StatusCode)
		}
		ip, loc, err := trace(ctx, s.Dial)
		check(t, err)
		t.Log(s.Hostname, ip, loc)
		if loc != want {
			t.Fatalf("expected %s, got %s", want, loc)
		}
	}
	verify(f.laptop, "JP")
	verify(f.phone, "DE")
	f.assign(f.lip, "Switzerland")
	verify(f.laptop, "CH")
	verify(f.phone, "DE")
}
