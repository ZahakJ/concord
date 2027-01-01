# Direct messages without the metadata

A design, not a description: nothing in sections 3 to 6 is built. Section 1
describes Concord as it is today and says, for each figure, whether it was
measured, read from the code, or estimated.

The content of a direct message is already closed to everyone but the two
accounts in it ([DESIGN.md](DESIGN.md) §7, §8). What is not closed is everything
around the content: the two people's IP addresses, the fact that they talk, when,
and how much. DESIGN.md §6.3 and §13 list that as the cost of peer-to-peer and
name onion routing as future work. This document is that work for the 1:1 case.

The short version. A direct message stops travelling peer to peer. It becomes a
fixed-size sealed cell that the sender hands to a node the sender chose, which
passes it to a node the recipient chose, which hands it to the recipient. The
two people never connect to each other unless both ask to. When the two nodes
are different machines run by different people, neither knows both ends.
Streams (attachments, history, calls) follow the same two nodes through a
spliced pipe. Padding is part of the cell format; cover traffic is an option
with a stated price.

---

## Contents

1. [What leaks today](#1-what-leaks-today)
2. [Goals, in tiers](#2-goals-in-tiers)
3. [The design](#3-the-design)
4. [Defaults](#4-defaults)
5. [Slices](#5-slices)
6. [Formal models](#6-formal-models)
7. [What this does not do](#7-what-this-does-not-do)

---

## 1. What leaks today

A direct message is a two-account MLS group built with the guild machinery
(`internal/app/dm.go`, `internal/net/dm.go`). Its messages are published on
gossipsub topics, one for messages and one for typing per channel, plus a
control and a meta topic, each named by a hash of the group id
(`internal/domain/model.go`). The two devices connect to each other over libp2p,
directly when hole punching works and through a circuit when it does not
(DESIGN.md §5). A message for a device that is offline is sealed and left in a
mailbox at the rendezvous (DESIGN.md §6.2).

Three sizes were measured for this document, on the tree at `70ca4e98`, with
throwaway tests against `internal/crypto/mls` and `internal/mbxseal`:

| Quantity | Value |
|---|---|
| MLS ciphertext for an n-byte plaintext, two-member group | n + 145 bytes (n + 146 from n = 100) |
| Mailbox envelope, version 2 (ML-KEM-768 + X25519), for an n-byte payload | n + 1149 bytes |
| Sealing one 4 KiB envelope / opening it, one core of a desktop CPU (Ryzen 7 7800X3D) | 124 µs / 87 µs |

The first row is the one that matters here. There is no padding anywhere on the
path, so the length of a message on the wire is the length of what was typed
plus a constant. "ok" and a paragraph are distinguishable by anyone who can see
the ciphertext, to the byte.

### 1.1 The other person

The peer in a 1:1 learns, without doing anything unusual:

- **Your IP address.** From the connection itself when it is direct. libp2p's
  own measurements put hole punching at roughly 70 to 80 % success (DESIGN.md
  §5.2), so most pairs are direct. Every relayed connection is immediately a
  hole-punch candidate, and the punch works by each side telling the other the
  addresses the outside world sees for it.
- **Your addresses when no connection is direct.** Identify sends every
  connected peer the node's listen addresses, LAN addresses included. A peer who
  holds your account key holds your peer ID (DESIGN.md §3) and can ask the DHT
  for your current addresses at any time (`FindPeer` in `internal/net/dht.go`).
  The peer does not need the conversation to be open, or you to answer.
- **Where you are, roughly, and when that changes.** An IP address places a
  person in a city and with a provider, and tells home from office from mobile
  data. Collected over weeks it is a movement log.
- **When each of your devices is online.** From the connection coming and
  going, and from the delivery acknowledgement, which is always on and is sent
  within a short beat of a device storing a message
  (`internal/app/receipts.go`). Read
  receipts and typing are opt-in and stay so.
- **Which nodes relay for you**, from the circuit address.
- **In a call, your addresses again.** The page's ICE candidates name host and
  server-reflexive addresses, and media then flows between the two IPs (DESIGN.md
  §9.2). The member relay of §9.3 does not help: it is one of the two parties.

### 1.2 A hostile member of a guild you are in

Read from the code, and to be demonstrated by the first test in section 5:

- **Everything in 1.1 about your addresses.** A guild member is connected to
  you, or can look you up.
- **That you have a conversation with a particular person.** gossipsub announces
  a node's topic subscriptions to every pubsub peer it is connected to, and
  `internal/net/pubsub.go` sets no subscription or peer filter. A DM's topics
  are opaque hashes, but they are stable, and exactly two accounts subscribe to
  them. A member connected to both of you sees the same unexplained topic on
  both.
- **The timing and exact size of every message in it.** Having learned the
  topic name, that member can subscribe to it. gossipsub will then forward the
  conversation's ciphertext to them. They cannot open it. They do get, for each
  message, the moment it was sent, its length to the byte, and the peer ID that
  published it.

So is anyone who merely uses the same rendezvous. Discovery dials every node
that advertises under the shared key (DESIGN.md §4.5), up to the connection
manager's ceiling, so a stranger on the same node is usually a connected peer
too.

### 1.3 Relays

A node that carries a circuit, the rendezvous or a member's desktop, learns both
IP addresses, both peer IDs, when the two are connected, and the size and timing
of everything that crosses (DESIGN.md §5.3, §6.3). It cannot read any of it.

### 1.4 The rendezvous

Beyond what it sees as a relay:

- **Every user's IP address and peer ID**, because every user connects to it.
- **Who asks for whom.** As the only DHT server in a small deployment, it
  answers each `FindPeer`, so it sees account A ask for account B's address.
- **Who leaves mail for whom.** The mailbox envelope is sealed with an ephemeral
  key, but the deposit arrives on a Noise connection authenticated as the
  depositor's peer ID, and it names the recipient's box. The node also knows
  which peer ID owns each box, because registering and draining are
  authenticated the same way (`internal/mailbox/protocol.go`). For a 1:1 the
  depositor is the sender. The ephemeral key hides nothing from the node that
  the connection has not already told it.
- **Envelope sizes and times.** Sizes are exact, for the reason above.
- **When a phone was woken**, and through it, so does the push provider: a
  contentless wake per deposit, at most one per box per 30 seconds.
- **When a device is looked at, and when its mailbox is in use.** A device
  reads its box when it connects, each time somebody comes back to the screen
  or asks it to reconnect, and otherwise once a minute, or every three with the
  app off the screen. It reads every five seconds while messages come out of it
  and for three minutes after the last one, or for a minute after it left a
  direct message there for somebody it has no connection to
  (`internal/app/mailtalk.go`); a phone off the screen does not. So the pace of
  the reads tells the node when the app was left and come back to, that a
  deposit was a direct message and not a guild's and that no device of the other
  person was connected to this one, and whether an envelope it handed out held a
  message this device could read.

### 1.5 An internet provider, and an observer of the whole network

A provider on one person's line sees which IP addresses that person exchanges
packets with, how much, and when. Today that includes the other person's
address whenever the connection is direct, which is the ordinary case: the 1:1
is visible as a flow between two home connections. The provider also sees that
the traffic is libp2p (port 4001 or QUIC) unless the device is using the
HTTPS door on port 443 (`cmd/rendezvous/p2pws.go`), where it looks like a
WebSocket to a web host. A short exchange with the node every five seconds marks
a conversation that runs through the mailbox.

An observer who can watch many links needs no cryptography at all. Direct
connections give the pair away outright. Relayed ones are matched by timing and
size: a record of some odd length into the relay from one address, and a record
of the same length out of it to another a few milliseconds later.

### 1.6 Summary

| Observer | IP of each end | That A and B talk | When | How much |
|---|---|---|---|---|
| The other person | yes | n/a | yes, per device | yes |
| A hostile guild member, or a stranger on the same node | yes | yes, by shared topic | yes | yes, to the byte |
| A relay carrying the pair | yes | yes | yes | yes, to the byte |
| The rendezvous | yes | yes: lookups, deposits, circuits | yes | yes, to the byte |
| One end's provider | that end; the other when direct | when direct | yes | yes |
| An observer of many links | yes | yes | yes | yes |

Every cell of that table is a "yes" except content, which none of them can
read. The rest of this document is about turning the cells to "no", in an order
set by how much each costs.

---

## 2. Goals, in tiers

Each tier is stated as a property that can be tested, and each has a limit that
is stated with it.

**Tier 1. The other person never learns your IP address.**
No packet travels between the two people's addresses, no address of yours is
handed to them by any protocol, and nothing they can ask any node returns one,
unless both of you have switched on a direct connection with each other. This
covers messages, attachments, history, and calls. It is a property against the
peer, and against anyone who is only a peer: a guild member, a stranger on the
same node.

Limit: the node you connect through sees your address. It has to.

**Tier 2. No single node knows both ends.**
The node that sees the sender's address does not learn who the message is for.
The node that knows who it is for does not learn who sent it or from where.
Lookups and deposits stop naming both people to one machine.

Limit: two nodes that share what they see, or one operator running both, are
back to Tier 1. With one node in a deployment there is no Tier 2 at all, and the
app must say so rather than draw a second hop that is the same machine.

**Tier 3. Watching the traffic tells less.**
In three steps of rising cost:

- *3a. Size.* Every cell is one of three sizes. A message, an edit, a reaction,
  a receipt and a call invite are the same length on the wire.
- *3b. Reflex timing.* Nothing is sent automatically within a fixed interval of
  receiving something. Nodes forward on a tick, in shuffled order.
- *3c. Cover.* A device sends and receives cells at a constant rate whether or
  not anyone is typing.

Limit: 3a and 3b raise the cost of matching flows; they do not defeat an
observer who watches both nodes for days, because in a deployment of a few
dozen people there are few other flows to hide among. 3c is the only step that
holds against that observer, and section 3.9 gives what it costs a phone.

**Also.** The same design should leave the rendezvous unable to say who talks
to whom from deposits or lookups, and it should not make first contact or
offline delivery worse than they are.

**Not a goal.** Anonymity. The two people know each other's account keys, and
this design does not hide an account from the person it is talking to, or hide
that a device runs Concord from its own node or its own provider.

---

## 3. The design

### 3.1 Two nodes, each chosen by the person it serves

Every path in this design has the same shape:

```
   sender ──► entry node ──► home node ──► recipient
   A's IP     chosen by A    chosen by B   B's IP
              sees A         knows B's box
```

The **entry node** is one the sender picked: an address in the sender's own
rendezvous list, or a member relay the sender has explicitly vouched for. The
**home node** is where the recipient keeps a mailbox and a standing connection.
It is one of the recipient's own nodes.

One rule carries Tier 1: **a device opens connections only to nodes its own user
chose, and to peers in its direct set.** It never dials an address supplied by
the other person. That matters because the other person supplies their home
node. If the sender dialled it, a hostile recipient would run a node, name it as
home, and read the sender's address off the connection. The sender instead
gives the cell to its own entry node and lets that node make the connection.

When both people use the same node, entry and home are one machine. The wire
format is the same and the path has one node in it: Tier 1 holds, Tier 2 does
not. When they differ, Tier 2 holds with no further mechanism. A sender whose
list has a second node uses it as entry whenever the recipient's home is the
first.

### 3.2 The direct set

Each device keeps a set of peers it may connect to directly. It contains the
user's own linked devices, the nodes the user chose, and any contact for whom
*both* sides have switched on "Connect directly". Nobody else.

The switch is a signed record sent inside the conversation's MLS group:
`direct{peer, counter, on}`. A peer is in the set only while this device's
latest record for it says on and the peer's latest verified record says on.
Only then do the two exchange current addresses, in the group, and only then is
hole punching allowed between them. Switching it off closes the direct
connections and stops the address exchange. It cannot make the other person
forget an address they already saw, and the switch says that.

Enforcing the set is not one check, because today an address leaves the device
by many routes. Each has to be closed, and each gets its own assertion in the
test of section 5:

| Route | Change |
|---|---|
| Outbound dial to a peer's own address | A connection gater refuses any non-circuit dial to a peer outside the set |
| Inbound direct connection | Closed after the handshake names a peer outside the set |
| Addresses in identify, the DHT record, invite codes | The address factory advertises circuit addresses only. A pinned, forwarded port (DESIGN.md §5.2) is a host-wide choice to be dialable and is labelled as publishing the address |
| Hole punching | The hole-punch service's address filter returns nothing for a peer outside the set |
| Discovery | The loop stops dialling everyone under the rendezvous key; it dials nodes, and peers the user has a guild or a conversation with, through circuits |
| `FindPeer` for a contact | Not issued for a peer outside the set; nothing needs the answer |
| Remembered peers, addresses handed to a linked device | Kept and handed on only for peers in the set |
| Call candidates | The page gets relay-only ICE with the in-process relay as its one server, and the core drops any non-relay candidate from outgoing signalling for a peer outside the set |
| Attachment fetches | Through the blind circuit (3.6), never a direct stream |
| Link previews | The sender's device fetches a preview, which shows its address to the linked site (`internal/app/preview.go`). A URL that first arrived in a message from the other person is not fetched when it is quoted back |

Sharing a guild is a separate question, and section 4 answers it. The mechanism
is per peer either way: if someone is outside your direct set, they are outside
it in a guild too, and guild gossip between the two of you goes through a
circuit or through other members of the mesh.

### 3.3 The drop: how a message travels

Messages, edits, reactions, receipts, MLS commits and call signalling for a 1:1
all become **cells** on one lane. A DM's topics are no longer joined on
gossipsub, which removes the leak of 1.2 outright: there is no subscription to
see and no topic to join.

```
   A ──(Noise, /concord/fwd)──► E ──(/concord/drop)──► H ──(B's standing stream)──► B

   cell     = seal(H's forward key,  box ‖ token ‖ expiry ‖ envelope)
   envelope = seal(B's device mailbox key,  pad(MLS ciphertext))
```

- `seal` is the hybrid construction the mailbox already uses, ML-KEM-768 with
  X25519 and a fresh ephemeral key (`internal/mbxseal`, DESIGN.md §6.2). The
  envelope is today's version 2 envelope with padding added inside it.
- The sender pads so that the whole cell is exactly 4, 16 or 64 KiB. The
  smallest cell has room for about 1.6 KiB of message record after two seals
  and the MLS framing (4096 − 1149 − 1149 − 146, less a few dozen bytes of
  header), which is every ordinary text message. 64 KiB is the mailbox's
  existing envelope ceiling; anything larger is an attachment and goes by 3.6.
- **E** receives the cell on a connection authenticated as A. It learns A, the
  time, the cell size, and which node comes next. It cannot open the cell.
- **H** opens the outer seal. It learns the box, the time and the size, and
  that the cell came from E. It does not learn A. It checks the token, stores
  the envelope, and pushes it down B's standing stream if B is connected. It
  deletes on acknowledgement, as the mailbox does now.
- **B** opens the envelope and hands the MLS ciphertext to the group. Who sent
  it is established there and only there, by MLS and the author's signature.

One cell goes to each of the recipient's devices and to each of the sender's
other devices. Delivery to a device that is online and to one that is not is
the same operation; the offline mailbox stops being a separate path.

The forward key is derived from the node's seed and published in a **node
card**, signed by the node's libp2p identity. Cards travel in invite codes and
in the records below, and are pinned on first sight. A node whose key changes
is treated as a node that changed.

### 3.4 Deposits without a depositor

Today the mailbox rations deposits by the depositor's peer ID. Once the home
node no longer sees the depositor, something else has to tell a contact's cell
from a flood.

Each account keeps a **deposit token**: 32 random bytes with an epoch number,
given to accepted contacts inside each conversation's MLS group, and registered
at the home node as a hash. A cell carries the token inside the layer sealed to
the home node. The node stores a cell only if the token matches the current or
previous epoch. A cell with no valid token, and a cell for a box that does not
exist, get the same answer, so the lane is not an oracle for who is registered
where.

One token per account rather than one per contact, on purpose. A token per
contact would let the home node tell contacts apart and count each one's
messages, which is most of a social graph under pseudonyms. With one token the
node sees only "mail for this box". The price is that removing a contact means
rotating the token and telling everyone else, which is one cell per contact.
Blocking someone does exactly that.

The token is a bearer secret known to every contact. It does not authenticate a
sender; MLS does. It bounds who can spend the node's memory on your behalf.
The node keeps a ceiling per box and its existing byte budget across all
depositors, and overflow evicts oldest first within a box, since "the heaviest
depositor" can no longer be named.

Each account publishes, to its contacts and inside the group, a signed
**delivery record**: per device, the box, the mailbox key, the home nodes with
their cards, and the current token. It replaces looking a person up.

### 3.5 First contact

A message request has no token to offer. It goes to a separate **request lane**
at the home node: smallest cell only, a small number held per box, a tight
budget across the node, the same uniform answer.

The requester needs the recipient's home node and a key to seal to. Those come
from whatever introduced the two: an invite code, which already carries the
inviter's node list (DESIGN.md §4.7), a personal invite link
([PERSONAL-INVITES.md](PERSONAL-INVITES.md)), or the profile record of a guild
they share. For someone known only by fingerprint, a
home node will return the signed **request card** its user registered, fetched
through the requester's entry node and checked against the fingerprint. That
tells anyone who knows a fingerprint that the account uses that node. It is
less than the same person learns today from the DHT, which also returns
addresses, and a user can decline to register a card and be reachable by link
only.

DESIGN.md §13 promises that an unaccepted request discloses nothing about the
recipient: not a profile, not the mailbox key, not whether they are online. The
request key is separate from the mailbox key so that this stays true, and the
uniform answer keeps the last part.

### 3.6 The blind circuit: attachments, history, calls

Some traffic is a stream: a file, a history batch, the tunnel that carries a
call. For these the two nodes splice a pipe.

```
   A ──► E ══► H ◄── B        B holds a standing stream to H.
   A asks E to open a pipe to H, with a sealed request naming B's box
   and carrying the token and a one-use cookie from B's delivery record.
   H tells B. B answers on a new stream. E and H copy bytes.

   ╞══════ Noise XX between A and B, then yamux ══════╡
```

Over the pipe the two devices run the same Noise handshake and stream
multiplexer every libp2p connection uses, so the pipe authenticates both peer
IDs end to end and the existing stream protocols (sync, files, signalling, the
media tunnel) run on it unchanged. Neither node is an endpoint of that session.
Identify's address push and hole punching are off on a blind circuit.

**Why not chain libp2p's circuit relay.** For one node, circuit v2 is sound and
is reused as it stands: when entry and home are the same machine and the sender
chose it, a blind circuit is an ordinary circuit with the direct-set rules of
3.2 applied. It cannot be extended to two. go-libp2p's relay refuses both a
reservation and a connect that arrive over a relayed connection (checked in
v0.52, `p2p/protocol/circuitv2/relay`), and a relay will connect only to a peer
holding a reservation on that same relay. So the second hop is a small protocol
of Concord's own between nodes: one sealed open request, then a byte copy. It
is deliberately not a general onion layer. There are exactly two hops, each
chosen by the person next to it, and no path selection for an attacker to
steer.

A node forwards only to the drop and circuit protocols of another node that
completes a Noise handshake under the peer ID named, refuses private and
loopback next hops unless the operator allows them, and rations distinct next
hops per client. It is not a proxy to arbitrary addresses.

### 3.7 What existing relays can run

- **A rendezvous on the current build** gives Tier 1 for streams today, through
  plain circuits, once clients enforce 3.2. It cannot give the drop lane.
- **The rendezvous binary, updated**, gains three services beside the mailbox
  and relay it already runs: forward, drop, and the circuit splice. None needs
  a new port, a database, or anything from the host that the current services
  do not (see [RENDEZVOUS.md](RENDEZVOUS.md)). Forwarding needs outbound libp2p
  connections to other nodes, which every host allows. A client talking to a
  node without them falls back to the single-node path and labels it.
- **A member's desktop** that already relays for friends (DESIGN.md §5.5) can
  run forward and the splice for people who have vouched for it, under its
  existing member-only access list and small quotas. It is an entry node, not a
  home: a mailbox on a machine that sleeps is a poor mailbox. It is never the
  entry for a conversation with its own owner, since that would hand the owner
  the address the conversation is hiding.
- **The HTTPS door on port 443** carries the device-to-entry leg unchanged. It
  is the better door for this purpose: to the device's provider the traffic is
  a WebSocket to a web host.
- **The TURN service** is not needed by this design and stays as it is.

Tier 2 needs a second node run by someone else. A deployment has three ways to
get one: the two people already use different nodes; the build or the invite
names more than one; or a friend's desktop serves as entry. A single operator
running two nodes on two hosts protects against a seizure or breach of one host
and not against the operator. The app shows which case a conversation is in.

### 3.8 Phones

A phone holds one connection, to its node, as it does now. It never serves any
of the above. For a 1:1 it holds no connection to the other person and no
gossipsub mesh for the conversation's topics, so Tiers 1 and 2 should cost a
phone *less* radio time than today's arrangement. That is an expectation, not a
measurement; slice 2 measures it.

In the background a phone is woken by the same contentless push as today and
drains its box. The push provider keeps learning when each device was woken.
Nothing in this design changes that, and nothing in it can.

Data: a message costs one 4 KiB cell per device it goes to, where today it
costs a few hundred bytes of gossip. Three hundred messages a day across two
devices each way is about 2.3 MiB a day. The home node's store grows by the
same factor: a 64 MiB store holds some 16,000 of the smallest cells, against
about two and a half times as many of today's envelopes, so the per-node budget
has to rise or the backlog for long-absent devices has to lean harder on
history sync.

### 3.9 Tier 3, and what it costs

**3a, size.** Part of the cell format. No setting, no cost beyond the bytes
above.

**3b, reflex timing.** The delivery acknowledgement is the worst offender: it
leaves the recipient within a fixed beat of the message arriving, which gives
an observer a matched pair at both ends for every message. It is delayed by a
random interval, exponential with a mean of a few seconds and a ceiling, and
rides with the next real cell when there is one. Typing signals are off by
default already; in a 1:1 they become cells like any other and stay opt-in.
Each node releases cells on a tick (250 ms proposed) in shuffled order, so
arrival order at a node does not survive it.

**3c, cover.** A device sends one smallest cell to its entry node and receives
one from its home node every T seconds, real if one is waiting and a dummy
otherwise. Dummies are addressed to a box the home node discards, so the link
between the two nodes carries them too. A real message then waits T/2 on
average for its slot. The arithmetic for 4 KiB each way:

| T | Data per day | Data per month | Mean added delay |
|---|---|---|---|
| 5 s | 135 MiB | 4.0 GiB | 2.5 s |
| 10 s | 68 MiB | 2.0 GiB | 5 s |
| 30 s | 23 MiB | 0.7 GiB | 15 s |
| 60 s | 11 MiB | 0.3 GiB | 30 s |
| 300 s | 2.3 MiB | 68 MiB | 2.5 min |

The battery figures below are estimates from a simple model of a cellular
radio, not measurements: about 1 W while the radio is up, and about ten seconds
of that after each isolated burst before it drops to idle, against a 19 Wh
battery. Slice 7 replaces them with numbers from a real phone.

| T | Radio energy per day | Share of a 19 Wh battery |
|---|---|---|
| 10 s or less | the radio never idles: about 24 Wh | more than the battery |
| 30 s | about 8 Wh | about 40 % |
| 60 s | about 4 Wh | about 20 % |
| 300 s | about 0.8 Wh | about 4 % |

Two conclusions follow. Cover at a rate that keeps conversation usable (T of a
few seconds) is a desktop feature: on mains power and an unmetered line it
costs a few GiB a month and nothing else. And on a phone the operating system
decides before the battery does: neither mobile platform lets an app send on a
timer while it is in the background, so a phone can keep cover only while the
app is on screen, or on Android from a foreground service at the cost above. A
phone in a pocket has no cover, and its wake comes through the push provider.

### 3.10 Latency budgets

Targets, from the sender's tap to the recipient's screen, both online, on
ordinary links. Each slice has a gate that measures against them.

| Path | Median | 95th percentile |
|---|---|---|
| Message, one node | 150 ms | 500 ms |
| Message, two nodes | 300 ms | 800 ms |
| Message, two nodes with the 250 ms tick at each | 600 ms | 1.5 s |
| Message under cover | T/2 more | T more |
| Call invite, two nodes | 500 ms | 1 s |

For comparison, a direct connection today delivers in one network round trip.
The one-node figure is what any relayed pair already experiences.

### 3.11 Calls: a separate and weaker profile

A call cannot wait for a tick and cannot be padded into silence. It gets Tier 1
in full, Tier 2 where the two people's nodes differ, and a small part of Tier
3.

- **Path.** The media tunnel that already exists (`internal/mediarelay`,
  DESIGN.md §9.3) runs over the blind circuit. One endpoint's core serves the
  in-process relay; both pages are given relay-only ICE with that relay as the
  only server, so no host or reflexive candidate is gathered for a peer outside
  the direct set. The setting that forces this for the browser suite today
  (`internal/app/ice.go`) becomes the rule.
- **Delay.** DESIGN.md §9.3 measured the tunnel itself at about a millisecond
  on a clean path, and loss turning into delay because the stream retransmits:
  a 160 ms round trip at 1 % loss gave a 185 ms jitter buffer, 5 % gave over
  400 ms. Each node adds its own detour to that. The budget is 250 ms mouth to
  ear through one node and 400 ms through two; past that a conversation is
  work. A call whose measured round trip exceeds the budget says so and offers
  the direct switch, which both people must accept.
- **Bandwidth.** The caps that protect a small rendezvous stay: video held to
  300 kbit/s on a circuit through a rendezvous, voice first (DESIGN.md §9.3).
  A private call between two people on one small node is a voice call with
  modest video. That is a real loss against a direct call, and the reason the
  direct switch exists.
- **Tier 3 for calls.** Voice is sent at a constant bit rate with discontinuous
  transmission off, so the stream does not show who is speaking or when. At
  32 kbit/s that is about 14 MB an hour each way, spent whether or not anyone
  talks. Nothing hides that a call is happening, when it started, or how long
  it ran, from either node or from an observer of the links. Ringing travels as
  ordinary cells and is covered as far as messages are.

### 3.12 The performance cost, in one place

| What | Today | With this design |
|---|---|---|
| Message latency, pair that punches | one round trip | 150 to 300 ms median (3.10) |
| Message latency, pair that already relays | through one node | the same, or one node more |
| Bytes per text message | plaintext + a few hundred | 4 KiB per device |
| CPU per message | one MLS encrypt | plus two hybrid seals: about 0.25 ms on a desktop core (measured, section 1); a phone core is several times slower and is measured in slice 2 |
| CPU at a node per cell | none | one hybrid open: about 0.09 ms, so one core opens roughly ten thousand cells a second |
| Node bandwidth, 500 users at 200 messages a day, two devices each | only relayed pairs | about 0.8 GiB a day through each node, an average under 100 kbit/s |
| Attachments and history | direct at line speed when punched | through one or two nodes, bounded by their links and circuit counts |
| Calls | direct, or the member relay | 3.11 |
| Phone connections for a 1:1 | one per peer device, plus mesh upkeep | none beyond the node |
| Availability with the node down | remembered peers still connect (DESIGN.md §6.5) | a 1:1 outside the direct set waits for any node in the list, or a vouched member relay |

The last row is the cost that is not about speed. Today a 1:1 survives the
rendezvous dying. A private 1:1 does not survive every node dying, because the
alternative is to connect the two people, which is the thing being prevented.
The app queues, says it is waiting for a node, and never falls back to a direct
connection on its own. People who have switched direct on with each other keep
today's behaviour.

The heavy item is streams. A rendezvous allows 64 concurrent circuits now
(DESIGN.md §5.4), sized for a world where circuits are the exception. Slice 8
measures what private-by-default does to that number before any default
changes for guilds.

---

## 4. Defaults

| Piece | Default | Setting |
|---|---|---|
| Drop lane for 1:1 messages | on | none; it is the transport |
| Deposit token, uniform answers | on | none |
| Cell padding (3a) | on | none |
| No direct connection to a contact (Tier 1) | on | "Connect directly", per contact, takes effect when both have it on |
| Calls with a contact outside the direct set | relayed, relay-only ICE | the same per-contact switch |
| Two nodes (Tier 2) | used whenever the sender has an entry node that is not the recipient's home | "Only send through two nodes", off: a conversation with one node available still sends, and says one node can see both ends |
| Two nodes for calls when one would do | off | "Route calls through two nodes" |
| Acknowledgement delay, node tick (3b) | on | the tick is an operator setting on the node |
| Typing, read receipts | off, as now | as now |
| Constant-rate voice | on for relayed calls | none |
| Cover traffic (3c) | off | desktop: on or off, with T. Phone: while on screen only, off by default, with the cost shown |
| Guild members | unchanged for now: members of a guild connect as they do today | "Never connect directly", host-wide, off |

**Recommendation.** Ship Tier 1, the drop lane, the token and padding as the
only way a 1:1 works, with no switch to turn them off. They are what makes the
claim true, and each costs little: tens to hundreds of milliseconds and a few
MiB a day. Make Tier 2 automatic wherever two nodes exist and honest where they
do not, and arrange for the reference build to name two nodes run by different
people, because a tier most users cannot reach is not a default. Keep cover
opt-in and desktop-first; on a phone its price is a fifth of the battery for a
thirty-second delay, and most people should not be charged that without
asking.

**The one decision that is not obvious** is the last row. A 1:1 with someone
who shares a guild with you is only as private as the guild's connections: if
guild members connect directly, that person learns your address there. The
conversation header should say so in words ("Sam can see your IP address
because you share Book club"), and the strict switch closes it at once for
anyone who needs it. Making strict the default for everyone is the right end
state. It moves every guild's traffic onto nodes, so it should follow the
capacity measurement of slice 8 rather than precede it.

---

## 5. Slices

In build order. Each lands alone, with its tests, and each states the
measurement that gates it. Security-critical code in slices 1 to 5 gets the
usual hostile review before release.

**0. The leak tests, failing.** A three-party harness in `internal/net`,
built on the relay-only topology that already exists
(`internal/net/relayonly_test.go`): A, B and a node on three distinct loopback
addresses, plus a second node and a bystander C. B and C are instrumented to
record everything a hostile peer could: the remote address of every connection,
every address in identify and the peerstore, every DHT answer about A, every
gossipsub subscription and message, every signalling payload.
- `TestPeerNeverSeesIP`: A messages B, sends a file, and rings. The string form
  of A's address must appear in nothing B recorded, and a packet capture on
  B's address must contain no packet from or to A's.
- `TestBystanderLearnsNoPair`: C, connected to both, must not be able to name a
  topic both subscribe to, nor receive any frame of the conversation.
- `TestNodeSeesOneEnd`: with two nodes, the entry node's log of what it handled
  must not contain B's box or peer ID; the home node's must not contain A's
  address or peer ID.
Committed as expected failures with today's numbers recorded: how many of A's
addresses B collects, and by which routes. Each later slice turns assertions
green and may not turn one red.

**1. The direct set.** The table of 3.2, the `direct` record, the per-contact
switch. Tests: `TestPeerNeverSeesIP` passes for messages over a plain circuit
through one node; each row of the table has a unit test that fails with the
change reverted; a pair with the switch on both sides still punches; switching
off closes the connection within a second. Measured: message latency over the
circuit against direct, on the netem profiles DESIGN.md §9.3 used.

**2. The drop lane, one node.** Cells, padding, the token, the delivery record,
the standing stream, the request lane; DM topics leave gossipsub. Tests:
`TestBystanderLearnsNoPair` passes; every cell on the wire is exactly one of
three lengths for a corpus of message kinds; a deposit with a wrong token and a
deposit to a missing box return identical bytes in indistinguishable time; a
blocked contact's old token stops working after rotation; a node on the
previous build is detected and the conversation is labelled. Measured: tap to
screen, median and 95th, against 3.10; seal and open cost on a phone; a
phone's radio-on time over an hour of a scripted conversation, before and
after.

**3. Forwarding, two nodes.** Node cards, the forward service, entry selection.
Tests: `TestNodeSeesOneEnd` passes; a client refuses to dial a home node named
only by the other person, proved by a hostile B that names its own listener and
counts connections from A (must be zero); a node refuses a private next hop, an
unauthenticated one, and a client past its ration of next hops; a changed node
key is refused until the user accepts it. Measured: two-node latency; forward
throughput and CPU on the smallest rentable machine.

**4. Calls.** The tunnel over the circuit, relay-only ICE as the rule,
constant-rate voice, the candidate filter in the core. Tests:
`TestPeerNeverSeesIP` passes for a full call in the browser suite, including a
page modified to offer host candidates (the core must drop them); packet sizes
and spacing of a call with one side silent are statistically the same as with
both talking. Measured: mouth-to-ear delay and concealment through one node
and two, on the netem profiles, against 3.11.

**5. The blind circuit, two nodes.** The splice protocol, the cookie, the
end-to-end handshake. Tests: `TestPeerNeverSeesIP` passes for files and history
with entry and home distinct; a node that alters or replays an open request is
detected; neither node can complete the inner handshake as either peer; a
cookie works once. Measured: throughput for a 100 MiB file through one node and
two.

**6. Reflex timing.** Acknowledgement delay and the node tick. Test: over a
scripted conversation, the lag between a cell arriving at B and the next cell
leaving B is not distinguishable from the lag in a run where nothing arrived,
at a stated sample size and significance. Measured: the latency cost against
3.10.

**7. Cover.** The constant-rate loop on desktop, the on-screen option on
phones. Tests: a recorded hour of link traffic with a conversation in it and
one without are not separable by a classifier trained on size and timing; real
messages are never delayed past T. Measured, on a real phone on cellular and on
Wi-Fi: battery per hour and data per hour at T of 30, 60 and 300 seconds, to
replace the estimates of 3.9.

**8. Capacity, and the guild default.** Member relays running forward and the
splice; a load test of one node with every guild connection relayed. Measured:
circuits, bandwidth and memory against node size, and the number of members a
small node carries. The result decides whether "Never connect directly"
becomes the default.

**9. Models.** Section 6, started alongside slice 2 and required to pass
before slice 3 ships, since slice 3 is where the two-node claim is first made.

---

## 6. Formal models

No model of Concord's protocols is in the tree yet. The plan is three models
under `docs/formal/`, each run in CI, each with a sanity lemma that proves the
protocol can complete so that a property is never true only because nothing
can happen.

Two tools, because the properties are of two kinds. **Tamarin** for trace
properties of the stateful parts: secrecy, agreement, forward secrecy, recovery
after compromise. **ProVerif** for the routing, where the claims are
indistinguishability claims and its equivalence checking between two versions
of a process is the direct statement of them.

Neither tool sees time or volume. A symbolic model cannot say anything about
Tier 3, and cannot see an address leak in an implementation detail such as
identify. Those are covered by the tests of section 5 and by nothing here.

### 6.1 The DM handshake (Tamarin, `docs/formal/dm-handshake.spthy`)

Models first contact through to the first application message: request card or
invite, request cell, acceptance, key package, welcome, delivery records, with
the hybrid envelope as two KEMs that can be broken independently. Long-term
account keys, device mailbox keys and per-epoch state each have a reveal rule.

- `executable`: a run exists in which A requests, B accepts, and each receives
  a message from the other.
- `request_discloses_nothing`: before B's accept event, the adversary, who may
  be the requester, cannot derive B's device mailbox key, delivery record or
  deposit token.
- `welcome_secrecy`: the group's initial secret is not derivable unless a
  long-term key of A or B was revealed before the welcome was processed.
- `join_agreement_injective`: if B completes a join believing the group was
  created by A with id g and secret k, then A created exactly one group g for B
  with secret k.
- `no_unknown_key_share`: if A and B share a group secret, each names the
  other, and only the other, as its peer.
- `envelope_hybrid_secrecy`: an envelope's payload is secret if the recipient's
  X25519 key is unrevealed *or* its ML-KEM key is unrevealed.
- `envelope_no_silent_downgrade`: once a device's hybrid advert is pinned, no
  classical envelope attributed to it reaches the delivered state without the
  recorded-downgrade event; under `require_pq`, without the owner's release
  event.
- `message_forward_secrecy`: a message sent in epoch e stays secret if every
  key of both parties is revealed only after both have deleted epoch e's state.
- `post_compromise_recovery`: after a party's state is revealed and that party
  then commits an update the adversary did not author, messages in later epochs
  are secret.
- `delivery_record_authentic`: if A accepts a delivery record for B, then B
  signed it, and A accepts none with a lower counter afterwards.
- `token_rotation_excludes`: after B rotates the token and omits C, no cell
  that C creates afterwards reaches B's stored state.

### 6.2 The use of MLS in a 1:1 (Tamarin, `docs/formal/dm-mls.spthy`)

MLS itself is taken as a primitive with its published guarantees. What is
modelled is what Concord adds around it in a two-account group: who may commit,
linked devices, the author signature, and ordering on a lane that reorders.

- `executable`: both accounts, with two devices each, exchange messages across
  one device add and one device removal.
- `dm_stays_two`: no device accepts a commit that seats a credential of a third
  account in a 1:1 group.
- `device_add_authorised`: if a device accepts a commit adding device d for
  account X, then X's account key certified d.
- `author_binding`: if a device shows message m in channel c as authored by X,
  then a device of X signed m for c in that group.
- `no_replay`: no device accepts the same application message twice.
- `reorder_safe`: accepting messages in any order within an epoch yields the
  same accepted set.
- `removed_device_excluded`: after a device accepts the commit removing d, no
  message it sends in later epochs is derivable from d's state.
- `fork_no_cross_accept`: when two commits race and one branch loses
  (DESIGN.md §7.5), no device accepts an application message from the branch it
  did not take.
- `receipt_authentic`: an accepted delivery or read receipt for message m came
  from a device of the other account and names a message this account sent.

### 6.3 Routing (ProVerif, `docs/formal/dm-routing.pv`)

Addresses are modelled as private names bound to the channel between a device
and each party it connects to; connecting to a party is the only way that party
obtains the name. The adversary is, in turn, the other person, the entry node,
the home node, and a bystander, each with all of its own keys.

Reachability and correspondence queries:

- `peer_ip_secret`: with B dishonest and both nodes honest, the attacker cannot
  derive A's address, across the drop, a blind circuit and a call set-up.
- `direct_needs_both`: every event "A and B connected directly" is preceded by
  A's opt-in for B and B's opt-in for A.
- `direct_revocable`: after either records the switch off, no later direct
  connection event occurs for that pair.
- `dials_own_nodes_only`: every event "A opened a connection to X" has X in A's
  own node list or in A's direct set; in particular never a node named only in
  a record signed by the other person.
- `relay_content_secret`: with both nodes dishonest and colluding, the attacker
  cannot derive a message.
- `deposit_needs_token`: every "stored for box b" event at an honest home node
  is preceded by a cell created by a holder of b's token at the current or
  previous epoch.
- `deposit_injective`: each stored event corresponds to a distinct cell; a
  replayed cell is not stored twice.
- `circuit_agreement`: if A completes the inner handshake over a blind circuit
  believing the far end is B, then B completed it with A on the same cookie,
  even with both nodes dishonest.
- `cookie_single_use`: no cookie opens two circuits.

Equivalence queries, each a pair of processes the stated attacker must not tell
apart:

- `entry_cannot_tell_recipient`: dishonest entry node, honest home node. A
  sends to B in one process and to B′ in the other, both homed at the same
  node.
- `home_cannot_tell_sender`: dishonest home node, honest entry node. The cell
  for B comes from A in one process and from A′ in the other, both using the
  same entry node.
- `home_cannot_tell_contacts`: dishonest home node. Two cells for B come from
  the same contact in one process and from two different contacts in the
  other.
- `no_box_oracle`: the answer to a tokenless cell for a registered box and for
  an unregistered one.
- `bystander_cannot_tell_pair`: a bystander connected to A, B and B′ at the
  libp2p layer; A talks to B in one process and to B′ in the other.

The two-node equivalences are stated with exactly one node dishonest. With both
dishonest they fail, and the model should include that failing query, marked as
expected, so that the limit of Tier 2 is in the model and not only in prose.

---

## 7. What this does not do

- **It does not survive two colluding nodes, or one operator who runs both.**
- **It does not hide a conversation from an observer of both nodes** unless
  both people run cover, and then only for as long as they do.
- **It does not hide the pair from a single node** in a deployment that has
  only one.
- **It does not hide your address from your own node, or the fact that you use
  Concord from your provider.**
- **It does not keep the push provider from learning when a phone was woken.**
- **It does not make a call private against traffic analysis.** A relayed call
  hides the two addresses from each other and, with two nodes, from any one
  node. Its existence and duration are visible.
- **It does not cover guild channels.** Section 4 says what a shared guild
  costs a 1:1 until the strict switch is the default.
- **It does not hide you on a local network.** mDNS still announces a Concord
  peer ID to the LAN (DESIGN.md §4.6). Outside the direct set nothing is dialled
  from that announcement, but the announcement itself names the account to
  whoever shares the Wi-Fi, and it should become a setting tied to trusted
  networks.
- **It costs availability.** A private 1:1 needs a node. DESIGN.md §6.5 will
  need its list rewritten when this ships, and §6.3 and §13 their tables.
