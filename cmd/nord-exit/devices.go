package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"time"

	"tailscale.com/tsnet"
)

// Use the control plane's unique MagicDNS labels, never an arbitrary
// hostname reported by a peer. Assignments still bind to the resolved IP.
func refreshDevices(ctx context.Context, s *tsnet.Server, path string) error {
	lc, err := s.LocalClient()
	if err != nil {
		return err
	}
	st, err := lc.Status(ctx)
	if err != nil {
		return err
	}
	names := map[string]netip.Addr{}
	for _, peer := range st.Peer {
		name, _, _ := strings.Cut(peer.DNSName, ".")
		if name == "" {
			continue
		}
		for _, ip := range peer.TailscaleIPs {
			if tailnet.Contains(ip) {
				names[name] = ip
				break
			}
		}
	}
	b, err := json.Marshal(names)
	if err != nil {
		return err
	}
	return writePrivate(path, string(b))
}

func watchDevices(ctx context.Context, s *tsnet.Server, path string) {
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		if err := refreshDevices(ctx, s, path); err != nil && ctx.Err() == nil {
			log.Print(err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func devices(root string) (map[string]netip.Addr, error) {
	path := filepath.Join(root, "devices.json")
	info, err := os.Stat(path)
	if err != nil || time.Since(info.ModTime()) > time.Minute {
		return nil, fmt.Errorf("no recent device list; start serve or use a Tailscale IPv4 address")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var names map[string]netip.Addr
	err = json.Unmarshal(b, &names)
	return names, err
}
