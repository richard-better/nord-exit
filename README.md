# nord-exit

## Single binary prototype

Run one Tailscale exit with separate WireGuard destinations for each device.
The Go program embeds tsnet, gVisor and wireguard-go. A custom in-memory
TUN keeps the client address available until the program selects a tunnel.
It needs no Docker, root, host routing changes or installed VPN commands.
The shell command at the repository root still runs the original Docker version.

Build with Go 1.27.4 or newer and Python 3. Use scripts/go from the
repository root. It patches a temporary copy of the pinned Tailscale module
so PeerAPI can select the tunnel based on the authenticated peer. A plain
Go build leaves exit DNS on the host resolver and can cause SERVFAIL or
send DNS outside the VPN. The module cache stays unchanged.

The test creates a local Tailscale control
server, relay, two clients and two WireGuard peers with the same destination
address. It exercises TCP, UDP, reassignment, connection teardown and denial
of unassigned clients without using a real account.

```sh
scripts/go test ./...
CGO_ENABLED=0 scripts/go build -o bin/nord-exit ./cmd/nord-exit
```

### NordVPN login

Generate a temporary [access token](https://my.nordaccount.com/dashboard/nordvpn/access-tokens/)
and enter it at the hidden prompt. For automation, pipe it on stdin.
The login command exchanges the token once and saves only the NordLynx
private key in nord-data/nord.key with mode 0600. The API is unofficial
and can change. Protect the entire data directory as a credential.

```sh
bin/nord-exit login
bin/nord-exit countries
bin/nord-exit probe Japan
bin/nord-exit serve
```

In another terminal, use the MagicDNS names from devices or Tailscale IPv4
addresses. Country names must match the catalog, including case.

```sh
bin/nord-exit devices
bin/nord-exit set phone Germany
bin/nord-exit set laptop Japan
bin/nord-exit set laptop Switzerland
bin/nord-exit list
```

The service shares one WireGuard tunnel per assigned destination. It fetches
an online server and its public key when the first client is assigned and
releases the tunnel when the last one leaves. The catalog can list countries
with no usable WireGuard servers. A failed lookup retries after 15 seconds.
An established tunnel does not automatically rotate servers on outage.
The probe command opens a separate tunnel and checks its public IP and
country via Cloudflare. Avoid probing an active country with the same key
because the VPN server can move a session between endpoints.

For live testing, `NORD_LIVE=1 scripts/go test -count=1 -run TestLiveRecommendations ./...`
checks public recommendations. With a logged-in data directory, run
`NORD_LIVE_DIR="$PWD/nord-data" scripts/go test -count=1 -v -run TestLiveExits ./...`
while the service is stopped. This uses a private test tailnet and real VPN
servers. The laptop switches from Japan to Switzerland while the phone
stays in Germany. The host's own routing is unchanged.

### Manual profiles

Manual profiles work without login and take priority over a matching country.
Create the directory with `mkdir -p -m 700 nord-data/profiles` first.

Save one [NordVPN WireGuard configuration](https://support.nordvpn.com/hc/en-us/articles/51499345558289-How-to-set-up-a-manual-NordVPN-connection-on-Linux-using-WireGuard)
per location as a private file, for example Germany.conf and Japan.conf in
nord-data/profiles. Use a single peer, numeric endpoint, IPv4 interface CIDR
and AllowedIPs including 0.0.0.0/0. Keys must be base64. The parser ignores
DNS, MTU and PersistentKeepalive and rejects scripts and unknown settings.
The earlier OpenVPN username and password cannot substitute for these files.

```sh
chmod 600 nord-data/profiles/*.conf
bin/nord-exit check
bin/nord-exit set 100.101.102.103 Germany
bin/nord-exit set 100.101.102.104 Japan
bin/nord-exit serve
```

Sign in using the printed link. Approve the new nord-go exit in Tailscale,
then select it on a test client. In another terminal in the same directory,
use `bin/nord-exit list` or change the assignment with `set IP PROFILE`.
Use `set IP off` to block that client. Use `-dir PATH` before the command to
share a data directory across working directories. Protect the entire directory,
including the persistent Tailscale identity. Review assignments when devices
are removed or IPs are reused.

The process loads the catalog and profiles at startup and checks assignments once per second.
Switching cancels that client's existing flows. Manual labels come from filenames.
Check validates configuration without establishing tunnels. Verify each exit IP
from the client before use.

This prototype relays public IPv4 TCP and UDP only, with up to 1024 concurrent
flows. IPv6 and ICMP are unsupported. Exit DNS queries arriving through
Tailscale PeerAPI go to Cloudflare over HTTPS inside the assigned tunnel.
Client DNS overrides and private relays can take a different path. Check
your own DNS and IPv6 behavior before relying on this for privacy.

## Docker prototype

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
