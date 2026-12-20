# The call relay

A design, with slices 1 and 2 built and listed. It gives every call a relay that carries
media when the two networks defeat a direct path, starting with the case that
has none today: two phones.

It builds on docs/CALL-API.md (the call layer and its fallback order) and
docs/DESIGN.md §9.2 and §9.3 (why the rendezvous's relay is off on the
reference deployment, and the member relay). Slices 1 and 2 are on the branch
`call-relay`, built on the spike (`call-relay-spike`), and on `main` since
2026-12-15, when the reference rendezvous began to list the relay ("Listing"
below). "The build" says what was settled while building them.

## Ground rules

- Speed and security decide. A relay that is listed and carries nothing is
  worse than no relay, and no check may again stop short of carrying bytes.
- No third party. The relay is the rendezvous the device already uses, or a
  member's device. Nobody else's STUN or TURN is ever listed.
- The relay never holds a key. Media is DTLS-SRTP between the two devices;
  the relay forwards ciphertext.
- The relay learns as little as a relay can, and this page says exactly what
  that is.
- The object is a guild. A server is a machine.

## The problem

A call has three paths today, in the order of docs/CALL-API.md:

1. direct, with reflexive addresses from the rendezvous's own STUN responder;
2. the member relay, when a desktop is in the call;
3. the rendezvous's TURN relay, when the rendezvous runs one.

The reference rendezvous runs none. Its relay was switched off in July 2026
after a measurement: it authenticated, allocated, and delivered nothing
(docs/DESIGN.md §9.2). The member relay needs a desktop in the call. So a call
between two phones, on carrier networks that give every destination its own
mapping, has path 1 fail and no path 2 or 3. That is the call that failed on
2026-12-15. A guest meeting, and a call with the caller's IP hidden, are
relay-only by policy and have no relay at all.

## The finding

The July failure was not a property of the host. It was a property of how a
TURN server is ordinarily built.

A TURN server gives each client a UDP port on the host, the relayed transport
address, and tells the client the host's public address and that port. When
both ends of a call relay through the same server, each sends to the other's
relayed address, so the server sends a packet from one of its own ports to
its own public address and needs the network in front of it to bring that
packet back. A container behind a proxy edge does not get it back. The
allocation succeeds because allocating involves no such packet.

In a Concord call both ends always allocate on the same node, because each
asks the rendezvous it bootstraps through and the call layer lists nothing
else. The only packets a call needs the relay to move are from one allocation
on the node to another allocation on the same node. Those never need to leave
the process.

The member relay already works this way (`internal/mediarelay`). Its relayed
addresses are queues in memory, one address per allocation out of a range no
device can reach (192.0.2.0/24, then 198.18.0.0/15), and it binds no UDP
socket. It is what carries a call between a phone's webview and a desktop's
page today, so the two questions a new data plane would raise are already
answered in the tree: web engines accept relay candidates whose addresses are
not routable, and the pairing works relay-only.

So the design is one sentence: **put the member relay's in-memory switch
under the rendezvous's TURN listener.**

## The options

**(a) Bridge allocations in the process.** The finding above. The relay
needs one inbound port the host can deliver, and nothing else from the
network: no routable relay address, no port range, no hairpin. It runs on the
machine the project already pays for. Because the relay has no code path that
sends to an IP address, "no open relay" and "no pivot into the operator's
network" stop being filters that must be right and become things the program
cannot do.

What it cannot do, by the same construction: relay towards a peer that has
not itself allocated on the node. A conventional relay lets one side relay
while the other sends to the relayed address directly. That pairing saves no
hop here, since both packets cross the node either way, and Concord does not
need to interoperate with a peer that cannot allocate.

**(b) A separate relay host that owns its public address.** A small VPS,
about four or five dollars a month with more traffic included than Concord
will use. It would run a conventional relay with real relayed sockets. It
costs a second machine to patch, monitor and keep a certificate on, a second
secret to distribute, and one more thing that can be down; the owner would be
the one running it. It buys nothing (a) lacks except traffic that is prepaid
rather than metered and a region chosen for the relay alone. It was the right
answer in July only because the relay then depended on the host's network.
Kept as an exit, with the conditions under "What only the owner can decide".

**(c) Any member's device as the relay.** Two different things hide in
this option.

*A device that is in the call serves its own call.* This is the member relay
with the rule "a phone never serves" lifted. Nobody new learns anything, since
the relay is one of the two parties. The cost is the relay's work on a phone
for the length of its own call, which is small beside encoding the call (to
be measured, slice 6). But when two phones cannot reach each other directly
their cores usually cannot either, and the tunnel between them rides a
circuit through the rendezvous: the same machine and the same bytes as (a),
with a reliable stream nested inside another, so loss becomes delay
(docs/DESIGN.md §9.3 has the table). It is a worse path than (a) to the same
place. Its value is that it exists whenever the two cores can talk at all,
with no relay deployed anywhere: a self-hosted rendezvous without a relay
still gets its phone calls through.

