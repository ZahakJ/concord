# Post-quantum Concord

This document answers one question for every place Concord agrees on a key or
seals something to one: if someone records it today and owns a quantum
computer in fifteen years, what do they read? It lists every such place, says
what is built, and orders the rest.

The short answer today, on branch `pq-mls`: a conversation or guild made by
updated devices, whose members all joined from updated devices, is closed to
that recorder. Everything older, and a list of smaller things below, is not
yet.

Contents: [the threat](#1-the-threat) · [inventory](#2-inventory) ·
[the sealed welcome, built](#3-slice-1-the-sealed-welcome) ·
[the routes considered for MLS](#4-the-routes-considered-for-mls) ·
[the plan](#5-the-plan-in-order) · [version skew and downgrade](#6-version-skew-and-downgrade) ·
[cost, measured](#7-cost-measured) · [what stays classical](#8-what-stays-classical-and-why) ·
[prior art](#9-prior-art) · [open decisions](#10-open-decisions) · [evidence](#11-evidence)

## 1. The threat

A quantum computer large enough to run Shor's algorithm recovers the private
key from any X25519, P-256 or Ed25519 public key. It does little to symmetric
ciphers and hashes: Grover's search halves the exponent on paper, and cannot
be run in parallel without losing most of that, so AES-256, ChaCha20,
XSalsa20, SHA-256 and HKDF keep their place, and AES-128 remains at NIST's
category 1.

That splits Concord's cryptography in two by what an attacker has to do and
when.

**Key agreement is attacked from the past.** Whoever records a key exchange
now can break it whenever the machine exists and read what the key protected.
Nothing done later undoes the recording. This is harvest now, decrypt later,
and it is the reason to act before any such machine exists. Every key
agreement in the inventory is judged against it.

**Signatures are attacked in the present.** A forged Ed25519 signature is
useful only while someone still checks signatures made with that key. A
recording of an old signature gives a quantum computer nothing. So
signatures can wait until such machines are near, with one caveat taken up in
section 5.7: statements meant to be believed for decades.

The recorder in this document sees every byte on every wire, and every byte a
rendezvous node, relay or guild node stores. It does not hold a member's
device. An attacker who takes a device is a different problem, treated where
it interacts with this one.

The defence throughout is hybrid: ML-KEM-768 (FIPS 203) together with X25519,
combined so the result is secret if either holds (`internal/hybrid`).
ML-KEM is young and lattice cryptanalysis is active; X25519 is old and
understood and falls only to the machine. Neither alone is a bet worth
making. Both come from Go's standard library (`crypto/mlkem`, `crypto/ecdh`);
nothing is vendored for this.

## 2. Inventory

Every key agreement and every seal to a public key, as the code stands on
`pq-mls`. "Closed" means closed to the recorder of section 1.

| # | What | Where | Agreement today | A recording is |
|---|---|---|---|---|
| 1 | Mailbox envelope v2 | `internal/mbxseal` | ML-KEM-768 + X25519, ephemeral sender, recipient keys derived from the account seed | **Closed** between devices that advertised. v1 (NaCl box) still goes to devices that never did. No forward secrecy: the recipient keys are static |
| 2 | MLS Welcome (a join) | `internal/crypto/mls`, vendored mls-go | HPKE to an X25519 init key, **plus** the sealed pre-shared key of section 3 | **Closed** when sealed (all members updated). Open otherwise |
| 3 | MLS commit path (TreeKEM) | same | HPKE to X25519 node keys | Open by itself, but a recorder who lacks the epoch before gains nothing from it (section 3.2). Open to a *removed member* with the machine |
| 4 | MLS application messages | same | AES-128-GCM under the epoch's keys | As closed as the epoch: see 2 and 3 |
| 5 | libp2p over QUIC | `internal/net`, go-libp2p, quic-go | TLS 1.3, X25519MLKEM768 | **Closed** already between two current builds, by Go's default (`TestTransportKeyExchange`). Measured, not assumed |
| 6 | libp2p over TCP, and every relayed connection | same | Noise XX, X25519 | Open |
| 7 | Device link | `internal/app/link.go` | The account seed crosses the libp2p stream; the link secret only authenticates | **Open over TCP or a relay**, closed over direct QUIC. The worst single item: see 5.2 |
| 8 | Restricted channel and audience grants | `internal/chanseal` | Key wrapped per account: X25519 derived from the account's Ed25519 key, static | Grants travel inside the guild's MLS group, so the network recorder must open that first. Open to a guild member outside the channel who has the machine |
| 9 | Guild keys and grants (design only) | `docs/GUILD-NODES.md` §2.4 | As 8, and **stored on nodes** | Would be open to anyone holding a node's disk. Must be hybrid before it is built: 5.5 |
| 10 | Guest leg | `internal/app/guestcrypt.go` | Ephemeral P-256, mixed with a 256-bit secret from the link's URL fragment | Closed to a recorder without the link. With the link, open |
| 11 | Booking | same | Ephemeral P-256 alone | Open: the meeting URL |
| 12 | Call media | the web view's WebRTC | DTLS-SRTP, key exchange chosen by the browser engine, not by Concord | Treated as open: no engine Concord ships on is known to negotiate a hybrid group here. The fingerprints are protected by MLS; the media key is not |
| 13 | TURN and the member relay | pion/turn in-process | Carries SRTP ciphertext | Same as 12; the relay adds nothing either way |
| 14 | Rendezvous connection | libp2p | 5 or 6 | As 5 or 6 |
| 15 | Guest and booking gateway, GIF proxy, push, release downloads, the Discord bridge's link to Discord | HTTPS | TLS by whatever terminates it | Go's client offers the hybrid group; what the far end picks is not ours. Nothing end-to-end depends on it |
| 16 | Keystore, device slot, history backup | `internal/identity` | Argon2id (64 MiB, 3 passes) then XSalsa20-Poly1305 | Symmetric. Closed |
| 17 | Message bodies and attachments at rest; attachment keys | `internal/store`, `internal/filecrypt` | XSalsa20-Poly1305, ChaCha20-Poly1305, keys from the seed or random per file | Symmetric. Closed |
| 18 | The Discord bridge's pipes, the launch socket, bot RPC | local | None | Never on a wire |
| 19 | Signatures: account, device certificates, MLS leaves, grants, governance, release manifest | Ed25519 | — | Not a recording problem (section 1). Plan in 5.7 |

Two things in this table were not known before it was made.

Row 5: the QUIC transport has been hybrid since the Go toolchain made
X25519MLKEM768 the default, because neither libp2p nor quic-go pins a curve
list. Nobody chose that, so nothing kept it. `TestTransportKeyExchange` now
does.

Row 7: linking a device sends the account seed over a stream that is Noise
whenever the two devices are not on a direct QUIC path. The seed is the
account. It derives the mailbox keys of row 1 and the wrap key of rows 8
and 9, so a recorded link, opened later, opens those too.

## 3. Slice 1: the sealed welcome

Built on `pq-mls`. `internal/pqwelcome` is the seal, `internal/crypto/mls/pq.go`
the engine, and a handful of additions to the vendored library carry it,
none of them a cryptographic primitive (`THIRD-PARTY-NOTICES.md`).

### 3.1 The hole

A member joins an MLS group by a Welcome. Inside it, encrypted with HPKE to
the X25519 key in the joiner's key package, is the *joiner secret* of the new
epoch. Every key of that epoch derives from it, and the next epoch's keys
derive from this epoch's and from a *commit secret* that travels, again,
under X25519. So one recorded join, opened once, opens the group from that
day on.

### 3.2 The remedy, and why it is enough against a recorder

RFC 9420 lets a commit name a pre-shared key. The key schedule then derives

    epoch_secret = KDF( KDF(joiner_secret, psk_secret), "epoch", GroupContext )

and the Welcome itself is encrypted under a key derived the same way. Whoever
lacks the pre-shared key has neither, whatever else they broke.

Concord's admitting commit names one external pre-shared key, id
`concord pq welcome v2`, whose value is never stored or sent between members:

    psk     = MLS-Exporter("concord pq welcome v2", context, 32)    of the epoch the commit leaves
    context = SHA-256(kp_1) ‖ … ‖ SHA-256(kp_n)    the key packages the commit adds, sorted bytewise

Every member of that epoch can compute it from the commit. A joiner cannot,
so the committer hands it over, sealed to keys the joiner made for this one
join:

    key  = HKDF-SHA256( ML-KEM-768 secret ‖ X25519 secret , salt, "concord pq welcome v1" )
    salt = SHA-256 transcript of: label, group id, SHA-256(key package),
           the joiner's two public keys, the sender's ephemeral key, the ML-KEM ciphertext

The argument has two steps.

*The first epoch of a group is never on a wire.* Its creator draws it at
random and is its only member. (This was not true of the vendored library
until this branch: 3.7.)

*If the recorder lacks epoch n, it lacks epoch n+1.* Epoch n+1 derives from
`init_secret[n]`, which is part of epoch n, and from the commit secret. The
recorder may well have the commit secret, since it travels under X25519. It
does not have `init_secret[n]`, so existing members are safe with no extra
work: this is the property the IETF's combiner draft states as "the overall
key schedule remains PQ-secure" between its full updates. The one way round
is the Welcome, which hands the joiner secret to a newcomer under X25519.
The pre-shared key closes exactly that: its value is an output of epoch n,
which by hypothesis the recorder lacks, and it reaches the joiner under
ML-KEM as well.

The context is there because two members can commit from the same epoch at
once, and only one commit wins. With an empty context (v1, never shipped)
both would seal the same value, and the joiner of the losing commit, who is
never a member, would hold the pre-shared key of the winning one; with the
recorded winning Welcome and X25519 broken, that opens the group. Bound to
the key packages admitted, the two values are unrelated. Every joiner of one
commit is sealed the same value, as before: they share the epoch anyway.

So a group that was made by a sealing build, and whose every join was sealed,
is closed to the recorder, at the cost of one key encapsulation per join and
nothing per message.

Both halves of the seal are needed only in the sense that breaking it takes
both. Its job is narrower than it looks: if ML-KEM fell tomorrow, the
attacker would learn an exporter value and still face the X25519 HPKE around
the joiner secret, which is where things stand today. The seal can make
matters better and cannot make them worse.

### 3.3 What it does not do

- **It does not heal a group with a classical past.** A group made before
  this, or one that ever admitted a member classically, may have been
  recorded when it was open. A sealed join into it derives its key from an
  epoch the recorder already has. The engine keeps a record per group and
  says which it is (3.6). Healing is 5.3.
- **It does not give post-compromise security against the machine.** Someone
  who copies a device's state and can also break X25519 follows every later
  commit. So does a *removed member* with the machine: they hold the old
  epoch and can open the commit path that was supposed to lock them out.
  Both need fresh post-quantum entropy delivered to every remaining member,
  which is 5.3 for small groups and 4.1 or guild keys for large ones.
- **It does not hide who joins.** Commits are public messages, as before.
- **It does not authenticate against the machine.** A quantum attacker who is
  *active during* a join can forge the Ed25519 signatures and stand in the
  middle. That is the signatures question (5.7), and no such attacker exists
  yet.

### 3.4 On the wire

A key package from a sealing build carries two additions, both ignored by a
build that does not know them (RFC 9420 §13.5 requires it, and upstream's
own random GREASE values exercise it on every join already):

- its leaf lists extension type `0xF052` (private-use range) in
  `capabilities.extensions`: "this device follows sealed joins";
- the key package carries extension `0xF052`: `0x01 ‖ X25519 key (32) ‖
  ML-KEM-768 encapsulation key (1184)`, both made for this key package and
  dropped when its Welcome is joined. It is a key-package extension, not a
  leaf extension, so it never enters a group's tree.

A sealing commit carries one PreSharedKey proposal: type external, id the
bytes of `concord pq welcome v2`, a fresh nonce. The id names the derivation
above; a future change to it takes a new id, and a new capability with it.
The capability says which derivation the device follows, not only that it
seals: `0xF051` was the capability of v1, and a device that lists only it
cannot follow a v2 commit. Such a device is read as one that does not seal
at all: its key package is not sealed to and its leaf holds sealing back,
exactly as for a build from before this.

A sealed Welcome travels as a bundle, in the field the Welcome always
travelled in:

    "CPQW" 0x01 | len(group id) | group id | n | n × ( SHA-256(key package) | seal ) | MLS Welcome

    seal:  0x01 | E (32) | ML-KEM ciphertext (1088) | nonce (12) | AES-256-GCM( epoch | flags | psk ) | tag (16)   = 1190 bytes

One commit can admit several joiners; each is sent the bundle cut down to its
own seal (`mls.WelcomeFor`). The seal is bound to the group and to the whole
key package, so a seal lifted from another join does not open.

The capability lives in the leaf because the leaf is signed, is in the tree,
and is therefore the same fact for every member. That is what makes the
rules of section 6 checkable by everyone and not a matter of what one peer
told another.

### 3.5 Who can seal

A member has to derive the pre-shared key to process the commit, and a build
from before this cannot. So a commit is sealed only when **every other leaf
in the tree lists the capability**. Otherwise the join is classical, exactly
as before, and the group is marked open.

A leaf says so when it was made by a sealing build, or when a sealing build
last committed with it: every commit that carries a path rewrites the
committer's leaf, and the capability is added then. A device that updated
keeps the leaf its old build made until it next commits. It can seal its own
commits meanwhile (the rule is about the *other* leaves), but it holds back
everyone else's until then. Section 5.3 fixes that for good by having every
device commit once after updating.

Joiners that asked for a seal and joiners from older builds cannot share a
commit, since one Welcome serves all of a commit's joiners. The app sorts a
queue into two commits when it has both kinds and the group can seal
(`mls.AdmissionBatches`).

### 3.6 Protected or open

Each device records, per group, one of two states (`mls.PQState`,
`Service.GuildPostQuantum`, `pq <guild>` in the CLI):

- **protected**: made by a sealing build, or joined through a seal whose
  committer said the group was protected; and no classical join seen since;
- **open**, with the reason: no record (it predates this); a member joined
  unsealed; a member's device could not have followed a sealed join; or the
  committer who admitted this device could not vouch for the group's past.

A member judges every commit it follows on the group as the commit leaves
it, before anything is stored: a private commit after decryption, proposals
sent by reference as well as by value, and an external join. A new leaf is a
join, whatever brought it (an Add, or a leaf at an index that was empty or
held another key). A join is sealed only if the new epoch was derived with
the sealing key, the new leaf came in by an Add and lists the capability;
one that cannot show all three counts as classical. A commit that names the
sealing key and also seats a leaf no seal could have reached leaves the
group open.

The record and the group it describes are stored in an order that a crash
or a failed write cannot turn into a false "protected". A change toward open
is stored, synced, before the group moves (member, committer and joiner
alike); if it cannot be stored, the commit or join is refused and nothing
moves. A change toward protected is stored after, so losing it leaves the
group called open.

An operation that fails after the open record is stored is not taken as
proof that the group did not move: storing a group is three writes, and the
group state may be on disk when a later one fails. The record goes back
only when the stored group is seen, after the failure, to be where it was;
a member's failed apply never puts it back. A spurious "open" costs a word;
a spurious "protected" is the one error this record exists to avoid. A
cancelled context does not cut a store in half either: the library stores a
group under a context that cannot be cancelled.

A commit is made, applied or joined one at a time on a device. A batch
stages its Adds over several calls, and a commit merged in between would
clear some of them while the seals still went to all; the sealing commit
also checks, before it seals, that the epoch is the one it began at and
that exactly its joiners are staged, and otherwise commits nothing.

The joiner takes the committer's word for the past (one flag inside the
seal). That is the same trust it places in the committer for everything
else: a committer who lies about this could as easily publish the messages.

No client shows this state yet. It is in the core for the clients to draw.

### 3.7 Two defects found in the vendored library

Both were found by checking the argument of 3.2 against the code, and both
are fixed on this branch.

**The first epoch was not random.** RFC 9420 §11 creates a group with "Epoch
secret: a fresh random value". The library derived it from an all-zero init
secret and an all-zero commit secret, so a new group's first epoch was a
function of its GroupContext alone: the group id and the hash of the
creator's leaf. And since a group's only member commits with no path, the
epoch of the first join (the one a direct conversation lives in for good)
was derived from that and another zero. Nothing published the creator's
first leaf to outsiders, so this was not an open door; but the secrecy of
every conversation's first two epochs rested on a public key happening not
to be published, and the first step of 3.2 was false as the code stood. The
init secret is now drawn at random (`group.NewGroup`,
`TestANewGroupsFirstEpochIsRandom`). Only groups made by a build with this
fix are ever called protected. This wants reporting upstream, and belongs
in the outside audit's scope (VS-SIGNAL.md step 5).

**The exporter's label.** `schedule.Exporter` used `"exporter"` where RFC
9420 §8.5 says `"exported"`. Nothing in Concord had called it, and
upstream's interop run checked every secret of an epoch except the
exporter's output. It is fixed, and the working group's twenty exporter
vectors now run (`schedule/concord_exporter_interop_test.go`). The sealed
welcome would otherwise have rested on a private variant of the standard.

## 4. The routes considered for MLS

### 4.1 The hybrid cipher suite (X-Wing)

`draft-ietf-mls-pq-ciphersuites` defines
`MLS_128_MLKEM768X25519_AES256GCM_SHA384_Ed25519` (0x0011) and relatives:
every HPKE operation in MLS (init keys, leaf keys, every node of the tree)
uses the ML-KEM-768 + X25519 KEM. Go's `crypto/hpke` has that KEM
(`MLKEM768X25519`), so the vendored library could gain the suite without a
new dependency.

It is the complete answer: Welcome, commit path, removal and post-compromise
security are all hybrid, by the protocol's own proof, and AES-256 comes with
it. What it costs:

- **Size.** A node's public key goes from 32 bytes to 1216, a path
  ciphertext from 48 to 1168. A Welcome carries the tree: two keys per
  member. A guild of 1,000 members has a Welcome of about 2.4 MB against
  about 0.2 MB now, and each commit's path grows by 1.2 kB per level and
  1.1 kB per ciphertext.
- **Skew.** A group has one suite for life. No old device can be in a hybrid
  group, and an existing group moves only by ReInit: a new group, every
  member re-added. Until every device of every member has updated, the suite
  cannot be used at all for that group. The sealed welcome degrades join by
  join; the suite is all or nothing.
- **Assurance.** It means writing a KEM adapter and key derivation into a
  library with one maintainer and no audit, on the path every message
  depends on. The draft is in IESG evaluation with open DISCUSS positions,
  so code points could still move.

Verdict: the right destination for direct conversations and small groups,
where the size is nothing, once the draft is an RFC and the upstream library
or a reviewed patch carries it. Not the first step, and not for large guilds,
where GUILD-NODES.md replaces the tree anyway.

### 4.2 A pre-shared key per epoch

This is the route VS-SIGNAL.md step 3 named, and section 3 is its first
half. It has two parts that are worth keeping apart, because they cost
differently:

- **At a join**, the pre-shared key can be *derived* from the epoch being
  left. One encapsulation, to the joiner. Cost independent of group size.
  Built.
- **At a rekey**, the entropy must be *new*, or it adds nothing to what the
  key schedule already chains forward. New entropy must reach every other
  member under ML-KEM: one 1088-byte ciphertext per leaf, per rekey. For two
  people that is nothing; for 1,000 it is a megabyte a commit. This is 5.3,
  and it is for direct conversations and small groups.

The injection point is the one RFC 9420 provides, and the combination is
MLS's own key schedule, which is why no new combiner had to be argued for.

### 4.3 Two groups side by side (the combiner draft)

`draft-ietf-mls-combiner` runs a second MLS group under a post-quantum suite
and exports a secret from it into the classical group as a pre-shared key,
on "full" commits; "partial" commits touch only the classical group. It gets
tree-shaped cost for the post-quantum part, and amortises it.

It needs everything 4.1 needs (a post-quantum suite in the library) plus a
second group to keep in step with the first, in a system whose commit
ordering has no server to arbitrate (DESIGN §7.5). Its insight is the one
section 3 uses: inject at the PSK, and the schedule carries it. Its machinery
is more than Concord should take on before 4.1 exists.

### 4.4 The variant that was tried and dropped

The first implementation named the *resumption* secret of the epoch being
left (RFC 9420's own resumption PSK, usage "application"). Its attraction was
that an old build can resolve a resumption PSK from its own state, so one old
member would not have held sealing back.

It cannot. The vendored library stores that cache as a JSON object keyed by
raw group-id bytes, which do not survive JSON, so after any reload an old
build no longer finds the entry and would fail the commit. The compatibility
did not exist in practice, and what was left was a key with a second meaning
(a resumption secret also proves past membership) kept in stored state. The
exporter value has one purpose and is never stored.

## 5. The plan, in order

Ordered by what a recording made today would give up, against what the fix
costs. Slice numbers are the order to build in.

### 5.1 Slice 1: the sealed welcome. Built

Section 3.

### 5.2 Slice 2: the transport, and the one secret that rides on it bare

**The device link (row 7).** The link's 256-bit secret is in the QR code or
pasted text and never on the wire; today it only makes the proofs. Use it as
a key: the issuer seals the response (the account seed, the certificate, the
invites) under

    HKDF( link secret ‖ ML-KEM-768 secret ‖ X25519 secret , transcript )

with the joiner's ephemeral hybrid key in its request. The link secret alone
already closes it to a recorder who never saw the code, with no public-key
assumption at all; the KEM covers the code photographed later. It needs a
protocol bump to `/concord/link/3.0.0`, answered by an updated issuer only,
so an old issuer can never be the one to send the seed bare to a new joiner:
the joiner is told to update the other device first, as 2.0.0 already does
to 1.0.0. About a hundred lines and a vector. It is ordered second only
because it was found while doing the first.

**TCP and relayed connections (row 6).** QUIC is done (row 5). For TCP,
list libp2p's TLS 1.3 security transport ahead of Noise on both the client
and `cmd/rendezvous`. Two current builds then negotiate TLS and get
X25519MLKEM768; an older peer has only Noise and gets Noise. It is a
two-line change, and it is **not built here** because it is not safe to make
blind: it changes the handshake of every TCP and every relayed connection on
every platform, the rendezvous nodes must be redeployed with it first, and
libp2p's choice between the two is made by multistream-select, which is not
authenticated, so an active attacker can still push a pair to Noise. Against
the recorder that last point does not matter; it is why this is hygiene and
the end-to-end layers are the defence. It wants one soak of the e2e and
interop suites over TCP-only and relay-only paths, then it ships.

After slice 1, the transport protects metadata and the handful of streams
that are not sealed end to end. After the device link is sealed, none of
those carries a key.

### 5.3 Slice 3: rekey with new post-quantum entropy

This is VS-SIGNAL.md step 1 (rekey direct conversations on their own) and
the second half of its step 3, built as one thing, because a classical rekey
and a post-quantum one are the same commit with or without a ciphertext.

Each leaf gains a standing ML-KEM-768 key (a leaf extension, 1184 bytes,
replaced whenever its owner commits). A rekey is an update commit that names
a second pre-shared key, `concord pq rekey v1`, whose value the committer
draws at random and encapsulates to every other leaf. For two people that is
one ciphertext; the app does it every so many messages or hours and after
every restart, as step 1 specifies. It gives three things at once:

- post-compromise security, classical and post-quantum: Signal's Double
  Ratchet and its post-quantum ratchet in one mechanism, at MLS's coarser
  grain;
- **healing**: a group with a classical past becomes protected from that
  epoch on, which is what turns every existing direct conversation from open
  to protected without anyone starting over;
- removal that holds against a removed member with the machine, when the
  removing commit carries it.

It also makes every updated device commit once, which settles 3.5.

The cost is linear in members, so it is on for groups up to a bound (32
leaves is 35 kB a rekey) and off above it. It depends on the tie-break for
two commits at once that step 1 already needs.

### 5.4 Mailbox (row 1)

Already hybrid. Two follow-ups, neither urgent: stop sending version 1 to
anyone once the installed base allows (`require_pq` exists for those who want
it now), and note that its recipient keys are static by design, so it has no
forward secrecy against a stolen seed. Slice 3's rekey bounds what a
recovered mailbox message opens, since the MLS layer inside moves on.

### 5.5 Channel grants and guild keys (rows 8 and 9)

Both wrap a symmetric key to an account's static X25519 key, derived from its
Ed25519 key. That public key is on every message, so the machine opens every
wrap to it.

For restricted channels the wraps travel inside MLS, so slice 1 keeps the
network recorder out; what remains is a guild member outside the channel.
For GUILD-NODES.md the wraps sit on nodes, outside MLS, next to the history
they open, kept for years. **That design must not be built with X25519
wraps.** The change, for both:

- each account publishes a grant key: ML-KEM-768, derived from the account
  seed under its own label, in a signed record (the membership log's `admit`
  for guild keys; the profile record for channels);
- a wrap becomes one ML-KEM ciphertext per account beside the X25519 one, the
  wrapping key `hybrid.Derive` of both: 1088 + 48 bytes a wrap against 48;
- a grant names its version; a member with no grant key cannot be a recipient
  of a hybrid grant, and the minter says so rather than fall back.

For a guild of 10,000 that is 11 MB a grant on the node against 0.5 MB, about
0.4 s of encapsulation for the minter, and no change for a member, who
fetches its own wrap. The Merkle proof over wraps is unchanged. Static
recipient keys mean a stolen seed opens every generation wrapped to it; that
is the trade GUILD-NODES §2.3 already states, not a new one.

### 5.6 Calls, guests, booking (rows 10 to 13)

**Calls.** The media key is negotiated by the web view's DTLS, which Concord
does not control. This document did not test what each engine negotiates, and
treats it as classical. Waiting for engines to adopt hybrid DTLS 1.3 leaves
the date, and the proof, to others. What Concord can do itself is encrypt frames before they reach
WebRTC (insertable streams, the SFrame shape) under a key from the
conversation's MLS exporter. Call media is then as closed as the
conversation, and the relay and DTLS become transport. Discord's DAVE does
this. It costs a frame transform on every platform's web view and about ten
bytes a frame, and is the largest item here by engineering. A recorded call
is the most sensitive thing still open after slices 1 to 3.

**Guests.** The link's fragment secret already keeps out a recorder without
the link. Adding ML-KEM to the page needs it in the browser: WebCrypto where
the engine has it, otherwise a small audited JavaScript implementation
served with the page. The page is served by the node (DESIGN §13 states that
trust), so this is worth doing only together with the booking leg, which has
no secret at all.

### 5.7 Signatures (row 19)

No recording of a signature helps anyone, so nothing here is urgent. But
three kinds of statement are meant to be believed long after they are made,
and for those the forger of 2040 is the adversary:

1. **the release manifest**, which every updater trusts for whatever it
   installs;
2. **device certificates and link tables**, which say which devices are an
   account;
3. **owner statements in the governance log**, which say who runs a guild.

The plan is a second signature, ML-DSA-65 (FIPS 204, Go's `crypto/mldsa`),
beside Ed25519, both required once a verifier has seen the signer use both.
The post-quantum key is derived from the same seed under a new label, so no
new secret exists to back up. Measured on this machine: 3,309 bytes a
signature and 1,952 a key against 64 and 32; 0.55 ms to sign and 0.14 ms to
verify against 0.017 and 0.039. That is free for a release (one a week) and
for a device certificate (a handful per account), noticeable for governance
entries, and out of the question for per-message signatures, which stay
Ed25519: they matter only to a live forger and MLS authenticates the sender
besides.

Order: releases first (one key, one file, the highest stake), then device
certificates, then governance. MLS leaf signatures move with the suite (4.1,
the ML-DSA suites of the same draft) and not before.

### 5.8 Symmetric strength

MLS suite 1 uses AES-128-GCM and SHA-256. Against Grover this is NIST
category 1, the level ML-KEM-512 targets and one below ML-KEM-768. It is not
a hole and it is not what "256-bit" means. It changes only with the suite
(4.1). Everything Concord chose itself is already 256-bit.

## 6. Version skew and downgrade

The rule for every item: **a capability is a signed fact, and once a peer has
it, the weaker form is refused, not negotiated.** The mailbox does this with
pinned adverts. The sealed welcome does it with the leaf.

For the sealed welcome, exactly:

| Committer | Joiner | Other members | What happens |
|---|---|---|---|
| updated | updated | all updated (or none) | Sealed. Stays protected |
| updated | old | any | Classical. Group marked open |
| updated | updated | one or more old | Classical: the old member could not follow. Marked open |
| old | updated | any | Classical. The joiner sees a tree with a leaf that does not seal, accepts, marks it open |
| updated leaf, but does not seal | updated | all updated | **Refused**, by the joiner (nothing stored) and by every member (commit not applied): `ErrPQDowngrade` |

The refusal is decided from the tree alone: if every leaf says its device
seals, an unsealed join of a joiner that asked has no honest explanation.
The joiner checks the tree in the Welcome; a member checks the tree it
already holds, against the commit as it applies it (3.6), so a commit sent
private or with its Add by reference is held to the same rule. Nobody takes
a peer's word for what it supports.

A key package that lists the capability and carries no usable offer is not
admitted at all. Admitting it classically would be the downgrade by another
door.

The joiner reads "asked" from its own key package, not from its record of
offers. That record holds the private halves of the newest 256 offers; when
it lets one go, the key package goes from the MLS client's pending set with
it, so no welcome to it joins. Were the two read apart, a key package whose
private half was dropped would look like one that never offered, and an
unsealed welcome to it would be taken.

The secrets of a join are wiped in memory once used: the seal's shared
secrets and derived key on both sides, the opened pre-shared key after the
join, the committer's copy after the commit, and a new group's random init
secret. Go gives no guarantee against copies the runtime made, and the X25519
and ML-KEM private keys of an offer are Go library values that cannot be
wiped from outside; they are dropped with the offer. None of these reach
disk.

Who could attempt a downgrade? Not the network: the capability is inside the
key package's signature and the leaf's, and the Welcome's pre-shared key list
is inside its encryption. Only the committer, by lying in its own leaf, and
the last row is that case. A committer who is simply old is not lying, and
the price of letting old devices keep working is that the group is open and
says so.

What is deliberately not done: refusing to join or admit across versions.
An unsealed group that works and is labelled is better than a split
community. `require_pq` exists as a setting for the mailbox; the same
setting for joins ("never join or admit unsealed") is a small addition once
clients show the state, and is an open decision (10.3).

A user who installs an older build over a newer one has leaves that promise
what the build cannot do. Sealed commits from others will then fail on that
device until it updates again or rejoins. The mailbox has the same property.

Verified against a real older binary, not only the in-tree stand-in:
`scripts/interop-pqmls.py` runs a build of `main` beside this branch in
three orders, 25 checks.

## 7. Cost, measured

AMD Ryzen 7 7800X3D, Go 1.27.4, one core, with other builds running on the
machine (so these are upper bounds, not best cases).

| Operation | Time |
|---|---|
| ML-KEM-768 key generation | 44 µs |
| ML-KEM-768 encapsulation | 37 µs |
| ML-KEM-768 decapsulation | 50 µs |
| X25519 | 34 µs |
| Joiner: make an offer (both keys) | 93 µs |
| Committer: seal to one joiner | 130 µs |
| Joiner: open a seal | 95 µs |
| A whole two-member join, both sides, classical | 0.96 ms |
| The same, sealed | 1.48 ms |

| Bytes, two-member join | Classical | Sealed | Added |
|---|---|---|---|
| Key package (join request) | 304 | 1,528 | 1,224 |
| Commit (to every member, once) | 478 | 1,761 | 1,283 |
| Welcome (to the joiner) | 792 | 2,100 | 1,308 |
| A 100-byte message | 246 | 246 | 0 |

The commit grows because it carries the joiner's key package by value. So a
join costs each existing member 1.3 kB once, the joiner 2.5 kB, and half a
millisecond between the two ends. A message costs nothing, in bytes or time.

**On a phone.** Not measured on a device: only an emulator was attached, and
it shares this CPU. The estimate: Go's ML-KEM is portable code, and a phone's
performance core runs such code three to five times slower than this
machine, so a sealed join costs under 3 ms of one core, a few millijoules,
and 2.5 kB of radio. A phone battery holds about 68 kJ. A thousand joins a
day would not show. The standing costs are zero: nothing runs between joins.
Slice 3's rekey is the item to measure on a real device before choosing its
interval; a line in section 10.

Signatures (5.7), same machine: ML-DSA-65 sign 0.55 ms, verify 0.14 ms;
ML-DSA-44 sign 0.33 ms, verify 0.09 ms; Ed25519 sign 0.017 ms, verify
0.039 ms.

## 8. What stays classical, and why

- **Per-message signatures and MLS leaf signatures: Ed25519.** Only a live
  forger gains from breaking them. 3.3 kB on every message is not worth
  defending against a machine that does not exist; the plan (5.7) covers
  what must outlive it.
- **The commit path: X25519**, until the hybrid suite (4.1). Section 3.2 is
  why a recorder gains nothing from it; 3.3 is who does.
- **TCP's Noise**, until 5.2 ships. Nothing end to end rests on it after
  slices 1 and 2.
- **X25519 beside ML-KEM, everywhere, for good.** Not a leftover: the hybrid
  is the design.
- **AES-128-GCM inside MLS**, until the suite changes (5.8).
- **Call media**, until 5.6. This is the one on the list that is a real gap
  and not a judgement.
- **Third-party TLS** (row 15). Not ours to change, and nothing secret to
  Concord's users depends on it.

## 9. Prior art

Evidence, not authority. Where Concord differs, the reason is given.

**Signal, PQXDH (2023).** Adds an ML-KEM-1024 encapsulation to the X3DH
handshake, to a signed prekey the server hands out, and mixes its secret with
the Diffie-Hellman outputs. Same aim as section 3 and the same shape: one
encapsulation at the start of a session. Concord has no prekey server, so the
joiner's key is made per join and travels in the key package it already
sends; that also makes it ephemeral, where Signal's last-resort prekey is
reused. Signal chose level 5 (ML-KEM-1024); Concord uses 768, as TLS, X-Wing
and the MLS draft do, for a third less data.

**Signal, the Sparse Post-Quantum Ratchet and the Triple Ratchet (2025).**
A second ratchet beside the Double Ratchet, advancing by ML-KEM, with the
kilobyte keys and ciphertexts erasure-coded into chunks spread over many
messages to hold overhead near 40 bytes a message. It answers what 3.3
leaves open: post-compromise security against the machine. Concord's answer
(5.3) is coarser: a whole encapsulation in a commit every so often, not a
trickle on every message. MLS already separates rekeying from messaging, the
commit is where rekeying belongs, and for two members the cost is one
kilobyte per rekey. The chunking is a response to a constraint (every message
must carry ratchet material) that MLS does not have.

**Apple, PQ3 (2024).** Hybrid at session start (ML-KEM-1024 with P-256) and
periodic post-quantum rekeying (ML-KEM-768), amortised rather than per
message, with a bound on how long a session may go without one. This is the
closest published design to slices 1 and 3 together, and its "amortise the
rekey, bound the interval" rule is the one 5.3 adopts. Apple kept signatures
classical for the reason section 1 gives.

**IETF, `draft-ietf-mls-pq-ciphersuites`** (Mahy, Barnes; in IESG
evaluation). ML-KEM and hybrid suites for MLS, including
`MLS_128_MLKEM768X25519_AES256GCM_SHA384_Ed25519` and ML-DSA suites.
Section 4.1. The destination for small groups.

**IETF, `draft-ietf-mls-combiner`** (Tian, Hale, Mularczyk, Alwen; working
group draft). A post-quantum MLS group whose exported secret is injected as a
pre-shared key into a classical one; full and partial updates. Section 4.3.
Concord takes its injection point and its observation that the schedule
stays post-quantum between injections, and diverges in deriving the join's
key from the classical group itself: with the first epoch never on a wire
there is nothing a second group would add until rekeying, and there Concord
encapsulates directly (5.3) because its groups that need it are small. The
draft requires the full update for removals; Concord's slice 1 does not have
it, and 3.3 says what that costs.

**X-Wing** (Barbosa et al.; `draft-connolly-cfrg-xwing-kem`). The
ML-KEM-768 + X25519 KEM with a combiner proved for exactly that pair.
`internal/hybrid` predates Concord's use of HPKE and combines by HKDF over
both secrets with a transcript salt that covers every public value, which is
the conservative generic construction and what the mailbox already ships.
New seals keep it for one reason: one combiner in the tree, already
reviewed. The MLS suite, if adopted, would use X-Wing proper through
`crypto/hpke`.

**TLS 1.3, X25519MLKEM768.** Deployed by default in Go, Chrome and Firefox.
It is what row 5 rides on and what 5.2 would extend to TCP.

**NIST FIPS 203 and 204.** ML-KEM and ML-DSA, the two primitives used or
planned here, through Go's standard library and nowhere else.

## 10. Open decisions

Each with a recommendation.

1. **Build order after slice 1: device link, or rekey?** The link (5.2) is a
   hundred lines and closes the worst single exposure, but forces "update
   both devices before linking". The rekey (5.3) is weeks, and heals every
   existing conversation. *Recommend the link first, this week; then the
   rekey with VS-SIGNAL step 1 as one project.*
2. **Prefer TLS over Noise on TCP (5.2)?** *Recommend yes, after a soak on
   TCP-only and relay-only paths and after the rendezvous nodes carry it.
   Not urgent once the link is sealed.*
3. **A strict setting: never join or admit unsealed?** It would let a careful
   user refuse open groups, and would lock them out of any guild with one
   old device. *Recommend offering it only after clients show the state, off
   by default, alongside the mailbox's `require_pq` as one switch.*
4. **Show protected/open in the clients?** The core reports it. *Recommend a
   quiet line in the conversation's details, no badge in the header: for the
   first months nearly everything will read open, and a wall of warnings
   teaches people to ignore them.*
5. **Adopt the hybrid MLS suite for direct conversations (4.1)?** *Recommend
   waiting for the RFC, then adopting it for new direct conversations and
   small groups only. Slices 1 and 3 give the same protection against a
   recorder in the meantime.*
6. **GUILD-NODES.md wraps (5.5).** *Recommend amending §2.4 to the hybrid
   wrap before any of it is built. A note is in that section now.*
7. **Hybrid signature on releases (5.7).** *Recommend doing it with the next
   signing-key ceremony: it is one file and one derived key.*
8. **Rekey interval on phones (5.3).** *Needs a measurement on a real device
   before a number is chosen. Recommend starting from the shape Apple
   published for PQ3, about every 50 messages and at least every 7 days, and
   after a restart.*
9. **Call media (5.6).** The largest item. *Recommend scheduling it after the
   rekey, and saying plainly in VS-SIGNAL.md until then that a recorded call
   is open.*

## 11. Evidence

| Claim | Test |
|---|---|
| The seal's format and key schedule are fixed, and a second implementation agrees | `internal/pqwelcome`: `TestVector`, `TestOpensPythonSeal`, `testdata/vector.py` (Python's cryptography, no Concord code) |
| The seal needs both secrets, and is bound to its group, key package and label | `TestBothHalvesMatter`, `TestNegativeTwins` |
| A new group's first epoch is random, not a function of public values | `third_party/mls-go/group`: `TestANewGroupsFirstEpochIsRandom` |
| The pre-shared key is RFC 9420's exporter over the added key packages, recomputed with HKDF alone | `internal/crypto/mls`: `TestSealKeyVector`; `third_party/mls-go/schedule`: `TestExporterMatchesTheInteropVectors` |
| Racing commits from one epoch seal unrelated keys; one commit's joiners share one | `TestRacingSealedCommitsSealDifferentKeys`, `TestTheSealedKeyBindsEveryJoiner` |
| A private commit and an Add by reference are judged like a public one | `TestMemberJudgesAPrivateCommit`, `TestMemberJudgesAnAddByReference` |
| "Open" is stored before the group moves, or nothing moves | `TestMemberStoresOpenBeforeTheEpochOrNotAtAll`, `TestCommitterStoresOpenBeforeTheCommitOrNotAtAll`, `TestJoinerStoresOpenBeforeTheGroupOrNotAtAll`, `TestAFailedWriteChangesNothing` |
| A joiner's classical keys and the Welcome do not open the epoch without the sealed key | `TestTheWelcomeDoesNotOpenWithoutTheSealedKey` |
| Sealed joins work for two and three members, and after a restart | `TestSealedJoinTwoAndThree`, `TestPQStateAndSealingSurviveARestart` |
| The key is not stored by anyone | `TestTheSealedKeyIsNotStored` |
| A downgrade is refused by joiner and by member, and nothing is stored or applied | `TestJoinerRefusesAnUnsealedWelcomeFromAGroupThatSeals`, `TestMemberRefusesAnUnsealedCommitFromAGroupThatSeals`, `TestSealedWelcomeTamperedOrStripped`, `TestKeyPackageThatSaysItSealsAndCannotIsNotAdmitted`, `TestAKeyPackagePastTheOfferCapFailsClosed` |
| Old and new builds share a group in every order | `TestOlderCommitterNewJoiner`, `TestNewCommitterOlderJoiner`, `TestAnOlderMemberHoldsSealingBackUntilItLeaves`, `TestAnUpdatedDeviceSealsAndThenSaysSo`, `TestMixedQueueIsTwoCommits`, `TestOlderBuildReadsANewKeyPackage` |
| The same through the app: guild, direct message, mixed guild | `internal/app`: `TestGuildJoinIsPostQuantumSealed`, `TestDirectMessageIsPostQuantumSealed`, `TestOlderBuildAndSealingBuildsShareAGuild` |
| The same against a real older binary | `scripts/interop-pqmls.py` |
| QUIC is hybrid, TCP is Noise | `internal/net`: `TestTransportKeyExchange` |
| Sizes | `TestPQSizes` |
