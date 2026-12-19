# Unlisted nodes: discovery by contacts, without the global listing

A design for the gate in `IDEAS.md`, now built (`internal/net/unlisted.go`,
`internal/app/unlisted.go`). Revised once after a blind critique.
That critique found a blocker: a stranger running a DHT server could be
dialled by the node's own lookups. It also found that the first draft
understated the lookup leak, and that its numbers were wrong at scale.
Sections 3, 5 and 6 carry the fixes.

## 1. Problem

Every node with a rendezvous configured announces itself under one guessable
key and dials everyone else who did (`DESIGN.md` §4.5; `internal/net/dht.go`,
`advertiseLoop` and `discoverLoop`). That is how members of a guild find each
other, and §4.5 states its price: anyone who computes the key and asks the
rendezvous gets the peer ID and addresses of every node on it, LAN addresses
included through identify, and every node dials them back.

Some nodes have no use for the listing and every reason to avoid it:

- **Headless bots and agents** (`concord --bot`, `concord agent`). They talk
  to the guilds they were invited to. The listing tells strangers that a
  machine at this address runs a bot, and makes every Concord node on the
  rendezvous dial it.
- **Lite clients built on the headless core** (`STABLE-API.md`) that make a
  fresh identity per conversation. Their whole point is that two of their
  conversations cannot be linked, but the listing lets anyone count the
  identities behind one address.
- **A person who wants their address known only to people they share a guild
  with**, which is what most people assume already holds.

Today the only opt-out is no rendezvous at all. That also gives up circuit
relays, hole punching and the mailbox, so a node behind NAT can then reach
nobody outside its LAN.

## 2. Prior art

- **Tor onion services** publish descriptors under a blinded key that only
  someone who knows the service address can compute. The directory can't list
  services. The lesson: look up what you already know; don't list what exists.
- **I2P hidden mode** keeps a router out of the network database. Its contacts
  still reach it through tunnels. The lesson: leaving the directory doesn't
  have to mean leaving the network.
- **Briar** has no directory at all. Contacts are added in person or by link,
  and each device reaches only its contacts. The lesson: contact-only
  discovery is a whole design, not a degraded mode. Briar's price is that
  first contact is out of band, which an invite code already is here.
- **libp2p's rendezvous protocol** namespaces registrations, but anyone can
  query a namespace by name. Renaming the key moves the listing; it doesn't
  remove it. That rules out the "configurable namespace string" version of
  this idea (section 6).

## 3. The design

A node may run **unlisted**: `Unlisted` in the profile's saved net config,
which any core user can set, and `CONCORD_UNLISTED=1` in the headless
binary's environment. Nothing changes for a node that does not set it.

An unlisted node:

1. **Never calls `Provide` on the rendezvous key.** Nobody can find it by
   asking for the listing.
2. **Runs the DHT as a client that talks to its rendezvous only.** It uses
   `dht.ModeClient`, not `ModeAuto`. A `QueryFilter` and a
   `RoutingTableFilter` admit only the configured bootstrap peer IDs, so no
   lookup, self-lookup or routing-table refresh ever dials a stranger who
   joined the DHT as a server. The query filter exempts the lookup's
   target, so `FindPeer` still dials the contact it finds.
3. **Still uses the rendezvous for everything else:** AutoRelay reservations
   and the `/p2p-circuit` address, hole punching (DCUtR), the mailbox, and
   the guest and booking gateways.
4. **Reaches listed contacts through the listing, without being in it.** On
   the usual discover pace it calls `FindProviders`, but dials only results
   whose peer ID is one of its contacts: a proven peer (item 6), one of its
   own devices, or a recorded contact. A listed contact is found this way
   without any per-contact signal to the rendezvous.
5. **Looks up by peer ID only what the listing cannot find.** That means its
   own linked devices, the peers of its direct messages, and, per guild, the
   members it can't reach otherwise. It stops for a guild once 4 of that
   guild's peers are connected, because gossip needs a mesh, not a full
   clique. The lookup uses `FindPeer`, which linked devices and calls already
   use (`devices.go`, `signal.go`). The rendezvous serves it for any peer
   connected to it, and an unlisted peer is connected because it holds a
   reservation there.