*A device that is not in the call relays for two members who are.* A member
then learns who is calling whom, when and for how long, and the caller's
address unless the tunnel rides a circuit. On a phone it is not acceptable:
a phone not in a call would be woken to carry someone else's on its battery
and its data plan, and a backgrounded app is not a dependable relay. On a
desktop it is acceptable as a choice its owner makes, off by default, which is
the "stage 2" of docs/DESIGN.md §9.3. It is how a guild keeps the rendezvous
out of its media entirely, and it fixes nothing that is broken today.

**(d) The combination chosen.**

| | What | When |
|---|---|---|
| (a) | The rendezvous relays between two allocations in memory | Now: slices 1 to 5 |
| (c), first form | A phone in the call serves its own call | Slice 6, where the rendezvous lists no relay |
| (c), second form | A desktop relays for other members' calls, opt-in | Later, on demand |
| (b) | A separate host | Not now; an exit with stated conditions |

## What was measured

All on 2026-12-15. Against the live rendezvous only by reading, as any client
on the internet can.

**The live node** (from one home connection on the west coast; the machine is
in `iad`):

| Question | Answer |
|---|---|
| `GET /turn` | 200, one entry: the STUN responder. No relay. |
| STUN Binding on UDP 3478, 12 requests | 12 answered; round trip 92 / 96 / 134 ms (min / median / max) |
| TCP connect to 3478, 5349 and an unused port | Accepted in about 37 ms, then reset at the first byte |

Two things follow. UDP reaches the machine and comes back from it, so the
legs between a client and the relay are not what failed in July. And the edge
accepts a TCP connection on every port whether or not a service is behind it,
so "the port is open" proves nothing about a relay there; the same goes for
any check that stops before data flows.

The round trip is the relay's price in delay. A packet between two devices
near that connection would travel to the machine and back: about 96 ms one
way in place of a few. That is inside what a conversation tolerates (under
150 ms is not noticed), and it is the reason the direct path stays first.

**The spike, on loopback** (branch `call-relay-spike`):

- Two allocations on one node exchange 50 of 50 voice-sized datagrams each
  way, byte for byte, while the process's UDP socket count does not change.
- The built rendezvous binary and two relay-only peer connections in headless
  Chromium: connected through the relay in 117 ms, 200 of 200 datagrams
  echoed. The only candidates either side ever saw were the relay's own
  192.0.2.x addresses.
- A permission towards loopback, a private address, the link-local metadata
  address, shared address space, a public address, or an address in the
  relay's range that is nobody's allocation: all refused.
- A third client that opens a permission towards someone's allocation and
  sends to it: nothing arrives, because an allocation hears only addresses it
  has itself opened a permission to.
- An allocation sending at several times its ceiling is held to it.
- July, rebuilt: a relay that authenticates, allocates and then drops. The
  probe reports both allocations good, no datagram carried, and fails.

**Cost of relaying** (same branch, `TestRelayCost`; one desktop core, TURN
over TCP on loopback, the two clients' work counted in with the relay's):

| Load | CPU per datagram | Per call |
|---|---|---|
| Voice, 50 packets/s of 160 bytes each way | 37 µs | 0.4 % of a core |
| Voice and capped video, 85 packets/s of 700 bytes each way | 49 µs | 0.8 % of a core |

Sixty allocations held at once cost 7.7 MB of heap, clients included.

## Capacity on the reference machine

The machine is a shared-cpu-1x with 256 MB. A shared vCPU there is promised
5 ms of every 80 ms, 6.25 % of a core, and may run above that against a
balance that holds at most 500 seconds of a full core.

Take the figures above as the relay's cost on that machine. They include the
clients' half of the work, which the machine will not do, and that surplus is
the allowance for its slower core; it is an assumption until slice 1 measures
it there.

- **CPU.** A voice call is 100 datagrams a second, 0.4 % of a core. If the
  relay had the whole sustained quota that would be about 17 voice calls at
  once, or 7 with video at the cap. The node's other work (libp2p, the DHT,
  the mailbox, circuits) takes a share nobody has measured. Plan on **8 voice
  calls at once, sustained**, with the balance covering peaks.
- **Memory.** Under 0.2 MB per allocation at rest. The worst case is every
  allocation's queue full, which happens only when a client stops reading:
  256 datagrams of up to 2 KiB, 0.5 MB each. Slice 2 cuts the queue to 64
  datagrams (over a second of voice), which bounds 64 allocations at 8 MB.
- **Bandwidth.** The spike's ceilings: 512 kbit/s per allocation each way
  (voice and low-bitrate video, the figure a call already takes on a circuit
  through the rendezvous), 8 Mbit/s for the node, 64 allocations. At 700-byte
  packets 8 Mbit/s is about 1,400 datagrams a second, 7 % of a core: the
  bandwidth ceiling and the CPU quota meet at roughly the same place, by
  choice.
