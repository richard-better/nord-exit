# nord-exit

Run one Tailscale exit node per NordVPN country on a single Docker host.
Each country gets its own Compose project, tunnel and persistent Tailscale identity.
Your laptop or phone selects the exit in Tailscale. Menagerie is optional.

## Try it locally

Use Linux containers with Compose 2.24 or newer, jq, /dev/net/tun and nftables.
The isolated smoke test runs on OrbStack on macOS.

```sh
./test
./nord-exit countries
```

The test starts a real logged-out tailscaled and an HTTP server on an internal
Docker network. It renames the gateway interface to simulate tun0 appearing
and disappearing. A request from the node must succeed only while tun0 exists.
A control request from the gateway checks the server is still reachable.
The test removes its containers and identity on exit. It needs no credentials.

## Connect a real exit

Create a private directory with `mkdir -m 700 secrets`. Save your
[NordVPN manual setup service credentials](https://support.nordvpn.com/hc/en-us/articles/47830508425745-How-to-set-up-an-OpenVPN-manual-connection-to-NordVPN-with-Gluetun)
as two single-line files, `secrets/username` and `secrets/password`.
Set both to mode 600. Docker mounts them only into the VPN container.

```sh
./nord-exit up Germany
./nord-exit status Germany
./nord-exit up Japan
```

Use the printed sign-in URL for each new node. In the Tailscale admin console,
approve the exit under the machine's route settings. Select nord-germany or
nord-japan on a test client. Status queries ipinfo.io from the node. Compare
its public IP with the client's and confirm the host still uses its usual IP.
Check DNS and IPv6 separately before relying on this for privacy.

```sh
./nord-exit logs Germany
./nord-exit down Germany
```

Down preserves the country identity for the next start. Treat the Docker
volume as a credential. Remove retired machines from your tailnet. After a
host restart run up again. If the gateway is replaced, use down then up to
recreate the pair together.

## How it works

Gluetun selects an OpenVPN UDP endpoint from the pinned image's catalog.
The node starts after the VPN health check. Userspace tailscaled runs as
UID 405 without Linux capabilities in the gateway's network namespace.
A separate nftables output rule rejects that UID's traffic outside tun0,
including DNS. The node uses a direct resolver through the tunnel. Tailscale
control traffic also goes through NordVPN, so a failed tunnel can take the
entire node offline. No host routing changes or published ports are required.

This is a prototype. The lab tests interface confinement. Real exit approval,
client forwarding, VPN reconnection, throughput and leak testing need a live
account. A catalog entry does not guarantee current server availability.

## One exit with per-device routing

The experimental `./shared` command starts a separate kernel-mode Tailscale
node named `nordvpn` and two dedicated Gluetun tunnels. It uses the same
credential files. Reserve 10.214.86.0/24 for its Docker bridge. Running it
alongside both standalone exits uses four VPN connections in total.

```sh
./shared up
# Sign in and approve nordvpn once. Use each client's Tailscale IPv4.
./shared set 100.101.102.103 Germany
./shared set 100.101.102.104 Japan
./shared list
./shared status
```

Select nordvpn in each client's Tailscale app. To change one device, repeat
set with its new country. Existing connections may break. The assignments
live in the router's Docker volume. Use `./shared set 100.101.102.103 off`
to block forwarding for that address. Deselect the exit on clients before
`./shared down`. Remove stale assignments when retiring devices. This version
keys routes by address, so review them if addresses are reassigned.

The router marks packets from tailscale0 using an nftables map and selects a
routing table per mark. It checks the next hop before masquerading. Each VPN
container forwards only between the router and tun0. Unassigned clients,
unmatched routes and forwarded IPv6 are dropped. Both countries stay warm.
Changing assignments needs no container restart or new Tailscale approval.

The router's own DNS, including lookups it resolves on behalf of clients,
uses the Germany tunnel. It can fail if Germany is unavailable. Direct IPv4
DNS traffic forwarded from clients follows their selected route. This is
not split DNS by country. The router's Tailscale control connection uses
the host's normal uplink. No automatic startup after a host reboot yet.

Run `./test-shared` on a Docker host with the bridge subnet free. It uses
two simulated clients and two HTTP servers answering at the same test IP
to check reassignment, isolation, unknown clients and gateway loss.