6. **Looks up only peer IDs that have proved themselves.** A device
   certificate is signed by the account but not by the device, so a member
   could certify somebody else's key and make the node dial a stranger. The
   lookup set is therefore limited to two sources:
   - its own devices, whose certificates its own account signed;
   - peers whose hello, over a Noise-authenticated connection, presented a
     credential bound to that connection's peer ID (`credentialBoundToPeer`).
   That second record is kept in the profile's settings, capped at 512, and
   is readable on disk like `peers.json` (`DESIGN.md` §13).
   An inviter qualifies the moment the joiner's first connection to it
   completes its hello. At most the 4 most recently seen devices per account
   are looked up. The sets are rebuilt at most every 30 seconds, since
   building one reads every guild's roster.
7. **Paces and backs off.** Lookups go in priority order: own devices, then
   direct-message peers, then recently seen peers, then the rest. A round
   resolves at most 8, every 30 seconds, and obeys the background and
   metered floors of `pace()`. Backoff is per peer and keyed on a failed
   *connect*, not a failed lookup, because the rendezvous keeps a departed
   peer's addresses for a while. It doubles up to 10 minutes and resets on
   a network change. A contact who comes back while in backoff is not
   stranded: it looks this node up, or dials it, from its own side.
   Two paths look up on demand, outside these rounds, and only inside the
   lookup set: reaching a peer for a call, which for anyone outside the set
   dials only the addresses already known, and the device keeper, which
   looks up this account's own missing devices on its own beat of 2 s
   rising to 30 s. Discovery never looks a provider up by id: a provider
   record without addresses is dialled from the peerstore or skipped.
8. **Has no public DHT and, by default, no mDNS.** A `FindPeer` sent to
   public servers would tell strangers whom it seeks. Saving both settings
   is refused, and if both arrive anyway (the environment variable over a
   saved public-DHT choice), unlisted wins and the public DHT stays off.
   mDNS would announce the node to the LAN, so unlisted turns it off unless
   `unlistedLAN` is set in the net config.
9. **Keeps the rest of the ladder:** remembered peers, and invite codes that
   carry the inviter's addresses, including its circuit address. Remembered
   peers are dialled at their saved addresses but, unlike on a listed node,
   not looked up by peer id when those addresses fail: that lookup would
   reach outside the lookup set of point 6 and the pacing of point 7.

The net layer takes a plain `func() []peer.ID` for the lookup set and knows
nothing of guilds or messages. The app builds the set. Normal nodes need no
change: an unlisted contact dials them, and everything above the connection
(gossip, sync, presence, calls) is unchanged.

## 4. Fit

- **Self-contained:** no new service, no new wire format. It is a switch over
  code paths that exist.
- **Relay as fallback:** unchanged. Hole punching still replaces the circuit.
- **Rendezvous untrusted and mortal:** an unlisted node depends on it more.
  The listing was its route to strangers, but the lookup is its route to
  contacts. When the rendezvous dies, remembered peers and mDNS still work,
  exactly as for a listed node (§6.5).
- **Logic in the core:** a field in `net.Config` and the lookup loop in
  `internal/net`. The app hands the net layer its contacts' peer IDs.

## 5. Threat model

**Default nodes: unchanged.** The flag is off unless set, and nothing a
listed node sends, stores or accepts changes. One fact about them belongs in
`DESIGN.md` §13 anyway. Today a listed node's DHT queries can reach any
stranger who joins the rendezvous's DHT as a server, and that stranger
learns its addresses.

For an unlisted node:

| Who | Learns today (listed) | Learns when unlisted |
|---|---|---|
| Anyone who asks the rendezvous | its peer ID and addresses; that it runs Concord | nothing without its peer ID; given the peer ID, its addresses (as today) |
| A stranger running a DHT server on the rendezvous | its addresses, when its queries reach them | nothing: queries go to the rendezvous only |
| Other nodes on the rendezvous | its addresses, and they dial it | nothing |
| Its contacts | its addresses (when connected) | the same |
| The rendezvous | its IP, peer ID, reservation, relayed pairs, mailbox tags | the same, **plus the peer IDs it looks up**: its own devices, its direct-message peers, and a few members per guild it can't reach through the listing |
| A network observer | Concord traffic to the rendezvous and peers | the same |

The new leak is the lookups. A contact who stays offline is looked up again
after each backoff, so over time the rendezvous sees the node's direct
message peers and a sample of each guild's unlisted members. It can cluster
those into partial membership. This is a real change to what an *unlisted*
node's rendezvous can learn, and `DESIGN.md` §6.3 and §6.4 are amended to say
so for unlisted nodes. A node that wants none of it stays listed. The
blinded lookup keys in alternative 5 would close it.

