# Running a rendezvous

How to decide whether your group needs a rendezvous node, and how to run one locally, with Docker, on a VPS or on fly.io.

Two Concord peers can only talk if at least one of them can accept an incoming
connection. On the same Wi-Fi that is free. Across the internet, home routers
usually refuse, and something has to introduce the two sides.

That something is a *rendezvous*: a small always-on node that helps peers find
each other and forwards their traffic when neither can be dialled directly. It
is not a server in the sense Concord is arguing against — it holds no accounts,
stores no history, and cannot read a message. [§6 of
DESIGN.md](DESIGN.md#6-the-rendezvous-node) sets out exactly what it can and
cannot see.

**You may not need one.** Work down this list and stop at the first that fits.

| Your situation | What to do | Cost |
|---|---|---|
| Everyone on the same Wi-Fi | Nothing. Peers find each other over mDNS. | Desktop-to-desktop only; Android's sandbox blocks the socket, and many work and campus networks drop the packets. |
| You already use Tailscale or WireGuard | Nothing. See [below](#the-easy-answer-tailscale). | Everyone needs to be on the same tailnet. |
| One person can forward a port | That person pins a port and adds one router rule. Invite codes carry their address. | Their home IP is inside every invite code they hand out. |
| Nobody can forward a port | Somebody runs a rendezvous. The rest of this document. | One machine has to exist somewhere. It does not have to be yours. |

Inside the app, **Can people reach me?** (in the Ctrl+K palette, and beside every
invite code) tells you which row you are actually in.

## The easy answer: Tailscale

If you and your friends are on a [Tailscale](https://tailscale.com) tailnet — or
any WireGuard mesh — you need no rendezvous at all. Every machine gets a stable
address that every other machine can dial directly, which is precisely the thing
home routers refuse to provide.

Start Concord normally on each machine; there is nothing to configure. Concord
listens on every network interface, the tailnet one included, and invite codes
carry this machine's network addresses, so a code handed to someone on the same
tailnet carries an address they can dial.

This is the best option for a private group: no public infrastructure, no
port-forwarding, and no IP address handed to strangers. It does not help you meet
someone who is *not* on your tailnet — for that, read on.

## Run one locally (to try it, or on a LAN)

```sh
make rendezvous          # builds bin/rendezvous
./bin/rendezvous
```

It prints its PeerID and its bootstrap addresses. Point a peer at one:

```sh
CONCORD_BOOTSTRAP="/ip4/192.168.1.50/tcp/4001/p2p/12D3KooW…" ./bin/concord-web
```

or paste the same address into **Settings → Connection → Rendezvous server** in
the running app, which saves it and dials immediately.

By default the node's identity is random, so its PeerID — and therefore its
address — changes on every restart. Pin it:

```sh
CONCORD_RELAY_SEED=$(openssl rand -hex 32) ./bin/rendezvous
```

Keep that seed. It *is* the node's identity; losing it invalidates every
bootstrap address you have handed out.

> A two- or three-node mesh on one machine is not a representative test of DHT
> discovery: the routing table is too small to converge the way it does in the
> open. Local runs are good for checking the node starts and peers connect to it,
> not for judging whether discovery works.

## Run one with Docker

The image builds only the node — no frontend, no app.

```sh
docker build -f infra/rendezvous/Dockerfile -t concord-rendezvous .
docker run -d --name rendezvous --restart unless-stopped \
  -p 4001:4001/tcp -p 4001:4001/udp \
  -e CONCORD_RELAY_SEED=$(openssl rand -hex 32) \
  concord-rendezvous
docker logs rendezvous     # read the printed bootstrap address
```

Both TCP and UDP on the same port: libp2p uses TCP and QUIC, and losing UDP
costs you the faster path and some NAT traversal.

Put the seed in a file rather than the command line if the host is shared — it is
the node's private identity, and `docker inspect` shows environment variables.

## Run one on a VPS

Any small machine with a public IP works; the node is a single static binary with
no dependencies. The cheapest tier at any provider is enough — it forwards
ciphertext and answers DHT queries, and 256 MB of RAM is plenty for a group of
friends.

```sh
# on the server
git clone https://github.com/ZahakJ/concord && cd concord
make rendezvous
sudo cp bin/rendezvous /usr/local/bin/concord-rendezvous
```

Give it a stable identity and a service that restarts it:

```sh
sudo tee /etc/concord-rendezvous.env >/dev/null <<EOF
CONCORD_RELAY_SEED=$(openssl rand -hex 32)
PORT=4001
EOF
sudo chmod 600 /etc/concord-rendezvous.env

sudo tee /etc/systemd/system/concord-rendezvous.service >/dev/null <<'EOF'
[Unit]
Description=Concord rendezvous node
After=network-online.target

[Service]
EnvironmentFile=/etc/concord-rendezvous.env
ExecStart=/usr/local/bin/concord-rendezvous
Restart=always
RestartSec=5
DynamicUser=yes
# It needs nothing from the filesystem but its own binary.
ProtectSystem=strict
ProtectHome=yes
PrivateTmp=yes
NoNewPrivileges=yes

[Install]
WantedBy=multi-user.target
EOF

sudo systemctl enable --now concord-rendezvous
sudo journalctl -u concord-rendezvous -n 30    # read the bootstrap address
```

Open 4001 on both TCP and UDP in the provider's firewall and in `ufw`:

```sh
sudo ufw allow 4001/tcp && sudo ufw allow 4001/udp
```

If the machine has a DNS name, set `CONCORD_PUBLIC_HOST` to it and the node
prints a `/dns/…` address instead of a raw IP. That address survives the machine
being rebuilt on a new IP, which a `/ip4/…` one does not — worth doing before you
hand the address to anyone.

## Run one on fly.io

`infra/rendezvous/fly.rendezvous.toml` is a working deployment on a free
account. Run the commands below from the repository root: that is the build
context the image needs. Rename the app first — fly app names are globally unique.

```sh
fly launch --no-deploy -c infra/rendezvous/fly.rendezvous.toml
fly secrets set CONCORD_RELAY_SEED=$(openssl rand -hex 32)
fly secrets set CONCORD_PUBLIC_HOST=<your-app>.fly.dev
fly deploy -c infra/rendezvous/fly.rendezvous.toml
fly logs                      # read the printed /dns/… address
```

fly's edge is the socket peer of every TCP connection, so the file has it name
each caller in a PROXY header (`handlers = ["proxy_proto"]` on tcp/4001) and has
the node read it (`CONCORD_TCP_PROXY_PROTO = "1"`). The two and a build that
knows them belong together: any one without the others refuses every device on
tcp/4001, while UDP and the HTTPS door go on working and hide it. So:

- A node deployed from an older copy of the file gets both lines and the new
  build in one deploy.
- Going back to an older build means going back to its `fly.rendezvous.toml` as
  well. `fly deploy --image` with the current file leaves the header in front of
  a node that cannot read it, and such a node logs nothing.
- After either, ask the port from outside. It must answer `/noise`:

```bash
printf '\023/multistream/1.0.0\n\007/noise\n' | nc -w 5 <your-app>.fly.dev 4001 | grep -a noise
```

**The call relay on fly.io.** The relay carries a call between two clients
that both allocate on this node, and it does so inside the process: an
allocation's relayed address is a queue in memory (198.18.0.0/15, reachable
from nowhere else), so no packet ever goes from the machine to its own public
address. That is the packet fly's edge dropped in July 2026, when an ordinary
TURN relay here authenticated, allocated and carried nothing. The relay needs
one inbound TCP port that the edge delivers, and nothing else from the network.
[CALL-RELAY.md](CALL-RELAY.md) is the design.

Turning it on is staged, so that a relay is never listed before it has carried
bytes from outside:

1. Uncomment the TCP 3478 service at the end of `infra/rendezvous/fly.rendezvous.toml` (it
   declares the PROXY protocol, which the relay needs behind the edge to
   know each client's address), set `CONCORD_TURN_SECRET` as a secret and
   deploy. Leave `CONCORD_TURN_ADVERTISE` unset. The log says
   `TURN relay carries bytes but is not listed`, and `GET /turn` is
   unchanged.
2. From outside, on two networks: `scripts/release-rendezvous.sh relay
   --staged /dns/<your-app>.fly.dev/tcp/4001/p2p/<id>`. It takes two
   allocations through the real edge and sends a second of voice-sized
   datagrams each way; it passes only if they arrive.
3. Then set `CONCORD_TURN_ADVERTISE=1` and deploy again. `GET /turn` now lists
   the relay, and `scripts/release-rendezvous.sh relay` (no `--staged`) is
   what every release with this rendezvous built in must pass.

## Handing the address out

The node prints something like:

```
/dns/rdv.example.com/tcp/4001/p2p/12D3KooWCzonwxmETSLwgDY9JAe9WczUHssnYTrSpCqkp6UXZg1q
```

Friends paste that into **Settings → Connection → Rendezvous server**, or start with
`CONCORD_BOOTSTRAP=…` (comma-separated for several). After that it is automatic:
an invite code generated by someone bootstrapped through your node carries the
node's address with it, so the person joining is pointed at it without being told
to configure anything.

## Building Concord with your rendezvous built in

If you hand out your own builds, you can build your node in, so the people you
give them to never paste an address — not on first run, and not when they restore
an account from its recovery phrase:

```sh
make web     RENDEZVOUS=/dns4/rdv.example.com/tcp/4001/p2p/12D3KooW...
make release RENDEZVOUS=/dns4/rdv.example.com/tcp/4001/p2p/12D3KooW... VERSION=v0.9.0
RENDEZVOUS=/dns4/rdv.example.com/tcp/4001/p2p/12D3KooW... scripts/publish-release.sh v0.9.0
```

Use the `/dns…` address the node prints (a DNS name survives a redeploy onto a new
IP); several nodes go comma-separated. The source names none, so a plain clone of
the project still ships with no node at all. A copy built this way says so in
`concord --version`, `concord --help` and on the About card, and Settings ›
Connection marks the address "Built in to this copy of Concord" with a way to
replace or clear it. An address the user sets — there, on the restore screen, or
by joining with an invite code — is saved and replaces the built-in one.

Build in the node's HTTPS door too, after its tcp/4001 address:
`/dns/rdv.example.com/tcp/443/tls/ws/p2p/12D3KooW...`. On a network that passes
only HTTPS (guest Wi-Fi, hotels, many offices) tcp/4001 and all UDP are blocked,
and that address is the only way in: the node's guest gateway hands a WebSocket
upgrade for `/` to its libp2p listener on loopback (`CONCORD_P2P_WS_PORT`,
default 4002), behind whatever terminates TLS on 443 (fly does). The node
announces the door itself when `CONCORD_PUBLIC_HOST` is set, so the relay
addresses it gives devices go through it as well. An install whose saved list
names the node by its tcp/4001 address alone still learns the door from its own
build: addresses a build lists for a node the user already lists are added to it.

Be honest with the people you give it to about the cost: the node you build in sees
each new user's peer id and network address, and when they are online. It cannot
read anything they send (DESIGN §6.4).

## Options

Everything is an environment variable, and none is required. `rendezvous --help` prints a short form of this table and `rendezvous --version` the version; both exit without starting the node.

| Variable | Default | What it does |
|---|---|---|
| `PORT` | `4001` | libp2p listen port, TCP and UDP. |
| `CONCORD_TCP_PROXY_PROTO` | off | Set to `1` when what stands in front of the TCP port opens every connection with a PROXY v2 header naming the caller (fly's `proxy_proto` handler, HAProxy's `send-proxy-v2`). The node then counts connections and relay reservations by that caller (an IPv6 caller is its /56), 16 of each; without it everybody behind the front shares the limits of one address, 8 connections in all. A connection without a header is refused, and any value but `1` or `0` stops the node. Never set it on a port that can be reached without passing the front: a caller could write the header and name any address. The node takes that port on every IPv4 interface, so a front on the same machine or beside it needs a firewall that lets only the front in. |
| `CONCORD_P2P_TCP_PORT` | `4003` | Loopback port the node's own TCP listener moves to when the line above is set. |
| `CONCORD_RELAY_SEED` | random | 32-byte hex seed fixing the node's identity. Set it, keep it. |
| `CONCORD_PUBLIC_HOST` | — | DNS name to advertise, so the printed address survives an IP change. |
| `CONCORD_GUEST_PORT` | `8080` | Plain-HTTP port of the gateway for browser guests joining a meeting with no install, and for the TURN credentials. It always runs. Guest links point at `https://` plus the DNS name in the rendezvous address, so something must terminate TLS on port 443 of that name and forward here. |
| `CONCORD_P2P_WS_PORT` | `4002` | Loopback port of the node's libp2p WebSocket listener. The gateway hands every WebSocket upgrade for `/` to it: the HTTPS door for networks that pass nothing else. |
| `CONCORD_P2P_WS_PUBLIC_PORT` | `443` | Port of the TLS front devices dial for the door, in the address the node announces. |
| `CONCORD_P2P_WS_ADDR` | — | The whole multiaddr to announce for the door instead (a node behind some other front). |
| `CONCORD_GIF_KEY` | off | Enables GIF search through this node. Without it the picker says the feature is unavailable. |
| `CONCORD_GIF_PROVIDER` | `giphy` | `giphy` or `tenor`. Tenor's public API was decommissioned in June 2026; it is kept for self-hosted mirrors. |
| `CONCORD_GIF_BASE` | the provider's API | API base URL, for a self-hosted mirror. |
| `CONCORD_GIF_CONTENTFILTER` | strictest | Content rating passed to the provider (for Giphy: `y`, `g`, `pg`, `pg-13`, `r`; default `g`). |
| `CONCORD_TURN_SECRET` | off | Enables the call relay (TURN over TCP). Credentials handed out at `/turn` are derived from it; it never leaves the node. Read the fly.io section above first. |
| `CONCORD_TURN_PORT` | `3478` | TURN listen port when the relay is enabled. TCP only. |
| `CONCORD_TURN_ADVERTISE` | off | `1` lists the relay at `/turn`. Unset, the relay runs and answers only `/turn?staged=1`, which no app asks: the release probe proves it from outside first. Even when set, the relay is listed only while its own self-check (two allocations through its own listener, at start and every ten minutes) carries bytes and its daily budget is not spent. |
| `CONCORD_TURN_DAILY_GB` | `10` | Bytes the relay writes to its clients in a UTC day, in gigabytes: relayed media with its framing, answers to requests, and 40 bytes of packet headers for each write, which is what a host bills as outbound traffic. At the budget it takes no new allocation and leaves `/turn`; at a tenth over, it writes nothing until midnight UTC. There is no unlimited setting. |
| `CONCORD_STUN_PORT` | off | UDP port for this node's own STUN responder. With it, two callers behind home routers find a direct path by asking this node for their address; without it they connect only through the relay, or not at all, unless they have switched **No third-party call servers** off. Works without the relay. The host must deliver UDP on this port to the node: check it from outside. |
| `CONCORD_STUN_LISTEN` | all interfaces | Address the STUN responder binds. On fly.io UDP only arrives on `fly-global-services`. |
| `CONCORD_PUSH_TOKENS` | `push-tokens.json` | Where push-wake tokens are kept, when push credentials are configured. See [PUSH.md](PUSH.md). |
| `CONCORD_RELAY_CIRCUIT_BYTES`, `CONCORD_RELAY_CIRCUIT_DURATION` | unlimited | Cap each relayed circuit (bytes each way; a duration such as `2m`). **Do not set these on a node Concord peers use:** a capped circuit is a "limited" connection, and gossipsub will not publish over one. They are for a node that relays only signaling. |
| `CONCORD_RELAY_MAX_CIRCUITS` | `64` | Concurrent relayed circuits per peer. |
| `CONCORD_RELAY_MAX_RESERVATIONS`, `CONCORD_RELAY_MAX_RESERVATIONS_PER_PEER`, `CONCORD_RELAY_MAX_RESERVATIONS_PER_IP` | `512`, `8`, `16` | Relay reservations in total, per peer, and per IP. |

The legacy `CONCORD_TENOR_KEY`, `CONCORD_TENOR_BASE` and
`CONCORD_TENOR_CONTENTFILTER` still work and select Tenor.

## What running one commits you to

- **It sees who talks to whom, and when.** It cannot read a message, a name, or a
  file — those are encrypted end to end and it holds no keys — but it necessarily
  learns which peers connect through it and at what times. Run one for people who
  are content for you to know that.
- **It uses very little.** Bandwidth is only what it relays, and it relays only
  for peers that cannot connect directly.
- **It is not a backup.** No history lives there. Its mailbox holds encrypted
  messages for offline devices, in memory only, for at most 14 days, and loses
  them on restart. If everyone's devices are lost, the conversation is gone; the
  node has nothing to restore from.
- **It going away is survivable.** Peers remember addresses they have reached
  before and re-dial them directly, so an outage degrades discovery rather than
  stopping the app.

## If it is not working

| Symptom | Likely cause |
|---|---|
| Peers never see each other, node looks healthy | UDP is blocked, or only TCP is forwarded. Open both on the same port. |
| A few devices connect over TCP and the rest are refused, more of them the more people use the node | The node is behind a proxy that hides the callers' addresses, so all of them share one address's 8 connections. Have the proxy write a PROXY v2 header and set `CONCORD_TCP_PROXY_PROTO=1`. |
| Nobody connects over TCP, UDP and the HTTPS door work, and the log says nothing | The front writes a PROXY header and the node does not read it: `CONCORD_TCP_PROXY_PROTO` is unset, or the build is older than it. |
| The log says `libp2p: REFUSING CLIENTS` | The rest of the line is the reason. `it came without a PROXY header`: `CONCORD_TCP_PROXY_PROTO=1` is set and the front does not write one; on fly.io the TCP 4001 service is declared without `handlers = ["proxy_proto"]`. `its caller holds as many as one may` or `opens them faster than one may`: one address is at its limit, and the number in the line says how often. `as many as this port takes are open or waiting`: the port is full; the line at the start says how many connections the machine holds (64 up to 1 GB of memory). |
| The address stopped working after a restart | No `CONCORD_RELAY_SEED`, so the identity — and the PeerID in the address — was regenerated. |
| The address stopped working after a rebuild | It was an `/ip4/…` address and the IP changed. Set `CONCORD_PUBLIC_HOST` and hand out the `/dns/…` form. |
| Works on the LAN, not across the internet | mDNS is doing the work locally. Set `CONCORD_DISABLE_MDNS=1` on a peer to test the real path. |
| A call between two people at home never connects | Both are behind home routers and nothing told them their external addresses. Set `CONCORD_STUN_PORT` and open that UDP port to the node; or each of them switches **No third-party call servers** off. |
| The relay's log says `turn: REFUSING CLIENTS` | Behind fly.io a connection reached the relay without the edge's PROXY header: the TCP 3478 service is declared without `handlers = ["proxy_proto"]`. Every client is refused while the node's self-check, which comes from loopback, passes. The staged probe from outside fails for the same reason. |
| Calls connect but nobody hears anything | A relay that is listed and does not carry. The node's self-check takes such a relay off `/turn` within ten minutes and says `turn: NOT LISTED` on stderr; `scripts/release-rendezvous.sh relay` tells you from outside. An older rendezvous with an ordinary TURN relay behind a proxy edge fails this way for good: update it. |
| Guest meeting links do nothing | The rendezvous address is an `/ip4/…` one, so there is no name to build the link from, or nothing terminates TLS on port 443 and forwards to `CONCORD_GUEST_PORT` (default 8080). |
| "Hide my IP on calls" says this rendezvous has no media relay | `CONCORD_TURN_SECRET` is unset; or `CONCORD_TURN_ADVERTISE` is not `1`; or the relay failed its self-check (stderr says `turn: NOT LISTED` and why); or the day's budget is spent; or peers cannot fetch relay credentials, which come from the guest gateway at `https://<name>/turn` and so need a `/dns/…` address and TLS in front, as for guest links. |