- **Money.** The machine and its address are already paid for. Outbound
  traffic is metered at the host's listed 0.02 USD per GB for this region. A
  voice call sends about 60 kbit/s each way, so the relay puts out about 54 MB
  an hour for it: a tenth of a cent. A call at the video cap is 460 MB an
  hour, under a cent. The relay saturated at its 8 Mbit/s ceiling for a whole
  month would be 2.6 TB, about 52 USD, which is why slice 1 carries a daily
  byte budget (below) and not only a rate.

One relay is one process. Two machines behind one address would each hold
half of a call's allocations and carry nothing between them, so the
deployment stays at one machine, and scaling out needs a way to pin both ends
of a call to one machine first. Nothing in this design needs it.

## The design

### Data plane

`cmd/rendezvous/turn.go` keeps pion's TURN server and its listener. The relay
address generator that bound a UDP port per allocation is replaced by the
switch of `internal/mediarelay`, exported for a host that is not a call
member's desktop. Each allocation gets an address of its own and a queue. A
packet is delivered into the queue of the allocation it is addressed to, or
dropped: over the sender's rate, over the node's rate, addressed to anything
that is not a live allocation, or larger than 2 KiB. Nothing is queued to
smooth a burst; a relay that queued would add the queue to every packet's
delay.

The rendezvous relay draws its addresses from 198.18.0.0/15 only (from
198.18.0.1), never from 192.0.2.0/24. The member relay uses the latter
(192.0.2.1 to .254, wrapping within it), a device may hold candidates from
both, and an address must never be live on a relay it was not issued by.

Removed with the old generator: the search for a routable relay address, the
refusal to start without one, the filter on private peer addresses and
`CONCORD_TURN_ALLOW_PRIVATE`. A relay on a laptop, behind a NAT, or behind a
proxy edge now behaves exactly as one on a host with a public address.

### How a client reaches it

In the order a call prefers them. All three land on the same switch, so two
ends that arrive differently still pair.

1. **TURN over UDP**, port 3478, the same socket as the STUN responder:
   Binding requests go to the existing responder under its existing budget,
   everything else to the relay. This is the path for the case that started
   this work. A phone on a carrier network can send UDP to a public address;
   what it cannot do is receive from an address it has not sent to. And only
   UDP keeps a lost packet from delaying the ones behind it. (Slice 3.)
2. **TURN over TCP**, port 3478, for networks that drop UDP. This is what the
   spike builds, because it is what the code already had. (Slice 1.)
3. **Through the rendezvous's 443 door**, for networks that pass only HTTPS.
   The core already holds a libp2p connection to the rendezvous through that
   door when nothing else passes. TURN's bytes ride a stream on it, exactly
   as they ride a stream to a member's desktop today: the phone-side pipe of
   `internal/mediarelay` is reused as it is, and the rendezvous serves the
   stream into the same switch. No new port, no certificate to manage, and
   the client is a Noise-authenticated peer ID, so quotas are per device.
   (Slice 5.)

A browser guest has no core and so no third path. A guest on a network that
passes only 443 needs TURN over TLS on port 443 of an address that is not the
gateway's, which is a second address on the host. Deferred until a guest is
seen to need it.

### Which relay a call uses

Both ends must allocate on the same node. With the one built-in rendezvous
that is automatic. In general it is a rule of the call layer (slice 4): the
offer names the gateway whose relay the offerer allocated on, and the
answerer uses it only if that gateway is one of its own rendezvous. A device
is never made to contact a host because a peer named it.

The order of docs/CALL-API.md changes in one respect. That page ranks the
member relay above the rendezvous's. That is right when the member relay
rides a direct connection between the two cores: no third machine, no cap.
It is wrong when the member relay rides a circuit, because the circuit goes
through the rendezvous anyway, as a reliable stream inside another. So:

1. direct;
2. the member relay, when the cores are connected directly;
3. the rendezvous relay: UDP, then TCP, then the 443 door;
4. the member relay over a circuit, when the rendezvous lists no relay.

The core applies this by which ICE servers it lists for a peer connection,
not by hoping candidate priorities fall the right way.

On paths 3 and 4 the call holds video to 300 kbit/s and a screen share to 540
lines at 15 fps, as it does on a circuit today. The relay's 512 kbit/s
ceiling is the backstop, not the control.

### Abuse controls

**No open relay, and no pivot.** By construction: there is no socket to send
from and no code that takes a destination address from a client and sends to
it. The test that holds this counts the process's UDP sockets while a call is
relayed and asks for permissions towards every class of real address. The
request-forgery guard is therefore not a list of address ranges that must be
kept complete.

**Credentials.** Today a credential is the expiry time and an HMAC over it,
good for an hour, handed to anyone who asks `/turn`, at most one every ten
seconds per address after a burst of twenty. Slice 2 changes three things.

- *Scope: one room.* The offerer draws a random 128-bit room token per peer
  connection and sends it in the offer. Each end asks `/turn?room=<token>`,
  and the credential is an HMAC over the expiry and the token. The relay
  admits a permission only between allocations of the same room and holds a
  room to four allocations (two ends, and the overlap of an ICE restart). The
  token is random per connection and per call, so it tells the node nothing
  it could tie to a guild, a channel or a previous call. A leaked credential
  opens one room that its two rightful ends are already in, and a client can
  no longer learn how many allocations are live by asking for permissions.
