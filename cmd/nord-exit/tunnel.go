package main

import (
	"bufio"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"strings"

	"golang.zx2c4.com/wireguard/conn"
	"golang.zx2c4.com/wireguard/device"
	"golang.zx2c4.com/wireguard/tun/netstack"
)

type profile struct {
	country         country
	address         netip.Addr
	endpoint        netip.AddrPort
	private, public string
}

func keyHex(value string) (string, error) {
	raw, err := base64.StdEncoding.DecodeString(value)
	if err != nil || len(raw) != 32 || string(raw) == strings.Repeat("\x00", 32) {
		return "", errors.New("invalid WireGuard key")
	}
	return hex.EncodeToString(raw), nil
}

// Accept a single full-tunnel peer. Never interpret wg-quick hooks or
// include the contents of a profile line in a diagnostic.
func parseProfile(r io.Reader) (profile, error) {
	var p profile
	var section string
	var full bool
	seen := map[string]bool{}
	s := bufio.NewScanner(r)
	for line := 1; s.Scan(); line++ {
		raw, _, _ := strings.Cut(s.Text(), "#")
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		bad := fmt.Errorf("unsupported or invalid profile line %d", line)
		if raw == "[Interface]" || raw == "[Peer]" {
			if seen[raw] {
				return p, bad
			}
			seen[raw] = true
			section = raw
			continue
		}
		name, val, ok := strings.Cut(raw, "=")
		field := section + strings.TrimSpace(name)
		if !ok || seen[field] {
			return p, bad
		}
		seen[field] = true
		val = strings.TrimSpace(val)
		var err error
		switch field {
		case "[Interface]PrivateKey":
			p.private, err = keyHex(val)
		case "[Peer]PublicKey":
			p.public, err = keyHex(val)
		case "[Peer]Endpoint":
			p.endpoint, err = netip.ParseAddrPort(val)
		case "[Interface]Address":
			for part := range strings.SplitSeq(val, ",") {
				prefix, e := netip.ParsePrefix(strings.TrimSpace(part))
				if e != nil {
					return p, bad
				}
				if prefix.Addr().Is4() {
					p.address = prefix.Addr()
				}
			}
		case "[Peer]AllowedIPs":
			for part := range strings.SplitSeq(val, ",") {
				if strings.TrimSpace(part) == "0.0.0.0/0" {
					full = true
				}
			}
		case "[Interface]DNS", "[Interface]MTU", "[Peer]PersistentKeepalive":
			// The in-process stack has its own MTU and dials numeric addresses.
		default:
			return p, bad
		}
		if err != nil {
			return p, bad
		}
	}
	if err := s.Err(); err != nil {
		return p, err
	}
	if !full || !p.address.IsValid() || p.endpoint.Port() == 0 || p.public == "" || p.private == "" {
		return p, errors.New("expected an IPv4 full-tunnel profile with one peer and numeric endpoint")
	}
	return p, nil
}

type tunnel struct {
	*netstack.Net
	dev *device.Device
}

func openTunnel(p profile) (*tunnel, error) {
	nic, n, err := netstack.CreateNetTUN([]netip.Addr{p.address}, nil, 1280)
	if err != nil {
		return nil, err
	}
	dev := device.NewDevice(nic, conn.NewDefaultBind(), device.NewLogger(device.LogLevelSilent, ""))
	config := fmt.Sprintf("private_key=%s\npublic_key=%s\nallowed_ip=0.0.0.0/0\n", p.private, p.public)
	if p.endpoint.IsValid() {
		config += "endpoint=" + p.endpoint.String() + "\n"
	}
	if err = dev.IpcSet(config); err != nil {
		dev.Close()
		return nil, errors.New("WireGuard rejected the peer configuration")
	}
	if err = dev.Up(); err != nil {
		dev.Close()
		return nil, err
	}
	return &tunnel{n, dev}, nil
}
