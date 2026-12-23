package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"tailscale.com/ipn"
	"tailscale.com/net/tsaddr"
	"tailscale.com/tsnet"
)

var tailnet = netip.MustParsePrefix("100.64.0.0/10")

func profiles(root string) (map[string]profile, error) {
	dir := filepath.Join(root, "profiles")
	files, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return map[string]profile{}, nil
	}
	if err != nil {
		return nil, err
	}
	result := map[string]profile{}
	for _, f := range files {
		name, ok := strings.CutSuffix(f.Name(), ".conf")
		if !ok {
			continue
		}
		if name == "" || name == "off" || strings.TrimSpace(name) != name {
			return nil, fmt.Errorf("invalid profile name %q", name)
		}
		info, err := f.Info()
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
			return nil, fmt.Errorf("%s must be a private regular file (chmod 600)", f.Name())
		}
		file, err := os.Open(filepath.Join(dir, f.Name()))
		if err != nil {
			return nil, err
		}
		p, err := parseProfile(file)
		file.Close()
		if err != nil {
			return nil, fmt.Errorf("%s: %w", f.Name(), err)
		}
		result[name] = p
	}

	return result, nil
}

func set(dir, client, name string, ps map[string]profile) error {
	ip, err := netip.ParseAddr(client)
	if err != nil || !tailnet.Contains(ip) {
		return errors.New("expected a Tailscale IPv4 address")
	}
	path := filepath.Join(dir, client)
	if name == "off" {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	if _, ok := ps[name]; !ok {
		return fmt.Errorf("unknown profile %q", name)
	}
	return writePrivate(path, name)
}

func writePrivate(path, name string) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.WriteString(name + "\n")
	if e := tmp.Close(); e != nil {
		return e
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

func clients(dir string) (map[netip.Addr]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	m := map[netip.Addr]string{}
	for _, f := range entries {
		ip, err := netip.ParseAddr(f.Name())
		if err != nil || !tailnet.Contains(ip) || !f.Type().IsRegular() {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, f.Name()))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		m[ip] = strings.TrimSpace(string(b))
	}
	return m, nil
}

func advertise(ctx context.Context, s *tsnet.Server) error {
	lc, err := s.LocalClient()
	if err != nil {
		return err
	}
	_, err = lc.EditPrefs(ctx, &ipn.MaskedPrefs{
		Prefs:              ipn.Prefs{AdvertiseRoutes: tsaddr.ExitRoutes(), CorpDNS: false},
		AdvertiseRoutesSet: true, CorpDNSSet: true,
	})
	return err
}

func serve(ctx context.Context, root, hostname string, ps map[string]profile) error {
	tunnels := pool{}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	g, err := newIngress()
	if err != nil {
		return err
	}
	defer g.Close()
	s := &tsnet.Server{Dir: filepath.Join(root, "tailscale"), Hostname: hostname, Tun: g}
	defer s.Close()
	st, err := s.Up(ctx)
	if err != nil {
		return err
	}
	if err := advertise(ctx, s); err != nil {
		return err
	}
	log.Printf("advertising %s at %v; approve the exit node in Tailscale", hostname, st.TailscaleIPs)
	go watchDevices(ctx, s, filepath.Join(root, "devices.json"))
	timer := time.NewTicker(time.Second)
	defer timer.Stop()
	for {
		m, err := clients(filepath.Join(root, "clients"))
		if err != nil {
			return err
		}
		tunnels.sync(ctx, g, m, ps)
		select {
		case <-ctx.Done():
			return nil
		case <-timer.C:
		}
	}
}

var version = "dev"

func run() error {
	showVersion := flag.Bool("version", false, "print version and exit")
	root := flag.String("dir", "./nord-data", "profiles, client assignments and Tailscale state")
	host := flag.String("hostname", "nord-go", "name on the tailnet")
	flag.Parse()
	if *showVersion {
		fmt.Println("nord-exit", version)
		return nil
	}
	args := flag.Args()
	if len(args) != 1 && !(len(args) == 3 && args[0] == "set") && !(len(args) == 2 && args[0] == "probe") {
		return errors.New("usage: nord-exit [-dir PATH] login|countries|probe COUNTRY|check|serve|list|devices|set DEVICE COUNTRY")
	}
	dir := filepath.Join(*root, "clients")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	if args[0] == "list" {
		m, err := clients(dir)
		if err != nil {
			return err
		}
		for ip, n := range m {
			fmt.Println(ip, n)
		}
		return nil
	}
	if args[0] == "devices" {
		names, err := devices(*root)
		if err != nil {
			return err
		}
		for name, ip := range names {
			fmt.Println(name, ip)
		}
		return nil
	}
	if len(args) == 3 {
		if _, err := netip.ParseAddr(args[1]); err != nil {
			names, err := devices(*root)
			if err != nil {
				return err
			}
			ip, ok := names[strings.ToLower(args[1])]
			if !ok {
				return fmt.Errorf("unknown device %q", args[1])
			}
			args[1] = ip.String()
		}
	}
	if len(args) == 3 && args[2] == "off" {
		return set(dir, args[1], "off", nil)
	}
	ctx := context.Background()
	switch args[0] {
	case "login":
		token, err := readToken()
		if err != nil {
			return err
		}
		return nord.login(ctx, *root, token)
	case "countries":
		list, err := nord.countries(ctx)
		if err != nil {
			return err
		}
		for _, c := range list {
			fmt.Println(c.Name)
		}
		return nil
	}
	ps, err := nord.load(ctx, *root)
	if err != nil {
		return err
	}
	switch args[0] {
	case "probe":
		if len(args) != 2 {
			return errors.New("expected a country or profile")
		}
		p, ok := ps[args[1]]
		if !ok {
			return errors.New("unknown destination")
		}
		return probe(ctx, p)
	case "check":
		count := 0
		for name, p := range ps {
			if p.country.ID == 0 {
				fmt.Println(name, p.endpoint)
			} else {
				count++
			}
		}
		if count != 0 {
			fmt.Println(count, "NordVPN destinations")
		}
		return nil
	case "set":
		if len(args) == 3 {
			return set(dir, args[1], args[2], ps)
		}
	case "serve":
		ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer cancel()
		return serve(ctx, *root, *host, ps)
	}
	return errors.New("expected check, list, serve or set IP PROFILE")
}

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}