- *Lifetime: begin within five minutes.* The first Allocate must come within
  five minutes of minting. A connection that began in time keeps refreshing
  for as long as it stays up, to a ceiling of twelve hours. Today's rule
  checks the expiry on every refresh, so a relayed call ends when its hour
  does.
- *The member path.* Through the 443 door the credential is minted on the
  stream for the peer ID that asked and refused from any other, as the member
  relay does now.

`/turn` stays open to callers with no account, because a guest has none. Open
is bounded: per address, per room, per allocation, per node, per day.

**Bandwidth and connections.** All by dropping or refusing, never by queueing.

| Limit | Value | Slice |
|---|---|---|
| Per allocation, each way | 512 kbit/s | 1 |
| The whole relay | 8 Mbit/s | 1 |
| Allocations | 64 | 1 |
| Datagrams per allocation | 500 a second | review |
| Bytes written to clients per day, after which the relay refuses new allocations and leaves `/turn` | 10 GB (operator's setting) | 1, review |
| Allocations per room | 4 | 2 |
| Connections and allocations per client address (a /64 for IPv6) | 8 and 4 | 2 |
| New allocations per client address | 16, then one every 2 s | review |
| Connections in all | 256 | review |
| What one connection is read at | 768 kbit/s, by holding the sender back | review |
| A connection that has not authenticated | cut at 5 s | 2 |
| A connection nothing has crossed | cut at 30 s | 2 |
| Answers on a connection that has authenticated | 10 a second, burst 60, then cut | review |
| Unauthenticated answers per source over UDP | 2 a second, burst 20 | 3 |

The per-address limits need the client's address. Over UDP the host delivers
it. Over TCP the socket's peer is the host's proxy, so the service is declared
with the PROXY protocol and the relay reads the header, trusting it only on
that host, as `cmd/rendezvous/clientip.go` already trusts the edge's HTTP header only there.

The UDP limit is the amplification guard: the answer to an unauthenticated
Allocate is larger than the request, so a forged source gets the same budget
a forged Binding request gets today.

The daily budget is the money guard. Ten gigabytes is about 180 hours of
voice in a day and at most 6 USD a month if someone managed to spend all of
it every day.

### What the relay operator learns

| | Direct call | Relayed through the rendezvous |
|---|---|---|
| The other party learns your address | Yes | No: it sees only the relay's unroutable address for you |
| The operator learns your address | It has it already: you are connected to it | The same |
| The operator learns that these two addresses are in a call | No (unless a circuit carries your cores) | Yes |
| When, how long, how many bytes | No | Yes |
| Voice or video, and the rhythm of packets | No | Yes |
| What is said or shown | No | No |
| Which guild, channel or account | No | No. The room token is random per call. Through the 443 door it sees the two peer IDs, which it sees on that connection anyway |

"Hide my IP" therefore means: hidden from the people in the call. It does not
mean hidden from the relay, and the app must keep saying so in those words.
Someone who will not show a call's existence to the reference rendezvous has
two answers, both theirs to choose: run their own rendezvous, which is one
binary and after this work relays on any host; or, later, a desktop of their
own guild as the relay.

One leak deserves a line of its own. A voice codec at a variable bitrate
makes packet sizes follow the speech, and sizes are visible to whoever
carries the packets. For a call with the IP hidden the call layer asks the
codec for a constant bitrate and no silence suppression (slice 4). It costs a
few kbit/s and removes the one thing a relay could learn about content.

### So that July cannot happen again

July's relay passed three checks: it was listed, it authenticated, it
allocated. It was never asked to carry a byte. Five layers ask. The first
four exist on the spike branch (the self-check there runs at start only); the
fifth is slices 1 and 4.

1. **The cause is gone.** The path that failed, a packet from the relay to
   its own public address, does not exist.
2. **The node proves itself before it lists itself.** At start, and every ten
   minutes after, the node takes two allocations through its own listener and
   sends datagrams between them. Until that passes, and whenever it fails,
   `/turn` does not list the relay.
3. **A new relay is staged, not advertised.** A node with the relay on lists
   it only when `CONCORD_TURN_ADVERTISE=1`. Before that it answers only
   `/turn?staged=1`, which no app sends. The operator deploys with the relay
   unlisted, runs the probe from outside through the real edge, and only then
   advertises it.
4. **The release guard carries bytes.** `relayprobe` asks a gateway for its
   call servers the way the app does, takes two allocations on every relay
   listed, and sends a second of voice-sized datagrams each way. It passes
   only if they arrive unchanged. `scripts/release-rendezvous.sh relay` runs
   it; `publish-release.sh` requires it of any relay the built-in rendezvous
   lists, with no flag to waive it; `relay --staged` is the gate for step 3.
   A rendezvous that lists no relay passes this check, since whether a
   release may go out with no relay at all is the existing `ice` check's
   question.
5. **Watching, after.** The same probe runs hourly against the live node from
   outside it and reports a failure where the maintainers will see it. In the
   app, a relay-only call whose selected pair carries nothing for five
   seconds says that the relay did not carry it; it does not sit silent. The
   call log's path share shows what the relay carries in practice.

Proving it on the host before advertising, in order. None of this has been
done; the relay is not deployed.

1. Restore the TCP 3478 service in `infra/rendezvous/fly.rendezvous.toml`, set the secret,
   leave `CONCORD_TURN_ADVERTISE` unset, deploy. The log must say the relay
   carries bytes and is not listed. `GET /turn` must be unchanged.
2. `scripts/release-rendezvous.sh relay --staged` from two outside networks,
   one of them a phone's carrier network. Then every ten minutes for a day:
   every run passes.
3. Read the machine's CPU and memory with eight probe pairs held open for ten
   minutes, and correct the capacity section above. One client address holds
   sixteen allocations, so this is `relayprobe --staged --hold 10m --pairs 8
   https://<host>` from one network (it was two pairs from four networks while
   an address held four).
4. Two phones on two carrier networks, a development build that asks for the
   staged relay: audio both ways, counted as RTP packets on both ends, for
   ten minutes; then the same with one phone on a network that drops UDP.
5. Slice 2 merged and reviewed. Then `CONCORD_TURN_ADVERTISE=1`, the probe
   again without `--staged`, and the next release picks the relay up through
   the guard.

## The build

Branch `call-relay`: the spike, then slices 1 and 2. What was decided while
building them, where this page left it open or said otherwise:

- **pion/turn 4.1.3, not 4.1.4.** 4.1.4's only change is a move to
  pion/transport/v4, which the pion/ice in the tree (through pion/webrtc)
  cannot build against. 4.1.3 has the allocation callbacks and the quota
  handler (both from 4.1.0) and the fix for stale nonces in ChannelBind. No
  advisory names pion/turn v4; the one against pion/stun v3 (GHSA-34rh-wp3j-6cxc,
  a panic on a malformed XOR-MAPPED-ADDRESS, fixed in 3.1.5) is already met by
  the tree's 3.1.7.
- **The credential.** The username is `<begin-by>:<room>`, the password the
  HMAC over it, as before. `auth` accepts it on every request until twelve
  hours after issue; the quota handler, asked only on Allocate, refuses it
  after five minutes. So a refresh, a permission or a channel bind keeps
  working for a call that began in time, and nothing new begins with a stale
  credential. The relay also ends each allocation at its credential's
  ceiling.
- **The room in the switch.** The quota handler reserves a place in the room
  and under the client's address, and the allocation-created callback binds
  the new allocation to it. A permission is granted only from the asker's own
  bound allocation to another bound allocation of the same room; a packet is
  delivered only between two of one room. An allocation with no reservation
  is closed.
- **Credentials with no room** (open question 2): `/turn` without `room=`
  mints one in a room of its own making (`u` and 64 random bits), counted
  apart, two allocations at most. All such allocations pair with each other,
  since today's two ends each ask on their own, and never with a scoped room.
  They come out of a second budget per address, sixteen (ten until the
  meeting fixes below) and then one every thirty seconds; past it `/turn`
  still answers, leaves the relay out and says `"relay":"busy"`, so a guest
  page does not take a withheld relay for a node without one and join
  directly.
- **The budget's edge.** At the daily budget the relay takes no new
  allocation and leaves `/turn` (staged or not). Calls already up may go on
  to a tenth over it; then the switch carries nothing until midnight UTC. So
  a month costs at most 1.1 times the budget a day, and a call is not cut the
  moment the budget is reached. (What the budget counts changed in the
  review, below.)
- **The PROXY header** is version 2, read only behind fly (as
  `cmd/rendezvous/clientip.go` trusts the edge's HTTP header). There, a
  connection without one is refused unless it comes from the node itself
  (loopback: the self-check). Off fly no header is read; one sent by a client
  is the start of a malformed stream.
- **Answers to a client that has not authenticated** come out of a budget per
  address, twenty and then two a second, over TCP already: past it the
  connection is cut. Over UDP (slice 3) the same budget is the amplification
  guard.
- **The guest page** fetches `/turn` again when the guest joins the call, so
  a guest who waits on the page longer than five minutes still begins in time.
- **The development switch** is `CONCORD_DEV_STAGED_RELAY=1` in a core's
  environment, or `make android-core DEV_STAGED_RELAY=1` for a phone: it asks
  `/turn?staged=1`. `publish-release.sh` refuses to run with
  `DEV_STAGED_RELAY` set. The browser suite's rendezvous runs its relay
  staged, and `voice-rendezvous-relay` uses the switch.
- **Watching** (layer 5, its outside half): `.github/workflows/relay-watch.yml`
  runs the release probe hourly against the built-in rendezvous. The in-app
  half (a silent relay-only call says so) is slice 4.
- **The load probe**: `relayprobe --hold D --pairs N` holds N pairs at once,
  each in a room of its own, carrying voice for D (proving step 3).

### The review

The security review of slices 1 and 2 (2026-12-15) read the relay as an
anonymous host on the internet would meet it. What it changed:

- **The budget counts what is written.** It counted the payload of delivered
  datagrams. The operator is billed for what the node sends: a datagram's
  framing and packet headers as well, and every answer to a request. A stream
  of one-byte datagrams was billed to the budget at one byte each and sent as
  up to eighty, and answers were not counted at all, so "at most 1.1 times the
  budget" was not true of the bill. Every write to a client is now spent from
  the budget, with 40 bytes for its packet headers, and at the hard stop the
  relay writes nothing.
- **Answers after authentication have a budget too.** A credential is free to
  anyone, and the answer to a bare twenty-byte request is several times its size.
  A connection that had authenticated once could ask without limit. It now has
  ten answers a second after sixty, and is cut past that.
- **Connections have a ceiling, and reading has a pace.** Limits per address
  do not bound someone with a routed IPv6 prefix, and each connection costs
  memory from the accept on a machine with 256 MB. The relay holds 256; at the
  ceiling the oldest connection that has not authenticated makes way. A
  connection is read at 768 kbit/s at most, by reading more slowly, so one
  client cannot make the node parse at the speed of its link. An allocation is
  held to 500 datagrams a second as well as to its bytes.
- **The address pool cannot be walked round.** pion takes a relayed address
  and discards it for every Allocate that carries EVEN-PORT, before the quota
  is asked. Each one moved the pool forward, so one client could wrap its
  131,071 addresses in seconds and then be given the address a call's peer had
  just left, towards which the other end still held a permission: among
  credentials with no room, which all pair, that is a stranger receiving the
  tail of someone's (encrypted) call and able to send into it. The pool now
  moves forward only when an allocation is bound to its room, and one address
  begins thirty-two allocations (sixteen until the meeting fixes below) and
  then one every two seconds.
- **A missing PROXY handler is said.** Behind the edge a connection without
  the header is refused. If the service is declared without the handler that
  is every client, while the self-check from loopback passes: July's shape.
  The outside probe catches it; the node now also says so in its log.
- **A staged phone build cannot be published by its name.** The publish
  script refused to run with `DEV_STAGED_RELAY` set, and took an APK built
  beforehand without asking how. A staged build's APK now has another name.

What it leaves, stated:

- **The relay can be filled.** Four client addresses holding sixteen
  allocations each are all sixty-four; eight holding thirty-two authenticated
  connections each are every connection. (Before the meeting fixes below it
  took sixteen and thirty-two addresses.) A relay open to guests has only
  addresses to count by. The quotas per peer ID of slice 5 are the answer for
  members; for now a full relay fails its self-check and leaves `/turn`.
- **The budget can be spent.** A few addresses relaying to themselves at the
  ceiling spend ten gigabytes in under three hours, and the relay is then gone
  until midnight UTC. The cost to the operator is bounded; the availability is
  not.
- **Credentials with no room see each other.** Any holder of one can learn,
  by asking for permissions, which relayed addresses among the unscoped are
  live, and so roughly how many such calls are up. Not who. This ends when the
  call layer sends room tokens (slice 4).
- **A room is four allocations, whoever takes them.** A web engine may take
  one allocation per local network and address family. When the call layer
  sends room tokens (slice 4), one end with two networks and two families
  could take all four and leave its peer none; the cap wants to be per end,
  or eight.
- **The self-check does not go through the edge.** It proves the data plane.
  Whether the port is delivered from outside is the staged probe's question
  and the hourly watch's, as before.

### Listing

Two people on networks with address-and-port-dependent mapping (Khwarizmi's
call log of 2026-12-15: both ends had server-reflexive addresses from the
rendezvous's STUN responder, and none of 166 candidate pairs connected)
cannot be connected by anything but a relay. So the relay was listed
(`CONCORD_TURN_ADVERTISE=1`) before slice 4, with today's app asking `/turn`
with no room. What slice 4 adds was sorted into what listing needs and what
can follow, by asking who gets a credential once it is listed and what bounds
them.

Anyone who can reach the gateway gets one, as before: `/turn` is open because
a guest has no account, and it always handed out credentials to the relay
that was then off. Listing changes no rule of the relay's; it changes only
that the app uses it. What bounds a stranger is what bounded one staged:
the per-address budgets for credentials, connections, allocations and new
allocations, the ceilings per allocation and for the node, and the daily
budget, which bounds the bill. None of slice 4 adds a bound on a stranger;
the room token is drawn by the offerer, so anyone can draw one.

- **Room tokens from the call layer: can follow.** Without them every
  allocation of today's app is unscoped, and the unscoped see each other: a
  holder can learn, by asking for permissions, which relayed addresses among
  them are live, and so about how many relayed calls are up. Not who, and not
  into a call: an allocation accepts a packet only from an address its own
  client has given a permission, which an end gives only to its peer's
  candidates, and the pool no longer walks round (the review). What crosses
  is DTLS-SRTP either way.
- **A cap per end within a room: can follow.** It matters only once rooms
  are shared by two ends; an unscoped credential is one end's.
- **Fresh credentials: needed, and done.** A credential must begin an
  allocation within five minutes. The app asked once, at call start, and
  gave every connection of the call those servers. Someone who joins a
  channel where another has sat for five minutes, or a connection restarted
  later in a call, gathered with a credential the relay refuses, and on the
  networks the relay is for that is a call that never connects. Now the app
  asks again every three minutes while a call is up, gives every connection
  the new servers for its next gathering, and an ICE restart that finds them
  older than four minutes asks first (frontend/src/lib/voice.js,
  ICE_REFRESH_MS; frontend/src/lib/icefresh.test.mjs).

  What one unscoped credential allocates stays two. Raising it to four, so
  that a call's connections could share one between refreshes, was tried and
  undone: a web engine allocates once per local network, and the browser
  suite's two ends on one address saw the first take all four of the
  address's allocations and leave the second none. The sharing itself is
  gone since (see "Meetings" below): every connection gathers with a
  credential of its own.
- **A silent relayed call said in the app: can follow.** It is diagnosis. The
  outside half, the hourly probe, is in place, and the call log already
  records each call's path.

The limits that listing leaves are those of "The review": the relay can be
filled and the budget spent by a few addresses, which costs availability and
not money. Until 2026-12-20 a call's connections also shared one
credential of two allocations between refreshes, so in a group call an end's
second relayed connection could find it spent; "Meetings" below is what
that cost and how it was ended.

### Meetings (2026-12-20)

An instant meeting makes its host's every connection relay-only, so the
limit above was hit by the first meeting with three people in it. In the
owner's meeting of 2026-12-20 the host's call log shows the connections to
guests gathering one relayed candidate or none, completing their gathering
after forty seconds, and never checking a pair; a guest page sat at "waiting
for the host" with the host's tile present, and a member was heard only after
a refresh happened to hand out a new credential. The host's desktop has five
local networks (a wired link and container bridges), so its engine asks five
times per connection; a guest's browser on the same machine shared the
address.

Three things were wrong, each enough on its own. The app gave every
connection one credential, good for two allocations, so the third connection
of a call had none. One address held four allocations and eight connections
and began sixteen allocations at once, where a host with four connections on
five networks opens twenty connections and asks twenty times. And the guest
page fetched its servers once per join, kept an earlier join's spent
credential when the fetch failed, and never gathered again, so a guest that
was refused stayed refused.

The app now keeps one unused set of servers in hand: a new connection, and
every ICE restart, takes it and another is asked for at once
(frontend/src/lib/voice.js, `_takeIce`; icefresh.test.mjs). An answer that
lost the relay is not taken over one that had it. The relay's per-address
ceilings are sixteen allocations, thirty-two connections, thirty-two
allocation starts and forty unauthenticated answers in a burst, and sixteen
unscoped credentials (`TestMeetingHostAndGuestBehindOneAddress` is the
meeting above: four host connections and a guest, five networks each, one
address; the old ceilings gave the third connection nothing). What one
credential allocates stays two, and the node's ceilings are unchanged, so
what a stranger can hold of the node grows from a sixteenth to a quarter
per address: availability, not money, as above. The guest page starts each
join with fresh servers, and a connection that has not come up ten seconds
after the host's offer, that gathered no relayed candidate, or that failed
asks for fresh servers and restarts ICE, at a walking pace for as long as
the guest stays, saying plainly after the second try that the call is not
connecting and what to check.

### The spike

Branch `call-relay-spike`, one commit on top of `main`. It is slice 1 without
the separate address range, the periodic self-check and the daily budget.

- `internal/mediarelay`: the switch exported (`NewSwitch`), with its ceilings
  as arguments.
- `cmd/rendezvous/turn.go`: the switch under the TCP listener; the routable
  address search and the private-peer filter removed; staged listing; the
  self-check at start.
- `internal/relayprobe`, `cmd/relayprobe`: the probe.
- `scripts/release-rendezvous.sh relay [--staged]`, called from
  `publish-release.sh`; the script's test covers it with a stub probe.
- Tests in `cmd/rendezvous`: the ones listed under "What was measured".

It proved that two allocations on one node exchange media with no relayed
socket, through the real binary and a real web engine, and that the probe
fails a relay built to fail as July's did. It did not prove anything about
the host: whether the edge delivers TCP 3478 to the machine as it does 4001
is step 1 above.

## Slices

Each is a mergeable unit with its own tests. Security review on 1, 2, 3
and 5.

**1. The data plane, the probe, the staging.** The spike, finished: the
separate address range, the self-check repeated every ten minutes, the daily
byte budget, `docs/RENDEZVOUS.md`, the manual and docs/DESIGN.md §9.2 brought
up to date, the commented block in `infra/rendezvous/fly.rendezvous.toml` restored with its
new reasoning. A development switch makes a core ask for the staged relay.
Then steps 1 to 4 of the proving order.
Tests: those of the spike; the self-check unlists a relay whose switch is
closed under it and lists it again; the budget refuses allocations past it
and `/turn` drops the relay; a browser spec `voice-rendezvous-relay`: two
browsers, relay-only, RTP counted both ways.

**2. Abuse controls.** Room-scoped credentials and the room rule in the
switch; begin-within-five-minutes; limits per client address with the PROXY
header; connection limits and timeouts; the shorter queue. The room rule
needs to know which client an allocation belongs to. The TURN library in the
tree (4.0.2) does not say; 4.1 has the allocation callbacks that do, so this
slice carries that upgrade (to 4.1.3: see "The build").
Tests: a credential for one room cannot open a permission into another; a
fifth allocation in a room is refused; a credential first used after five
minutes is refused and one in use at six minutes still refreshes; a ninth
connection from one address is refused while another address connects; a
forged PROXY header from anywhere but the edge is ignored; a fuzz of the
header parser; a client that never reads cannot grow the node's memory; an
hour of relayed call survives the credential's expiry.

**3. UDP.** The listener beside the STUN responder, the budget on
unauthenticated answers, the probe on a UDP URL, and steps 2 to 4 of the
proving order again for it.
Tests: the spike's tests over UDP; a flood of unauthenticated Allocates from
one source gets twenty answers; the netem table of docs/DESIGN.md §9.3
(none; 80 ms and 1 %; 80 ms and 5 %) for TCP against UDP, which is the
measurement that justifies the slice.

**4. The call layer's side.** In the core of docs/CALL-API.md, for both
engines: the relay named in the offer and the own-rendezvous rule; the order
above; `path: "rendezvous-relay"`; the video and screen caps on a relayed
path; fresh credentials at an ICE restart; a silent relay-only call reported;
constant bitrate with the IP hidden.
Tests, in network namespaces: two cores behind address-and-port-dependent
NATs connect through the rendezvous relay and not otherwise; UDP blocked:
through TCP; a member relay on a direct connection is preferred to the
rendezvous relay, one on a circuit is not; a peer that names a gateway the
device does not use gets no relay from it; with `hideIP` no candidate but the
relay's ever leaves the device, and the call is refused with `no-relay` when
the rendezvous lists none.

**5. The 443 door.** The rendezvous serves the relay stream protocol into the
same switch; credentials per peer ID; quotas per peer ID.
Tests: 443 only (every outbound port dropped but TCP 443): two phones' cores
connect a call; one end by UDP and the other through the door pair; a peer
ID over its quota is refused while another is served.

**6. A phone serves its own call.** The member relay's server on a phone,
only while it is in a call, only when the rendezvous lists no relay.
Tests: two phone builds, a rendezvous with no relay, UDP blocked: the call
connects; CPU and battery per call hour on a real phone, against the same
call direct. The gate: no more than two points of battery per hour over the
direct call.

**Later, on evidence.** TURN over TLS on a second address for guests behind
443-only networks. A desktop relaying for other members' calls. A separate
relay host.

## What only the owner can decide

Decided by the owner on 2026-12-15: the daily budget is 10 GB; the region stays
`iad`; video through the relay is capped at 512 kbit/s, voice first; a separate
host is not wanted; and an ordinary guild call may fall back to the rendezvous
relay without asking. The proposals as they were put:

1. **The daily budget.** Ten gigabytes a day is proposed: at most about
   6 USD a month if it were spent in full every day, and cents in ordinary
   use.
2. **The region.** The relay is where the rendezvous is. From the west coast
   that is 96 ms one way for a relayed call. Moving the machine west would
   cut it to a fraction for callers there and raise it for callers in the
   east and in Europe. One machine, so one choice.
3. **Video through the relay.** Proposed: capped at the circuit's figure,
   voice first. Uncapped video means a larger machine or the separate host.
4. **A separate host.** Not proposed. The conditions that would change that:
   relayed traffic above 200 GB a month for two months running; the UDP legs
   through the host's edge measured worse than a direct UDP path by more than
   the netem table tolerates; or a region for the relay that the rendezvous
   cannot be in.
5. **That an ordinary guild call may fall back to the rendezvous relay
   without asking.** docs/CALL-API.md already says so. It is restated because
   it is the point where the operator of the rendezvous starts learning which
   two addresses are in a call. Proposed: yes; a call that connects is worth
   more than that, and the same node already carries the circuit between the
   same two devices' cores.

## Open questions

1. **One socket or two for STUN and the UDP relay.** One keeps the standard
   port, which more networks pass. Two keeps the responder's code untouched.
   Proposed: one, with the split in front of both.
2. **The room token and today's page.** Until slice 4 the page asks `/turn`
   with no room. Slice 2 keeps an unscoped credential working, under a
   smaller rate and its own count of two, until the call layer sends tokens;
   then it goes.
3. **Group calls.** A mesh of n people is n(n-1)/2 peer connections, and
   each relayed one is two allocations. Sixty-four allocations is one room of
   eight with every pair relayed. That is a limit worth having: a room that
   size wants a forwarding unit, not a relay.