A rendezvous adopted from an invite code becomes one of the node's bootstrap
peers at its next launch, and so one of the DHT servers that sees its
lookups. That is the same trust the node already gives any rendezvous it
uses.

**Abuse.** An unlisted node can't be turned into a dialler of strangers. It
looks up only peer IDs that proved their own key to it, and its own
devices, with at most 4 devices per account. Load on the
rendezvous is bounded at 8 lookups per 30 seconds per node, less on
battery and metered links, plus the on-demand lookups of point 7: proven
peers being called, and the account's own devices.

**What it doesn't do.** It hides no address from a contact, the relay or the
rendezvous. It doesn't make one person's two unlisted identities unlinkable
by IP to someone who already knows both peer IDs. It isn't onion routing.

## 6. Numbers

- A listed node runs one `FindProviders` every 15 s and one `Provide` every
  3 h, and dials every provider: O(nodes on the rendezvous).
- An unlisted node runs the same `FindProviders` and no `Provide`, and dials
  only its contacts among the results. On top of that it runs at most 8
  `FindPeer` per 30 s, only for contacts the listing doesn't find, plus
  one per call to a proven peer it is not connected to and one per missing
  own device per device-keeper beat.
- Wait for a returning unlisted contact, when L such peers are offline in
  its lookup set: about ⌈L/8⌉ rounds of 30 s, after priority. The guild
  stop rule keeps L small: 4 per guild plus own devices and direct-message
  peers.
  - L = 10: one or two rounds, up to 60 s.
  - L = 100: 13 rounds, up to 6.5 minutes. A direct-message peer still goes
    first, in the first round.
  - L = 1,000 would be 63 minutes. It doesn't arise, because the stop rule
    and the per-account cap hold L near 4 × guilds + devices + direct
    messages.
- A listed contact who restarts is found by the next `FindProviders`
  within 15 s, as today.
- An invite redemption is immediate either way, because it dials the code's
  addresses.
- A `FindPeer` against a one-server DHT is one round trip. The integration
  test measures it.

## 7. Alternatives

1. **Don't build.** The listing stays the price of a rendezvous, and nodes
   that want out lose NAT traversal. Lost: the cost lands on exactly the
   nodes (bots, per-conversation identities) that gain nothing from the
   listing.
2. **A configurable namespace string.** Lost: the key is still guessable by
   anyone who knows the string. One application's nodes would enumerate
   each other, which moves the leak rather than removing it.
3. **A secret namespace per guild**, provided under a key derived from the
   MLS group secret. Lost for now: every epoch change re-provides under a
   new key, a node in many guilds provides many records, and the rendezvous
   still learns who shares a guild, from co-located records. Contact lookup
   gets the same reach with less machinery. Worth revisiting if lookups
   prove slow.
4. **Discover-only without lookups.** `FindProviders` alone, no `FindPeer`.
   Lost: two unlisted nodes could never find each other again after a
   restart, which is the case the lite clients need.
5. **Blinded lookup keys** (the onion-service scheme from section 2). Each
   pair of contacts derives a per-day key, and each side provides its
   address record under it. That closes the lookup leak in section 5. Lost
   for now as the larger build. It is the next step if that leak matters
   in practice.
6. **Make unlisted the default.** Out of scope. Discovery between friends
   who haven't connected since they changed networks would then rest on
   lookups alone. That change should follow measurement of this mode, not
   precede it.

## 8. Build slices

1. `net.Config.Unlisted` and `net.Config.Contacts func() []peer.ID`:
   no `Provide`, `ModeClient` with bootstrap-only filters, discover dials
   contacts only, refused together with `PublicBootstrap`, mDNS off by
   default. Unit tests.
2. The lookup loop, with priority, cap, connect-keyed backoff and resets.
   Tests with a fake finder and a fake clock.
3. `app.Config.Unlisted`, the saved net-config field, `CONCORD_UNLISTED`
   in `cmd/concord`, `GetUnlisted`/`SetUnlisted`, the proven-peer record, the
   lookup and allow sets (4 per account, guild stop rule, 30-second cache),
   the help text, and `DESIGN.md` §6.3, §6.4 and §13.
4. An integration test, skipped with `-short`: a rendezvous, two unlisted
   nodes in one DM, a listed stranger and a hostile stranger running a DHT
   server. The unlisted pair connects, chats, restarts and reconnects by
   lookup. Neither stranger ever holds a connection from either unlisted
   node, or finds them in `FindProviders`.
