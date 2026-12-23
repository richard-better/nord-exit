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
