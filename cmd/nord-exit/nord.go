package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/term"
)

type nordAPI struct{ base string }

var nord = nordAPI{"https://api.nordvpn.com/v1"}

func (a nordAPI) get(ctx context.Context, path, token string, dst any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.base+path, nil)
	if err != nil {
		return err
	}
	if token != "" {
		req.SetBasicAuth("token", token)
	}
	client := http.Client{Timeout: 12 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("NordVPN request: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return fmt.Errorf("NordVPN returned HTTP %d", res.StatusCode)
	}
	if err = json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(dst); err != nil {
		return errors.New("invalid NordVPN response")
	}
	return nil
}

func readToken() (string, error) {
	var b []byte
	var err error
	if term.IsTerminal(int(os.Stdin.Fd())) {
		fmt.Fprint(os.Stderr, "NordVPN access token: ")
		b, err = term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Fprintln(os.Stderr)
	} else {
		b, err = io.ReadAll(io.LimitReader(os.Stdin, 4097))
	}
	if err != nil {
		return "", err
	}
	s := strings.TrimSpace(string(b))
	if s == "" || len(b) > 4096 || strings.ContainsAny(s, " \r\n\t") {
		return "", errors.New("expected one access token on stdin")
	}
	return s, nil
}

func (a nordAPI) login(ctx context.Context, root, token string) error {
	var result struct {
		Key string `json:"nordlynx_private_key"`
	}
	if token == "" {
		return errors.New("missing token")
	}
	if err := a.get(ctx, "/users/services/credentials", token, &result); err != nil {
		return err
	}
	if _, err := keyHex(result.Key); err != nil {
		return errors.New("NordVPN did not return a valid NordLynx key")
	}
	return writePrivate(filepath.Join(root, "nord.key"), result.Key)
}

type country struct {
	ID         int
	Name, Code string
}

func (a nordAPI) countries(ctx context.Context) ([]country, error) {
	var list []country
	if err := a.get(ctx, "/servers/countries", "", &list); err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, errors.New("empty NordVPN country list")
	}
	for _, c := range list {
		if c.ID <= 0 || len(c.Code) != 2 || strings.TrimSpace(c.Name) == "" || strings.ContainsAny(c.Name, "\r\n") {
			return nil, errors.New("invalid NordVPN country")
		}
	}
	return list, nil
}

type server struct {
	Station, Status string
	Locations       []struct{ Country country }
	Technologies    []struct {
		Identifier string
		Pivot      struct{ Status string }
		Metadata   []struct{ Name, Value string }
	}
}

func (a nordAPI) recommend(ctx context.Context, p profile) (profile, error) {
	q := url.Values{"filters[servers_technologies][identifier]": {"wireguard_udp"}, "filters[country_id]": {fmt.Sprint(p.country.ID)}, "limit": {"5"}}
	var servers []server
	if err := a.get(ctx, "/servers/recommendations?"+q.Encode(), "", &servers); err != nil {
		return profile{}, err
	}
	for _, s := range servers {
		if s.Status != "online" || len(s.Locations) == 0 || s.Locations[0].Country.ID != p.country.ID || s.Locations[0].Country.Code != p.country.Code {
			continue
		}
		ip, err := netip.ParseAddr(s.Station)
		if err != nil || !ip.Is4() || !ip.IsGlobalUnicast() || ip.IsPrivate() || tailnet.Contains(ip) {
			continue
		}
		for _, tech := range s.Technologies {
			if tech.Identifier != "wireguard_udp" || tech.Pivot.Status != "online" {
				continue
			}
			for _, meta := range tech.Metadata {
				if meta.Name != "public_key" {
					continue
				}
				pub, err := keyHex(meta.Value)
				if err != nil {
					continue
				}
				p.public = pub
				p.endpoint = netip.AddrPortFrom(ip, 51820)
				p.address = netip.MustParseAddr("10.5.0.2")
				return p, nil
			}
		}
	}
	return profile{}, fmt.Errorf("no online WireGuard server for %s", p.country.Name)
}

func (a nordAPI) load(ctx context.Context, root string) (map[string]profile, error) {
	ps, err := profiles(root)
	if err != nil {
		return nil, err
	}
	path := filepath.Join(root, "nord.key")
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		if len(ps) == 0 {
			return nil, errors.New("run login or install a WireGuard profile first")
		}
		return ps, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return nil, errors.New("nord.key must be a private regular file")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	key, err := keyHex(strings.TrimSpace(string(b)))
	if err != nil {
		return nil, err
	}
	list, err := a.countries(ctx)
	if err != nil {
		return nil, err
	}
	for _, c := range list {
		if _, manual := ps[c.Name]; !manual {
			ps[c.Name] = profile{country: c, private: key}
		}
	}
	return ps, nil
}
