# Concord: how it works

Concord is a peer-to-peer group chat, voice and video application: a Go core
with a Svelte front end, shipped as one binary. There is no company, no account
database, and no server that stores your messages. Every guild ("server") is a
cryptographic group, every message is end-to-end encrypted, and the one piece of
infrastructure it can use is untrusted by construction.

This document is the design paper. It explains what peer-to-peer means for each
job a server normally does, defines every term the first time it appears, and
describes each mechanism precisely enough that you could argue with it. It is
written to be read straight through without opening the source; a [map of the
code](#14-map-of-the-code) is at the end for when you want to. For the short,
plain-language account of what data exists and who can read it, see
[PRIVACY.md](PRIVACY.md).

---

## Table of contents

1. [The problem, and the thesis](#1-the-problem-and-the-thesis)
2. [Client–server, peer-to-peer, and three hard problems](#2-clientserver-peer-to-peer-and-three-hard-problems)
3. [Identity: a keypair is an account](#3-identity-a-keypair-is-an-account)
4. [Discovery: what a distributed hash table is, and how Concord finds people](#4-discovery-what-a-distributed-hash-table-is-and-how-concord-finds-people)
5. [Reachability: NAT, hole punching, and relays](#5-reachability-nat-hole-punching-and-relays)
6. [The rendezvous node](#6-the-rendezvous-node)
7. [Group encryption: MLS, epochs, and membership with no arbiter](#7-group-encryption-mls-epochs-and-membership-with-no-arbiter)
8. [The life of a message](#8-the-life-of-a-message)
9. [Voice and video](#9-voice-and-video)
10. [Guests: joining with no account](#10-guests-joining-with-no-account)
11. [Storage, history, and catching up](#11-storage-history-and-catching-up)
12. [Assets: why nothing is fetched at runtime](#12-assets-why-nothing-is-fetched-at-runtime)
13. [Threat model: what Concord defends against](#13-threat-model-what-concord-defends-against)
14. [Map of the code](#14-map-of-the-code)

---

## 1. The problem, and the thesis

Centralized chat platforms have a structural property that no privacy policy can
fix: the operator sits between every message you send and every friend who reads
it. The operator authenticates you, stores your history, relays your voice, and,
with the best intentions in the world, *can* read, mine, moderate, lose, leak, or
be compelled to hand over all of it. Transport encryption (TLS) does not change
this: the server terminates TLS, so the plaintext exists on the operator's
machines by design. Availability, privacy, history and membership are promises
the operator makes to you, not guarantees you hold.

Concord's thesis, in one sentence:

> If the participants do the work a server would otherwise do, then nobody has
> to be trusted. The price is that a room can only be as big as its members'
> own bandwidth.

Everything below is either a mechanism that discharges some server's job onto
the participants, or a statement of what that costs.

### Self-contained, not minimal

Concord ships stories, a soundboard, a meme editor, polls, events, calendars,
more than twenty themes and a game collection for your profile. It is not a
minimal application. It is a self-contained one: one binary, no external
services, no runtime fetches by default, no account database. Features are built
to hold that line rather than trimmed to avoid testing it. The soundboard's
sounds are compiled in too: short Opus files rendered from physical models by
a script in the repository, played from the app's own bundle. Emoji
and typefaces are compiled in rather than requested from a CDN. Story
backgrounds are drawn presets, not stock images pulled down on demand.

Where a feature genuinely cannot be built without reaching a third party, the
line holds by making the reach opt-in rather than by dropping the feature or
quietly taking it: link cards fetch nothing until you have said yes, YouTube
embeds and game box art ship off, and §12 explains each. That "by default" is load-bearing, and the moment it
stops being true of something, this document is wrong rather than aspirational.

### What Concord does not have

- **No account database.** Your identity is a keypair on your device. There is
  nothing to sign up for, no email, no phone number, no username table, and
  nothing to breach.
- **No message store.** History lives on the devices of the people in the
  conversation and nowhere else.
- **No trusted server.** There is one optional piece of infrastructure (§6). It
  is cryptographically incapable of reading what it carries, and the system is
  designed to survive its loss.
- **No runtime fetches.** No fonts, no emoji images, no analytics, no crash
  reporting, no update ping to anything except the release repository you can
  see. A request to a font host on every launch would reveal your IP and the
  moment you opened the app (§12).
- **No second thing to install.** Whatever ships has to work on a fresh machine
  with nothing else present, a rule that got written down only after an
  optional, off-by-default helper which shelled out to a separately installed
  program was built and removed twice.

### The trade

Concord targets friend groups and communities, not million-user servers. Text
scales fine; a full mesh of live audio connections does not scale to stadiums,
and does not need to. That single trade is what buys everything else, and it is
stated up front rather than discovered later.

---

## 2. Client–server, peer-to-peer, and three hard problems

### The client–server model

In a centralized system nobody talks to anybody. Everybody talks to the
middleman:

```
        alice ──────┐                  ┌────── carol
                    ▼                  ▼
               ┌─────────────────────────────┐
               │       COMPANY SERVER        │
               │  • authenticates everyone   │
               │  • stores every message     │
               │  • relays every voice call  │
               │  • sees EVERYTHING          │
               └─────────────────────────────┘
                    ▲                  ▲
        bob ────────┘                  └────── dave
```

This is not a lazy design. It is a *convenient* one, because the server answers
four questions for free: where is bob (he has a session with me), can I reach
him (he dialled me, so yes), is this really bob (I authenticated him), and who
should get this message (I keep the member list). Remove the server and all four
questions come back, unanswered.

### The peer-to-peer model

In a peer-to-peer system the participants *are* the system. Each person runs a
node; nodes connect directly to each other:

```
        alice ◄════════════════► carol
          ▲  ╲                 ╱  ▲
          ║   ╲               ╱   ║        every line is a direct,
          ║    ╲             ╱    ║        Noise-encrypted connection
          ║     ╲           ╱     ║        between two peers
          ▼      ╲         ╱      ▼
         bob ◄════╲═══════╱═══► dave
```

### The three hard problems

| Problem | Why it is hard without a server | Answered in |
|---|---|---|
| **Discovery**: how does Alice learn Bob's current address? | Home connections have no stable, publicly listed address, and there is no directory to look him up in. | §4 |
| **Reachability**: having his address, how does she get a packet to him? | Home routers drop unsolicited inbound traffic by default. Both ends are behind one. | §5 |
| **Trust**: with nobody vouching, how does she know it is Bob? | Anyone can claim any name. Anyone can offer any key. | §3, §7 |

A fourth follows from the third: with no server-side gatekeeper, encryption is
not a feature you switch on but the only mechanism that decides who can read
what. Which means Alice must be able to encrypt to *a group whose membership
changes*, correctly, with nobody to arbitrate. That is §7.

Discovery and reachability are frequently confused, so here is the blunt form:
discovery is finding out where someone is; reachability is being able to send
them a packet once you know. They are solved by different mechanisms, they fail
independently, and each has its own set of fallbacks. §4 and §5 are separate
chapters for that reason.

### Why the difficulty is worth it

Because solving these problems among the participants means nobody else has to
be trusted. Privacy stops being a policy the operator promises and becomes a
property of the mathematics. Client–server is mailing every letter through one
post office that photocopies each page "for safety". Peer-to-peer is handing
your friend a sealed, tamper-evident envelope that only they can open, with no
post office in the picture.

---

## 3. Identity: a keypair is an account

### A keypair as an account

On first run Concord generates 32 random bytes, a **seed**, and derives an
**Ed25519 keypair** from it. Ed25519 is a digital-signature scheme: the private
key can sign a message, and anyone holding the public key can verify that
signature and cannot forge one.

```
   32 random bytes (the seed)
          │
          ▼  Ed25519
   ┌──────────────┐         ┌────────────────────────────────┐
   │ private key  │────────►│ public key  (shareable)        │
   │ never leaves │  derive │   ├─► libp2p PeerID  ← address │
   │ the device   │         │   └─► fingerprint   ← identity │
   └──────────────┘         └────────────────────────────────┘
          │
          ▼  sign anything → unforgeable proof it came from this account
```

That keypair *is* the account. There is no row in a database that says the
account exists; the account exists because you hold the key. Nobody can suspend
it, rename it, or issue a second one. Nobody can help you if you lose it either,
which is why the seed is also expressible as a 24-word BIP39 recovery phrase.

### Your address is derived from your identity

Concord's networking is built on **libp2p**, a toolkit that gives every node a
**PeerID**. For Ed25519 keys the public key is short enough that libp2p embeds
it in the PeerID verbatim rather than hashing it, so a PeerID is a public key in
disguise.

This single fact removes an entire category of infrastructure. When you dial a
peer, the transport handshake (**Noise**, the same construction WireGuard uses)
proves the far end holds the private key for the PeerID you dialled. If it does
not, the handshake fails. There is no certificate, no certificate authority, and
nothing to revoke: *the address is the identity check.* An attacker who
intercepts your connection cannot impersonate the peer you asked for; the best
they can do is stop you reaching it.

### Fingerprints, and what verification proves

A PeerID is 52 characters of base58, fine for a machine and useless for reading
aloud. So Concord also derives a **fingerprint**:

```
   fingerprint = base32( SHA-256(public key)[0:20] )   grouped in fours
               = "2XXL XRW4 TT5D 6QK7 …"                (32 characters, 160 bits)
```

The app calls this a **safety number**, which is the term the field has settled
on for a fingerprint two people read to each other. Its purpose is narrow, and
the narrowness matters:

- **What it defends against.** The one attack the mathematics cannot see is a
  substitution at first contact: an attacker who hands you *their* key while
  claiming to be your friend. Every subsequent guarantee then holds perfectly,
  for the wrong person. Comparing fingerprints over a channel the attacker does
  not control (in person, over the phone, in an existing verified conversation)
  detects that substitution, and detects nothing else.
- **What "verify" does in the app.** It sets one local boolean beside that
  fingerprint in your own encrypted database. It is a record of *your* claim to
  have compared them out of band. It is not a cryptographic proof, not a
  signature, and not visible to anyone else. Nothing verifies it for you, which
  is the point: the human step is the security.
- **What it gates.** Adding someone to a guild directly requires that you have
  verified them, and a guild invitation pushed at you is only auto-accepted from
  a verified contact.

Because a fingerprint is derived from the **account** key, it does not change
when you add a device, which is convenient and slightly dangerous, so Concord
posts a local notice into the conversation when a contact's device set grows
(*devices*, below). That notice is the half of safety numbers that catches an
account quietly growing a second reader.

### Devices versus accounts

An **account** is the seed and the keypair derived from it: stable across every
machine you use, and the thing fingerprints are computed from. A **device** is
one installation. Each installation generates its own separate 32-byte device
seed, which never leaves it.

Linking a second device does not copy an identity so much as *certify* one:

```
   Account key  (Alice)                       Device key  (Alice's phone)
        │                                              │
        │  signs ──────► DeviceCert {                  │
        │                  account pubkey,  ◄──────────┘
        │                  device pubkey,
        │                  device name,
        │                  issued-at
        │                }
        ▼
   Every peer can check: this device speaks for this account.
```

- The **certificate is signed by the account key** over a length-prefixed,
  domain-separated encoding of its fields, so it cannot be replayed into another
  context.
- A linked device gets **its own network address** (its PeerID comes from its
  device key, so two devices of one account do not collide) and **its own place
  in every group's key tree** (§7). It signs its own messages with its own key.
- Every authorization decision normalizes a credential to an account first: a
  device certificate resolves to its `account` field only if the signature
  verifies, otherwise the raw bytes are used. A forged certificate therefore
  cannot masquerade as somebody else's account; it becomes an unknown identity
  instead.
- Consequences that fall out of this and are enforced: banning an account
  removes *every* device leaf it holds, because a ban that removed only the
  first would leave the banned account still reading and posting from the
  second; and a second device joining a guild does not produce a bogus "joined
  the server" notice.

**The linking handshake.** The already-unlocked device (the issuer) shows a QR
code carrying a 32-byte secret and its own address. The new device dials the
peer ID in the code over a Noise-encrypted stream (protocol
`/concord/link/2.0.0`), so it reaches the issuer and nobody else, and sends a
request: an HMAC over the secret with a role label and a fresh nonce, its device
public key, and a device name. The issuer refuses a request whose device key is
not the key of the connection it arrived on.

The code is a bearer secret: anyone who photographs the QR code or reads the
pasted text knows it and can send a valid request. The HMAC therefore keeps out
only those who never saw the code; what keeps out those who did is the owner.
The issuer handles a request in three steps:

1. **It takes the code.** Under one lock it checks the proof and the code's age
   by its own clock (the monotonic clock and the wall clock, so a code does not
   outlive a laptop's suspend), and the first valid request removes the code. A
   wrong proof leaves the code in place. Any later request, concurrent or not,
   is refused: with "already used by another device" while the dialog is still
   open, with "no active link offer" once it is closed or a new code replaced
   it. A request past two minutes is refused with "code expired".
2. **It asks the owner.** The issuer's dialog shows the requesting device's name
   and a six-digit code, the SAS: HMAC-SHA256 of the secret over the issuer's
   peer ID and the device key, reduced mod 10⁶. It sends the new device a wait
   frame, and only on that frame does the new device compute the same six digits
   and show them. The owner compares the two screens and presses yes or no. The
   name is whatever the requesting device sends (Concord sends a name for its
   platform, but any client can send any name) and proves nothing; the digits are what
   tie the prompt to the device in the owner's hand. Someone who only saw the
   code cannot shop for a key whose digits match, because the new device shows
   its digits only after its own request has taken the code, and only one
   request can. Someone who can also *replace* the code the new device receives
   (a tampered paste or `concord://` link) is not stopped by this: it can learn
   the digits that device will show from a code of its own, search about 10⁶
   keys for a match under the real code, and get there first. Closing that needs
   a commit-reveal SAS, which is future work; until then the QR scanned straight
   off the issuer's screen is the path that resists it.
3. **It answers.** Nothing leaves before a yes within 60 seconds. A no, a closed
   dialog, a new code or silence turns the device away, and the code stays spent.

On a yes the issuer hands over the account seed, a device certificate it signs
for the joiner's device key, its bootstrap configuration, the list of
fingerprints it has verified, and one invite code per guild so the new device
can join every existing group. The joiner checks that the certificate verifies,
that it certifies *its own* device key, and that the seed it was given derives
the account named in the certificate, before writing anything to disk. A
Tamarin model of this handshake proves eight lemmas about it, among them that
someone who saw the code does not learn the seed (the owner confirms only the
device in their hand), that a code is redeemed at most once, and that none is
redeemed after its two minutes.

Devices from before 0.61 speak `/concord/link/1.0.0`, which handed the seed to
any valid request. The two versions refuse each other rather than link without
the confirm step. A 0.61 issuer still answers 1.0.0, but only with a refusal
asking for an update, does not spend the code, and its dialog says an older
device tried. A 0.61 new device never speaks 1.0.0; an issuer that does not
offer 2.0.0 gets "the other device runs an older Concord… update Concord on
it". There is no fallback.

### The keystore

The seed is the only true secret, so it gets the strongest treatment on disk.
It is sealed with **NaCl secretbox** (XSalsa20-Poly1305) under a key stretched
from your passphrase with **Argon2id**: 64 MiB of memory, 3 passes, 4 lanes, a
fresh 16-byte salt per save. Argon2id is memory-hard, so guessing your
passphrase costs an attacker 64 MiB of RAM per guess, which is what makes
offline brute-force expensive rather than free. The parameters are recorded in
the file so they can be raised later without breaking existing keystores. The
plaintext seed never touches disk. A wrong passphrase is indistinguishable from
a corrupted file, by design.

Three further keys are derived from the seed by HKDF-SHA256 with distinct
labels: `concord-store-v1` for the local database, `concord-mls-sig-v1` for the
group signing key, `concord-mbx-enc-v1` for the offline mailbox. Distinct labels
mean that even a total break of one context cannot be levered into another, and
because they are *derived* rather than stored, a restarted device recomputes
them and carries on with nothing to back up.

---

## 4. Discovery: what a distributed hash table is, and how Concord finds people

Alice wants to send Bob a message. Before anything else can happen she must
learn a current address for him. This section is about that and nothing else.

### 4.1 Start with a hash table

A **hash table** maps keys to values. You hash the key to an index, and the
value lives there. One machine holds the whole table; lookups are one step.

A **distributed hash table (DHT)** spreads that same table across many machines
with no coordinator. The design problem is a single question: *given a key,
which machine holds it?* It has to be answered without asking anyone, because
asking requires a directory, which is what we are building.

Kademlia, the DHT design libp2p uses, answers it like this:

1. **Give every node an identifier from the same space as the keys.** Node IDs
   and keys are both fixed-length bit strings.
2. **Define a distance between two identifiers.** Kademlia's distance is
   *bitwise XOR, read as an unsigned integer.*
3. **Store each key at the nodes whose IDs are closest to it.** No election, no
   allocation table. "Who holds key K" is a pure function of the IDs in the
   network.

### 4.2 Why XOR

XOR distance looks strange until you notice what it measures: the length of the
shared prefix.

```
   key    K = 1011 0110 1001 …
   node   P = 1011 1100 0011 …
            ─────────────────── XOR
                0000 1010 1010 …
                └──┘
             4 leading zeros ⇒ 4 bits of shared prefix ⇒ a small distance

   node   Q = 0011 0110 1001 …
            ─────────────────── XOR with K
                1000 0000 0000 …
                └┘
             0 leading zeros ⇒ differs at the first bit ⇒ an enormous distance
```

XOR is symmetric (d(A,B) = d(B,A)), so if A is a useful contact for B, B is a
useful contact for A, and every lookup that passes through a node teaches it
something it can reuse. It is also *unidirectional*: for any key and any
distance there is one identifier at that distance and no other, so lookups from
different starting points converge on the same neighbourhood rather than
wandering. And because distance is dominated by prefix length, the identifier
space behaves like a binary tree with the keys at the leaves.

### 4.3 Why the routing takes O(log n) hops

Each node keeps its contacts in **buckets** by shared-prefix length: bucket *i*
holds up to *k* peers whose IDs share the first *i* bits with its own and differ
at the next. In Concord's DHT *k* = 20. So a node knows a great many peers
"near" itself and only a handful in each successively more distant half of the
space, a routing table of about log₂(n) buckets rather than n entries.

A lookup for key K asks the closest contacts it knows (α = 10 in parallel) a
single question: *who do you know that is closer to K than you are?* Each answer
comes from a node with a longer shared prefix with K than the last, so each
round fixes at least one more bit and halves the remaining search space:

```
   you ──ask──► a node sharing ≥1 bit with K
                     ──ask──► a node sharing ≥2 bits
                                  ──ask──► ≥3 bits
                                              ⋮
                                       ──► the ~20 nodes closest to K
                                           (they hold the record)

   halving each round ⇒ ~log₂(n) rounds.  A million nodes ⇒ about 20 hops.
```

That is the whole reason a DHT is usable: the *storage* is spread over everyone,
but the *search* touches a logarithmic number of nodes. A lookup also does not
stop at the first answer. It keeps querying until the closest handful of peers
have been reached, so one absent or lying node does not end the search.

### 4.4 Content-addressed keys, and provider records

Nobody hands out DHT keys. They are computed, which is what makes independent
nodes agree without talking:

- **The key is a hash of the thing being looked up.** Concord's namespace is the
  literal string `concord/dht/v1`; the DHT key is its SHA-256 hash. Every
  Concord node in the world computes byte-identical keys with zero coordination.
  This is what *content-addressed* means: the name is derived from the content,
  not assigned by an authority.
- **The value is not the data.** Concord stores no data in the DHT. It stores a
  **provider record**: a small note saying *"peer P can serve key K, and here
  are P's current addresses."* Publishing one is called **providing**; a record
  points at a peer rather than containing anything.

So `Provide(K)` means: walk the routing table to the ~20 nodes closest to K and
ask each to remember "I provide K". `FindProviders(K)` means: walk to the same
neighbourhood and collect the notes you find there.

Provider records are **soft state**. They carry a validity (about 24 hours in
this DHT) and are forgotten when it lapses, so the publisher republishes, every
3 hours in Concord's case. Nothing has to be deleted when a node dies; its
records age out on their own. A DHT is therefore a *self-cleaning* directory,
which matters a great deal when the things being indexed are laptops.

### 4.5 What "advertising under a rendezvous key" means

Put the two halves together and the mechanism is almost anticlimactic. Every
Concord node, on startup:

1. computes the key from `concord/dht/v1`,
2. calls `Provide` on it, republishing every 3 hours, and
3. calls `FindProviders` on the *same* key every 15 seconds, dialling anything
   new that comes back.

The DHT is not being used as storage. It is being used as a **mailing list**:
the key means "I am a Concord node", and the value is where to find whoever said
so. That is a *rendezvous point*, an agreed-upon location where parties who have
never met can each leave a note for the other.

Two consequences:

- **The key is guessable.** It is a hash of a published string. Anyone can
  compute it and enumerate the addresses of everyone advertising under it. Your
  messages stay sealed; the fact that you run Concord, and from where, does not.
  This is why the public-DHT rung below is opt-in.
- **A DHT is only distributed if it has many servers.** A node that cannot
  accept inbound connections cannot store records for others, so Concord peers
  participate as DHT *clients* (they also pin their reachability to "private" so
  relay reservations happen immediately, §5). In a deployment with one
  rendezvous, the phone book is therefore one shelf, held by that node. The
  Kademlia machinery is what makes that degrade gracefully into a distributed
  table the moment there is more than one server: a second rendezvous, a friend
  on a public IP, or the public network in rung 4.

### 4.6 The ladder Concord climbs

Concord does not have "a discovery mechanism". It has four, tried in this order,
and only two of them involve a server of any kind:

```
  ┌────────────────────────────────────────────────────────────────────────┐
  │ 1 · mDNS on the local network            no server, no internet       │
  │     "any Concord peers here?" shouted at the LAN                      │
  ├────────────────────────────────────────────────────────────────────────┤
  │ 2 · Remembered peers from past sessions  no server                    │
  │     yesterday's friends at yesterday's addresses                      │
  ├────────────────────────────────────────────────────────────────────────┤
  │ 3 · The DHT via your own rendezvous      one untrusted node           │
  │     everyone advertises under the same computed key                   │
  ├────────────────────────────────────────────────────────────────────────┤
  │ 4 · The public IPFS DHT  (opt-in)        no Concord server at all     │
  │     thousands of strangers' nodes hold the record instead             │
  └────────────────────────────────────────────────────────────────────────┘
```

**Rung 1, mDNS.** *Multicast DNS* is DNS shouted at a local network instead of
asked of a server: a UDP packet to a multicast group that every machine on the
segment receives. Concord broadcasts under its own service tag so it only finds
other Concord instances, and dials anything that answers.

```
        Your Wi-Fi
   ┌────────────────────────┐
   │  Alice ◄────► Bob      │   one multicast packet → a direct connection.
   │  (no internet at all)  │   No servers. Works on a plane.
   └────────────────────────┘
```

Multicast is blocked on plenty of corporate and locked-down networks, and
Android's sandbox denies the socket that the implementation needs, so its
failure is logged and ignored rather than fatal.

**Rung 2, remembered peers.** Every peer you have shared a guild with is written
to a small local cache with its addresses and a last-seen timestamp. This is the
rung that needs *nothing*: if the rendezvous is gone, yesterday's friends are
still dialable at yesterday's addresses. Specifics, because "we remember peers"
is the kind of claim that hides a lot:

- at most 64 peers, at most 8 addresses each;
- forgotten after 30 days without a successful connection;
- retired after 5 consecutive *outages*, counted at most once per outage and
  never once per dial attempt, so the friend who happens to be asleep on the
  night the rendezvous dies is not deleted by a retry loop;
- addresses are only recorded for peers you share a guild with, and only
  addresses at a host that traffic arrived from (a peer can *claim* any address
  in the handshake; a claim is not evidence);
- dialled on the first pass of every launch, since a restart should reach
  yesterday's friends before any DHT lookup completes, and after that only while
  the rendezvous is unreachable.

Known gap: this cache is plaintext on disk. See §13.

**Where the first address comes from.** Nothing is compiled into the source:
a plain build names no node, and starts with rungs 1 and 2 only until the user
pastes an address (Settings › Connection, or the restore screen) or redeems an
invite code, which carries the inviter's list (§4.7). Whoever builds and hands
out a copy can stamp a node into it (`make … RENDEZVOUS=…`, docs/dev/building.md);
that copy then starts from it, names it in `--version`, `--help` and About, and
treats it as a starting point the user replaces, never an override.

**Rung 3, the DHT.** As described above. Your rendezvous is the bootstrap node
(the way into the network: a DHT can only refresh a routing table that already
has somebody in it) and, in a small deployment, the DHT server that stores the
records. Reaching a bootstrap node is retried with exponential backoff for the
life of the process, because the first attempt routinely fails through nobody's
fault (the app launches before the OS finishes bringing up the network, a laptop
resumes from sleep, a VPN flaps) and a failure there is total rather than
partial: a node that never reached a bootstrap peer has no way in at all.

**Rung 4, the public IPFS DHT (opt-in).** The same Kademlia network that IPFS
uses, with thousands of public servers. Turning this on means two people who
have never met, with no server of their own, can still find each other. Its
price is the metadata described in §4.5, now paid to strangers: your peer ID and
addresses become visible on a public network, and the key you advertise under is
guessable, so an observer can enumerate Concord nodes. Messages stay sealed; the
fact of running Concord does not. That is the user's trade to make, so it is off
unless they make it.

### 4.7 Invite codes: the out-of-band rung

There is a fifth path, and it is the one most people use first. An **invite
code** is a compact base64 blob you paste into a chat, carrying the guild's
opaque handle and name, the inviter's peer ID, the inviter's current addresses,
and the rendezvous list the inviter is using. It is discovery by human courier:
the joiner's app configures itself entirely from the code, dials the addresses
it names, and asks to join.

Two details in the implementation. Relay addresses are only included once a
relay reservation is held, because libp2p only lists a circuit address when it
will work, and a code is a permanent artifact: a confidently wrong address
pasted into a chat costs every future joiner a dial timeout. And a rendezvous
the inviter was *configured* with is advertised in its DNS form rather than the
IP snapshot libp2p renders, because a DNS name survives the host being
redeployed onto a different address.

---

## 5. Reachability: NAT, hole punching, and relays

Alice now has an address for Bob. That does not mean she can reach him.

### 5.1 What NAT is, and why it breaks inbound connections

Your home router owns a single public IP address. Your devices have private
addresses (`192.168.x.x`, `10.x.x.x`) that mean nothing on the internet. The
router performs **Network Address Translation**: on the way out it rewrites the
packet's source address and port to its own, and records the substitution in a
table so that replies can be rewritten back.

```
   Bob's laptop            Bob's router                       the internet
   192.168.1.7:51000  ──►  203.0.113.9:40001  ──────────────►  server:443
                           └── table entry created by
                               THIS OUTBOUND PACKET

   server:443 ──────────►  203.0.113.9:40001  ──►  192.168.1.7:51000   ✓ matched
   stranger   ──────────►  203.0.113.9:40001  ──►  ???                 ✗ dropped
```

The critical detail is that the table entry is created by an outbound packet. An
inbound packet that matches no entry names no internal destination the router
could compute, so it is discarded. This is why you can browse the web from
behind a NAT and cannot be dialled, and why the entire client–server internet
works while peer-to-peer needs the rest of this section.

NATs differ in how strictly they match, and the differences decide what works:

| Behaviour | What it means | Punchable? |
|---|---|---|
| Full cone | one external port per internal socket; anyone may use it | yes, easily |
| Address-restricted | only the host you sent to may reply | yes |
| Port-restricted | only the exact host:port you sent to may reply | yes, with care |
| Symmetric | a fresh external port per destination | no |

Symmetric NAT is the killer. If the router assigns a new external port for every
destination, then the port a third party observed you using is not the port you
will use when you contact Bob, so telling Bob that port tells him nothing.

### 5.2 Hole punching (DCUtR)

If a NAT entry is created by an outbound packet, then two NAT'd peers can create
entries *for each other* by both sending at once. That is hole punching.

```
   The problem:                       The mechanism:

   Alice ─►│NAT│  ✗  │NAT│◄─ Bob      1. Both learn the address the outside
           router    router              world observes for the other.
                                       2. Both send to it AT THE SAME TIME.
   Neither router has a table          3. Each router, having just seen an
   entry, so each drops the               OUTBOUND packet to that address,
   other's first packet.                  now has a table entry that permits
                                          the matching INBOUND one.

   Result:  Alice ◄══════════════════► Bob     direct, full speed, no third party
```

Two things must be arranged, and neither peer can do them alone: each must learn
its own externally observed address (which requires someone outside to tell it),
and the two sends must be simultaneous within roughly a round-trip time.

libp2p's answer is **DCUtR**, *Direct Connection Upgrade through Relay*. The two
peers first establish a **relayed** connection (§5.3), then use that channel to
exchange their observed addresses and to measure the round-trip time so both can
start dialling at the same instant. The relay is scaffolding: it exists to carry
the handshake that makes it unnecessary.

**Success rate.** This is a property of the internet's NAT population, not of
Concord. libp2p's own measurement campaigns report roughly 70% success over TCP
and roughly 80% over QUIC. Most pairs go direct; a minority (symmetric NATs,
some carrier-grade NAT deployments, restrictive corporate firewalls) never do,
and for those the relay is not a stepping stone but the connection.

**The escape hatch that removes every intermediary.** Concord lets you pin the
port it listens on. Pin it, forward it on your router, and you are directly
dialable with no punching, no relay and no rendezvous in the path: the one
setting that buys a fully unmediated connection. It is a setting rather than a
default because it needs the port to be *stable*, and an ephemeral port changes
every launch, so no forwarding rule can follow it. Concord checks the port is
free before binding (libp2p will not reliably tell you: its TCP transport sets
`SO_REUSEPORT`, so a second instance silently shares the port and inbound
connections land at whichever identity the kernel prefers), verifies that *both*
TCP and UDP came up on it, falls back to an ephemeral port rather than refusing
to start, and tells the UI when it had to, because a half-working forward that
nothing complains about is worse than no forward at all.

### 5.3 Circuit relay, and why it cannot read what it carries

When punching fails, packets have to go through somebody. libp2p's **Circuit
Relay v2** provides that, and its structure is the reason a relay is not a
server.

```
   Alice ─►│strict│      │strict│◄─ Bob        no direct path exists
             NAT             NAT

   ┌── Noise A↔R ──┐   ┌── Noise R↔B ──┐       the relay's own two hops
   Alice ────────► │ R │ ◄──────── Bob         (it is an endpoint of these)
                   └───┘
   ╞════════════ Noise A↔B ═════════════╡      the peers' own session,
                                                spliced THROUGH the relay
   ╞═════════ MLS group ciphertext ══════╡     inside that, for members only
```

Mechanically: Alice holds a **reservation** with the relay, so it will accept
circuits addressed to her. Bob asks the relay to connect him to Alice; the relay
splices his stream to hers and forwards bytes. Alice and Bob then run their *own*
Noise handshake end-to-end over that spliced pipe, and that is the whole
argument:

- The relay is **not an endpoint of the A↔B session.** It forwards the outer
  ciphertext of a handshake it is not party to. It cannot read it and cannot
  inject into it, because the handshake authenticates both PeerIDs (§3) and any
  tampering fails the authenticator.
- Inside that session sits a **second, independent** layer: MLS group ciphertext
  (§7), openable only by group members. The relay is not a member.
- So a relay learns Alice's IP, Bob's IP, that they are connected, when, and how
  many bytes. Nothing else is available to it, not as a matter of policy but of
  construction.

### 5.4 Why a relay is a fallback and not the norm

- **Latency.** Two hops through a third machine instead of one, plus whatever
  detour its geography imposes.
- **Throughput.** Bounded by the relay's link and by explicit resource limits,
  but not by a per-circuit meter. On the rendezvous: 512 reservations, 64
  concurrent circuits, 8 reservations per peer and 16 per IP. On a peer relaying
  for friends: 32 reservations, 8 circuits, 4 per peer and 4 per IP, because it
  is somebody's laptop rather than a server. There is no per-circuit byte or
  duration cap, and that absence is load-bearing rather than generous: a relay
  advertising *any* limit makes every connection through it a "limited"
  connection on both ends, and go-libp2p quarantines those, with gossipsub
  refusing to attach a limited peer to a mesh. Measured on the relay-only test
  topology with the previous 1 h / 512 MB cap: the two devices connected,
  presence fired, both rendered each other ONLINE, and then not one message
  crossed in either direction. A relayed connection Concord cannot publish over
  is worse than none, so the meter went. What bounds abuse is the counts above,
  plus the member-only ACL on a peer relay, which is the real answer to
  "strangers spending my machine" (§5.5).
- **It is somebody else's bandwidth**, and asking for it should be the exception.
- **It is designed to be replaced.** Every relayed connection is immediately a
  DCUtR candidate; when punching succeeds the circuit is dropped.

### 5.5 A relay is not necessarily *the* rendezvous

This is the part most descriptions of Concord get wrong, including this
document's previous edition. Any sufficiently reachable node can relay, and
Concord uses that:

- **Rendezvous nodes are offered first.** They are dedicated, always public, and
  named in invite codes.
- **Then friends.** A Concord node that finds a routable address on one of its
  own network interfaces starts a relay service. Its access list admits only
  peers it has tagged as guild members, so being publicly reachable does not
  turn a user's machine into free transit for strangers.
- **The candidate list is live, not fixed.** Peers connect and disconnect, the
  user re-points the app at a different rendezvous, addresses are observed later.
  Fixing the relay set at startup would pin a NAT'd peer to a rendezvous for the
  life of the process, so when it died that peer could not be reached at all.
- **Only vouched-for peers are offered as our relay.** Whoever relays for you
  sees every friend who dials you through the circuit: their peer IDs, their
  addresses, when they connect. The circuit address also ends up in your invite
  codes and your DHT record, so it is handed to people who never chose it.
  Offering any connected stranger would let anyone who simply advertises the
  Concord rendezvous key volunteer as your relay and collect the lot.

- **A desktop in a call also relays that call's media** for a member who
  cannot reach it directly, through the libp2p connection rather than a new
  port (§9.3). That service rechecks membership every 30 seconds.

Known gap: circuit relay privileges, once granted, are never withdrawn. See §13.

---

## 6. The rendezvous node

This is the chapter to read if you only read one. "Serverless" invites the fair
question *what is that thing you deploy to fly.io, then?*, so here is the
complete answer: what it runs, what it can see, what it cannot, and what stops
working the day it dies.

### 6.1 What it is

One Go binary, a couple of thousand lines including everything below, running as
a single process on the smallest machine a host will rent. It holds a stable
identity derived from one environment variable (`CONCORD_RELAY_SEED`) so its
address is predictable and can be embedded in invite codes. It stores none of
your data. There is no database, no user table, no message store, and, apart
from an optional push-token file, nothing on its disk that concerns you.

```
   ┌─ ─ ─ ─ ─ ─ ─ ─ ─ ─ ─ ─ ─ ─ ─ ─ ─ ─ ─ ─ ─ ─ ─ ─ ─ ─ ─ ─ ─ ─ ─ ─ ─ ─ ┐
   │                      RENDEZVOUS NODE                              │
   │                                                                   │
   │  1  DHT server        stores provider records (§4)                │
   │  2  Circuit relay     splices two streams (§5.3)                  │
   │  3  Offline mailbox   holds sealed envelopes for absent peers     │
   │  4  Guest gateway     plain-HTTPS door into a meeting (§10)       │
   │  5  Booking gateway   plain-HTTPS door to a host's free slots     │
   │  6  GIF proxy         fetches results and image bytes (§6.6)      │
   │  7  Push bridge       optional, contentless wake notifications    │
   │  8  TURN relay        optional, off by default (§9)               │
   │                                                                   │
   └─ ─ ─ ─ ─ ─ ─ ─ ─ ─ ─ ─ ─ ─ ─ ─ ─ ─ ─ ─ ─ ─ ─ ─ ─ ─ ─ ─ ─ ─ ─ ─ ─ ─ ┘
```

### 6.2 Service by service

**1 · DHT server.** Runs the Kademlia DHT in *server* mode, meaning it stores
provider records for others rather than only querying (§4.4). This is what makes
"advertise under the Concord key and find whoever else did" work between two
peers on different networks.

**2 · Circuit relay.** Accepts reservations from peers and splices circuits
between them, as §5.3 describes, with the limits in §5.4.

**3 · Offline mailbox.** With no server holding messages, a direct message to
somebody who is offline has nowhere to go. The mailbox is the minimum viable
answer: a bounded, in-memory, opaque drop box.

```
   sender                                   rendezvous                recipient
   ──────                                   ──────────                ─────────
   tag = SHA-256(recipient account key ‖ "concord-mbx-v1")[0:16]
   seal MLS ciphertext to the recipient device's mailbox keys, using a FRESH
   EPHEMERAL sender key: version 2 (ML-KEM-768 + X25519) to a device that
   advertised a hybrid key, version 1 (NaCl box, X25519) to one that has not
        │
        └── deposit(tag, sealed) ─────────►  map[tag] → []envelope
                                                    │
                                                    │  ◄─ drain(tag)  on reconnect
                                                    └─  deleted only on ack
```

Each of its properties is a refusal:

- The address is a **16-byte opaque tag**, the truncated hash of the recipient's
  account key with a fixed salt. A sender can compute it (they already hold that
  key as a group credential). The node cannot invert it.
- The envelope is sealed with an **ephemeral sender key**, so the node cannot
  learn who deposited it even in principle. It learns only which peer's
  connection carried the deposit, which it needs for fair accounting.
- It is **post-quantum where both ends allow it** (0.69). Envelope version 2 is
  `0x02 ‖ ephemeral X25519 (32) ‖ ML-KEM-768 ciphertext (1088) ‖ nonce (12) ‖
  AES-256-GCM`, the key `HKDF-SHA256(ML-KEM secret ‖ X25519 secret)` with a salt
  that hashes the recipient's two keys, the ephemeral key and the ciphertext
  (`internal/hybrid`, the combiner nod and ferry use; `internal/mbxseal`). Both
  keys derive from the account seed and are never stored. A device announces
  that it opens version 2 with an advert signed by its account key; the first
  valid advert pins that (account, device) and it is sent version 2 only from
  then on. Mailboxes are per device, so the choice is too: a phone still on an
  older build keeps getting version 1. A classical envelope from a pinned device
  is delivered once MLS names its sender, and recorded and logged (most often a
  device that went back to an older build; a sender stripping the protection
  looks the same). `require_pq` holds every classical envelope instead: the
  message waits on disk, sealed, under Privacy & safety (or `mailbox` in the
  console) until the owner lets it in or discards it. The records follow every
  erase path of the conversation they belong to, go after 30 days, and are
  capped at 200.
- It is **memory only**: 64 KiB per envelope, 200 envelopes per box, 64 MiB
  total, 14-day expiry. Nothing is written to disk, which is also why losing the
  node loses nothing that matters. An undelivered envelope is recovered by
  ordinary history sync from any member who has the message (§11).
- **Deposits are only accepted to tags that have registered**, which requires
  proving control of the account key via the connection's own authentication.
  You cannot spam a mailbox that does not exist.
- Overflow within one box does not evict oldest-first. It evicts the oldest
  envelope belonging to the *heaviest depositor* in that box, so a flooder
  displaces only its own mail and cannot flush a victim's genuine pending
  messages.
- Deletion happens on **acknowledgement**, not on delivery, so a recipient that
  crashes mid-processing gets its mail again.

**4 · Guest gateway.** One of the node's two plain-HTTPS surfaces, the two places
where somebody with no Concord install reaches a Concord user at all. It serves
a single self-contained page and pipes that page's WebSocket into a libp2p
stream to the meeting host. What crosses that pipe is sealed between the page
and the host; the gateway's power lies in serving the page. Fully described in
§10.

**5 · Booking gateway.** The other one, sharing the same HTTPS listener. It
serves the booking page for a `/book/<token>` link and relays each of that
page's requests over one short libp2p stream to the host named in the link.
The node holds no calendar: it does not know which tokens are real, which slots
are free, or what was booked. The host computes and keeps all of it, and an
offline host means the page says so rather than answering from a cache that
does not exist. What this node *does* own is abuse control for the open-web
side. A visitor has no identity, so the only handle to rate-limit a scripted
booker by is their IP, and that is visible only here: browsing slots gets a
loose budget, booking gets a hard trickle, because a booking mints a meeting
room on the host's disk.

**6 · GIF proxy.** See §6.6; the design reasoning is the interesting part.

**7 · Push bridge (optional).** On a mobile device a process that is not running
cannot notice a deposit, so, only if the operator configures platform
credentials, the node sends a **contentless wake** on deposit: for Apple, a
generic "New encrypted message" alert (iOS discards silent pushes from
force-quit apps); for Android, a data-only `{"wake":"1"}`. Tokens are keyed by
the opaque mailbox tag, never by identity, and are rate-limited to one wake per
mailbox per 30 seconds. This is the only component that stops being commodity
infrastructure, because it holds Apple/Google credentials. With no credentials
configured it does not exist, and the mailbox works as before.

**8 · TURN relay (optional, off).** A media relay for hiding participants' IP
addresses from each other. §9 explains what it does, why it is switched off on
the reference deployment, and why a *dead* relay is worse than no relay.

### 6.3 What it can therefore observe

| It sees | Because |
|---|---|
| **IP addresses** of every peer that connects to it | it is the other end of a TCP/QUIC connection |
| **Peer IDs**, i.e. public keys | the transport handshake authenticates both ends |
| **Who talks to whom, and when**, for relayed pairs | it splices the two ends of the circuit |
| **Sizes and timing** of relayed traffic | it counts the bytes it forwards |
| **That a peer runs Concord**, and its addresses | that is what a provider record says |
| **Opaque mailbox tags**, envelope sizes, deposit times | it is the drop box |
| **Guest search terms and the results fetched** (if the GIF proxy is on) | it makes the upstream request on your behalf |
| **A browser guest's metadata**: the host's peer id, an opaque link id, the guest's IP, timing, frame count, record sizes in 256-byte buckets, `/turn` fetches and the relay allocation | it pipes the guest's WebSocket to the host; the frames inside are sealed between the guest page and the host (§10.3) |
| **Everything a guest sees and says, if it serves a modified guest page** | it serves the page, `no-store`, so it could serve an altered copy to one visitor once; whoever terminates its TLS can too |
| **A booking visitor's IP, and every request they make**: the link token, the slot picked, the name and note typed; the host's display name, blurb and free/busy slots | the booking page's leg is plain HTTPS terminating here, and the node re-marshals the request before relaying it. Only the meeting link handed back is sealed to the visitor's page, against a passive node only |

That list is the metadata cost of peer-to-peer. It is not a bug that can be
patched out; onion-routed discovery is the only real answer and is future work.

An **unlisted** node (`docs/UNLISTED.md`, off by default) changes two rows.
It is absent from the listing, so the node no longer learns from a provider
record that it runs Concord. But it finds the contacts the listing cannot
find by asking for their peer IDs, so the node sees those lookups: its own
devices, its direct-message peers, and a few members of each guild it has too
few connections in. Repeated over time, that is partial guild membership.

### 6.4 What it provably cannot

| It cannot | Because |
|---|---|
| Read any message, edit, reaction, attachment or history batch | it is not a member of any MLS group and holds no group key |
| Read the peer-to-peer session it relays | it is not an endpoint of that Noise handshake (§5.3) |
| Read any voice or video | media is DTLS-SRTP between browsers and never transits it (§9) |
| Read a mailbox envelope | it is sealed to keys derived from a seed it never sees; since 0.69, between updated devices, with ML-KEM-768 and X25519 together, so a recording stays closed against a future quantum computer too |
| Learn who is in a guild, or that a guild exists | membership lives in MLS ratchet trees on members' devices; topic names are hashes. For an unlisted node, partly: its peer-ID lookups name some members (§6.3) |
| Impersonate anybody | a PeerID *is* a public key; the handshake would fail (§3) |
| Forge, alter or reorder a message | every message is authenticated under the group key |
| Retain your history | it stores no messages, and the mailbox is bounded, opaque and in memory |

The exceptions in that table's direction are the two plain-HTTPS legs. The
guest leg (§10) is sealed end to end, but the node serves the page that does
the sealing, which is why guests are meeting-scoped, single-channel and
labelled as guests. The booking leg is readable here except for the meeting
link, which is why a booking carries a name and a note and nothing else.

### 6.5 The day it dies

Be specific, because "it degrades gracefully" is what everybody says.

**Keeps working, with no server anywhere in the path:**

- **Existing friendships.** Remembered peers are dialled on the first pass of
  every launch and re-dialled whenever the rendezvous is unreachable (§4.6). If
  a friend is still at yesterday's address, you connect.
- **Everyone on your LAN**, via mDNS.
- **Sending and receiving messages** between connected peers. Delivery is
  gossipsub between peers; the rendezvous was never in that path.
- **History catch-up.** Sync is a direct peer-to-peer request (§11).
- **All group cryptography, membership changes and governance.** These are
  peer-to-peer by construction; there was never an arbiter to lose.
- **Voice and video** between peers who can already reach each other. Media was
  never relayed; signalling rides a peer-to-peer stream.
- **Inbound reachability**, if a friend with a routable address is online to
  relay for you (§5.5), or if you pinned and forwarded a port.

**Stops working:**

- **Meeting anyone new by DHT lookup.** Your only DHT server is gone, so
  `FindProviders` has nobody to ask. Workarounds, in order of convenience: paste
  a fresh invite code out of band (it carries live addresses), turn on the public
  DHT (rung 4), or point the app at another rendezvous.
- **Being reachable at all, if you are behind a strict NAT and no friend can
  relay.** You can still reach out; nobody can reach in.
- **The offline mailbox.** A direct message to somebody offline waits until you
  are both online at once. Nothing is lost; it simply is not stored anywhere.
- **Guest links, completely.** The gateway *is* the door, and it is on that host.
- **GIF search**, and **push wakes** on mobile.

**What re-homing costs.** Paste a new rendezvous address in Settings ›
Connection (or, restoring an account from its phrase, on the restore screen).
The peer cache carries your friends across; new invite codes carry the new node.
Old invite codes embed the dead node's PeerID and are worthless, which is the
argument for keeping `CONCORD_RELAY_SEED` stable forever: it is the node's
identity, and every invite code ever issued names it.

### 6.6 The GIF proxy, the one place the node does work on your behalf

Everything else the rendezvous carries is ciphertext. GIF search is different in
kind, and the reasoning is the interesting part.

A GIF picker that calls the provider's API directly from the client sends every
keystroke of every search, and every member's IP address, to that provider. The
usual fix is for the platform to proxy the search itself, which does not remove
the leak — it relocates it, to the company running the platform, who then see
the searches instead of the provider. Concord relocates it too, to the
rendezvous you already run and already connect to constantly: the same trade,
made with an operator you chose.

The property that makes it worth having is that the node fetches **the bytes, not
just the results**:

```
   member                      rendezvous                     upstream GIF API
   ──────                      ──────────                     ────────────────
   search("cat") ──────────►  request + operator's API key ──────►
                              ◄─────────────────────────── results (with URLs)
   ◄── results with NO URLs,
       only HMAC-signed handles
   fetch(handle) ──────────►  verify HMAC, re-check allowlist ───►
                              ◄──────────────────────────── image bytes
   ◄── image bytes ─────────
       rendered as a data: URL

   The member's browser never opens a connection to the provider. Not once.
```

Without that second round trip the feature would be a privacy claim with nothing
behind it: a URL handed to the browser is a request the browser makes, and the
provider sees the IP anyway.

The node fetches arbitrary remote media on peers' behalf, so it is written as
hostile-input plumbing:

- **Peers can never supply a URL.** A result carries an opaque handle: the
  upstream address plus an HMAC under a 32-byte secret generated fresh at
  process start and never persisted. A forged handle and an address that is not
  allowed produce the same innocuous answer. Handles die on restart, and the UI
  says "search again" rather than failing mysteriously.
- **Every fetch is re-checked against a host allowlist**, including on each
  redirect, with a hop limit.
- **Bodies are size-capped** by a limiting reader rather than by trusting a
  declared content length, and the content type must map to a known image
  format.
- **Requests are token-bucketed per peer**, with searches drawing on a much
  tighter bucket than media fetches.
- **The outbound request carries headers the node chose**: one constant
  user-agent, no cookies, no referrer, nothing forwarded from the peer. The
  provider sees one IP for the whole guild and nothing that distinguishes
  members.
- **Upstream error text is never echoed back**, because it can contain the API
  key.
- The client **re-validates everything it gets back** (subtype, size,
  dimensions), on the stated grounds that the node is not trusted to be honest.

With no API key configured the node answers "unavailable" and the picker says so.
That is a supported state, not a failure: it is what lets the client tell an
unconfigured node from a broken one.

Sending a found GIF seals it into an ordinary encrypted attachment, so recipients
need no new code and do not fetch it from the provider either. "Save to this
server's GIFs" moves a good result into the guild's own pack, after which it
needs no proxy at all.

**Who learns what.** The rendezvous operator sees your search terms and which
results you fetched. The upstream provider sees the rendezvous's IP and the
search terms, with no way to attribute either to a person. Other guild members
see an ordinary encrypted image. A network observer sees Noise-encrypted libp2p
traffic to a node you already talk to constantly.

Since the operator sees the terms, there is a switch: *Privacy & safety → GIF
search*, **on** by default. On is the right default because the trade is made
with a machine the user already chose to route everything through, and turning it
off by default would break a working feature to protect them from a party they
are already talking to — but the setting's own description names what the
operator can see, so the trade is stated rather than assumed. Off is enforced in
the service at all three doors (the readiness probe, the search, and the media
funnel that sending and saving share), so a handle minted before the switch was
flipped cannot still be redeemed. The guild's own pack is unaffected: it never
left the machine. See `internal/app/offdevice.go`.

### 6.7 Why "untrusted infrastructure" rather than "server"

A server is something whose correct behaviour you depend on. This is not that.
The distinction is testable: assume the node is fully malicious and enumerate the
damage. It can refuse service, return nothing, drop bytes, count bytes,
correlate IP addresses and timing, and serve a guest a modified meeting page
that reads that guest's view of the meeting. It cannot
read a member's message, forge one, join a group, learn a roster, or keep your
history. And the system is built so that its absence is a degradation rather
than an outage (§6.5).

That is what "untrusted" means here: not "we promise not to look", but "looking
would not help".

---

## 7. Group encryption: MLS, epochs, and membership with no arbiter

### 7.1 Why pairwise encryption is not enough

Encrypting a two-person conversation is a solved problem. A group is not, and
the two reasons are separate:

- **Cost.** Sealing each message separately for every recipient is O(n) work and
  O(n) bandwidth per message, and establishing sessions after a membership change
  is O(n²).
- **Agreement.** Far more importantly, pairwise sessions have no shared notion
  of "the group". Two members can hold different beliefs about who is in it,
  forever, with no mechanism that notices. In a system with no server to be
  authoritative, that is fatal: encryption is the *only* thing deciding who can
  read, so "who is a member" must be a cryptographic fact and not an opinion.

**MLS** (*Messaging Layer Security*, RFC 9420) is the IETF standard built for
this, and now shipping in Apple and Google's messengers. In Concord every guild
is one MLS group:

```
   Guild "gamers"  ══  one MLS group  (one shared group secret per epoch)
     ├── #general  ══  gossipsub topic   messages, sealed to the group
     ├── #memes    ══  gossipsub topic
     ├── meta      ══  gossipsub topic   channels, roles, profiles, packs (sealed)
     └── control   ══  gossipsub topic   membership changes ("commits")
```

Topic names are hashes, not labels: `concord/c/` followed by the first 16 bytes
of a SHA-256 over the group's identifier and a domain-separated channel
identifier. The pub/sub network cannot tell which guild or channel a message
belongs to, or even that two topics belong to the same guild.

### 7.2 The ratchet tree, an epoch, and a commit

MLS arranges members as the leaves of a binary tree. Every node in the tree
holds a key pair. A member knows the private keys along its own path to the root
and no others. The root secret is the group secret.

```
                       ● root ← this epoch's group secret
                      ╱   ╲
                     ●     ●        every node holds a key pair
                    ╱ ╲   ╱ ╲
     leaves →      A   B C   D      one leaf per member DEVICE

   Alice (leaf A) knows the private keys on A → ● → root. Nothing else.

   To re-key, Alice replaces every key on her path and encrypts each new
   secret to the sibling subtree she is NOT in: 2 ciphertexts here,
   log₂(n) in general. Everyone in the tree can then compute the new root.
   Nobody outside it can.
```

That structure is what makes group rekeying cheap: O(log n) ciphertext for a
full group rekey, rather than O(n).

Two terms follow directly:

- An **epoch** is a version number for the group. Each epoch has its own key
  schedule derived from that epoch's root secret. Epoch *e*'s secrets are
  derived from epoch *e−1*'s plus fresh entropy, forward only, through a one-way
  key-derivation function.
- A **commit** is the message that moves the group from epoch *e* to epoch
  *e+1*. It carries the tree updates, is signed by the committing member's leaf
  key, and must be applied by every other member gaplessly and in order. That is
  what makes comparing two members' epoch numbers a precise statement of which
  commits one of them is missing, and it is the basis of history sync's commit
  backfill (§11).

In Concord, commits are *only* member additions and removals. There are no
standalone proposals, no periodic self-updates, no empty commits. A third
message type, the **Welcome**, is handed privately to a joiner: encrypted to the
*key package* they published (their leaf's public keys plus their credential), it
carries enough group state for them to begin at the current epoch.

### 7.3 Forward secrecy and post-compromise security, concretely

These two phrases are used loosely everywhere. Here is what they mean here,
including their limits.

**Forward secrecy: compromise now does not retroactively open the past.** When
the group advances from epoch *e* to *e+1*, epoch *e*'s secrets are deleted, and
they cannot be recomputed from *e+1*'s because derivation runs one way. An
attacker who takes your device today, with today's keys, cannot open traffic
sealed in previous epochs.

> The limit, stated plainly: forward secrecy protects *captured network
> traffic*. It does not protect *your local database*, which holds your
> decrypted history sealed under a key derived from your seed. Someone who takes
> your device and your passphrase reads your history. Forward secrecy means the
> ciphertext an eavesdropper recorded last month stays useless, not that your
> messages evaporate.

**Post-compromise security: the group heals.** An attacker holding epoch *e*'s
secrets loses them the moment a commit they cannot read advances the group,
because the new root secret mixes in entropy encrypted to the leaves, and they
are either not at a leaf, or their leaf has been removed. Removal is therefore
not a policy flag; it is a rekey that makes the removed member's keys
arithmetically useless.

> The limit: MLS delivers post-compromise security when a member performs an
> update. Concord's only commits are adds and removes, so a guild with a stable
> roster does not rekey on its own. Post-compromise security is realised at the
> next membership change, not on a timer. Most group chat has neither forward
> secrecy nor post-compromise security at all, so this is still a long way ahead
> of the usual — but "we rekey on membership change" is a smaller claim than
> "we rekey continuously", and it is the true one.

### 7.4 Authorising membership changes with no server to arbitrate

Two questions that look like one, and separating them is the whole design.

**Who *is* a member?** Answered cryptographically, not administratively. You are
a member if and only if you hold a leaf in the ratchet tree. There is nothing to
consult and nothing to disagree about.

**Who *may change* membership?** Answered by a **signed, replayable governance
log** that every peer folds into identical state.

```
   Each governance operation carries:
       ├─ the author's ACCOUNT public key
       ├─ a sequence number and a wall-clock timestamp
       ├─ the operation itself   (role_upsert | role_delete | role_assign |
       │                          ban | unban | mute | unmute | slow_mode |
       │                          transfer_owner | set_heir | claim_heir)
       └─ an Ed25519 signature over all of the above

   Operations travel MLS-ENCRYPTED on the guild's meta topic, and are re-served
   in history sync. Every peer sorts them by (sequence, timestamp, hash), a
   deterministic total order independent of arrival order, and folds them into
   roles, role assignments, bans, mutes, per-channel slow mode, and who the
   guild's owner and designated heir currently are. Invalid or unauthorised
   operations are skipped, not fatal.
```

The trust anchor is the **current owner**, and *current* is doing real work.
The founding key, the account stamped into the guild when it was created, is
only the seed the replay starts from. Ownership then moves along a chain of
`transfer_owner` ops, each signed by the then-reigning owner, and the anchor is
the head of that chain: a founder who handed the guild over is an ordinary
member from that op onward, and a stale op they sign afterwards is dead on
arrival. Because the chain is folded in the same canonical order everywhere,
every peer computes the same head without asking anyone. No MLS state is
touched by a handover at all; the crown is a fact about the log, not about the
ratchet tree.

`set_heir` and `claim_heir` are the same mechanism aimed at the owner who
*vanishes* rather than hands over. Only the reigning owner may name an heir (or
revoke the designation with an empty target), and only that heir's own
signature converts the designation into ownership. The claim is valid whenever
the heir uses it, and is not gated on the owner having gone quiet, since
wall-clock liveness is not a fact two sides of a partition can agree on, and
gating on it could crown two owners at once. So an heir holds a permanent,
revocable break-glass, and the UI says as much when it is granted. Any ownership
change voids the standing designation: it was the old owner's trust decision,
and the new owner names their own.

From there, permissions are a bitmask (manage members, manage messages, manage
channels, manage guild, manage roles, mute members, act as a sync host), and the
escalation-prevention invariants are enforced during replay on every peer:

- a role you create cannot carry permissions you do not hold;
- a role you create or edit must rank strictly below your own highest rank;
- only the current owner may grant a role to the current owner;
- the current owner cannot be banned or muted;
- only the current owner transfers ownership or names an heir; a banned heir
  cannot claim, but a transfer to a banned fingerprint goes through and lifts
  the ban, because the owner outranks every ban and a ban that could veto a
  handover would let anyone who folds one in first keep the old owner in place;
- `slow_mode` rides manage-channels, and its six-hour ceiling is clamped inside
  the replay rather than in the UI that issues it, so a hand-crafted op folds to
  the same state on every peer.

**Open question: what a kicked member's signature still does.** A kick
(`remove_member`) leaves the member's roles in place, and the replay
of the state-changing ops (`role_*`, `ban`/`unban`, `remove_member`/`readmit`,
`mute`, `slow_mode`, `retention`) asks only whether the
signer holds the permission (`Can`), not whether the log has put them out. So a
kicked holder of manage-members can sign `readmit` naming themselves, and every
peer folds it: they are back in, and their other ops count again. The
audit-only ops that settle state (the channel, category, guild-name, forum and
post ops) already refuse a removed or banned signer, and so does the meta lane
(`memberHasPerm`); the enforcing ops do not. Fixing it changes the fold, and
builds that fold the same log differently split the guild's state between
them, which is why it is written down here and not changed in passing. The
options:

1. Refuse a removed or banned signer in every arm the owner does not sign,
   from a point in the log the owner marks with a signed op, so every build
   that knows the mark folds the same way and an older one is told to update.
   The simplest rule; it needs the mark.
2. Make a kick or ban strip the target's roles in the replay itself. This
   closes the hole for every arm at once, but a readmitted member comes back
   with no roles, and older builds fold the old way until they update.
3. Leave the fold alone and refuse at ingest: a new build does not store or
   relay an op from a signer its state has removed. Cheap, with no mark, but
   ingest order differs between devices, so the fold would depend on arrival,
   which the canonical order exists to rule out.
4. Leave the protocol alone and have the kicking client also issue
   `role_assign` removals for the target's roles. No fold change, but a
   moderator cannot remove a role ranked above their own, so the hole stays
   for those.

Option 1 was written up and put through the design gate (`docs/IDEAS.md`);
it did not survive, and option 4 is what is built.

**Option 1 as proposed.** The owner's device signs one op, `kick_rule`, bound
to the guild in `Color` as `door` is. From the mark's place in the canonical
order on, one check at the head of the fold refuses any op whose signer the
state at that point records as removed or banned, unless the signer is the
current owner. A readmit or unban from someone entitled to sign it clears the
tombstone and the person's signatures count again from there; a self-readmit
is a removed signer's op and is refused; a transfer clears both marks as now;
a removed heir cannot claim. An older build folds `kick_rule` to nothing and
relays it, so it goes on folding a removed signer's ops, and the folds
converge when it updates, since both hold the same log. The threat is a
kicked role-holder with a patched client who chooses Seq and Time freely, and
whose ops sync re-serves.

**Why it was not built.** It stops no attacker that option 4 done in the
right order does not also stop. The signer picks an op's place in the order,
and the sync path has no backdating guard, so a kicked moderator places an op
before the kick, where the rule never looks: a ban of the moderator who kicked
them (the fold has no rank check, and a ban strips the banner's roles, so the
kick then folds to nothing), or a role granted to a fresh key that is never
removed and readmits them later. Against that, the fold change splits
mixed-build guilds without any attacker: a moderator who grants manage-members
as they are kicked has the grant applied on older builds and refused on newer
ones, the grantee's commits fork the epoch, and a kicked heir's claim can make
two owners. And the mark itself can be backdated by a former owner, who was
the owner at any point in their own reign.

**What is built (option 4, in order).** A kick now revokes *before* it kicks.
`KickMember` revokes the heir designation if it names the target and the
kicker is the owner, signs a `role_assign` removal for each role it may take,
and only then signs `remove_member`. Revoked after, there was a stretch of the
order in which the member was out and still held a role, and a self-readmit
placed there folded everywhere; revoked first, any op placed after the kick
meets a signer with nothing to sign with, provided every removal was signed
(a kick whose removals failed says so and stops). A ban needs none of this, since the
fold strips a banned member's roles in the ban itself and a banned heir cannot
claim. A kick by a moderator who lacks manage-roles cannot strip; the owner's
device signs the removals (and the heir revocation) when it takes the kick in,
but only for a kick that arrived live from a kicker who outranks the member
and is not out themselves: the fold has no rank check, so without that a
patched client's kick of an admin would have the owner's own signature strip
them. It lands after the kick, so it narrows that case without closing it. All of
these are ordinary ops every build folds alike.

What remains open is backdating, and it needs ops that commit to the log's
head they were signed against (next paragraph). That is the one fold change
worth paying the mixed-build cost for, and when it comes it should also refuse
a removed heir's `claim_heir`, the one case only a fold rule closes.

Two neighbours of this question bear on the ops that settle channel state on
catch-up (topic, type, place, links, forum tags and banner, a post's tags and
marks). An op does not commit to the log's head, and its sequence number is
the signer's to choose, so a moderator who was demoted can sign one numbered
before the demotion and have it folded as authorized; for a post's lock that
silences people. And a build from before these ops changes the fields by frame
alone, which the next settle on a newer build undoes, so a post an older
client unlocked is locked again on newer ones. The first wants ops that name
the head they were signed against; the second goes away once older builds are
past.

**Then the two halves are joined.** When a commit arrives on the control topic,
every receiver reads the committer's identity out of the commit's *signed public
framing*, no group secrets required, maps the leaf index to an account, and
refuses to apply the commit unless that account is the current owner or holds
manage-members. A patched client can publish whatever commit it likes; it is
simply dropped by everyone. The gate runs identically on the live control topic
and on commits backfilled through history sync. Two related refusals fall out of
the same rule: a member who cannot commit is refused when they try to *mint* an
invite code, and refused again when a joiner asks them to serve one, because a
code that cannot be honoured would fork the joiner onto a private epoch, which
is a worse failure than an error message.

Bans are enforced at the gate rather than merely recorded: a join request is
matched against the banlist by the *account* fingerprint of the presented
credential, which is what makes a ban survive rejoining under a new device.

### 7.5 What this design costs: no merge

There is no conflict resolution for concurrent commits, and pretending otherwise
would be the hand-waving this document is trying to avoid.

Two authorized members who commit at the same epoch fork the group. One branch
loses. Its members do not reconcile; they **recover by being re-welcomed**. A
heal loop notices the group is stranded, finds an authorized committer that is
online, sends a fresh key package, and joins at the current epoch, overwriting
its local group state. Local mitigations keep this rare (a mutex serializes
add-and-publish on one node; the first commit seen at an epoch wins the local
log slot) but concurrency across two machines is unhandled, and the recovery
path is re-admission rather than merge.

### 7.6 Engineering notes

The cipher suite is MLS suite `0x0001`
(`MLS_128_DHKEMX25519_AES128GCM_SHA256_Ed25519`), chosen because its signature
algorithm is Ed25519, the same algorithm as a Concord account. That alignment
buys a real property: the MLS signing key is **derived from your seed** by
HKDF-SHA256 with the label `concord-mls-sig-v1`, so a restarted device
recomputes it and keeps signing with nothing to back up. (On a *linked* device
the MLS credential is the device certificate and the signing key is the device
key itself, so the same property holds per device.) Supplying the signing key
rather than letting the library generate a random one took a single isolated
patch to the vendored MLS library; it adds no cryptographic logic, and the
library's RFC 9420 interoperability vectors still pass.

One exposure to name. Commits are MLS *public* messages, signed rather than
encrypted, because a receiver must be able to identify the committer before
applying anything. The control topic's name is a hash of the group identifier,
so only members can derive it. But a **removed** member still knows that
identifier, and can therefore keep subscribing and watch the roster change after
their removal. Message content stays sealed; membership churn does not.

### 7.7 Restricted channels

A guild is one MLS group, so everything sealed for it is readable by every
member. A channel that only some members may read therefore needs a second
key. Concord gives each restricted channel one: a random 32-byte key, used
with XChaCha20-Poly1305, under which the channel's messages, files, typing,
receipts and call signalling are sealed *before* they enter the guild's MLS
envelope. A member who is not allowed receives the MLS frame, opens it, and
finds a ciphertext under a key it never held. (`CONCORD_CHANNEL_ACCESS=0` turns off issuing access ops; a build with it off still follows the ones in the log.)

**Who is allowed** is a governance fact, so it lives in the signed governance
log (section 7.4) as a `channel_access` op: a read rule and a post rule, each
"everyone", "everyone except…" or "only…", over roles and named people, plus
a "keep bots out" switch. A rule is evaluated in a fixed order: the owner
always may; a banned or kicked account never may; a person denied by name is
out, one allowed by name is in; a marked bot is out when bots are kept out; a
denied role is out; under "only…" an allowed role is needed. Only the guild's
current owner may write the op, following the ownership chain of section 7.4
(`transfer_owner`, `claim_heir`); one signed by anyone else folds to nothing.
Bots are marked by a `bot_mark` op, also the owner's alone. A bot's own
declaration (`concord --bot` says so in its live profile) is a hint: the
owner's client marks a declared bot when it admits it, before the commit that
adds it, and until the owner has decided, a declared bot gets no wrap in a
channel that keeps bots out. Every device keeps the declarations it has seen
across restarts, and serves them with the member roster, so a member who
joins later learns them too; a declaration is believed only from the account
itself or from the owner or a sync host, since a false one about a person
would shut them out until the owner decided. The owner's decision always
wins, and a bot cannot unmark itself.

Access is honoured only in guilds whose owner is pinned by the guild's group
id (section 7.4, guilds created by 0.61 or later). An older guild takes its
owner from a record any member could have sent, so an access op there proves
nothing: such guilds fold no access op, and the editor says so. While a
device cannot confirm the owner of a newer guild, every channel any access op
names reads as closed, never open.

**Distributing the key.** The sender who needs a key and holds none mints one
and publishes a *grant*: the key wrapped once for each allowed account
(X25519 derived from the account's Ed25519 key, HKDF, ChaCha20-Poly1305),
signed by the minter, naming the governance head it was computed against.
Every member computes the allowed set from its own fold of the log; a key is
only ever used to send if its grant's recipients equal that set exactly and
its minter is in it. A grant naming one extra account is therefore never used
by an honest sender, and a removal changes the set, which retires every key
minted before it. Keys also rotate after seven days. A recipient who is named
but cannot open its wrap says so (`chan_key_bad`), and honest senders stop
using that key. Newly allowed members are served earlier history by members
who already hold it, each sealing under a key it minted itself, whose wraps it
knows to be honest.

**Why only the owner.** The governance log is gossiped and has no order
beyond what signers claim, so an admin who is later demoted can still sign an
op dated before the demotion, and every node will fold it as valid. For most
ops that is a nuisance; for access it would be a leak, since the backdated op
could let the attacker back in. An earlier design kept moderators as editors
and added `seal` ops plus a second, stricter fold to void such ops. Two
reviews found ways around it, and its fail-closed rule let a former
moderator's junk op make honest clients delete a channel's history. It was
removed. The owner's signature cannot be made by anyone else, so it cannot be
backdated by anyone else, and access is judged from the ordinary fold.

A former owner, though, still holds their key, and can sign an op dated
inside their own reign after handing the guild on. So a handover is a cut.
The fold counts only access ops and bot marks of the current owner's reign;
everything from before it is *held*: a held channel is closed to everyone but
the current owner, and a held bot mark still counts as a mark but not as the
owner's decision. The new owner's client signs again, on its own, every held
record and mark it already had, with the same value, when it folded the
handover, and only if its copy of the log was caught up before then (a new
device of the new owner cannot tell a record it had from one planted
alongside the handover); this happens whether or not the build issues access ops, so an
owner without the feature is not left with closed channels. Anything that
arrived with the handover or after it is listed in the owner's channel access
editor, worded, marked as having arrived after the handover, and is signed
only when the owner keeps that one record; "keep all" never covers it, and
Discard signs the channel open instead. The owner is told when one arrives.
This matters because a former owner can still sign an access op dated inside
their old reign: it folds as a held record and closes the channel, open or
not, until the owner discards it. Each item is read
again just before it is signed, and one that changed meanwhile is skipped.
The ops are the guild's log, which every member folds alike, so that list is
also every channel other members hold closed. Until the owner signs, the
channel is closed rather than run by the last owner's word, so a former
owner's late op changes nothing, and nothing from an earlier reign can make
a client delete history. The transfer dialog says that private channels
close to all but the new owner until the new owner's app confirms them. A former owner can still race their own handover:
an op signed just before handing over is as good as one signed just after.
That is the power they had a moment earlier, not a new one.

The ownership chain itself is pinned. Once a device's copy of the log is
caught up (a governance sync round has completed since it joined or
started), it records each handover (`transfer_owner`, `claim_heir`) its fold
holds, and from then on refuses, from any source and backfills included, a
handover or `set_heir` by the same signer that would sort before it; the
guild shows that it refused one, once per refused op. Without the pin a
former owner could sign a second handover dated before the real one and give
the guild to someone else. Caught up means that at least two different members have served it the log
(one, in a guild of two), so a former owner who is the only member a fresh
device reaches cannot have a bogus handover pinned. When a pin does refuse
something, the device cannot tell which owner is real, so it treats access as
it does with an unverified owner: every channel any access op names is
closed, to everyone, the owner included, and nothing restricted is sent open.
The banner offers one way out: keep the owner this device knew. That settles
the pins, and from then on a rewrite against them by the same signer is
refused without a new dispute, so a former owner cannot close the channels
again and again. There is deliberately no "ask the members again": it would
drop the pins and let the backdated handover win, one click away on a
prompt the attacker can raise. A device that pinned the wrong owner leaves
the guild and joins again. The count is of accounts, so one person with two
accounts in the guild counts twice; and in a guild of three, a member who is
offline holds back pinning on a fresh device until they are back. Before it is caught up a device pins nothing: a
former owner could otherwise send a fresh joiner a bogus later handover
before the real one reached it, and the joiner would refuse the real one for
good; unpinned, the fold simply re-judges when the real one arrives. Pins
already stored keep refusing after a restart. A device that meets both
handovers before it is caught up, such as a member joining from the former
owner's own copy, still takes the earlier one; closing that needs ops that
name the log head they were built on.

A pin also names the owner its handover dethroned: for a transfer, its
signer; for a claim, the owner who named the heir. The claim is signed by
the heir, so a pin keyed on the signer alone did nothing against the founder
it removed, who could sign a ban of the heir, a revocation of the heir or a
transfer, date it before the claim (Seq and Time are his to pick), and have
the fold void the claim, on the live path and by sync. Now, once a device
has pinned a handover, the dethroned owner's ops dated before it are refused
from any source, except the access ops, which the cut already holds for the
new owner to review, and a member's marks on their own forum post. The
refusal raises the same conflict as a rewritten handover. An outgoing owner's
own ops of the burst that ended in his transfer, arriving live out of order
just after it, are his to order and are taken.

The dethroned owner is not the only one who can void a claim: a moderator
who could ban at that point in the log can ban the heir, dated before it,
just as well. So the pin is also held by its outcome: an op from anyone,
dated before a pinned handover the device's fold applies, that would make the
fold stop applying it is refused the same way.

The other way round, a handover that arrives late can take away what the
device already holds: a claim is valid whenever the heir uses it, so an heir
the owner has since revoked or banned could date the claim before the
revocation, and the fold takes it. A caught-up device refuses a new claim or
transfer that, folded, would make a naming, revocation, ban, kick or handover
it already held and applied stop applying. An honest claim that reaches a
device only after the owner's later ops is refused there too: the same
split. And the ownership ops now carry their guild's binding, as the
membership ops do, so a naming signed for one guild does not name the heir
in another; one from an older build carries none and is still accepted.

The cost is the one transfer pins already had. A ban the owner really signed
just before the claim, that reaches a device only after the device has pinned
the claim, is refused there; a device that met the ban first folds it, the
claim after it is void, and nothing is pinned. The two keep different owners,
and neither changes its mind on a later sync: which side a device is on is
fixed by what it had folded when the claim would have been pinned, and the
refusing side shows the conflict. A device that is not caught up yet pins
nothing and takes the ban. For a transfer the refusal is wider than the
ownership ops: an honest role or ban op the outgoing owner signed before
handing over, lost on the way and reaching a pinned device only by a later
sync, is refused there too, raises the conflict, and that device never holds
it. Older builds refuse nothing of this and keep
serving such an op to everyone.

A device that pinned a claim on an older build and then took such an op has
its log repaired on the first fold after the upgrade: an op of the dethroned
owner dated after his last naming of the heir and before the claim, that is a
transfer, another `set_heir` or a ban of the heir, voids the claim wherever it
folds, so it cannot have been held when the claim was pinned (short of a ban
lifted again before the claim, whose dropping changes nothing but the heir's
roles); those ops are dropped from the log, the heir owns the guild again, and
the guild shows the conflict, since an older build may also have reached the
old owner through an honest revocation that raced the claim. A claim voided by
anything else, such as a ban dated before the naming, is not guessed at: the
guild raises the conflict and keeps the owner it has. Other authority ops a
former owner slipped in under an older build (a role, a ban of someone else)
do not void the handover and cannot be told from honest ones after the fact;
they stay.

The owner's power is the owner's account key, and every device linked to that
account holds it. A linked device the owner has lost but not unlinked can
still sign access ops; unlinking it is what stops it.

One residual is documented rather than closed. Role rules ("deny role X",
"only these roles") read role membership from the ordinary fold, and role
grants are moderators' ops. Someone who once could hand out roles can still
backdate a grant of an allowed role to themselves. Naming people instead of
roles avoids it, and the editor says so when a rule uses roles.

**What deletes history.** An honest client that loses access drops the
channel's keys, leaves its typing topic and any call, and hides it. It deletes
the history it already holds only when the owner excluded that account by
name, or marked it a bot in a channel that keeps bots out. An exclusion that
comes from a role change, or from a state the node is still settling, hides
the channel and keeps what was received, because a deletion cannot be undone.

**Posting** is not cryptographic. Anyone holding the key can seal a frame;
what stops a muted member is that every honest client drops and refuses its
posts, exactly as with a mute, and the composer says "You can read but not
post here". A modified client can still send one, and honest clients will
not show it.

**What it does not do.** Someone who loses access keeps what they already
received, unless the owner excluded them by name (above); a modified client
keeps everything. The
channel's name, its existence and its access record are visible to the whole
guild: what is said in it is not. Builds from before this feature cannot read
a restricted channel at all; the editor counts the allowed members last seen
on such a build.

**Threads and forums.** A thread (a forum post, or one started from a
message) has no access record of its own: it may be read by who may read
every parent it has. One parent is the forum or channel its record names; but
that record is unsigned, so a forged one could move a thread from under a
restricted channel to an open one. A thread's id therefore names its parent:
eight random bytes followed by the first eight bytes of a hash over the parent
and those bytes. Every node finds a thread's restricted parent from the id
alone, whatever the record says or whether it names a parent at all. Threads
made before this have random ids; for those, restricting a channel has the
owner's client sign a `thread_bind` op for each thread already under it. Only
the owner's bindings count, and only for a thread that has no access record
of its own, to a parent that is not itself a thread; the owner can undo one
(`thread_unbind`). A binding by anyone else would be a way to hide a thread
of an open channel from everyone outside some restricted one. Since a
thread's readers are those allowed in all its parents, neither the id nor a
binding can widen a thread. A thread has its own key, wrapped to exactly that
set, and its opening message, which rides the guild-wide announcement of the
new thread, travels sealed under it with the key's grant alongside. The
thread's title is part of that announcement and is seen by the whole guild,
like a channel's name. One case stays open for old threads the owner has not
bound: a node that first learns of one from a forged record naming no parent
takes it for an ordinary channel; its own posts there are then unsealed, and
honest nodes drop them.

**Waiting for the log.** A grant names the governance head its minter
computed the set against. A node that has not folded that op holds back
sealing in the grant's channel and in its threads for up to a minute, then
uses a key of its own or refuses. A minter whose head never arrives is not
waited for again for an hour, so a forged head costs at most a minute per
hour, and a minter whose op was merely slow is waited for again later. The
distrust is one device's judgment and is not shared: other devices wait for
the same minter on their own.

---

## 8. The life of a message

Everything above, in one narrative.

Alice types "hello" in `#general` of a guild she shares with Bob and Carol. Bob
is online. Carol is asleep with her laptop shut.

```
  ALICE                                                            BOB
  ─────                                                            ───
  ① a Message record is built: id, sender = Alice's account key,
     content, timestamp, kind
       │
       ▼
  ② sealed to the GUILD's MLS group at the current epoch.
     Only members' keys open it. Alice's leaf signature authenticates it.
       │
       ▼
  ③ published to gossipsub topic  concord/c/<hash(groupID, channelID)>
     (a name that reveals neither guild nor channel)
       │
       ├──── ④ stored locally: body sealed again at rest under the
       │         store key derived from Alice's seed
       │
       ├══════ peer-to-peer, inside a Noise session ═══════════════►  ⑤ arrives
       │       (direct if punched, through a circuit if not;                │
       │        either way the relay is not an endpoint of it)               ▼
       │                                                     ⑥ MLS.Decrypt →
       │                                                        "hello", plus
       │                                                        authenticated
       │                                                        proof of author
       │                                                              │
       │                                                              ▼
       │                                                     ⑦ stored, rendered
       │
       └──── ⑧ for CAROL, who is offline: the same ciphertext is sealed
                again to her device's mailbox keys (hybrid ML-KEM-768 +
                X25519 if her device advertised it, else a NaCl box), using a fresh
                ephemeral sender key, and deposited at the rendezvous under
                her opaque 16-byte tag. It sits in memory for up to 14 days.
                     │
                     ▼
                Carol opens her laptop → registers → drains her mailbox →
                acknowledges (which is what deletes it) → and, separately,
                asks a connected member for anything else she missed (§11).
```

Two things to underline:

- **Two independent encryption layers, for two different adversaries.** MLS
  protects the message from anyone who is not a group member, including every
  relay and the rendezvous. Noise protects each hop from anyone watching the
  wire. The rendezvous is neither a group member nor an endpoint of the peers'
  Noise session, so it holds bytes it cannot interpret in either layer.
  On an off-grid link (a file carried on a USB stick, `internal/transport`)
  there is no Noise layer. The second layer there is a seal under a key
  exported from the guild's current MLS epoch, with the bundle's day and tag
  as associated data: it keeps a finder or a listener who is not a member at
  that epoch from reading the MLS frame's group identifier, epoch, or a
  commit's roster, but it is derived from the same group state as MLS, so it
  is not independent of it. A seized member device opens the outer layer of
  everything recorded in the current epoch. The design and its limits are the
  "Off-grid links" entry in `docs/IDEAS.md`; the leaks are listed in §13.
- **Edits, deletes, reactions and pins ride the same channel.** They are
  ordinary messages with a `kind` and a target message identifier, equally
  encrypted and equally authenticated. Each re-emits the updated state so every
  peer converges, and because storage is idempotent by message identifier,
  replays are harmless. Authorization is enforced where it can be checked: only
  the original author may edit, matched against the stored sender key, and only
  the author may delete, except that in a guild a member holding Manage Messages
  may delete anyone's message.

---

## 9. Voice and video

### 9.1 Media is peer-to-peer, and Go never holds a media key

Text is small and delay-tolerant. Audio and video are large and real-time, and
the browser already has a well-tested stack for that. So Concord splits the job:
the browser does the media, Go does the matchmaking.

```
   Alice's browser  ══ WebRTC: Opus audio + video, DTLS-SRTP ══►  Bob's browser
        ▲                                                              ▲
        │  SDP / ICE "signalling": how to connect                      │
        └──── relayed as opaque blobs over a libp2p stream ────────────┘
              presence rides gossipsub · Go never holds a media key
```

There is no WebRTC stack in the Go tree: no codec, no track handling, no
mixer, and no DTLS. The keys that encrypt a call are negotiated by the two
browsers and never leave them. Go does forward media in one case, the member
relay of §9.3, and there it moves SRTP ciphertext between two TURN allocations
without any key to open it. The claim is therefore "Go never holds a media
key", which is narrower than the old "media never touches the backend". The old
claim was an absence; this one is a property of the design, and it rests on the
fingerprints in the SDP, which travel over the Noise-authenticated signalling
stream and never through the relay.

**What signalling is.** Two browsers cannot start a call by wishing at each
other. Each must tell the other what codecs it supports and what network
addresses to try: a *session description* (SDP) and a set of *candidate*
addresses (ICE). That exchange is signalling. It is small, and it needs any
authenticated channel at all rather than a special one. Concord carries it over
a dedicated libp2p stream between the two peers, one fire-and-forget framed
payload per message, and carries voice-room presence on a gossipsub topic per
channel with a 3-second heartbeat. So the thing a commercial platform runs a
signalling server for is here just another peer-to-peer message.

**Topology is a full mesh**: every participant opens one connection to every
other. Glare (both sides offering at once) is resolved deterministically by
comparing peer IDs, so exactly one side is "polite" and rolls its offer back.
A *first* offer must never be rolled back, though: in WebKit and Chromium alike
the remote track on that transceiver then never unmutes (WebKit bug 329796),
and in Safari that is silence. So the polite side holds its first offer to a
peer for 0.95 s and answers the impolite side's instead. When a first offer was
rolled back anyway, by a client that does not hold, the side whose offer won
moves its voice to a fresh m-line, which arrives unmuted; a side that had to
roll back asks the other to do the same. A peer that refuses to yield at all
does not wedge the call either: once our own offer has gone unanswered, we
answer the offer we set aside. Video tiles go away when the far side's SDP
removes the track, never on a track's mute. A session nonce rides every
signalling message so a page refresh is distinguishable from a heartbeat, which
is needed because a relayed connection's allocation can outlive the tab and keep
reporting itself healthy for minutes. A mesh is why voice targets small rooms:
it is the bandwidth ceiling of pure peer-to-peer.

**A call belongs to the person, not to one device.** Each device of an account
hears the others in the room's presence like anyone else's, with the count of
media connections its page reports, so a phone knows its desktop has answered:
it stops ringing and offers "In call on *device* · Switch here". Joining from a
second device moves the call. The new device joins first; once it is connected
to somebody, it sends `call_take` over the Notes group, which only the
account's own devices belong to. The device in the call then leaves, and its
goodbye says `moved`. A device never connects to another device of its own
account, since the two would play each other's microphones into one room.
While both are briefly present, everyone else shows one tile for the person
and plays one of them: the newest device that is connected, or before that
the device that was already there. A `call_take` is honoured only if it is
under 30 seconds old, so a copy that arrives again on catch-up hangs up
nothing. It must also name a device of the account that this node's own roster
shows in that call. The voice topic never carries `take`, because anyone in
the guild can publish there. If the old device is still heard in the room a
few seconds after the request (its clock is more than the window off, say),
the new one says so: "Couldn't move the call from *device*". Two devices of
one person that both stay past a switch keep one tile, which carries a
"2 devices" mark.

**Quality is tuned, not left to the default.** Browsers negotiate Opus timidly,
around 32 kbit/s, mono, tuned for a bad phone line. Concord rewrites the Opus
parameters in every offer and answer: fullband 48 kHz, in-band forward error
correction on, discontinuous transmission off, and a configurable bitrate (64
kbit/s by default, clamped to 8–320 kbit/s). Because those parameters describe
what you will *receive*, the sender's own encoder ceiling is raised separately,
and voice is marked high-priority network traffic. A screen share's audio rides
its own media line in **stereo** at a higher rate, because music through a mono
speech codec is the thing everybody notices.

**Screen sharing and camera are independent sources**, each with its own senders
per peer, so either can be added or removed without disturbing the other. Stream
kind (screen or camera) is announced out of band so the UI can lay out focus and
theatre tiles correctly. On platforms that capture no audio with the screen,
Concord can capture the chosen audio input instead with echo cancellation, noise
suppression and automatic gain all off: the Linux "Monitor of *output*" case.
Devices swap with a track replacement rather than a renegotiation, so switching
microphone mid-call leaves no gap.

### 9.2 IP privacy: the state of it

WebRTC connects peers directly. That is the point, and it has a consequence:
each participant learns the others' IP addresses. Among friends this is
unremarkable, and equally true of BitTorrent and most VoIP. For a **meeting link
you paste somewhere public** it is a deanonymization vector: a stranger who
clicks it sees your home IP, and you see theirs.

The standard fix is a **TURN relay**. When a client sets its ICE transport
policy to relay-only it offers *only* relayed candidates, so its real address
never leaves the machine. If both ends relay, media flows client → relay →
client and neither participant sees the other's address. The relay does, since
it has to in order to forward, but the relay is already untrusted infrastructure
that cannot read the media, which stays DTLS-SRTP encrypted end to end. The
trade is moving one piece of metadata from "any stranger with a link" to "the
one node you already bootstrap through". Credentials are time-windowed HMACs
derived from a shared secret, so the secret itself never ships to a client.

Concord implements this, and its history is the reason for its shape.

> In July 2026 the relay on the reference deployment (fly.io) authenticated,
> allocated, reported success, and carried nothing. An ordinary TURN server
> hands each client a relayed transport address on the host and advertises it.
> When both ends of a call relay through the same server, each sends to the
> other's relayed address, so the server sends a packet from one of its own
> ports to its own public address and needs the network in front of it to bring
> the packet back. Fly's edge does not. Allocating involves no such packet, so
> every check that stopped at the allocation called the relay healthy.

The relay was switched off, and calls connected directly. Before that it had
failed once already, worse: with no relay address configured it advertised
`0.0.0.0`, allocation succeeded, the app forced relay-only transport for guest
meetings and "hide my IP", and those calls had one useless candidate. Chat kept
working, because chat is libp2p rather than WebRTC; audio never arrived.

The relay now removes the packet that needs the hairpin
([CALL-RELAY.md](CALL-RELAY.md)). In a Concord call both ends allocate on the
same node, because each asks the rendezvous it bootstraps through. So an
allocation's relayed address is a queue in the relay's own process, the in-memory
switch the member relay already used (§9.3), and a packet from one allocation to
another never leaves it. The addresses come from 198.18.0.0/15, which no device
can reach any other way. The relay binds no relayed socket and has no code path
that sends to an IP address, so "no open relay" and "no pivot into the operator's
network" are properties of the program rather than filters that must stay
complete. A relay on a laptop, behind a NAT, or behind a proxy edge behaves as one
on a host with a public address.

Two rules carry the lesson of July. **A dead relay is worse than no relay**: no
relay means calls connect directly, which loses IP privacy and keeps the call;
a dead relay that is listed silences every call that needs it. And **no check
may stop short of carrying bytes**. The node proves its relay to itself at start
and every ten minutes, two allocations through its own listener with datagrams
both ways, and `/turn` lists the relay only while that passes. A new relay is
staged: it is listed only when the operator sets `CONCORD_TURN_ADVERTISE=1`,
after `scripts/release-rendezvous.sh relay --staged` has carried bytes through
the real edge from outside. A release with a built-in rendezvous runs the same
probe against every relay that rendezvous lists, with no way to waive it. The
reference deployment lists its relay since 2026-12-15, after a staged load
probe; CALL-RELAY.md, "Listing", says what was required first and what was
left to follow. An app asks for its call servers again every three minutes
while a call is up, since a credential must begin within five.

A credential names a room, a random token the two ends of one peer connection
share, and the relay connects only allocations of one room, four at most. It must
be first used within five minutes of being issued and then lasts the call, up to
twelve hours. The relay holds each allocation to 512 kbit/s, itself to 8 Mbit/s
and 64 allocations, each client address to eight connections and four
allocations, and itself to a daily byte budget (10 GB by default), past which it
takes no new allocation and leaves `/turn`. What the operator of a relaying
rendezvous learns, and what "hide my IP" therefore means, is tabled in
CALL-RELAY.md: hidden from the people in the call, not from the relay.

When no media relay is available, calls connect directly. The privacy page
leaves "hide my IP" as a preference — greying it out locked the switch, and
left it stuck on if it had already been flipped — and says in plain words that
a connected rendezvous is not a media relay. Creating a meeting, and the guest
page, warn the same way. Joining a call does not toast "no relay". If they
asked to hide their IP and TURN is missing, the app says so once. Nothing
silently pretends.

One more note about outbound contact during a call. Two peers behind NAT need
each side's external address, and a browser only learns that from a STUN server.
The rendezvous can be that server (`cmd/rendezvous/stun.go`: UDP, Binding only,
off unless `CONCORD_STUN_PORT` is set, independent of the relay), and when it
is, a call asks nobody else. When it is not, a call asks nobody at all: two
peers behind NAT then relay through the rendezvous or, with no relay, do not
connect. The app used to add a public Google STUN server here, and the shipped
rendezvous listed the same one, so every call start told a third party the
caller's IP. That server is now behind a switch the user owns, **No third-party
call servers** in Privacy & safety, on by default
(`frontend/src/lib/callice.js`); the rendezvous never lists it. The price of the
default is connectivity on a rendezvous that has not opened the one UDP port,
and it is paid there rather than in telling a company who is calling.

**The rendezvous STUN responder is live** on the reference deployment, so calls
between two home routers get server-reflexive candidates. What it cannot fix is
a phone on mobile data: the carrier's NAT gives each destination its own
external mapping, so the address STUN reports is not the one the other peer
must use, and no candidate pair answers. That case is what §9.3 is for.

**A future optional SFU**, a *selective forwarding unit*, which forwards frames
without decoding them, could scale rooms beyond what a mesh allows while
forwarding still-encrypted frames, so it would not become trusted. It does not
exist yet.

### 9.3 The member relay: a desktop in the call carries it

A phone behind carrier NAT and a desktop behind a home router often have no
working ICE pair at all. The relay that connects them is not a server anyone
rents: it is the desktop, which is one of the two people in the call, reached
through the libp2p connection the two cores already hold for chat and
signalling (`internal/mediarelay`).

```
phone webview --TURN/TCP, loopback--> phone core --libp2p stream--> desktop core (pion/turn)
                                                                          | in-memory switch
desktop webview --TURN/TCP, loopback--------------------------------------+
```

The desktop runs pion's TURN server in-process. Its clients arrive as libp2p
streams on `/concord/mediarelay/1.0.0` rather than as TCP connections, and its
relayed addresses are in-memory queues rather than UDP sockets. Each allocation
gets an address of its own in 192.0.2.0/24 (then 198.18.0.0/15), ranges no
webview can reach any other way; one address per allocation matters because a
TURN permission is granted per IP, and the relay admits a permission only
towards a live allocation of the same call. Both webviews allocate on that one server,
so the packets between their two allocations never leave the process. The relay
binds no UDP port and has no code path that sends to an IP address, so it
cannot be an open relay, an amplifier or a pivot; a test counts the process's
UDP sockets while it relays. The phone side is a loopback TCP listener per call
that copies bytes into the stream; it parses no TURN.

**Who may use it.** Before a byte of a stream is read, its Noise-authenticated
peer must be a member of a guild this node shares or a known contact, and not
blocked. The first frame names a channel, and the desktop checks by its own MLS
roster that the requester may take part in that channel's calls (`callMember`),
that the requester is in this node's voice roster for the room, that this
node's own page has opened a connection to it (the page is what knows who is
past a lock), and that the desktop is itself in that call: in this first stage
it relays only calls it is an endpoint of. The answer is a TURN credential minted for that
peer ID and that call, refused from any other connection: the TURN
authentication handler maps each stream's synthetic client address back to the
peer it came from. A credential must be used within 60 seconds and then lasts
as long as its peer keeps passing the roster check, which runs again every 30
seconds; a removed or banned member loses the relay within one check, closing
for this service the gap in §13. Quotas: 8 tunnelled streams per node, 4 per
peer per call, 16 streams still in their first frame, a per-peer rate on opening
streams, 4 credentials per peer per call (the oldest one no live connection
uses is retired), 4 Mbit/s per allocation and 20 Mbit/s per node, datagrams of
at most 2 KiB, all enforced by dropping, never by queueing. A connection that
has not authenticated within 5 seconds is cut, and so is one idle for 30.
Identify advertises the protocol to every peer it talks to; libp2p offers no
per-peer protocol list, so a stranger learns that a desktop serves, and is
refused at the gate.

**Which relay.** Both ends must allocate on the same server, because a relayed
address means something only inside it. Each side decides alone: whichever end
serves (identify publishes the protocol only while the switch is on), and if
both do, the lower peer ID. The relay is one more ICE server for that one peer
connection (`CallRelayFor`); its candidates have the lowest priority, so it
carries a call only when nothing direct connects. It is not a third party, so
"No third-party call servers" does not apply to it.

**Over the rendezvous circuit.** When the two cores have no direct libp2p
connection either, the tunnel rides their circuit through the rendezvous as one
more stream. The rendezvous then carries call ciphertext, as it already carries
chat. The page holds video to 300 kbit/s on such a path and the relay drops whole
media frames above 512 kbit/s each way on a connection that rides a circuit, so voice comes first and the
rendezvous's small machine is not asked to carry video calls. The client gives
hole punching a second before it commits a tunnel to a circuit, since a stream
stays on the connection it was opened on. libp2p prefers QUIC where both ends
listen on it, and the tunnel does not force a transport.

The caps are for the rendezvous's sake, so they apply only to a circuit
through a rendezvous (a hop this node bootstraps through, or one it cannot
read; `SharedCircuit` in `internal/mediarelay`). A circuit through a member's
machine, or a relay that is the user's own desktop on a direct connection,
carries video uncapped.

**Screen shares.** A share asks for at most 1920x1080 at 30 fps and goes out
at up to 2.5 Mbit/s with the "balanced" degradation preference, so a starved
encoder gives up size before smoothness (`_capVideo` in `lib/voice.js`).
Chromium treats a screen capture as detail content and, left alone, holds its
resolution and drops frames: on a 300 kbit/s circuit a 1080p share with a video
playing in it went out at 4.9 fps (voice-share-framerate spec), which is what
a phone watching a desktop's share over the rendezvous saw. On a capped circuit
a share now goes out at most 540 lines high, at 15 fps, with
"maintain-framerate": 15 fps at 960x540 in the same spec. "Copy call
diagnostics" lists each video stream's codec, size, frame rate, encoder or
decoder, and quality limit, and whether a circuit cap is on.

**What it costs in delay.** A libp2p stream is reliable and ordered, so a lost
packet on the tunnel's path stalls the stream for one retransmission rather
than costing one audio frame. Measured with Chromium, relay-only ICE, the
tunnel over loopback under netem (delay applied in each direction, loss on
every packet of the tunnel's port), 30 seconds of a tone:

| libp2p transport | added delay each way, loss | connect | RTCP RTT | jitter buffer | concealed | lost |
|---|---|---|---|---|---|---|
| QUIC | none | 100 ms | 1 ms | 31 ms | 0.00 % | 0 |
| TCP | none | 200 ms | 1 ms | 32 ms | 0.00 % | 0 |
| QUIC | 80 ms, 1 % | 601 ms | 160 ms | 185 ms | 0.66 % | 0 |
| TCP | 80 ms, 1 % | 701 ms | 191 ms | 197 ms | 0.60 % | 0 |
| QUIC | 80 ms, 5 % | 601 ms | 161 ms | 462 ms | 1.74 % | 0 |
| TCP | 80 ms, 5 % | 701 ms | 330 ms | 410 ms | 2.02 % | 0 |

No packet is lost end to end, since the stream retransmits; loss turns into
delay instead, which the jitter buffer absorbs by growing. At 1 % loss the call
is indistinguishable from a clean 160 ms path; at 5 % the buffer passes 400 ms
and about 2 % of samples are concealed, which is audible as a lag rather than
as dropouts. QUIC keeps the round trip flat under loss where TCP's doubles,
because QUIC streams do not block each other and its loss recovery is quicker.
The circuit through the rendezvous adds its own round trip to these; it is not
in the table because it was not simulated here.

**Settings.** "Carry my own calls through this computer" (Privacy & safety) is
on by default on desktops; a phone never serves. Relaying for friends' calls,
with the relay named in signalling, is the next stage and will be off by
default.

**The call log.** Each device keeps a small record of its own calls, so a call
that would not connect can be understood afterwards from the device alone
(internal/calllog): states, the kinds of path ICE found (a candidate's type and
whether its address is private or public, never the address), the relay asked
for and granted, failures and timings. Peers and calls appear as short hashes
of their IDs keyed with a secret drawn at each start and never written, so the
lines of one run can be followed but nobody holding the file can test it for a
peer ID they know. Every event, from the core or the page, passes one allowlist that
drops any event or field it does not know, keeps only short tokens, numbers and
booleans, and strips addresses, URLs, host names and anything token-like from
error text. The file is `calls.log` in the config directory, owner-only (0600),
at most three files of about 1.7 MB. It is on by default and can be turned off
or deleted in Privacy & safety. Nothing in it leaves the device.

---

## 10. Guests: joining with no account

Sometimes the person you want in a call should not have to install anything: a
client, a contractor, somebody who will be in one meeting. Guests are that path,
and they are the one place Concord relaxes its trust model, so the relaxation is
bounded on every axis.

### 10.1 How it works

```
   HOST (a full Concord peer)                                 GUEST (a browser)
   ──────────────────────────                                 ─────────────────
   creates a "meeting" guild, mints a link:
     https://<gateway>/guest#h=<host peer id>&k=<32-byte secret>
                    ▲                └───────────┬───────────┘
                    │                     in the URL FRAGMENT, which a
                    │                     browser never sends to the server
                    │
                    │            guest opens the link ──────────────┐
                    │                                               ▼
              ┌─────┴──────────────────────────────┐      one self-contained
              │        RENDEZVOUS GATEWAY          │      page, hard CSP,
              │  serves the page; upgrades to a    │◄──── nothing external
              │  WebSocket; pipes it byte-for-byte │      TLS
              │  into a libp2p stream to the HOST  │
              └─────┬──────────────────────────────┘
                    │  Noise
   finds the link ◄─┘  by its id; the frames inside are
   sealed between the page and the host (§10.3).
   The host runs the whole session and is the
   guest's crypto endpoint into the MLS group
```

The gateway is a **dumb pipe**: it dials the host (reachable because the host
holds a relay reservation with that very node), forwards newline-delimited
frames in both directions, and keeps no state. It never sees the link's secret
and cannot read the frames it forwards.

The secret `S` is **32 bytes** from a cryptographic random source; minting fails
rather than fall back to anything weaker. The page derives two values from it
with HKDF-SHA256: a 16-byte **link id**, sent in clear so the host can find the
link, and a 32-byte **link key** `K`, which never leaves the page. The host
keeps each link (`S`, guild, channel, expiry, history switch, guest cap, the
guests admitted and those banned) in the `guest.links` setting. Settings are
not encrypted at rest, so a stolen device yields `S` and a seat in the meeting
until the link expires. A link mailed out on Monday still works on Wednesday
after the host has restarted, and changing a meeting's lifetime keeps the same
`S`, so a link somebody already has keeps working. Expiry is checked at the
door and polled during the session. Lifetimes are a short menu (an hour, a day,
a week, a month) with a hard ceiling, because a host picks "office hours all
week" rather than solving a duration puzzle, and a fixed set is also what stops
a peer talking your client into keeping a room forever.

A link is **limited** and **revocable**. It admits at most five distinct guests
(two for a booking room): the page keeps a random guest id per link in local
storage, a new id is refused before the knock when the link is full, and a
returning id does not use another slot (it still knocks if the meeting is
locked). **Remove from call** bans that id for that link. **Revoke** deletes the
link and ends every session in the meeting at once, including guests still
knocking or mid-handshake, with a sealed `end`; the host's mesh closes the
guest's peer connection. The link is re-checked after the guest's `join` and at
admission under the same lock revoke takes, so a revoke during the handshake or
the knock wins. For an event's room only the node that hosts it (`GuestHost`)
can revoke, because `S` lives there; it mints a fresh link and stamps it on the
event. Booking rooms are revoked by cancelling the booking. Links in the old
`#t=` format are dropped on load, event rooms are re-stamped and outstanding
booking rooms are re-minted with a note to the host that the visitor's link
changed; the page refuses a `#t=` link without sending the token.

### 10.2 What a guest can and cannot reach

**Can:** send and read chat in one channel of one meeting, from the moment they
are let in (the last 30 messages too, if the host turned that on for the link;
it is off by default); join the call with audio; turn on camera; share their
screen.
They appear in the roster explicitly labelled as a guest, under a self-asserted
display name that is sanitized of characters that could fake formatting or a
mention.

**Cannot:** reach any other channel (there is no frame that changes channel);
reach any other guild; read history beyond those 30 messages; hold an identity,
a key package, or a leaf in the MLS group; be verified; appear in a member's
contact list; or persist beyond the meeting.

The bounds are explicit: at most 5 guests per meeting and 5 distinct guests per
link, 24 bytes of display name, 2000 bytes per message, a chat rate limit of 5
messages refilling one per second, a separate and much larger bucket for
signalling, a 20-second window to say hello, 8 handshakes in progress per link
and 64 per node (these do not count against the guest cap), 64 KiB per frame, a
30-minute idle timeout outside a call and 3 hours inside one.

A meeting can be **locked**, in which case an arriving guest *knocks* instead of
joining. A knocking guest is registered (and counts against the cap) but
completely inert: no chat, no history, no roster, no signalling, no call, until
admitted, re-checked at the point of delivery as well as at the gate. The lock
is a **lease** rather than a flag, re-announced every few seconds while it is on,
so a host that crashes or reloads unlocks itself instead of leaving a door
nobody alive can open.

### 10.3 The guest leg's encryption, and its cost

The frames between page and host are sealed. The page opens with
`{"type":"hello","v":2,"link":<link id>,"gn":<16 random bytes>,"gpk":<ephemeral
P-256 key>}`; the host always answers `{"type":"chal","hn":…,"hpk":…}` with its
own fresh nonce and ephemeral key, for a live link, a dead one or an unknown one
alike, so the gateway cannot tell them apart. Both sides compute `Z` by ECDH and
derive one AES-256-GCM key per direction with HKDF over `K ‖ Z`, salted with
`gn ‖ hn`, the info binding the version, link id, host peer id and both
ephemeral keys. Every later frame is `{"type":"e","c":…}`: a record whose nonce
is a per-direction counter the receiver demands in order, over JSON padded with
spaces to a multiple of 256 bytes. The guest's first record, `join` (name and
guest id), proves it holds `K`; if it fails to open, or the link is unknown,
expired or revoked, the host closes the stream without a word, so every failure
looks the same. After `chal` both sides drop any clear frame, and the page shows
its own text for the one clear frame the gateway may send before it ("host
unreachable"), never that frame's prose. `K` authenticates; `Z` gives forward
secrecy, so a link that leaks later does not open a visit someone recorded.
WebCrypto exists only in secure contexts, so the page refuses to connect
elsewhere. The full design and its review are in `docs/dev/guest-e2e.md`.

The gateway therefore sees metadata (§6.3) and ciphertext. **What it can still
do is serve a modified page.** The page is served `no-store` from the gateway
and reads the secret from the fragment, so an altered copy served to one IP,
once, would read everything that guest sees and says: members' messages in the
meeting while the guest is present, the call, and history if the host enabled
it. Whoever terminates TLS in front of the gateway has the same power. The
meeting dialog says this where the link is minted. Serving the page from a
second origin would narrow it and is future work.

The host's node is the guest's only endpoint. Guest chat is MLS-encrypted onto
the guild's topic: the host opens the guest's record and seals it on their
behalf, with the message marked as a guest message and carrying the guest's
self-asserted name as decoration. A member reading it should understand it as
the UI presents it: *somebody who called themselves this, relayed by the host.*
The host can read the guest's messages, as before, and that is why guests are
meeting-scoped, single-channel, capped, and labelled.

Guest media is ordinary WebRTC between the browser and the host's app, DTLS-SRTP
encrypted, never through the rendezvous's pipe. The DTLS fingerprints travel in
sealed SDP, so a TURN relay cannot swap them; with a relay (meetings ask for
it) the relay carries only SRTP ciphertext. With no relay available, the guest
page says the call is direct in plain words rather than quietly exposing the
guest's address.

**Booking** (the booking gateway) gets a lighter version. The booking link is public
by design, so the only secret is the meeting URL the host returns: the page
sends an ephemeral P-256 key with the booking and the host seals `{meetingURL,
ics}` under HKDF of the ECDH result, salted with both keys. The keys are not
authenticated, so this holds against a node that only reads; one that rewrites
the exchange gets the URL and, knowing the visitor's name, could knock as the
visitor. The host should treat a booking knock as unauthenticated.

---

## 11. Storage, history, and catching up

### 11.1 On disk

Your history lives only on your own devices. Locally it is a **SQLite database**
(pure Go, no C toolchain), and what is protected is specific rather than
hand-waved:

- **Message bodies are sealed** with NaCl secretbox under a key derived from your
  seed by HKDF with the label `concord-store-v1`, with a fresh nonce per write. A
  stolen database file yields no readable messages.
- **Attachments are sealed under their own per-blob key**, which is not in the
  database at all; it travels inside the (sealed) message body. See §11.3.
- **What stays in the clear** is worth reading twice, because "encrypted at
  rest" is often heard as more than it is: sender account keys, display names,
  timestamps, message kinds, reply and pin state, reactions with the fingerprint
  that made them, guild and channel names, categories, profiles including
  avatars and banners, custom emoji images, nicknames, read state, the signed
  governance log, settings, delivery and read receipts, the messages you deleted
  for yourself, and your pinned and archived chats with their timers. The
  conversation gallery adds one fact per
  attachment: which message carries a photo, a video or a file, in which
  channel and when (the attachment's name, size, blob id and key stay in the
  sealed body). A channel panel adds, per register, the panel's anchor id,
  the writer's account key, the slot, the revision, the kind of widget and the
  writer's time; the item or value itself stays sealed. Also outside the database: the MLS group state
  directory. So a stolen laptop without the passphrase yields the *shape* of your
  social life, who and where and when and in which rooms, while message content
  stays sealed. §13 states this as a gap rather than leaving you to infer it.
- **Edits keep their history.** Each device keeps the earlier bodies of a
  message it received, sealed like the message, up to 20 versions or 64 KiB a
  message, so that "(edited)" can show what it used to say. A device keeps only
  versions it received itself; there is no protocol for fetching them.
- **Deletion depends on who may reveal it.** A deleted message leaves a
  tombstone row. Its body is overwritten with a sealed empty string on every
  device except those whose account holds Manage Messages in a guild that has
  moderators: those keep the sealed body so that a moderator can reveal the
  original, until **Empty trash** in Privacy & safety overwrites it. A direct
  message has no moderators, so there a delete erases the body on every side.
  The decision is made once, when the delete is applied
  (`erasesDeletedBodies`). The earlier versions, reactions, receipts, bookmark
  and pin go in the same transaction, and the database runs with
  `secure_delete` on, so freed pages are zeroed rather than left readable. A
  device on 0.60.x keeps the body of every deleted guild message; the first
  start of 0.61 on a device that skipped 0.60.5 clears what deleted rows hold,
  once, as 0.60.5 did.
- **Delete for me is a hide.** It is a per-message register synced to the
  account's own devices through the Notes group; nothing is sent to the
  conversation, and the body and its attachment stay on the device, sealed,
  so that Undo works.

**Search is local-only and has no index.** It walks your own messages newest
first, decrypts each body, and matches in memory, stopping as soon as it has
enough results. That is slower than a server-side index and it is the entire
point: the query never leaves your machine, and a server-based application
structurally cannot offer you that. Unread counts are computed with SQL alone,
decrypting nothing. **Export** dumps a channel to Markdown, because your data is
yours.

### 11.2 Catching up with nobody holding anything for you

With no server buffering messages, a peer that was offline has to ask. The
protocol is a direct peer-to-peer request:

```
   Bob was offline ─────────────────────────►  Bob reconnects
      (missed messages, a rename, two                  │
       new roles, a membership change)                 ▼
                          "for guild G: I am at epoch 7, and here is my
                           latest timestamp per channel"
                                                       │
                                       ◄───────────────┴─────────────────
                                       ① MLS commits after epoch 7, in the
                                          clear (they are signed public
                                          messages, and are re-authorised
                                          on arrival as if they had come
                                          live)
                                       ② one payload, MLS-ENCRYPTED to the
                                          group at the responder's epoch:
                                          messages, profiles, categories,
                                          emoji, GIF-pack records,
                                          governance operations
                                                       │
                                                       ▼
                          applied idempotently by message id; the UI fills
                          in the gap
```

Details that matter:

- **The cursor is per channel**, taken as the latest of *sent* and *updated*, so
  a reaction or a pin on an old message brings it along too. It is backdated by
  five minutes to absorb clock skew between two machines that trust no clock.
- **The responder answers only members**, checked against the connection's
  authenticated identity. Membership is not a courtesy here: add commits carry
  joiners' key packages in the clear, so serving them to a non-member would leak
  the roster.
- **Everything is bounded**: 200 messages per channel per response, a 700 KiB
  payload budget under a 1 MiB transport frame, two rounds per guild per peer, a
  20-second timeout. Truncation is safe because whatever is saved advances the
  cursor and the next round continues from there.
- **Epoch gaps are reported, not papered over.** If the responder's commit log
  cannot bridge the requester's epoch to its own gaplessly, it says so, and the
  requester marks the guild out of sync and heals by re-admission (§7.5).
- **Sync is not only on reconnect.** It runs on peer connect, on a periodic
  anti-entropy loop, whenever applying a live commit fails, and when the OS
  resumes the app. Peers holding the sync-host permission are asked first.

**The trust boundary, stated plainly.** A catch-up response is the serving
member's copy of their own disk. They are not a witness to any of it, and the
design no longer asks them to be for the parts where authorship matters.

**Every message carries its author's own signature.** It covers the message's
id, its channel, the author's account key, the display name, the kind, the
reply target, the base direction, the send timestamp and a hash of the body,
and it is checked against the key the message itself names as sender — no
roster lookup, so it still verifies years later on a peer that has never met the
author and cannot ask anyone. Forging a message attributed to Alice therefore
needs Alice's private key. A message whose signature does not verify is refused
outright, on the live lane and the catch-up lane alike.

An *edit* is the one mutation that changes what a signature covers, so the edit
action carries a second signature: the author's, over the target row as it will
read once applied. Only the author can produce it, and the receiving peer
rebuilds the signed form from its own copy of the row before checking it.

What the signature deliberately does not cover is state that happened to the
message afterwards — deleted, edited, pinned, its reactions. That is governed by
the rules below rather than by the author's pen, and a tombstone carries no
signature at all, because its body is gone and there is nothing left to attest.

Three gates sit on top of that. MLS commits are re-authorised through the §7.4
governance gate as the epoch advances, so a member cannot smuggle in an
unauthorised membership change. *Destructive* reconciliation — tombstoning,
overwriting, replacing reactions, or overwriting an already-known profile — is
restricted to the guild owner or a member holding the sync-host permission; an
ordinary member may only fill gaps. And pack records prove their own authority
(§12).

**The residual, stated as plainly.** A signature that is absent cannot be
distinguished from one that never existed. Every message written before this
field did, and everything a peer running an older build holds, arrives unsigned,
and refusing those would delete history rather than protect anybody. So an
unsigned message that arrives through catch-up is stored and **marked**: the
client shows it as unverified beside the timestamp, because the name on it is
the serving member's claim and not a proof. Refusing unsigned messages outright
becomes possible only once the field is everywhere, and that is a later
decision, not this one.

What can be refused now is refused. Every build since 0.58 signs every message,
so an account's unsigned messages all come before its first signed one. A
device keeps, per account, the date of the earliest message it has seen that
account sign, on either lane. An unsigned message that another member serves
under that account's name, dated on or after that, is not history and is
dropped, as the live lane drops an unsigned frame from an account it has seen
signing. What is still stored and marked is what could be honest: a message
dated before the account began to sign, or under a key never seen signing. A
marked message is never news whatever date it carries. It raises no
notification, mentions nobody, is in no inbox, and reaches no bot as a new
message. The date on it is the serving member's to choose, and all it buys is
a marked line in the past.

### 11.3 Attachments

Images and files never travel inline. Each is sealed with a fresh random key,
content-addressed by the SHA-256 of its *ciphertext*, and referenced from the
message body by a token carrying the blob identifier and the key. The key lives
only inside the (MLS-encrypted, then at-rest-encrypted) message, so the reference
is a **capability**: holding it is what lets you decrypt, and the ciphertext is
useless without it.

Fetching walks connected members of the relevant guild one at a time rather than
fanning out, verifies the hash before storing, and moves on if it does not match.
Serving is ungated on purpose: any peer that asks gets the ciphertext, because it
is meaningless without the key and the 256-bit identifier is unguessable. The
payoff is that every member who has viewed an image becomes a source, which is
what keeps pictures loadable after the sender goes offline. Caps: 5 MiB per
inline image, 25 MiB per generic file, a 1 GiB local cache evicted
least-recently-used. Deleting or hiding a message does not drop its blob: the
same blob may back other messages, so it leaves under the same eviction.

**Pictures are cleaned before they are sealed.** `internal/imgmeta` walks the
container of a PNG, JPEG, GIF or WebP and copies only the parts that make up
the picture, so the pixels are unchanged and location, camera details, dates,
thumbnails, XMP, IPTC and comments are left behind; the colour profile stays,
and so does the orientation, as a 32-byte tag. Every route meets it in the
core (`internal/app/imageclean.go`): the composer, paste, drop, share sheet,
GIF search, profile and guild pictures, stories, emoji and an imported chat
export. A HEIC or AVIF picture the renderer can decode is redrawn as a JPEG
before it is sent; one it cannot decode goes as a file. Files are cleaned in
`internal/bmffmeta` when they are ISO base media (MP4, MOV, M4A, HEIC, HEIF,
AVIF): the index box is rebuilt without location, device details, dates and
the tracks that are neither picture nor sound, and every chunk offset is moved
to match, or the file is refused. A refused file, a video with text tracks, a
video container nothing reads (Matroska, WebM, AVI, MPEG streams, ASF, FLV)
and TIFF, raw, JPEG XL and JPEG 2000 pictures are held for the person's choice
(`internal/app/attach.go`, `frontend/src/lib/mediastrip.js`). What is left
(documents, other audio, unknown bytes) is sent as it is; the composer asks
the core (`FileGoesAsIs`, from the file's first 64 KiB) and shows a line
saying so before the send.

**Pictures are made smaller, then previewed.** Right after cleaning, a chat
picture goes through `internal/imgscale` (`internal/app/imagescale.go`). A JPEG
or PNG longer than 2048 pixels on its long edge is scaled down to 2048 by
averaging the area each output pixel covers, in linear light with
premultiplied alpha, and encoded again: JPEG at quality 85, PNG for a PNG (a
screenshot keeps its edges and its transparency). A JPEG inside the limit but
over 1 MiB is re-encoded at quality 85 and kept only if that made it smaller.
The colour profile and the orientation tag are copied across from the
cleaned header, so the picture looks and stands as it did; nothing else
survives, because the output is encoded from pixels, and the stripper runs
over it again regardless. GIF, WebP and APNG go as they are: an animation
stays one, and the standard library has no WebP encoder, so JPEG is what
every target decodes. A photo may come in at up to 25 MiB to be scaled; what
is sealed is held to the 5 MiB inline cap. "Send original" in the composer
(`SendOriginalAttachment`) skips the scaling and the re-encode for that one
picture, and its metadata is removed all the same.

Decoding is the part that reads hostile bytes, so it is bounded before it
starts and while it runs. The header is read first, and a picture over 16384
pixels on a side or 50 megapixels in all is never decoded: a few kilobytes of
PNG can claim a picture that takes gigabytes. One decode runs at a time in the
process, so a burst of sends costs one picture's memory, not many. Each call
has a 20-second deadline, past which its result is dropped. A decoder panic
is recovered. Whatever goes wrong, the cleaned picture is sent as it would
have been before this existed.

A picture that is still well over the preview's size (its long edge over 720
pixels, and over 96 KiB unless it was just scaled) gets a preview 480 pixels
on its long edge, a JPEG at quality 72 (PNG when it has transparency), sealed
as a blob of its own. The image token is not changed, so every build shows
the full picture. The preview is named in a rider right after the token:

    ![image](concord://attach/v1/...)[lp](concord://lp/v1/<base64url JSON>)
    JSON: [{"pv":"<full blob id>","i":{"b":"<preview blob id>","k":"<keys>","t":"jpeg"}}]

The `[lp]` rider is the retired link-preview form. Every release since v0.61
removes it wherever a body is shown and draws nothing from it, and those
releases' stores already read `i.b` out of it as a blob the message names
(`store.BlobIDsIn`), so an older member keeps and serves the preview blob like
any other while showing only the full picture. Builds before v0.61 print the
rider as text under the picture. It is inside the same signed, MLS-encrypted
message as the token, and the preview is content-addressed like any blob, so
it is as authentic as the picture it stands for. Receivers
(`frontend/src/Attachment.svelte`) draw the preview first, and fetch the full
picture when it is opened, saved or copied, or when at least half of it is on
screen and the frame is wider in device pixels than the preview: a fast scroll
past a channel of photos costs only their previews. A rider whose fields do
not have a token's shapes is no preview.

Which preview stands for a picture is a claim of the message that carries
it, and nothing else: anyone in the channel can post the same picture's
token with a rider naming a preview of their own. So the renderer caches a
preview under its own blob id, never under the full picture's
(`cachedPicture` in `frontend/src/lib/attachments.js`), and a reply quote
draws the preview only its quoted message's own token names; the media
gallery and the composer's recent pictures draw full pictures only. A
sender can also make a preview that shows something other than the
picture, so reporting never relies on one: the report dialog fetches and
shows each picture's full file, and the evidence it exports names pictures
by their full blob ids, listing any preview apart as the sender's claim.
The lightbox, save and copy always use the full picture.

Before decoding, `imgscale` bounds memory from the header three ways: each
side at most 16384 pixels, at most 50 million pixels, and at most 256 MiB
for the decoded buffers, estimated from the header's colour model (16-bit
RGBA is eight bytes a pixel) plus, for a progressive JPEG, the coefficient
buffers the decoder holds until its last scan.

**A video carries its own poster.** While a video waits in the composer, the
renderer draws a poster from its first good frame (`frontend/src/lib/poster.js`:
a few moments in the first seconds are tried and the first that is neither
near-black nor flat wins), at most 960 pixels on its long edge, and measures
the clip's size and length. `SendVideo` cleans the poster like any picture,
holds it to 512 KiB and 1920 pixels a side from its header alone (it is never
decoded in the core), seals it as a blob of its own and names it in a rider
right after the unchanged file token (`internal/app/poster.go`):

    [file](concord://file/v1/...)[lp](concord://lp/v1/<base64url JSON>)
    JSON: [{"po":"<video blob id>","i":{"b":"<poster blob id>","k":"<keys>","t":"jpeg"},"w":640,"h":360,"d":6041}]

The `[lp]` rider is the retired link-preview form: every release since v0.61
removes it wherever a body is shown and draws nothing from it, and those
releases' stores already read `i.b` out of it as a blob the message names
(`store.BlobIDsIn`), so an older member keeps and serves the poster while
showing the video as it always did. A video sent before the poster was ready,
or by an older build, has none, and the player shows the clip's own first
frame. With a poster the player fetches nothing until the video is played.
The players themselves (`VideoAttachment.svelte`, `AudioAttachment.svelte`)
paint playback position from a requestAnimationFrame loop that runs only
while something plays, straight into a CSS variable, with no per-frame
component state.

---

## 12. Assets: why nothing is fetched at runtime

Concord bundles a lot: 3,720 Twemoji SVGs, 143 animated emoji, 101 meme
templates, and eight typefaces in 22 subsetted WOFF2 files. That is roughly 25 MB
of the binary. (The meme templates are the one optional set: they live in
`frontend/public/memes/`, and the editor falls back to bring-your-own images when
that directory is absent.)

The principle: no webfont, icon or image is ever fetched at runtime. A request to
a font host or an image CDN on every launch tells that host your IP address and
the moment you opened the application. Repeat it daily and it is an activity log
kept by a third party you never chose, describing an app whose entire purpose is
that no third party knows anything. There is no way to have this feature and the
CDN. So the assets ship in the binary, every stylesheet reference is same-origin,
and the favicon is an inline data URI rather than one more request.

The same reasoning shapes four features that *could* have been remote:

- **Guild GIF packs and custom emoji.** A guild curates its own collection.
  Records travel on the guild's meta topic (MLS-encrypted); the images ride the
  ordinary encrypted-attachment path (§11.3) and post as ordinary image
  messages. Nothing leaves the machine, and searching a pack is a local string
  match.
- **Link cards** are built by the sender, once, when the message is sent,
  and only after the sender has said yes: the first link goes out bare and the
  app asks, and Privacy & safety holds the same choice. The core fetches the
  page, or YouTube's or Vimeo's oEmbed and the video's picture server, behind an SSRF guard with a 6-second
  budget and a 512 KiB cap, redraws the picture as a JPEG of at most 480×270,
  and appends the card to the message as markdown that 0.60 already renders: a
  titled link with the domain, and the picture as an ordinary sealed
  attachment. The author's signature covers it, and readers fetch nothing
  (`internal/app/linkcard.go`). A YouTube link with no card is a placeholder
  that contacts nobody until it is tapped, and playing loads from
  `youtube-nocookie.com`.
- **Game box art.** A profile can list the games you play, and Steam's public
  storefront has the covers. Those are images on Valve's CDN, fetched by the app
  itself, so rendering one hands Valve your IP and the time — and a profile card
  would do it with no click at all, which is the link-preview problem wearing a
  different hat. So covers are **off by default** and collections render a
  gradient generated from the title hash instead; the fallback was designed to
  stand on its own rather than to look broken, which is what makes the default
  affordable. The backend also allowlists the cover URLs it will store
  (`validGameCover`), because an arbitrary-host URL in a profile would be a
  deanonymizing beacon aimed at everyone who opened your card. The allowlist
  bounds *which* third party; the switch is what bounds *whether*.
- **Game title search.** The same profile section can suggest real titles while
  you type, from the same storefront. This one is not an image but a *query*,
  which is worse: autocomplete asks again on every keystroke, so a title
  half-typed leaves the machine along with the IP behind it. It is **off by
  default** too, and the editor works without it — type a title and it is added
  as written. The switch lives in the Go service rather than in the interface
  (`internal/app/offdevice.go`), because a preference in the webview guarding a
  backend that still holds the code to make the call is a promise, not a gate.
  An install that already had a game collection when the switch arrived keeps
  the feature on, on the evidence that it had been using it; the decision is
  recorded once rather than re-derived, so emptying the collection later does
  not retract it.

### How a pack record proves its own authority

A GIF-pack entry and a custom emoji are not authorship, they are **authority**:
somebody holding manage-guild put an image in the guild's shared assets, where it
renders in every member's picker. Both lanes have to establish that, and for a
long time only one of them could.

```
   GOSSIP path (guild meta topic)          HISTORY-SYNC path
   ──────────────────────────────          ─────────────────
   MLS authenticates the announcer         MLS authenticates the RESPONDER
            │                                       │
   check: does the announcer hold          the responder is whoever answered,
   MANAGE GUILD?                           NOT the admin who created it —
            │                              so ask the RECORD instead:
        yes ▼ apply                                 │
        no  ✗ drop                          does its signature verify for
                                            THIS guild, and does its author
                                            hold MANAGE GUILD in our own
                                            governance state?
                                                    │
                                            yes ▼ apply   no ✗ drop
```

The record carries the adding admin's account key and their signature over it.
The guild it belongs to is **under** that signature without travelling in it: the
verifier substitutes the guild whose (MLS-encrypted, per-guild) lane the record
arrived on, so a pack signed for one guild produces different bytes when replayed
into another and fails. Cross-guild replay is closed by never asking the record
where it belongs. The permission is judged against the *receiver's* governance
state, not the responder's word — the same posture a backfilled MLS commit is
held to — and pack records are applied after the governance operations in the
same response, so an admin promoted while you were away is already an admin by
the time their emoji is judged.

This lane **fails closed on an absent signature too**, which is where it parts
company with messages. An unsigned message is the entire history of every guild
that predates the field, and refusing it would delete history; an unsigned pack
record is exactly the injection being blocked. The gossip lane still accepts
unsigned records, because there the announcer is MLS-authenticated and their
authority is checked directly, which is the whole of what a signature would add.

Records created before signatures existed are not destroyed and do not silently
stop working. At launch, every guild where **you** hold manage-guild has its
unsigned emoji and GIFs signed with your own key — an admin's signature on a pack
record says "somebody entitled to put this in the guild put it there", and an
admin re-signing a record they already hold is making that statement truthfully
about something they could add from scratch in the same breath. It is not a claim
about who added it first, and the key on the record is the adopting admin's own.
A member without the permission leaves their copies alone, because signing would
be a claim they are not entitled to make; their copies stay usable locally and
simply do not spread, which is the correct answer for them.

The older bounds all still hold underneath: records are validated exactly as a
local addition is (name and tag patterns, a 500-entry pack ceiling for new
identifiers, image data URIs restricted to PNG/JPEG/GIF/WebP under 256 KiB, with
SVG excluded so there is no stored scripting).

One thing this does not fix: the sync payload carries only additions, so a member
holding an old copy can re-offer a record its author legitimately signed and
later removed. Deletion propagation is a tombstone problem, not a signature one.

---

## 13. Threat model: what Concord defends against

Security claims are meaningless without a stated adversary.

### Defends against

| Adversary | Why they fail |
|---|---|
| Network eavesdropper (Wi-Fi, ISP) | Every hop is Noise- or DTLS-encrypted; payloads are independently MLS- or SRTP-encrypted. They see ciphertext twice over. An off-grid link has no Noise layer; what it exposes is listed below. |
| A malicious or compromised rendezvous / relay | Never a group member, never an endpoint of the peers' own session. Its worst behaviour toward members is refusal (§6.7); browser guests are the exception below. |
| "Hack the server" | There is no central store to breach, subpoena, or leak. |
| Message forgery or tampering | Every message is MLS-authenticated under the group key and signed by the sender's leaf. |
| Forgery by a member relaying your history | Messages carry their author's own Ed25519 signature over the message and the channel it belongs to, checked against the key the message names — no roster, so it holds years later against an author who has left. A member serving catch-up is a courier, not a witness, and a signature that fails is refused on every lane (§11.2). Unsigned history predating the field is shown as unverified rather than attributed. |
| A member without manage-guild injecting an emoji or GIF pack | Pack records carry the adding admin's signature, bound to the guild; catch-up refuses one whose signature does not verify or whose author does not hold manage-guild in *your* governance state (§12). |
| Impersonation on the network | A PeerID *is* a public key; the transport handshake fails against anyone who does not hold the private half. |
| Impersonation at first contact | Out-of-band fingerprint ("safety number") comparison, plus a local notice when a contact's device set grows. |
| Retroactive decryption of recorded traffic after a key leak | Forward secrecy: past epochs' keys are deleted and cannot be recomputed. |
| A removed member reading new messages | Removal is a rekey, not a flag; their keys become useless (§7.3). |
| A member escalating their own privileges | Governance operations are signed and replayed identically on every peer, under invariants that cap what a role may carry and where it may rank. |
| A stranger learning anything by messaging you | An unaccepted message request discloses nothing: not your profile, not your mailbox key, not that you are online. |
| The GIF provider profiling your guild | No member's browser ever contacts it; it sees one IP and no way to tell members apart (§6.6). |
| A font or asset host logging your launches | Nothing is fetched at runtime (§12). |

### Does not defend against, and the known gaps

| Not protected | The detail |
|---|---|
| **Metadata privacy** | Inherent to peer-to-peer. The rendezvous sees IPs, timing and sizes; peers you connect to learn your IP, as in any P2P system. Onion-routed discovery is future work. See §6.3 for the complete list. |
| **Anonymity** | Concord authenticates identities; it does not hide them. If you need anonymity, use a network layer built for it. |
| **A malicious member you invited** | Encryption protects the group's secrets from outsiders. It cannot stop an insider screenshotting, and it is not meant to. |
| **A stolen device, in full** | Message bodies, attachments and the identity seed are encrypted at rest. Sender keys, timestamps, reactions, profiles, avatars, guild and channel names, the governance log, settings, and the MLS group state directory including leaf private keys, are on disk in the clear. Someone with the disk learns the shape of your social life and can decrypt captured group traffic at the current epoch; message *content* in your database still needs your passphrase. |
| **`peers.json` is a plaintext contact list** | Remembering peers so friendships survive the rendezvous means writing peer IDs, addresses and last-seen times beside the encrypted store, readable without the passphrase. Each entry converts directly into the fingerprint the app shows for verification, so a stolen laptop or a config directory swept into a cloud backup yields the social graph, who and where and when, while every message stays sealed. Individually these addresses crossed the wire anyway; the *set* is what the encrypted store is otherwise careful never to write in the clear. It wants sealing with the same key as everything else, which means loading it after unlock rather than before, which is why it is not done yet. |
| **Relay privileges are granted but never revoked** | Removing or banning someone drops them from the guild, but nothing withdraws the tag that grants them circuit relay access, so until the process restarts they keep it and keep being re-dialled. The call media relay does not depend on that tag alone: it rechecks the roster every 30 seconds (§9.3). |
| **Unsigned history cannot be told from stripped history** | A message that carries a signature is verified and refused if it fails, so forging one attributed to somebody else is closed. What remains is the absence: every message written before the field existed, and everything a peer on an older build holds, arrives unsigned, and a member serving catch-up could hand over an unsigned message with anyone's name on it. Such a row is stored and displayed as **unverified** rather than attributed, so the claim is qualified rather than believed — but it is kept, because refusing it would delete history instead of protecting anyone. Refusing unsigned messages outright is available only once the field is ubiquitous (§11.2). |
| **A removed pack entry can come back through sync** | Injection is closed — pack and emoji records prove their author's manage-guild on both lanes (§12) — but the sync payload carries only additions, so a member holding an old copy can re-offer a record its author legitimately signed and later removed. Fixing that is a tombstone, not a signature. |
| **What an off-grid link exposes** | A file or any future radio link has no Noise layer. Each bundle is sealed again under a key exported from the guild's current MLS epoch, so someone who is not a member at that epoch reads no content, group identifier, epoch or roster, and cannot recognise the guild. They do see each bundle's day and an eight-byte tag that changes every day and every epoch, so they can count one guild's bundles per day and measure their sizes, and a transmitting radio reveals that a device is there. The seal has no forward secrecy inside an epoch: a seized member device opens the outer layer of everything recorded since the last membership change, though inner MLS still protects past epochs. A member one commit behind can open nothing newer until a repeated commit reaches it, and a removed member still reads the commit that removes them. Only guild channel messages and commits travel; direct messages, attachments, Welcomes and joins do not. |
| **A removed member watching the roster** | Commits are signed but not encrypted, and a former member still knows the group identifier, so they can keep observing membership churn. Content stays sealed (§7.6). |
| **A stranger can sit in the rendezvous's DHT** | Anyone may join the rendezvous's DHT as a server. The rendezvous then hands that node out as a "closer peer", and a listed node's lookups and table refreshes dial it, so it learns the listed node's addresses. An unlisted node (`docs/UNLISTED.md`) queries and routes through its rendezvous only and is not reached this way. |
| **The `contacts` table grows and is never pruned** | One row per peer ID ever seen. Only unverified rows are ever deleted, and this is the same mechanism that lets strangers reach you at all. |
| **Concurrent membership commits do not merge** | One branch loses and its members recover by re-admission (§7.5). |
| **A call reveals your IP unless a relay carries it** | The rendezvous relay (§9.2) hides it from the other party, not from the relay's operator. Guest meetings are the case that most needs one. A member relay (§9.3) carries calls that cannot connect directly, but it is one of the two parties and so learns both IPs; it hides nothing from them. |
| **Push notifications require trusting the node** | The push bridge holds Apple/Google credentials; wakes are contentless and keyed by opaque tag, but that node stops being commodity infrastructure. Self-hosting without push is fully supported. |
| **Your passphrase is the at-rest anchor** | Configure convenience auto-unlock and at-rest encryption no longer protects you from someone who compromises that machine. |
| **A rendezvous that serves a browser guest a modified page** | The guest leg is sealed between the guest page and the host, but the rendezvous serves that page. An altered copy could read what that guest sees and says in the meeting. Booking's seal holds only against a node that reads without rewriting (§10.3). |
| **Public-scale spam and abuse** | This is a friend-group tool, not a public platform. |

### Concord versus a centralized platform

| Property | A centralized platform | Concord |
|---|---|---|
| Who can read your messages | The operator (plaintext to them) | Only group members (MLS end-to-end) |
| Central point to hack, subpoena, or ban | Yes | None (P2P; one optional untrusted node) |
| Forward secrecy / post-compromise security | No | Yes (MLS ratchet; PCS on membership change) |
| Where history lives | Their datacenter | Your devices |
| Private full-text search | Server-side; they see your queries | Local-only |
| Data export | Limited | One-click Markdown |
| Identity | A row in their database | A keypair you own |
| Self-hostable infrastructure | No | Yes, and untrusted when you do |
| Runtime asset fetches | Many | None |
| Running cost | Their servers | Roughly free |
| What it costs you | n/a | Small rooms; metadata is not hidden |

---

## 14. Map of the code

About 25,000 lines of product Go plus roughly 10,000 of tests, in strict layers
where each depends only on those below it, and a Svelte front end of about
42,000 lines. Every dependency is pure Go, with no C toolchain, which is what
makes "one file, download and run" possible on every platform.

```
  ┌────────────────────────────────────────────────────────────────┐
  │ UI          Svelte app: guilds, chat, voice, settings          │  frontend/
  ├────────────────────────────────────────────────────────────────┤
  │ App / API   Service orchestrates everything; a transport-      │  internal/app
  │             agnostic bridge exposes it identically to the      │  internal/bridge
  │             browser build (HTTP + SSE) and the native window   │
  ├──────────────┬──────────────────┬──────────────────────────────┤
  │ Domain       │ Storage          │ Media                        │  internal/domain
  │ pure model:  │ encrypted SQLite │ WebRTC in the browser;       │  internal/store
  │ guilds,      │ history, search  │ Go relays signalling, and    │
  │ channels,    │                  │ SRTP ciphertext as a member  │
  │ messages,    │                  │ relay; never a media key     │
  │ topic hashes │                  │                              │
  ├──────────────┴──────────────────┴──────────────────────────────┤
  │ Network     libp2p host · mDNS + DHT discovery · relay ·       │  internal/net
  │             gossipsub · invite/sync/signal/link/attach streams │
  ├────────────────────────────────────────────────────────────────┤
  │ Crypto / ID Ed25519 identity · device certificates ·           │  internal/identity
  │             MLS group encryption · at-rest sealing             │  internal/crypto/mls
  └────────────────────────────────────────────────────────────────┘
```

```
  internal/identity/    Ed25519 identity, device certs, Argon2id keystore, BIP39
  internal/crypto/mls/  MLS group-encryption engine (swappable Engine interface)
  internal/domain/      pure model: guilds, channels, messages, topic derivation
  internal/net/         libp2p host, discovery, relay, gossipsub, and the
                        invite / dm-invite / sync / hello / signal / link /
                        attach / chronicle / release / guest / booking /
                        gifsearch stream protocols
  internal/store/       encrypted SQLite: history, reactions, settings, search
  internal/mailbox/     the offline store-and-forward mailbox + push bridge
  internal/link/        device-linking offers and HMAC proofs
  internal/app/         the Service: orchestrates everything; the shared API
  internal/bridge/      transport-agnostic bridge; signed self- and peer-update
  cmd/concord-app/      the app: main_web.go, the browser-served front end
                        (HTTP + SSE), and main_wails.go, the native desktop
                        window (Wails)
  frontend/             Svelte UI, and every bundled asset
  cmd/rendezvous/       the untrusted node: DHT, relay, mailbox, guest gateway,
                        GIF proxy, optional TURN
  mobile/               gomobile core for the Android/iOS shells in apps/
  third_party/mls-go/   vendored MLS library + the deterministic-key patch
```

**Where the tests are pointed.** Identity and keystore behaviour (the seed never
appears in the keystore file; a wrong passphrase fails closed); MLS group flows
(ratchet, removal, outsider exclusion); at-rest encryption and wrong-key
failure; message-action authorization; governance replay and escalation
invariants; the guest framing contract (§10); and in-process multi-peer
integration tests under Go's race detector.

How to build and run all of this is in [RELEASING.md](RELEASING.md) for
maintainers and [CONTRIBUTING.md](../.github/CONTRIBUTING.md) for the development loop.
