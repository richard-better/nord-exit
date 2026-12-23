# nord-exit

Run one Tailscale exit with separate WireGuard destinations for each device.
The Go program embeds tsnet, gVisor and wireguard-go. A custom in-memory
TUN keeps the client address available until the program selects a tunnel.
It needs no Docker, root, host routing changes or installed VPN commands.

## Getting started

Install on macOS with Homebrew or download a [release](https://github.com/richard-better/nord-exit/releases/latest)
for macOS or Linux. Run these commands on the machine that will host the exit.

```sh
brew install --cask richard-better/tap/nord-exit
```

With Nix on Apple silicon or Linux (arm64 and x86_64), run without installing or
add the binary to your profile. The flake uses the same release archives
as direct downloads and verifies their hashes.

```sh
nix run github:richard-better/nord-exit -- --version
nix profile add github:richard-better/nord-exit
```

For a declarative configuration, add
`inputs.nord-exit.url = "github:richard-better/nord-exit";` to your flake
and include `inputs.nord-exit.packages.${pkgs.stdenv.hostPlatform.system}.default`
in `environment.systemPackages` or `home.packages`.

Use a private working directory for the gateway and its credentials.

```sh
mkdir -m 700 ~/nord-gateway
cd ~/nord-gateway
```

### NordVPN login

Generate a temporary [access token](https://my.nordaccount.com/dashboard/nordvpn/access-tokens/)
and enter it at the hidden prompt. For automation, pipe it on stdin.
The login command exchanges the token once and saves only the NordLynx
private key in nord-data/nord.key with mode 0600. The API is unofficial
and can change. Protect the entire data directory as a credential.

```sh
nord-exit login
nord-exit countries
nord-exit probe Japan
nord-exit serve
```

Sign in using the printed link. Approve the new nord-go exit in Tailscale,
then select it on a test client. In another terminal in the same directory,
use `nord-exit list` or change the assignment with `set IP PROFILE`.
Use `set IP off` to block that client. Use `-dir PATH` before the command to
share a data directory across working directories. Protect the entire directory,
including the persistent Tailscale identity. Review assignments when devices
are removed or IPs are reused.

In another terminal, use the MagicDNS names from devices or Tailscale IPv4
addresses. Country names must match the catalog, including case.

```sh
nord-exit devices
nord-exit set phone Germany
nord-exit set laptop Japan
nord-exit set laptop Switzerland
nord-exit list
```

The service shares one WireGuard tunnel per assigned destination. It fetches
an online server and its public key when the first client is assigned and
releases the tunnel when the last one leaves. The catalog can list countries
with no usable WireGuard servers. A failed lookup retries after 15 seconds.
An established tunnel does not automatically rotate servers on outage.
The probe command opens a separate tunnel and checks its public IP and
country via Cloudflare. Avoid probing an active country with the same key
because the VPN server can move a session between endpoints.

### Manual profiles

Manual profiles work without login and take priority over a matching country.
Create the directory with `mkdir -p -m 700 nord-data/profiles` first.

Save one [NordVPN WireGuard configuration](https://support.nordvpn.com/hc/en-us/articles/51499345558289-How-to-set-up-a-manual-NordVPN-connection-on-Linux-using-WireGuard)
per location as a private file, for example Germany.conf and Japan.conf in
nord-data/profiles. Use a single peer, numeric endpoint, IPv4 interface CIDR
and AllowedIPs including 0.0.0.0/0. Keys must be base64. The parser ignores
DNS, MTU and PersistentKeepalive and rejects scripts and unknown settings.

```sh
chmod 600 nord-data/profiles/*.conf
nord-exit check
nord-exit set 100.101.102.103 Germany
nord-exit set 100.101.102.104 Japan
nord-exit serve
```

## Routing and limitations

The process loads the catalog and profiles at startup and checks assignments once per second.
Switching cancels that client's existing flows. Manual labels come from filenames.
Check validates configuration without establishing tunnels. Verify each exit IP
from the client before use.

This prototype relays public IPv4 TCP and UDP only, with up to 1024 concurrent
flows. IPv6 and ICMP are unsupported. Exit DNS queries arriving through
Tailscale PeerAPI go to Cloudflare over HTTPS inside the assigned tunnel.
Client DNS overrides and private relays can take a different path. Check
your own DNS and IPv6 behavior before relying on this for privacy.

## Build and test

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

For live testing, `NORD_LIVE=1 scripts/go test -count=1 -run TestLiveRecommendations ./...`
checks public recommendations. With a logged-in data directory, run
`NORD_LIVE_DIR="$PWD/nord-data" scripts/go test -count=1 -v -run TestLiveExits ./...`
while the service is stopped. This uses a private test tailnet and real VPN
servers. The laptop switches from Japan to Switzerland while the phone
stays in Germany. The host's own routing is unchanged.

## Packaging

On macOS with Xcode and jq, set `SIGN_IDENTITY` to a Developer ID Application
identity and `NOTARY_PROFILE` to a notarytool keychain profile. Run
`scripts/package 0.1.0` from a clean checkout after testing. It produces
a signed, stapled universal Mac disk image for Homebrew, a ZIP of the same
binary for Nix, Linux amd64 and arm64 tarballs and
`SHA256SUMS` in `bin/release/0.1.0/`. Copy the generated `release.json` from the
same directory to the repository root and commit it for Nix. Publish the
three archives, the DMG, its `.dmg.sha256` file and `SHA256SUMS` on a GitHub release tagged `v0.1.0` at that
commit, substituting the new version throughout.

## License

[MIT](LICENSE)
