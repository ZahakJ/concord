# Social: a page per account, for the people you connected with by code

A design, not a description. Nothing here is built. Figures marked *measured*
are taken from Concord's own documents (DM-METADATA.md §1, POST-QUANTUM.md
§5.7); every other figure is an estimate with its arithmetic shown, to be
replaced by a measurement in the slice that names its test. Written by a
Claude agent. Revision 3, 2026-12-16, against `origin/main` at `dd767cea`,
with Khwarizmi's branch `social-1215` (`09651340`), its reviews, his two
notes and the two blind critiques (`docs/social/CRITIQUE-1.md`, `docs/social/CRITIQUE-2.md`) as input.

Related documents: `docs/IDEAS.md`, `docs/DESIGN.md` (§1, §6, §11, §13),
`docs/GUILD-NODES.md`, `docs/DM-METADATA.md`, `docs/POST-QUANTUM.md`.

## Revision 3: what changed after the second critique

| # | Item | Answer | Where |
|---|---|---|---|
| 1 | No re-admission rule | An element of the removed set is (contact, counter). Odd is out, even is in, and the highest counter wins, in a heal as anywhere | 3.1, 3.6 |
| 2 | The store alone sees the graph | Three throwaway identities: one to ask for a token, one to write, one to read. The token is asked for through the relay and spent after a random delay. The write session never reads another page | 3.3, 3.5, 5 |
| 3 | `moved` hands the contact list to the rendezvous | Relocation and every pair note ride in the sender's own doors on stores that are alive. The mailbox is used only when every store is dead, trickled, and section 5 says what that gives away | 3.8, 5 |
| 4 | The kill switch moved to the relay | Store circuits have their own pool and a budget per address at the relay. A session opens when Social is opened, not when the app is. `heads` has its own rate and its own share. The store's default cap is three times the stated load | 3.3, 3.5 |
| 5 | The direct path | It dials as a throwaway identity, and every request carries an HMAC under a key only a current reader holds | 3.10 |
| 6 | The second operator is not named | The relay is the rendezvous that already exists. The store is a `concord --node` a member runs. There is no reference store. Section 5 counts what a member who runs one knows | 3.2, 5, 9 |
| Minor | Row nonce; slot count; heads size; DESIGN §1 | Rows use a one-use key and a fixed nonce, said outright. 12 slots. About 40 KiB. The amendment is written | 3.3, 3.4, 7, 6.6 |
| | Stale device | A device warns before publishing when its Notes is older than 14 days and it could verify no door | 3.6 |

Still open: RFC 9474 has no implementation in `go.mod` and needs its review
before a public release; private builds admit by code. The egress price is
unconfirmed.

## Revision 2: what changed, finding by finding

| # | Finding | Answer | Where |
|---|---|---|---|
| 1 | The shelf is a server we depend on | There is one store, and it is GUILD-NODES' storage role: a separate node process with its own key, never the rendezvous. Pages work device to device when every store is dead. Relocation travels off the dead store (by mailbox note in revision 2; in the doors on surviving stores since revision 3). Nothing stays on a store more than 35 days after its owner last touched it, and ring secrets change every 30 days. What a seized disk holds is listed | 3.2, 3.10, 6.4 |
| 2 | Rotation does not always precede publish | The ring epoch and the removed set travel through Notes. A device never writes below the highest epoch it has seen from Notes or from any authenticated head. The ring secret is derived from the owner secret, the ring, the epoch and the removed set, so two devices cannot draw different secrets for one state, and a device with a stale removed set lands in a different, detectable branch. One case remains and is stated: a device that has heard nothing | 3.6 |
| 3 | Quotas are unenforceable; an anonymous file host | Writes need an allocation, opened with a blind token the operator issued. All of a page's slots count against one allocation. Nothing is evicted. The operator can delete an allocation and block a hash. Owners refresh on any connect | 3.3, 6.5 |
| 4 | No node-wide egress cap | A daily cap with no unlimited setting, as TURN has. Half is divided into a floor per allocation, so spending the shared half silences nobody | 3.3 |
| 5 | Metadata is larger than stated | Buckets are gone: a device takes the whole table of changed heads. Every read and write goes through a relay run by a different operator from the store. The claim "opened, not merely followed" is withdrawn. A second operator is a precondition for a public release | 3.5, 5, 9 |
| 6 | `del` and `drop` are replayable | Every verb signs the node id, a version and an expiry | 3.3 |
| 7 | The formats do not fit | Rewritten with real sizes. The first chunk is inside the head, so opening a page is one request. The table entry is 40 bytes | 3.4 |
| 8 | No problem statement; wrong scale | Written. The first version is capped at 512 contacts and two rings. Lists and anything larger wait | 1, 7 |

The eight questions:

1. *Who has this problem, at what size?* Section 1. Tens of people, capped at
   512.
2. *Does the reference rendezvous host a shelf, and who answers a takedown?*
   No. The store is a separate node. Its operator answers, with the two
   operator verbs of 6.5.
3. *Shelf or guild-node store?* The guild-node store. Section 3.2 says which
   parts of that design are built now and where a page needs something
   different.
4. *What works when every listed store dies?* Section 3.10.
5. *How does a device learn the current epoch without trusting the store?*
   From Notes. A store can raise what a device believes, never lower it (3.6).
6. *What admits a write and caps egress without identity?* A blind token and
   the daily cap with floors (3.3).
7. *Is a second operator a precondition?* Yes, for any public release (9.1).
8. *What are the real head formats and round trips?* Section 3.4.

Left open by revision 2 and taken up in revision 3: who the second operator
is (now named), the blind-signature scheme (still to review), and the
stale-device case (accepted, with a warning rule).

## Contents

0. The design in one page
1. The problem
2. Prior art
3. The design
4. Alternatives considered and rejected
5. Who learns what
6. Access, revocation, erasure, seizure and takedown
7. Cost
8. Adversary pass
9. Open questions, with a recommendation for each
10. Build slices and their tests
11. What exists, and what Khwarizmi built

---

## 0. The design in one page

1. **A page is state, not a log.** A card and a bounded set of posts. The
   owner's devices hold the truth; contacts hold a cache.
2. **Publishing costs the same whatever the audience.** A post is sealed once
   under a key every reader of that audience holds, and put once on a
   **store**. Readers pull. The publisher sends nothing per contact.
3. **The store is the guild-node store, not the rendezvous.** A separate
   process with its own key, named by the page's owner, holding ciphertext it
   cannot open. The rendezvous stays what DESIGN §6.1 says it is.
4. **A store is a convenience that can die.** With no store, a contact's
   device fetches the same sealed objects from the owner's device when both
   are on. With a store, nobody has to be online for anybody.
5. **Access is a key, and it changes on a clock and on removal.** Each ring
   has a **door**, a fixed slot holding one 72-byte row per reader, and a
   **room** per epoch holding the posts. A new epoch is a new door table and a
   new room. No message goes to any reader.
6. **Every device of the owner agrees on the epoch without asking a store.**
   The epoch travels through Notes, and the ring secret is derived, not drawn.
7. **The only way in is a code,** and the handshake that redeems it runs an
   ephemeral ML-KEM-768 + X25519 agreement. Everything after is symmetric.
8. **No one operator sees both who and what.** A device reaches a store under
   throwaway identities through the rendezvous relay that already exists. The
   store is a node a member runs. There is no reference store.
9. **Writing to a store needs the operator's token,** blind, so the operator
   knows it admitted somebody and not which page is theirs.
10. **Replies are direct messages** that quote a post.

Two limits, stated once. Two operators that compare logs know who reads whose
page. And a device that keeps the account seed after being unlinked is still
the account, as `internal/app/unlink.go` says.

---

## 1. The problem

**What is wrong today.** A person using Concord with several friend groups
has no way to show a photograph or a few lines to the people they know, as
individuals, and have it there when each of them next looks.

- A **guild or a forum channel** shows every member to every other member.
  The roster is the MLS tree. People from different parts of a life end up in
  one list.
- A **story** (`internal/app/story.go`) is scoped to a guild, is text on a
  preset, lasts a day, and has the same roster.
- A **direct message** to each person is a push per person, and a picture is
  sent once for each.
- All three reach someone who is offline only through a mailbox built for
  64 KiB envelopes, or wait for both to be online.

**Who has it.** The owner asked for it. Beyond that there is no measurement
of demand, and this document does not claim one. IDEAS.md §1 says to stop if
nobody has the problem; the honest position is that one person does and that
the first version should be small enough to find out about the rest.

**At what size.** Tens of people. A contact is made by redeeming a one-time
code, in person or sent by hand, and nobody redeems thousands. The first
version caps an account at **512 contacts**. Section 7 says what the design
would cost past that, so the cap is seen to be a choice of scope and not a
wall in the mechanism.

**What it is not.** Not a public audience, not a forum (forum channels are
that), not a way to be found.

---

## 2. Prior art

**Secure Scuttlebutt.** A signed, append-only feed per identity, gossiped
among friends. It teaches that a single-writer feed replicated by pull works
offline. It fails here because feeds and follows are public, an append-only
chain cannot erase, a signature under the identity key is a proof the reader
can show anyone, and a first sync is beyond a phone.

**SSB private groups.** One symmetric key, wrapped per recipient in slots
found by trial decryption. It teaches the row table of 3.6. It fails on
removal, which was left as "start a new group".

**Briar.** Blogs synchronised only between contacts, device to device. It
teaches contact-only distribution, connecting by code, and that the pairwise
path is a sound floor. It fails on offline (two devices must be on together,
later patched with a mailbox the user must keep running) and every item
crosses every link.

**Nostr.** Signed events posted to relays the author names; readers pull. It
teaches dumb replaceable stores, O(1) publishing, and the author telling
readers where to look. It fails on privacy: events are public and signed, a
reader's filter names the authors it follows, and deletion is a request.

**Cwtch.** Servers are boards of ciphertext; a client downloads the board and
keeps what it can open. It teaches that hiding what you read means fetching
more than you need. This design does that for the table of changed heads,
where an entry is 40 bytes, and not for content.

**Bluesky PDS.** A signed repository per account on a host, movable between
hosts, content-addressed blobs. It teaches that the unit is the account's own
repository. It fails because it is public and rests on large always-on
infrastructure.

**MLS as a broadcast group.** One sender, TreeKEM removal in O(log N). It
fails because the tree names every member to every member and every reader
must process every commit in order.

**Privacy Pass (RFC 9576 to 9578) and blind RSA (RFC 9474).** An issuer signs
a token it cannot later recognise. It teaches how a store can ration writes
by something that costs, without learning which writer is which.

**Tor's guard and exit split, and DM-METADATA.md's two nodes.** One hop knows
who, the other knows what. It teaches the only affordable answer to finding
5, and DM-METADATA §2 already states its limit: two nodes that share what
they see are one node.

---

## 3. The design

### 3.1 Terms

- **Contact.** An account connected to this one by redeeming a code.
- **Pair key** `P`. 32 bytes shared by the owner and one contact.
- **Owner secret** `O`. 32 random bytes per account, carried to the
  account's other devices through Notes and the device-link handover.
- **Ring.** One audience. The first version has two: **card** (every
  contact) and **page** (every contact not shut out).
- **Epoch** `e`. A counter per ring. It rises every 30 days and at every
  removal.
- **Removed set** `T`. For a ring, a set of (contact, counter). A contact's
  counter starts absent, becomes 1 when it is removed, 2 when it is let back,
  and so on: odd is out, even is in. Where two copies differ, the higher
  counter for each contact wins.
- **Door.** A ring's fixed slot. It holds the row table for the current
  epoch.
- **Room.** A ring's slot for one epoch. It holds the content.
- **Slot.** 16 bytes, `SHA-256(W.pub)[:16]`. Only the holder of the signing
  key `W` can write it.
- **Store.** A node that holds slots. **Allocation**: what one token buys on
  one store.

### 3.2 One store: the guild-node storage role

GUILD-NODES.md designs a node that is not the rendezvous ("a separate process
with a separate key", §1.5), that an owner names, that holds sealed objects
by content address and serves them (§1.1), and whose operator sets
`--max-disk` and `--max-rate` (§6.5). None of it is built. Social builds that
storage role, as `concord --node` with the role `store`, and a guild later
uses the same code for attachments, large-file chunks and archive pages.

The same in both: the node key and process, sealed content-addressed objects,
the rule that a reader checks everything against something the node cannot
make, operator limits, the egress account, delete and block.

Where a page needs something different, and why:

| GUILD-NODES | A page | Why |
|---|---|---|
| The node knows the owner by a service key and is added by pasting a code | An allocation is opened by a blind token | The operator of a guild's node knows which guild it serves. The operator of a page's store should not know whose page it holds. Both doors can exist on one node |
| Each reader device holds a ticket under a pseudonym | A reader shows nothing; knowing the slot is the right to read it | A ticket per device lets the node count an audience exactly and follow each reader. For a guild of thousands that is the price of quotas per member. For a page it is the contact list under pseudonyms |
| Append-only lanes, numbered by the node, heads signed by the node | One small head per slot, signed by the owner, replaced in place | A page is state. Lanes, the commit register, fan-out and presence are later roles on the same node |

**Who runs what.** The relay is the rendezvous that already exists. A store
is a `concord --node` that a member runs: the page's owner, a friend, or a
guild for its members. There is no reference store, and the project does not
run one for the public. Nobody new is invited to see metadata: the relay
already sees every device's address, and a store's operator is someone its
users chose and know. A person whose store and rendezvous are run by the same
hands is told so (3.5).

The rendezvous is not changed, except for the relay rule of 3.5. The
reference Fly machine for it stays 256 MB with no volume, and "stores none of
your data" stays true of it. DESIGN §1's "no message store" and §13's "no central store to breach,
subpoena, or leak" do not stay true as written; 6.6 gives the amendment.

### 3.3 The store's verbs, admission and limits

One stream protocol. Every request that changes anything carries a signature
over

    domain ‖ verb ‖ node id ‖ slot ‖ name ‖ version ‖ expiry ‖ SHA-256(bytes)

so a request recorded at one store is refused at another, after its expiry,
and below the stored version.

| Verb | Signed by | The store checks |
|---|---|---|
| `open(A.pub, token)` | the allocation key `A` | the token verifies and was not spent this period |
| `renew(A.pub)` | `A` | the allocation exists; the store has room |
| `slot(A.pub, W.pub)` | `A`, and `W` for its claim (slice 2a item 5) | at most 12 slots in an allocation |
| `put(W.pub, name, …)` | `W` | the slot is in a live allocation; for `head`, version is the stored one plus one and the epoch does not fall; quota; the hash is not blocked |
| `del(W.pub, name, …)`, `drop(W.pub, …)` | `W` | as above |
| `get(slot, name)` | nobody; the reader must hold the slot itself (3.4: the table of heads does not give it) | the egress account, charged for what is sent; answers with the size first |
| `heads(since)` | nobody | `since` is one of six fixed spans; one a minute per session, from its own tenth of the cap; slots are named by a hash a reader can compute and `get` does not take (3.4) |

**Admission.** A token is a blind signature by the store's operator over a
random value and a period (RFC 9474; one period is 35 days). The operator
hands a person a code. The device asks for the token through the relay, under
a throwaway identity used for nothing else, and presents the code. It spends
the token under a different throwaway identity (a write session's, §10, slice
3a as built, item 3) after a random delay of up to two days; until then the page is served device to device. The operator
knows which code it honoured, so which person, and not that person's address.
An operator that runs the stock store, and anyone who takes its disk, cannot
tell by cryptography which allocation that person opened. An operator that
changes its store can: blindness hides which token a signature became, not
which key made it, so a store that hands each person a key of their own
knows at `open` whose token it is. Only people comparing the key they were
given with each other catches that, and that check is not built yet (slice
2b as built, item 9; a requirement on slices 3, 4 and 8 before the token is
offered to people). On a store of N pages the stock store hides one among N,
and section 5 says how little that is when N is small.

Until the token scheme has had its review, a private build admits by the code
alone: the store then knows which person opened which allocation. (Slice 2b
built the token; it is off by default until that review. As built: §10,
"Slice 2b as built".)

Without a token an account has no allocation, and its page is served device
to device only (3.10).

**Limits.**

| Limit | Default | Notes |
|---|---|---|
| Bytes per allocation | 16 MiB | all of a page's slots together |
| Slots per allocation | 12 | two doors, a blob slot and an owner slot; two rooms, twice over while an epoch turns, and twice more in a fork |
| One object | 5 MiB | the inline picture cap |
| Life of anything | 35 days after its last signed put or touch | no exception; this is the retention ceiling |
| Allocations | disk ÷ 16 MiB | when full, `open` is refused; **nothing is evicted** |
| Egress | `CONCORD_STORE_DAILY_GB`, default 30, no unlimited setting | a tenth is for `heads`; of the rest, half is divided equally into a floor per live allocation and half is first come, less a twentieth of the cap for owners' reads of their own slots (at most twice `AllocBytes` an allocation a day). Everything a store serves in a day, own reads included, is within the cap (the tokens' `tokenkey` and `issue`, a thousandth each, aside). The default is three times the load of 1,000 users in section 7 |

The floor is what keeps the cap from being a switch anyone can throw. Reading
in a loop spends the shared half and then the floors of the allocations
whose slot names the reader knows, which are pages it is a contact of. Every
other page still has its floor. Minting allocations to read from needs
tokens.

**Refresh.** Once a day, at a random time while connected and whether or not
Social is open, a device of the owner opens a write session, asks each listed
store for its own heads and puts back whatever is missing or older than a
week.

**Refusals.** To a reader every refusal is the same. To a writer who proves
it holds `W`, a store that removed an allocation says so (6.5), so the device
stops putting it back there.

### 3.4 Formats and round trips

All sealing is XChaCha20-Poly1305 with a random 24-byte nonce. Sizes are
padded to the classes named.

**A room head** (4, 16 or 64 KiB; object name `head`):

    W.pub 32 ‖ epoch 4 ‖ version 8 ‖ expiry 4 ‖ nonce 24 ‖
    seal(key, items of the first chunk ‖ SHA-256 of each older chunk) ‖ sig 64
    key = HKDF(S, "concord page room v1")

The first chunk is the card, or the newest posts (Khwarizmi's `Item` and
`Card`: text to 4,000 bytes, up to ten pictures, an expiry). A page holds at
most 500 posts in at most 32 chunks, so the hash list is at most 1 KiB. Older
chunks are objects named by their hash.

**A door head** (5.7, 10.2, 19.2 or 37.2 KiB for 64, 128, 256 or 512 rows, with its notice; the exact layout and sizes are in section 10, "Slice 1 as built"):

    W.pub 32 ‖ epoch 4 ‖ removed head 16 ‖ members head 16 ‖ version 8 ‖
    expiry 4 ‖ notes 32 ‖ rows ‖ notice nonce 24 ‖ notice 1,040 ‖ sig 64
    row   = tag 8 ‖ AEAD(k, S ‖ room slot)           8 + 48 + 16 = 72 bytes
    head  = HKDF(O, "removed head" ‖ ring ‖ e ‖ SHA-256(T))[:16]
    mhead = HKDF(O, "members head" ‖ ring ‖ e ‖ SHA-256(T) ‖ version ‖ SHA-256(M))[:16]
    tag   = HKDF(P, "row"  ‖ door ‖ e ‖ head ‖ mhead ‖ version)[:8]
    k     = HKDF(P, "wrap" ‖ door ‖ e ‖ head ‖ mhead ‖ version)

`M` is the set of contacts with a row, sorted, each with a value derived
from its pair key `P`, so a contact re-paired on one device and not yet on
another makes another member set. Such a device must not write the door at
all once the re-pair's epoch has started; 3.8 says how it knows. The members head is keyed by `O` for the
same reason as the head, and takes the version so that it is new with every
version and two doors do not show whether the members changed between them.
It takes `T`, so the two branches of a fork carry different members heads
whether or not their audiences match. A reader copies it, as it copies the
head.

The head is keyed by `O`. An unkeyed `SHA-256(T)[:16]` (this section's first
draft) could be tested against a candidate list: `T` is a few entries, each the
hash of a public account key and a small counter, and a store or any former
contact recovered a shut-out in milliseconds (review F1). It also gave every
door of an owner who never removed anyone one constant, and told a removal from
a clock epoch. Keyed, and bound to the ring and `e`, the same bytes come only
from the same `(O, ring, e, T)`, so devices of one account still agree and a
fork (one `e`, two `T`) still shows as two values, and nobody without `O` can
test a guess. A reader never computes it; it copies the 16 bytes.

Rows are filled to the class with filler rows derived from `O`, the ring,
`e`, `T`, `M`, the version and the row's index, which look random to everyone
else, and then sorted as whole 72-byte rows. Every row changes with every
version and with every member set, so two doors of one epoch do not show
which contacts were added between them, and two doors of one version built
with different members (two devices racing) share no row. A row is
the one exception to the random nonce: its nonce is fixed at zero, which is
sound because each `k` seals exactly one plaintext, `S` and the room slot
being functions of the same inputs as `k` (3.6). Slice 1 has a test that no
`k` is ever used for a second plaintext.

A door also carries, after the rows, a **notice** of at most 1 KiB sealed
under `HKDF(S, "notice")` (the owner's current stores and reach; its format
from slice 4b: §10, "Slice 4b as built", item 1), and may
name one object of **sealed notes** (3.8).

**A picture** is a sealed blob named by the hash of its ciphertext, padded to
a multiple of 64 KiB, in a blob slot that has no head. Pictures go through
the existing cleaner, scaler and previewer unchanged.

**The table of changed heads.** One entry per slot whose head changed in the
span asked for: `hid 16 ‖ version 8 ‖ SHA-256(head)[:16]`, 40 bytes, where
`hid = SHA-256("concord store heads v1" 0x00 ‖ slot)[:16]`, sorted by `hid`.
A device always asks for the whole table, and finds the slots it reads by
hashing them. **Changed in review 2a (F3a):** the table first listed slots
themselves. `get` needs nothing but a slot and a name, and `head` is a fixed
name, so anyone who fetched the table could read every door and room head on
the store: every page's size class, every sealed head kept for the day a key
leaks, and every page's floor of egress spent by a loop (3.3 says a looping
reader reaches only the floors of pages it knows). A reader is meant to hold
a slot because a door or a pairing gave it (3.6, 3.7); the hash keeps that
true, since nobody can go from `hid` back to the slot. `since` is one of 1 hour, 6 hours, 1 day,
3 days, 7 days or everything, so a cursor cannot mark a device.

**Round trips,** each through the relay:

| To do | Requests |
|---|---|
| Learn what changed | 1 (`heads`) |
| Open a page whose epoch the device holds | 1 (room `head`), then the previews in parallel |
| Open a page whose epoch moved | 2 (door `head`, room `head`), then previews |
| Publish text | 1 (room `head`) |
| Publish a picture | 3 (blob, preview, room `head`) |
| New epoch | 2 (room `head`, door `head`) |

### 3.5 Reaching a store

A device never speaks to a store as itself or from its own address.

- **Throwaway identities, one per purpose.** A dial-only libp2p host with a
  new key, which does not listen, joins no DHT and announces nothing. There
  are three kinds and they never share a session: one to ask for a token; a
  **write** identity, which touches only the owner's own allocation; and a
  **read** identity, which reads other people's pages. So the store never
  sees one session both own a page and read others. A read session opens
  when the Social screen is opened, not when the app comes to the front. A
  write session opens to publish and for the daily refresh.
- **Through a relay run by somebody else.** The store keeps a circuit
  reservation at one or more rendezvous relays that its own operator does not
  run. The device dials `/p2p/<relay>/p2p-circuit/p2p/<store>`. The session
  inside the circuit is between the throwaway key and the store's key.
- **The relay rule.** A rendezvous may list store nodes it will hold a
  reservation for. Circuits to them come from a pool of their own, so they
  never take one of the 64 circuits that carry people behind NAT, and the
  pool is held to a quarter of the relay resources both share, so it never
  starves them. Each client address (a /64 for IPv6) has a daily byte budget
  for store circuits, counted again at its /56 and /48 (an IPv4 address at
  its /24) with a small multiple of it, and the relay has a daily total; the
  per-circuit allowance is set well above a session's needs so an honest
  session is not cut. A full pool, or a full share, does not just refuse: a
  newcomer that holds less takes the place of the biggest holder's oldest
  circuit, so no handful of addresses keeps everybody else out. A stranger looping `heads` spends its own address's
  budget at the relay and the `heads` tenth at the store. Whoever holds many
  /48s still holds many budgets, and whoever spends the relay's daily total
  first closes the pool for everybody until the UTC day turns (slice 3b as
  built, item 11).
  This is the third of the asks in Khwarizmi's boards study, narrowed: the
  destination is a listed store, not an arbitrary host, and nothing reaches a
  user's device through it.

The relay's operator sees the device's address, that it uses that store, when
and how many bytes. The store's operator sees a throwaway key arriving from
the relay, and slots. Section 5 is exact about each.

If a device's rendezvous and its store are run by the same person, the app
does not pretend. It says, in Social's settings: "One operator can see who reads
whose page." (How the device knows: §10, slice 3a as built, item 8.) DM-METADATA §2 sets the same rule for its second node.

A circuit is a Noise session (POST-QUANTUM row 6), so the names of slots, not
their content, would be open to a recorder with a future quantum computer.

### 3.6 Keys, epochs and rotation

Everything the owner needs for a ring is derived:

    S        = HKDF(O, "ring secret" ‖ ring ‖ e ‖ SHA-256(T))
    W_room   = Ed25519(HKDF(O, "room sign" ‖ ring ‖ e ‖ SHA-256(T)))
    W_door   = Ed25519(HKDF(O, "door sign" ‖ ring))
    A        = Ed25519(HKDF(O, "allocation" ‖ store node id))

A reader is given `S` and the room slot, never `O`, so it can read and cannot
sign. The head's signature under `W_room` is what tells a reader the owner
wrote it; a ring key alone could not, since every reader holds it. The
account key signs nothing on a page.

**A new epoch** is: raise `e` (and raise a contact's counter in `T` if it
was removed or let back), seal
the content under the new `S` and put the new room, then put the door with
one row per current member. Readers see the door change in the table of
heads, fetch it, open their row, and read the new room. The old room is
dropped. Every member does one extra request. The owner uploads the door (at
most 37.2 KiB) and the ring's text.

It happens every 30 days, at a removal, at a re-admission, and at a re-pair
(3.8).

**Agreement between the owner's devices.** The pair `(e, T)` for each ring is
a record in the Notes group, which is MLS between the account's own devices
and does not pass through a store. A device applies three rules:

1. It never puts a door or a room below the highest `(e, T)` it has seen,
   from Notes or from any head it could verify. A store that serves an old
   owner slot, or an empty store after a wipe, cannot lower that.
2. Before any publish it takes what Notes mail it can reach and reads its own
   doors.
3. On adopting an epoch it says so in Notes. The device that made a removal
   shows which of the account's devices have not yet confirmed.

**Forks.** Two devices that hold the same `(e, T)` derive the same secret
and the same room, and for the same contacts the same door, byte for byte, so
racing to publish an epoch on different stores cannot diverge. If one of them
has a newer contact, its door has one more row and the higher version; if
both race to one version with different contacts, their doors share no row
(the members head, 3.4), so neither shows the other's contact. Two devices that hold different `T` for the
same `e` derive different secrets and different rooms. A reader that meets two
doors with one epoch and two different removed heads knows it is a fork, reads
both, and waits (`AssemblePage` returns `ErrFork`). Each owner device, on learning the other's record, moves to
`e + 1` with the two sets merged contact by contact, the higher counter
winning, and both doors are replaced. So a contact shut out on one device and
let back in later on another ends as the later act says, and a heal neither
bars anyone for good nor brings anyone back.

**The case that remains.** Device A removes a contact. Device B has not
received the Notes record and cannot reach a store that A wrote to. B
publishes. B's post is under the old secret, and the removed contact can read
it. B cannot know. Nothing short of an authority that is always reachable
closes this, and Concord has none by design. It is bounded three ways: Notes
is delivered by the mailbox within the fortnight it keeps mail; the 30-day
clock ends the old secret regardless; and A's screen names B as unconfirmed.
And B warns: before publishing, a device whose last Notes sync is older than
the mailbox's 14 days, and which could verify no door of its own on any
store, says that another device may have removed someone it has not heard
about, and asks whether to post anyway.

### 3.7 Connecting

Khwarizmi's codes and proofs stand (`internal/pages/code.go`): a 128-bit
one-time secret, HMAC proofs bound to both peer ids, redeem once, "met" for a
code shown in person (and only a code that arrives by camera or NFC counts: item 18 of §10). Two additions to the same two frames. The scanner sends
an ephemeral ML-KEM-768 encapsulation key and an X25519 key; the issuer
answers with the ciphertext and its own X25519 key.

    P = hybrid.Derive(salt = transcript, "concord page pair v1",
                      ML-KEM secret, X25519 secret, code secret)

Each side then sends, sealed under `P`, its **grant**: the two door slots,
the blob slot, its stores, and its **reach** (its rendezvous nodes, its
device keys, and the signed hybrid-key advert `mailboxpq.go` already makes).
About 4 KiB each way, once. Adding a contact starts no epoch: the new
contact's row is added to the current door.

Redeeming needs one of the issuer's devices online, as a DM invite does.

### 3.8 Notes between a pair

A few things must pass between one contact and the owner. A connection is
mutual: each side has a row in the other's doors and reads them. So a note
rides in **the sender's own door**.

- What every current reader may know goes in the door's sealed **notice**:
  the owner's stores and reach. Relocation is this. An owner who moves stores
  writes the new list into the notice on every listed store that is still
  alive, and readers pick it up the next time they see the door change.
- What is for one contact goes in **sealed notes**: one object in the door's
  slot, a list of entries each addressed by a tag from `P` and sealed to that
  contact's hybrid keys (`mbxseal` version 2, about 1.3 KiB an entry), with a
  counter and an HMAC under `P`. A reader fetches the object when the door
  names one and looks for its own tag.

Three notes exist in the first version:

- **Re-pair.** A contact unlinked a device. Its remaining device puts, in its
  own door's notes, an entry for each page it follows: a fresh pair key, its
  signed revocation of the old device and its own certificate. The owner
  takes it only from a device whose certificate verifies and is not revoked
  by anything it has seen, replaces `P`, and starts a new epoch. The unlinked
  device held the old `P` but not the owner's keys, so it cannot read the new
  one and has no row from then on, provided no owner device writes a door of
  the new epoch with the old `P` (below).

**A door after a re-pair.** `(e, T)` reaches the owner's other devices in
Notes (3.6), the contact table with `P` in the owner slot (3.9), so a device
can hold `e + 1` and the contact's old `P`. Its door would have a row under
the old `P`, and that row holds the same `S` and room slot as the new key's
row in the door of the device that took the re-pair: `S` and the room depend
on `(O, ring, e, T)`, never on `P`. The unlinked device knows the door's name
and holds the old `P`, so from that one door it reads the whole epoch, and
the contact's good device finds no row there and takes itself as removed.
The rule:

- The Notes record that starts a re-pair epoch carries, beside `(e, T)`, the
  `MemberKeyID` of the pair key it replaced (sealed in Notes like the rest;
  the key id is the same on both sides of the pair, so it never leaves a
  device in the clear).
- Before it writes a door, a device passes every replaced key id it holds
  for the ring as `DoorInput.Replaced`. `BuildDoor` refuses a member that is
  not shut out and is still listed with one (`ErrReplacedKey`).
- On that error the device puts no door. It reads the owner slot, takes the
  new `P`, and builds again; until it has the new `P` it writes nothing for
  that ring, as with rule 1 of 3.6.

The core enforces the check once it is given the list; carrying the list in
Notes, passing it, and not writing on `ErrReplacedKey` are slices 4, 6 and
7's duty. A re-pair key already in the table, sent by two contacts or by one
person from two accounts, is refused at the re-pair (slice 7); `BuildDoor`
names it `ErrSamePair` if it gets that far.
- **New owner secret.** When the owner unlinks a device, the account draws a
  new `O`, which changes every door. The old doors, on each store, get a last
  notes object with an entry per contact: the new doors and a new pair key,
  sealed to that contact's keys, which the unlinked device does not hold. At
  512 contacts that object is about 670 KiB, cut into 16 pieces by tag so a
  reader fetches about 42 KiB. An unlinked device that kept its files reads
  nothing after that. One that kept the seed is the account.
- **Bye.** The contact disconnected. The owner drops the row at the next
  epoch.

Being removed needs no note. The door is signed, and a reader that finds no
row for itself in the current door has been removed; an honest device then
erases what it held.

**When a side has no store alive,** or no allocation at all, the same entry
goes as a mailbox note to the other side's devices, and only then. A
relocation by mailbox is trickled: one deposit every few minutes, in random
order, over a day or more. Section 5 says what that still gives away.

### 3.9 The owner's own devices

Each device is independent. What a second device needs is in an **owner
slot** sealed under a key from `O`: the contact table (about 120 bytes a
contact: 61 KiB at 512) and any work in progress. Posts are in the rooms. A
device that connects reads the table of heads, finds its own slots in it, and
merges: items are a set keyed by id, the later revision wins, and the store's
version check orders the writes. `O`, the epochs and the removed sets come
from Notes, never from the owner slot.

A phrase restore brings back the account key and nothing else, as it does for
every conversation. The restored account starts a new page and its contacts
reconnect by code.

### 3.10 The day every store dies

DESIGN §6.5 asks for specifics.

**Keeps working, with no store anywhere:**

- Every page a device has already fetched, until its posts expire.
- Writing, editing and erasing on the owner's own devices.
- **Reading, device to device.** A device answers `get` for its own slots
  with the same sealed bytes. The reader dials as a throwaway identity, so a
  relay on the path is not shown the pair by their keys. Every request
  answers a nonce from the owner's device with an HMAC: under the current
  `S` for a room or a picture, and under the pair key of a contact who is
  currently in the ring for a door. A removed contact knows the door's name
  and holds neither, so it gets the same silence as a stranger, counted
  before anything is read. Serving keeps the byte meters, the header refusal
  and the whole-reply deadline from Khwarizmi's reviews. A reader with the
  Social screen open, and no store answering, dials the owner's devices where
  it last saw them and at the relay paths in their reach. It does not ask our
  rendezvous to find them unless a person presses Find, which is his rule and
  a good one.
- Epochs, removals and re-pairs: the epoch is in Notes, the doors are served
  the same way, and pair notes fall back to the mailbox (3.8).
- Connecting by code.

**Stops working:**

- Reading the page of someone whose devices are all off. That is the whole
  of what a store adds, and it is what a DM is without the mailbox.
- Second-device sync of the contact table, until the two devices meet.

**What the direct path costs.** The two devices see each other's addresses,
and the owner's device sees who asked and when (the pair key says which
contact). That is true of every direct
connection in Concord, and it is why a store is used first when there is one.

**Moving.** An owner lists up to three stores. Losing one loses nothing: the
owner's device puts the page on another and writes the new list into the
notice of its doors on the stores that remain.

### 3.11 What Social does not have

A reply opens the 1:1 with the post's author and sends a message that names
the post; both sides show it under the post. There are no public comments, no
likes others see, no reposts, no follower counts, no view receipts, no post
notifications, no video and, in the first version, no lists. A page contact
gets one right outside pages: its DM invite skips the Requests tray.

---

## 4. Alternatives considered and rejected

| Alternative | Why not |
|---|---|
| **Do not build it;** make a guild of your contacts | The roster shows each of them to all of them, and pictures still wait for a member to be online |
| **Do not build a store;** device to device only (Khwarizmi's v1) | Each picture uploaded once per contact; nothing while the owner is offline. Kept as the floor of 3.10 |
| Put the store in the rendezvous (revision 1) | It makes the rendezvous a host of content, which DESIGN §6.1 says it is not, and puts who and what in one operator's hands |
| A second, separate store design beside GUILD-NODES | Two things to run, review and explain |
| Push each update through each contact's mailbox | O(N) seals and deposits a post, and the mailbox holds 64 KiB envelopes in memory |
| Wake the owner's phone to serve | Battery in proportion to readers; the push provider learns the pattern |
| Contacts pass copies to each other | Contacts learn of each other; a copy cannot be recalled |
| One MLS group per page | The tree names every member; every reader processes every commit |
| Ring secrets drawn at random | Two devices of one account can draw different ones for the same epoch (finding 2) |
| A chain of move tables from slot to slot (revision 1) | 180 days of tables on a store, and a reader away longer is lost. A fixed door needs neither |
| Buckets of heads (revision 1) | The set of buckets marks a device, and a store can thin a bucket |
| Private information retrieval for content | A scan of the whole store per query |
| Decoy reads | Blur, at k times the bytes; an interim measure where a relay does the work |
| A fresh throwaway identity per page | Twenty sessions to open a feed; the store learns little less, since it sees no address either way |
| Limits per address | IPv6 and VPNs make addresses free |
| Evict the longest-idle slot when full | Favours whoever writes constantly |
| A read ticket per reader device | The store counts and follows each reader |
| Records signed by the account key | A transferable proof in every reader's hands |
| A key tree for O(log N) rows | At 512 the whole table is 37.2 KiB |
| A reference store run by the project | A new party that sees metadata for everyone, and a host of content the project answers for. A member's node is neither |
| Relocation by mailbox as the normal path (revision 2) | A thousand deposits from one address to a thousand tags is the contact list, to the rendezvous |
| One throwaway session for everything (revision 2) | The store sees the owner of one page read the others |

---

## 5. Who learns what

The relay is the rendezvous. The store is a member's node. Different people
run them.

**The store's operator learns:**

1. For each slot: that it exists, the time and padded size of every write,
   and how often and when it is read. It cannot tell a post from an edit.
   It can tell an erase when the erase sends `del` (for the post's pictures,
   or for an older chunk object that changed with it), and a refresh, which
   starts with `renew` and puts again what is a week old (slice 4a as built,
   fix round, item F12). It can tell that a picture was added, to within
   64 KiB, and the size of an audience as one of four classes (64, 128, 256,
   512).
2. Which slots make one allocation: one page's doors, rooms and pictures.
3. Which slots one read session read. Opening the feed reads the rooms of the
   pages at its top, so this is **a part of what one unnamed device
   follows**. The set is stable, so the store can tell that two read sessions
   are probably the same device. A read session never touches the device's
   own allocation, so the store is not shown which page that device owns. It
   can still guess, on a small store, from a write session and a read session
   that keep arriving close together.
   As built (slice 5 fix round, M4): a device reads a contact's page from
   one of the contact's stores, its store of the day, drawn at random and
   kept until the UTC day turns; another store is asked only when that one
   fails. So, **per read**, one operator learns it: that store sees the
   door, the room head, the older chunks and pictures read, when, and
   their sizes. **Per day**, each other store of the contact learns at most
   one get of one door for that contact (the daily compare, so 4b's
   cross-store key compares still run), and every store learns of a read
   that failed over to it. The compare comes at a random time within five
   minutes of the day's first read of that contact, or at the screen's
   close if the screen closes first: so the other stores learn the time of
   that read to within five minutes, or the time of the close. Each
   compare get is made over a read session of its own, under a throwaway
   identity opened for that one get and closed after it, never over the
   screen's read session to that store. The compares of a short visit
   run together at its close, so a store that serves several of the
   reader's contacts can link their gets by the moment, though not by the
   session. Over a screen visit, the store of
   the day sees the part of the reader's follow set whose store of the day
   it is; a store that only gets a compare's door get learns nothing else of
   who the reader reads. The store of the day and the day's
   compare are kept across a restart (in the contact's claim), so a phone
   that restarts the app often still uses one store a day and compares
   once.
4. **Whom it admitted.** A member who runs a store gave each code to a person
   it knows. The blind token hides which of its N allocations is whose, and
   no more: with N pages it is one among N, and the operator can narrow it by
   when a page first appeared (hence the delay before spending), by its size
   class, and by when it is written. The set a page hides in is the codes
   redeemed in the same two days, not N, and on a friends' store that is
   often one. On a store of five friends this is close to knowing. A person
   who needs it not to be known runs their own store.
   This holds against an operator that runs the stock store. One that
   changes its store to give each person a key of its own learns whose
   token each `open` spends, and nothing the person sees differs, until
   contacts compare the key ids they were given (slice 2b as built, item 9:
   required, not built).

It does not learn any address of a user, any account or device key by
cryptography, any content, card or name, or who is shut out.

**The relay's operator (the rendezvous) learns:** the address of each device
that opens a store circuit, to which store, when, and how many bytes each
way. So it knows who uses Social, which store they use, and roughly when
someone posted a picture. A read is one circuit, to the store of the day;
the daily compare adds one short circuit a day to each other store of the
contact, at a random time within five minutes of a read or at the
screen's close. It does not learn any slot. It learned every
device's address already: a device opens a store's circuit only through a
relay on its own rendezvous list, never one a path or a contact names, and
dials that relay only at the addresses its list gives, never at one a path
names (slice 3a fix round, item F4; fix round 2, item R1). Its owner can also
name relays for Social alone in `CONCORD_SOCIAL_RELAY` (`pages.SocialRelayEnv`,
`pageRelays`). The rendezvous list serves the mailbox and calls, and goes into
invites, contact links and device-link codes, so a relay private to one machine
is named there and not on it.

**One relay per device, stated.** A device reaches a store through one
relay for all its sessions, token, write and read alike (`pagenet.Device`).
A store that reserves at more than one relay sees which relay each session
came through, so with several relays the relay id splits the store's users
into groups and joins one device's sessions across kinds within its group.
With the one relay a store has in 3b, this shows nothing; a store with
more must expect it, and choosing the relay per session among the store's
is left until a store has more than one (review 3a, L6).

**Together,** a relay and a store that compare logs match a circuit's time
and size on both sides and get the address that reads and the address that
writes. That is the residual, and it is unavoidable only in this sense:
Concord has no anonymity layer (DESIGN §13), and anything short of one can be
joined by the parties it passes through. When one person runs both, they need
not compare anything, and the app says so.

**The rendezvous, as mailbox, when every store of a sender is dead.** A
relocation then goes by mailbox: up to 1,024 deposits from one address to as
many tags. Trickled over a day they are mixed with other mail, but a
rendezvous that looks sees one address leave mail for an unusual number of
tags, and the tags are devices it can name. That is the contact list, the
class of fact DESIGN §6.4 says a node cannot learn, and here it can. It
happens only in that case; a person can decline it and let contacts
reconnect by code. A re-pair or a bye by mailbox is a handful of deposits,
and shows the rendezvous one pair, as a DM deposit does today.

**The other reader of the table of heads.** Anyone may fetch it. It shows
that opaque entries changed and when; an entry is a hash of a slot (3.4), so
a stranger learns no slot it can read. A former contact knows the door it used
to read, so it sees when that ring starts an epoch, and on a store with few
pages it can guess which new slot is the new room and from then on see when,
not what, the owner posts. A busy store hides it among others. Stated, not
fixed.

**A contact learns** the owner's device keys and rendezvous nodes (in the
reach), the audience's size class from the door, and that the owner has a
note for somebody when a notes object appears.
It also reads each ring's epoch in the clear. A ring starts at a random epoch
below 2^31 (§10 item 20), so the number counts nothing; a change between two
doors it has seen shows that something happened (a clock epoch, a shut-out, a
re-pair) and not which. The door's removed head is keyed by `O` (§3.4), so it
shows only whether two doors agree, never who is in the set. The members
head is keyed by `O` and bound to the ring, `e`, `T` and the version (§3.4).
It shows one thing: for two doors of one ring, epoch, `T` and version (two
devices racing), whether they were built for the same members with the same
pair keys. It never shows who the members are, how many, or who differs;
doors that differ in ring, epoch, `T` or version carry unrelated values, so
across versions and across the two branches of a fork it shows nothing. In
a race the rows show the same bit (all equal or none shared), which is the
price of byte-identical doors. A contact is not the only one who sees it: a
store offered both racing doors (it reads the one it refuses), and a former
contact who still knows the door's name, see the same bit and nothing more.

**Connecting (slice 5 fix round, L9).** A code's scanner dials the issuer
as its real peer id, at the addresses the code gives, so any relay carrying
that circuit (normally the issuer's rendezvous) sees the two peer ids pair,
once, at connect: as a DM invite does. The issuer names the page-pair
protocol (identify) only while it holds a live code, so any peer it is
connected to then learns that it uses Social; with no live code the node
names no Social protocol, and a stream for it gets libp2p's stock
"protocol not supported" (the page-pair leak, closed).

**Against today.** A DM deposit names both peer ids to the rendezvous
(DM-METADATA §1.4). Khwarizmi's design names both peer ids to any relay
carrying the pair and tells the owner who read. Here no single operator holds
a pair from reading while a store is alive (connecting shows one, above), and
the owner is told nothing, except on the direct path of 3.10.

---

## 6. Access, revocation, erasure, seizure and takedown

### 6.1 Acts

| Act | What happens | Takes effect |
|---|---|---|
| **Shut out** a contact | Its counter in the page ring's removed set becomes odd; new epoch. Stays in the card ring | Forward |
| **Let back** a contact | Its counter becomes even; new epoch; it gets a row again | From that epoch. It does not get the epochs it missed |
| **Remove** a contact | Odd in both rings' removed sets; new epochs | Forward |
| A contact **unlinks a device** | Re-pair; new epoch | Forward, once the owner's device has the note |
| The owner **unlinks a device** | New `O`; a sealed note for every contact with a new pair key | Forward, per contact as each reads its note |
| **Erase** a post | Room head replaced; blob deleted | On each reader's next sync |
| **Erase the page** | Every slot dropped; an empty door | As above |

"Forward" means: nothing sealed after the new epoch opens with the old keys.
The exception is the stale device of 3.6.

### 6.2 What a removed contact keeps

Everything its devices fetched, with the keys. The ring secrets of the epochs
it was in. The door's name, so it sees when later epochs begin and the
audience's size class, and on a small store may time the new room (section
5). It cannot read anything from the new epoch on, and cannot write.

A shut-out contact is told nothing. A stock client shows the card and no
posts. A modified client can see a door with no row for it.

### 6.3 Erasure, honestly

Erasing removes a post from the owner's devices and asks each store to delete
it. An honest store does. An honest reader's device deletes its copy at its
next sync, from the store and from the file. Nothing reaches a device that
stays offline, a modified client, a screenshot or a backup. A store that
keeps ciphertext keeps something only a reader who had the key can open. A
store can serve the old head to a reader that has not seen the newer one; the
reader's highest-version rule and a second store are the defences, and
neither is a proof. The 35-day ceiling bounds it.

### 6.4 What a seized store holds

For each live allocation: the current room of each ring, the previous one for
at most its remaining days, the doors, and the sealed pictures of posts not
yet expired or erased. Nothing older than 35 days past its owner's last
touch. Whatever logs the operator chose to keep. Besides, as bookkeeping
(slice 2a item 13): each slot's public key and counters, a dropped slot's for
35 days after the drop; the ids of allocations and slots the operator removed,
for good, so their keys stay refused; blocked hashes; the hashes of unspent
codes; with the token on, a hash of each token spent this period and the
last (slice 2b item 6), dropped a period after its own ends, and the lowest
period a token may still name, for each token key the store has taken a token
of, with that key's id; the day's four egress totals (the fourth, own
reads, since 4a fix round 2); for the current UTC day only, each
allocation's own reads, as a mark (4a fix round 4, I2); and the time of
the last GC.
No table gives the order its rows were written in to SQL:
each is keyed by a hash with no row id, except the objects, whose row ids are
random (slice 2b item 6). The file is another matter: a page of a table
keeps its rows where they were written, so a forensic reader of the raw file
could read the order of opening from it. The GC therefore writes the tables
and indexes that hold a row per page, per code or per spent token again in
key order every ten minutes, when something was written, and at a clean
stop; what is written since the last GC lies in order until the next. An
object put again is written on new pages, so where its bytes lie in the file
follows its last put, not its first (but on a full store, which writes it
over in place); and the few rows that share a leaf lie in the order they were
last put (slice 2b item 6). The sorter's temporary files stay in the store's
directory. A
running store checkpoints its write-ahead log after every erasure, within a
second unless a reader holds the log, so what was erased is not on the disk
of a store seized while it runs.

What opens it: a current ring secret, which is on the devices of the owner
and of each current reader. So a store's disk together with one reader's
unlocked device yields what that reader could already see, back to the start
of the current epoch and no further on the store's side. A kept post is
re-sealed into each new room, so its text is always under the current secret
only. A kept picture's ciphertext stays while it is kept; its key is only in
the current room.

The disk does not hold: any key, any account or device key, any address of a
user (those were at the relay), or the contact list. It holds the node's own
keys: `node.key`, and with the token on the operator's token key
(`token.key`). Seizing the token key lets the seizer mint tokens, that is
admit itself; it does not link any token to the code that bought it, which
the blind signature hides from the key's holder too (slice 2b item 8). The owner slot holds the
contact table sealed under `O`.

### 6.5 Takedown

A store is a host of ciphertext that somebody may tell it about. Its operator
has two verbs:

- `store rm <allocation>` deletes an allocation and refuses its key from then
  on. The owner's device is told, so it does not put the page back there.
- `store block <hash>` refuses a ciphertext hash, now and later.

A notice that comes with a key gives the operator knowledge of one object; it
can then delete it and block it. The operator of each store answers for that
store, and admits to it by codes it hands to people it knows. There is no
reference store for the project to answer for. Deleting, blocking and not
admitting are all refusal, which is the one thing Concord lets a node do. What a link to a slot and a key can be used for is
bounded by design: it is fetched only by Concord's store protocol, not by a
browser; an allocation is 16 MiB; its floor of egress is small; and it is
gone 35 days after its owner stops touching it. This is engineering, not
legal advice.

### 6.6 What DESIGN.md must then say

Two sentences change, and only these.

- §1, "no server that stores your messages" and "no message store": messages
  are still stored nowhere but on members' devices. *Add:* "A page is the
  exception a person opts into: its sealed posts may be held, for at most 35
  days, by a store node that a member runs and the page's owner chose. The
  rendezvous holds none of it."
- §13, "There is no central store to breach, subpoena, or leak": *becomes*
  "There is no central store. A member's store node holds sealed pages for
  the people it admitted; section 6.4 of SOCIAL.md lists what its disk
  yields, which is nothing readable without a reader's device."

---

## 7. Cost

*Measured* inputs: a hybrid seal is 124 µs and an open 87 µs for 4 KiB on a
desktop core; an Ed25519 signature is 17 µs. The rest is arithmetic from the
sizes in 3.4.

**The publisher's device.**

| | 10 contacts | 100 | 512 |
|---|---|---|---|
| A text post, per store | 4 to 16 KiB | the same | the same |
| A picture post, per store | picture (0.3 to 0.8 MiB typical) + preview (about 40 KiB) + head | the same | the same |
| A new epoch (monthly, or a removal) | 5.7 KiB door + the ring's text | 10.2 KiB + text | 37.2 KiB + text |
| CPU for a new epoch | 64 wraps, under 1 ms | 128 | 512, about 1 ms |
| A new contact | about 8 KiB of handshake; the door again | the same | the same |
| Moving stores | the doors again | the same | the same |
| A new owner secret (rare) | 13 KiB of sealed notes | 130 KiB | 670 KiB |
| Relocation with every store dead (rarer) | 28 KiB by mailbox, trickled | 280 KiB | 1.4 MiB over a day or more |
| Contact table | 1.2 KiB | 12 KiB | 61 KiB |
| Daily refresh | one write session and one `heads` request per store | the same | the same |
| Serving readers, with a store | nothing | nothing | nothing |

**A reader's phone,** on a store of 1,000 pages. Three in ten change a room
in a day (about 400 entries) and each page's four heads are refreshed weekly
(about 570 a day): about 1,000 entries, 40 KiB of table.

| | Following 10 | 100 | 512 |
|---|---|---|---|
| Table of heads on open, once a day | 40 KiB | the same | the same |
| Feed, first screen: 20 rooms and 20 previews | about 1 MiB | the same | the same |
| A followed ring's new epoch | one door, 5.7 to 37.2 KiB | the same | the same |
| State | 3 KiB | 30 KiB | 150 KiB |
| Background radio for Social | none | none | none |

A device reads when the Social screen opens and once a minute while it stays
open. The owner's daily refresh is the only traffic outside that.

**Opening one contact's page,** keys held, nothing cached, through the relay.
Targets, to be measured in slice 5 on a real phone:

| Link | Text on screen | First screen of previews |
|---|---|---|
| Session open; 50 ms a hop | 0.2 s | 0.6 s |
| Session open; 150 ms a hop | 0.6 s | 2 s |
| First request of a session | about eight more hop round trips: 0.4 s, or 1.2 s | |
| Page seen before | at once, from the cache, then refreshed | |

The read session is opened when the Social screen is, so the last row but
one is paid on the first page of a visit and shown from the cache meanwhile.

**The store and the relay.** A page with a week of posts is about 5 MiB
against a 16 MiB allocation: 1,000 pages is 5 GiB typical and 16 GiB at
quota. A thousand users at 10 MiB a day is 10 GiB a day, a third of the
default cap, and 300 GiB a month: about 6 USD at 0.02 USD a GiB (the first
critique's price for Fly, still not confirmed). The relay carries the same
bytes again, on the rendezvous operator's bill, inside its own daily total.
A member's store for a few dozen friends is a hundredth of this.

**Past 512.** The mechanism does not stop there. A door for 16,384 readers is
1.15 MiB and a picture seen by all of them costs a store 0.4 to 5 GiB. What
stops is the premise: nobody redeems that many codes, a note for each of that
many contacts is megabytes, and such an account is a broadcaster that should run its
own store. That is a different feature, and it is not designed here.

---

## 8. Adversary pass

**A malicious contact.**

| Attack | Result |
|---|---|
| Hands its keys to others | Works; an insider can always pass on what it reads. The next epoch ends it |
| Writes or defaces the page | Fails. It holds `S`, not `W` |
| With a store, forges a post to other readers | Fails. The head is signed, and `W.pub` hashes to the slot the door gave each reader |
| Learns who the other contacts are | Fails. Rows are tags under keys it does not hold. It learns the size class |
| Reads in a loop | Spends the shared egress and then that page's floor on that store, for that day. Other pages keep theirs; this page has its other stores and the direct path. **Removal does not end it** (review 2a F3d; this row first said it did): the door's key is fixed for the life of `O`, so a removed contact knows the door's slot for good and can spend that page's floor on every store, every day. It reads only the door, which shows it nothing new (6.2) |
| Forwards a link code | The first redeemer gets in, marked not met; the owner sees a new contact |
| As a publisher: oversized pictures | Refused from the stated size, then from the reply's first bytes; decode bounded from the header by `imgscale`; decoded once |
| As a publisher: a flood of posts | 500 posts and 32 chunks; a reader fetches what it scrolls to, within a per-contact daily meter |
| Sends a false re-pair or notice | A notice is in a door only the owner can sign; a re-pair needs `P` for the HMAC and an unrevoked certificate |

**A malicious store.**

| Attack | Result |
|---|---|
| Reads content | Fails |
| Withholds | Works, visibly; the reader tries the next store, then the owner's devices |
| Serves an old head | Refused by a reader that saw a newer one. A reader that did not is shown an old page, for at most the life of that epoch |
| Serves an old owner slot or an old door to the owner's device | The device does not write below what Notes told it (3.6) |
| Replays a `del` or `drop` taken at another store | Fails: node id, version and expiry are signed |
| Keeps erased ciphertext | Works; useless without a reader's key |
| Removes a row from a door | Fails: the door is signed whole |
| Links a read session to a person | Needs the relay's logs |
| Links a page to the person it admitted | Running the stock store: one among the N it admitted, narrowed by timing; section 5. Changing its store to give each person a key of its own: **works, unseen**, until contacts compare key ids (slice 2b as built, item 9; required before the token is offered to people) |
| Links a page's owner to what that device reads | The write and read sessions are separate; it can guess from their timing on a small store |

**A malicious relay.** Sees who uses the store and how much. Cannot read or
alter the session inside the circuit. Can refuse, which is visible.

**A stranger.** Cannot write without a token. Can read only slots it has
names for. Can fetch the table of heads, which is opaque, once a minute a
session, until its address's budget at the relay is spent; that spends the
`heads` tenth at the store and no page's floor. Gets silence from a device on
the direct path.

**A stranger with many identities** (slice 2a as built, item 2; fix check 2a
r2, findings 1 and 3). Peer ids are free. On a 1 GB store: 16 ids, or 8
direct addresses, that keep opening silent streams keep the transient scope
full, and every new stream, the owner's included, is refused while they
do; 13 ids that each know a different page's slot (contacts or former
contacts), or 4 IPv4 addresses that do, hold the whole 128 MiB of request
and reply memory, so a 14th page's reads are refused. Nothing is read,
written or kept on the disk; it is an outage for as long as they keep at
it. The per-peer and per-address caps make it take that many; they cannot
make it take more, because a store that lets strangers read cannot count
people. Slice 2b does not close it (this entry first said it did): reading
takes no token, and writing already took a code. Slice 3 is what closes it
(the relay's per-address budgets bound how many ids one client brings
through, and the store takes circuits only from its relays). Until then: a
public listener on a small box is the operator's risk.

**Someone with tokens to spend.** Gets one 16 MiB allocation per token for 35
days, with a floor of egress. Bounded by the operator's issuance; removed by
`store rm`.

**The rendezvous.** As relay it sees who uses which store and how much.
Social issues no lookup for a contact through it. It sees pair notes only
when a sender has no store alive, and then section 5 applies.

**A former contact.** Section 6.2. On the direct path it has no key to answer the nonce with.

**A contact's unlinked device.** Reads until the epoch that follows the
re-pair. If it kept the seed it can re-pair as the account, which is the limit
`unlink.go` states.

**The owner's unlinked device.** Reads until each contact has read its
note. Cannot write from the moment `O` changes.

**The owner's own stale device.** Section 3.6: publishes under the old
secret until it hears.

**A network observer.** Sees a device exchange bytes with a relay. One who
watches the relay and the store can match sizes and times, as the two
operators could.

**A recorder with a future quantum computer.** The pair key is hybrid and
ephemeral on both sides; ring secrets, rows and content are symmetric at 256
bits; pair notes are hybrid. Circuits are classical, so slot names in a
recording open; content does not. Signatures and the blind token are
classical, which matters only to a forger who is present.

---

## 9. Open questions, with a recommendation for each

1. **Is a second operator a precondition for release?** *Yes, and it is
   named.* The relay is the existing rendezvous. The store is a member's
   `concord --node`. The condition for a public release is therefore not that
   the project find a partner; it is that the release ships no store of its
   own and that the app tells a person plainly when their store and their
   rendezvous are in the same hands. The argument for holding to it: with one
   operator the store sees the address and the slot together, which is the
   contact graph, the class of fact DESIGN §6.4 says a node cannot learn. The
   argument against: DMs already show the rendezvous who leaves mail for
   whom. True, and not a reason to add to it.
2. **Which blind signature.** *RFC 9474, RSABSSA-SHA384-PSS-Randomized,*
   built in slice 2b (`internal/pagestore/blindrsa`; §10, "Slice 2b as
   built"). It is not `crypto/rsa` arithmetic alone, as this item first
   said: `crypto/rsa` has no raw private-key operation, so the arithmetic is
   `filippo.io/bigmod`, the constant-time library `crypto/rsa` itself is
   built on, which was already in `go.mod`; `crypto/rsa` verifies. All four
   Appendix A vectors pass. It is new cryptographic code and gets its own
   review before a public release; the switch stays off and private builds
   admit by code alone until then. **Open until that review.**
3. **How a person gets a store.** *Recommend:* run `concord --node` yourself,
   or take a code from a friend or a guild that runs one. With none, a page
   is device to device. Whether the guild screens should offer "host pages
   for members" is a later question for GUILD-NODES.
4. **The stale device (3.6).** *Accept it as stated,* with the
   unconfirmed-device notice on the removing device and the warning on the
   stale one. Refusing to publish instead would trade a rare leak for a device
   that cannot post, and break "no device needs another".
5. **Thirty-day epochs and the 35-day ceiling.** *Recommend these.* A page
   whose owner is away more than five weeks leaves its stores and returns
   when a device of theirs next connects.
6. **The cap of 512.** *Recommend it.*
7. **Lists.** *Later.* A list is a third ring; it needs a way to grant a ring
   after connecting, which is one more sealed note, and more slots.
8. **Hiding a shut-out,** by giving shut-out contacts a row to an empty room.
   *Later;* it is one more slot.
9. **Redeeming a link code while the issuer is offline.** *Later.*
10. **Timing of the new room by a former contact on a small store.** *State
    it.* A room created ahead of time would blur it, at one more slot.
11. **Khwarizmi's picture rebuilder.** *Judge it as a replacement for
    `imgmeta` on every route,* in its own change.
12. **A throwaway host inside the process, or a helper.** *In the process,*
    measured in slice 3.

---

## 10. Build slices and their tests

Each lands alone. Security code in slices 1 to 3, 6 and 7 gets one review
pass. Every networked test runs in the push gate with in-process hosts;
review 1444 found the branch's networked tests skipped under `-short`.

**1. The pure core** (`internal/pages`: derivations, heads, doors, rooms;
Khwarizmi's model and codes).
Tests: fixed vectors for every derivation; two devices with the same `(e, T)`
and the same contacts
produce byte-identical doors; with different `T` they produce different
secrets; a head altered in any byte is refused; a door opens for each member
and nobody else; padding gives only the listed sizes; every parser is
fuzzed; removed-set merges are commutative, and shut out, let back, shut out
on two devices in any order ends as the highest counter says; no row key
ever seals two plaintexts. A Tamarin model with four lemmas: a removed contact cannot derive a
later secret; a reader accepts only heads the owner signed; a re-pair from a
revoked device is not accepted; a device never publishes below an epoch it
has received.

**Slice 1 as built: exact encodings and deviations.** Written by the
builder of `internal/pages`, in the branch that builds it. Where this list and
3.4, 3.6 or 3.7 differ, this list is what the code does, and why.

1. *Row tag and row key take the door's removed head, not the hash of `T`.* A
   reader cannot compute anything from `T`, only from the 16 bytes the door's
   header carries, so `tag = HKDF(P, "row" ‖ door slot ‖ e ‖ head ‖
   members head ‖ version 8)[:8]` and `k` likewise (the version: item 12; the
   members head: item 4), where `head =
   HKDF(O, "concord page removed head v1" ‖ ring 1 ‖ e 4 ‖ SHA-256(T))[:16]`,
   keyed by `O` so the header does not let anyone test a guess at `T` (§3.4,
   review F1). The row key takes 16 bytes of a PRF output under
   `O`, not 16 bytes of an unkeyed hash, so nobody outside can search for two
   removed sets that share it (review F11). `S`, `W_room` and the filler rows keep the full hash, under `O`.
   "door" is the door's 16-byte slot.
2. *The code secret enters the pair key as 32 bytes.* `hybrid.Derive` takes
   only 32-byte secrets and the code secret is 16, so the third secret is
   `HKDF(code secret, "concord page code v1")`. The salt is
   `hybrid.Transcript` of, in this order: the label, the code id, the code's
   mode (one byte, item 18), the scanner's challenge, the issuer's challenge, the issuer's device id, the
   scanner's device id, the scanner's ML-KEM encapsulation key, the
   scanner's X25519 key, the issuer's ML-KEM ciphertext, the issuer's X25519
   key. Each is length-prefixed by `hybrid.Transcript`.
3. *The notice has a synthetic nonce.* A random nonce would make two
   devices' doors differ and break "byte for byte". Its nonce is
   `HKDF(S, "concord page notice nonce v1" ‖ SHA-256(header ‖ padded
   notice))[:24]`, from `S` under its own label rather than from the notice
   key, so it repeats only where the whole sealed notice repeats. The
   notice's associated data is the 112-byte header (everything before the
   rows). This is the second exception to
   the random-nonce rule, after the row.
4. *Byte-identical doors need the same version and expiry; one version
   names one member set.* Both are inputs. The version is the stored one plus
   one (3.3: the store takes a door head only at that version, and
   `AssemblePage` refuses one below the last seen, across epochs too), so it
   is a counter, never a hash: a hash is not monotone and would be refused
   or roll back at random, and a notice-only change at the same members needs
   a new version too (review N1). The expiry must come from the epoch, not
   the device's clock, or two racing devices sign different bytes. This
   holds for doors only: a room head and an older chunk have a random nonce,
   so slice 6's "two devices leave identical bytes" means identical doors,
   and identical room *contents*, not room bytes.
   Since the version is a counter, two devices can reach one version with
   different members. Were the rows a function of the version alone, their
   doors would share every row but the differing contacts', and anyone who
   holds both would see who differs (measured: one row of 64). So the core
   mixes the member set into every row: the header carries a **members
   head**, `HKDF(O, "concord page members head v1" ‖ ring 1 ‖ e 4 ‖
   SHA-256(T) 32 ‖ version 8 ‖ SHA-256(M))[:16]`, which the row tag and row
   key take after the removed head, and the filler rows take `SHA-256(M)`
   itself. `M` is the members with a row (not out in `T`), sorted by id,
   each as its id and `HKDF(P, "concord page member key v1")`, hashed as
   `SHA-256("concord page members v1" ‖ count 4 ‖ (id 32 ‖ key id 32) ...)`.
   The pair key is in it, so a contact re-paired on one device and not yet
   on another gives doors that share no row, not all rows but one (review
   N123 finding 1). Keyed by `O`, nobody without `O` can test a guess at
   `M`; with the version in it, it is new with every version, so it does not
   show whether the members changed; with `T` in it, the two branches of a
   fork do not show whether they have the same audience (review N123
   finding 2).
   One version with the same members gives the same bytes on every device;
   with different members, doors that share no row
   (`TestDoorRowsChangeWithMembers`, `TestDoorRaceSharesNoTagOrBody`,
   `TestDoorRepairSharesNoRow`). Callers keep the version as stored + 1.
   That is not the whole rule after a re-pair. The core keeps the two doors
   of a re-pair race unlinkable, but the stale device's door still gives the
   old pair key a row with the new epoch's `S`, since `S` does not depend on
   `P`. So a device passes the replaced key ids from Notes as
   `DoorInput.Replaced`, `BuildDoor` refuses a member still holding one
   (`ErrReplacedKey`, `TestDoorRefusesReplacedKey`), and the device then
   syncs its contact table before it writes (§3.8, "A door after a
   re-pair"). Two members with one pair key give `ErrSamePair`
   (`TestDoorRefusesSamePair`).
5. *The door's exact layout:* `W.pub 32 ‖ epoch 4 ‖ removed head 16 ‖
   members head 16 ‖ version 8 ‖ expiry 4 ‖ notes 32 ‖ rows ‖ notice nonce 24
   ‖ notice 1,040 ‖ sig 64`. `notes` names the sealed-notes object (zeros for none) in the
   clear, since the store sees the object anyway. The notice is a 1,024-byte
   padded plaintext (1,020 bytes of content). Real rows come first, then
   filler row `i` for `i` from the number of real rows up to the class:
   `HKDF(O, "filler" ‖ ring 1 ‖ e 4 ‖ SHA-256(T) ‖ SHA-256(M) ‖ version 8 ‖
   i 4)`, 72 bytes.
   All rows are then sorted bytewise as whole 72-byte rows, not by tag, and
   a parser refuses any door whose rows are not in strictly rising order (so
   two equal rows are refused too). Sizes: 5,848, 10,456, 19,672
   and 38,104 bytes (the 512-row door is 37.2 KiB).
6. *The room's exact layout:* as 3.4; the sealed body is `count 1 ‖ SHA-256
   of each older chunk ‖ the first chunk (JSON)`, padded, with the 48-byte
   header as associated data. At most 31 older chunks (32 with the first).
   Older chunks are `nonce ‖ seal` padded to the same three classes, with
   `"concord page chunk v1" ‖ 0x00 ‖ W.pub` (the room's key) as associated
   data, named by the hash of the object.
7. *Head signatures carry a label* (`concord page door head v1`,
   `concord page room head v1`, each followed by one 0x00 byte), so a door
   can never pass as a room. The signed message is that label ‖ every byte
   of the head before the signature.
8. *Three derivations 3.6 implied and did not name:* `W_blob = Ed25519(HKDF(O,
   "blob sign"))`, `W_owner = Ed25519(HKDF(O, "owner sign"))` and the owner
   slot's seal key `HKDF(O, "owner seal")`.
9. *HKDF encoding.* HKDF-SHA256, `O`, `S` or `P` as input keying material, no
   salt, info = label ‖ each field as a 4-byte length and its bytes. Labels
   are `concord page <name> v1`. `T` is hashed as SHA-256("concord page removed
   v1" ‖ count 4 ‖ (contact 32 ‖ counter 4) sorted by contact, zero counters
   left out); the hash is an input under `O`, never published (item 1). A
   contact is named in `T` by SHA-256 of its account key.
   The label itself is not length-prefixed, so no label may be a prefix of
   another; `TestLabelsPrefixFree` checks every `concord page` string in the
   package. Padding everywhere is `length 4 (big-endian) ‖ body ‖ zeros` to
   the class size, and a parser refuses a length past the end or any
   non-zero filler.
   Vectors: `internal/pages/testdata/vectors.py`, computed apart from the Go.
   Besides every key, it builds one whole door from fixed inputs, with its
   own XChaCha20-Poly1305 (HChaCha20 over the `cryptography` package's
   ChaCha20-Poly1305) and Ed25519, and pins its SHA-256; it also pins the
   notice nonce, the code id (`KID`) and both code proofs (with the mode,
   item 18). It also builds a room head, an older chunk and a picture blob
   with fixed nonces: Go opens the first two, and seals the third with the same
   nonce and compares the hash, so the layouts, labels and associated data of
   the objects whose real nonces are random are pinned too
   (`TestSealedObjectVectors`). The fuzz targets for the parsers re-sign or
   re-name what they mutate, so they reach past the signature and hash checks.
10. *A picture's `Media` carries a 32-byte key;* the nonce is in the blob.
    The blob is `nonce ‖ seal(length ‖ picture ‖ zeros)`, a multiple of
    64 KiB, at most 5 MiB, with `"concord page picture v1"` as associated
    data.
11. *The Tamarin model is `docs/formal/pages.spthy`,* run by `scripts/formal.sh`
    with the lemma lists `docs/formal/pages.lemmas` and `docs/formal/pages.device.lemmas`
    (the second with `-DDEVICE`). Every lemma is verified; `docs/formal/README.md`
    lists them. Lemma 3 is `repair_accepted_only_as_sent`: the refusal of a
    revoked device is the rule `not_after_revocation`, and the lemma shows
    what is accepted is what the named device sent.
12. *The version is in every row.* Row tag, row key and filler all take the
    door's version (and the member set, item 4). Without it, rows depend on `(P, door, e, T)` only, so
    within an epoch they stay put, and the store, any contact or any former
    contact who keeps two doors sees one row appear for each contact added
    between them, and counts the adds (section 5 promises the size class
    only). With it, every row of every version is new, and an add looks like
    a notice change. A row key still seals one plaintext: `S ‖ room slot` is
    the same for every version of an epoch.
13. *The removed set is capped where it grows.* `T` is never pruned: an
    entry dropped on one device would lose to any copy that kept it. So
    `ShutOut` refuses a new contact once `T` holds `MaxRemoved` (1,024)
    entries, and `Merge` refuses a result past it, both with
    `ErrRemovedFull`. A refused shut-out is not made, and so it **fails open
    for that contact**: they keep their row (`TestRemovedFullFailsOpen`; an
    earlier draft said "fails closed", which was wrong, review F5). The
    caller's duty on `ErrRemovedFull` from a shut-out: leave the contact out
    of `Members`, start an epoch, and tell the owner the set is full;
    `BuildDoor` cannot do it, since it never sees who was refused. A device
    whose merge is refused must stop publishing on its old `T` (slice 6
    shows it as the stale-device case) until the owner resolves it. No
    device can make a set the others refuse to decode.
14. *A reader's checks live in the core, and it does the opening itself.*
    `AssemblePage` takes the parsed door, the reader's pair key `P`, the raw
    room head, the raw older-chunk objects by name, a clock, and what the
    reader last accepted (`Seen`: door version, epoch, removed head, room
    version). It opens the row, parses the room at the slot the row names,
    opens the room, and opens each listed chunk against its name, so a
    caller cannot hand it content opened under another key or an older chunk
    that is not the one named (review F4: an earlier shape took opened
    structs on trust while its doc claimed a hash check). It refuses: a clock
    before `MinClock`, 2026-01-01 UTC, before the format existed (`ErrPage`;
    `time.Time{}` is near year 1, an unset clock is 1970, and a dead one
    reads 1970 plus its uptime, so nothing would ever expire; review N3, N123
    finding 3 and its round 2); a door
    or room past its expiry; a door with no row for `P` (`ErrNoRow`); a door
    of the last epoch with another removed head (`ErrFork`, checked before
    any version, because the two branches are different rooms and their
    versions mean nothing to each other, review F3; the reader keeps what it
    shows and waits for the heal at `e + 1`, as §3.6 says); a door version or
    epoch below the last accepted, or a room version below the last in the
    same epoch; a room not at the row's slot, not opening under the row's
    secret, or of another epoch than the door; a chunk that is missing, not
    the object its name hashes, or that does not open, or a name listed twice;
    posts in the card ring, a card in the page ring or outside the first
    chunk; more than 500 posts across all chunks, or one id twice. It drops
    expired posts. Slice 5 calls it and stores `Seen`.
15. *A chunk has one encoding.* `ParseChunk` accepts only the bytes the
    encoder would write for what it parsed: no unknown fields, other key
    case, duplicate keys, `null`, extra whitespace or trailing data. Text
    (name, note, post) must be valid UTF-8, checked on write too, so the
    encoder never rewrites it. Base64 (a picture key, a code) is strict:
    no stray trailing bits, no CR or LF.
16. *Parsed heads own their bytes.* `ParseDoor` and `ParseRoom` copy the
    head (38 KiB at most), so a caller may reuse its buffer.
17. *Keys are `[32]byte` (the code secret `[16]byte`), so the compiler holds
    the length.* `O`, `S`, `P`, the KEM and X25519 secrets and the code secret
    are fixed arrays in every exported signature (`DoorInput.Owner`,
    `Member.Pair`, `Door.Open`, `Room.Open`, `SealChunk`, `PairKey`, ...).
    Before, a 31-byte key panicked on reader paths too (review F9), and §3.8
    delivers pair keys over the wire, so one unchecked length in slice 5 or 7
    would have been a crash a contact could cause. A wire value goes in
    through one explicit conversion (`[32]byte(b)`, which panics only if the
    caller skipped the length check it needs for a slice anyway; use
    `[32]byte(b[:32])` after checking `len(b)`, or `copy`). Everything else
    that takes bytes (`ParseDoor`, `ParseRoom`, `OpenChunk`, `OpenPicture`,
    `DecodeCode`, `DecodeRemoved`, `ParseChunk`, a zero `Door` or `Room`)
    returns an error and never panics; `TestNoInputPanics`.
18. *The code's mode is in both proofs and in the transcript.* A code's first
    byte says "met" or "link" and was in the clear, outside every proof, so a
    link code could be re-shown with the byte flipped and the scanner would
    record "met" while the issuer recorded "link" (review F2). Now both
    proofs take the mode as their first part, and `PairFrames.Transcript`
    carries it right after the code id. The issuer uses the mode it minted
    the code with, the scanner the byte it decoded, so a mismatch fails the
    handshake on both sides. This does not stop a hostile issuer who mints a
    "met" code and sends it as a link: the scanner cannot tell. So slice 4
    marks a contact "met" only when the code arrived by camera or NFC, never
    from a pasted string or a link, whatever the byte says.
19. *A lost shut-out is reported, not prevented.* Highest-counter-wins is what
    §3.1 says and what makes merges commute, but it can undo a concurrent
    act: device A shuts a contact out and lets them back (counter 2); device
    B, not having heard, shuts them out (counter 1); the merge says "in", and
    the later human act was "out" (review F6). The rule stays, with no format
    change. `Flipped(own, merged)` lists the contacts whose in or out differs
    between a device's own set and the merge, so slice 6 shows the owner,
    on the device whose act lost, "Sam is in again: shut them out again?".
    A new shut-out is counter 3, which wins.
20. *A ring starts at a random epoch below 2^31* (`StartEpoch`). The epoch is
    in the clear in every door and room, so from zero it counts removals,
    let-backs and re-pairs for anyone who joined today, and the gap between
    the card ring's and the page ring's epochs counts the shut-outs and
    let-backs between them (review F8). Each ring draws its own; §3.6 rule 1
    only needs order. The 30-day clock epochs and each heal add to it as
    before, but the start is unknown to a reader, so a difference between
    two doors a reader saw is still visible, a count since the start is not.

**2. The store** (`concord --node`, role `store`; blind tokens; the issuer).
Tests: every verb with a wrong key, node id, stale version or past expiry is
refused, including a `del` replayed from a second store; a spent token is
refused; a full store refuses `open` and evicts nothing; a blocked hash is
refused; `rm` is reported to the writer and to nobody else; egress stops at
the cap while an untouched allocation still gets its floor; nothing survives
35 days untouched; a reply over the reader's cap is refused from its header;
a restart keeps the store; `heads` is held to its rate and cannot spend a
floor; the RFC's vectors for the token; admission by code alone works with
the token switched off. Measured:
requests a second and memory on the machine it will run on.

**Slice 2a as built: the store with no token.** Written by the builder of
`internal/pagestore`, in the branch that builds it. Where this list and 3.3,
3.4, 6.4 or 6.5 differ, this list is what the code does, and why. The blind
token and its issuer are slice 2b.

1. *Where.* `internal/pagestore` is the role; `concord --node` runs it
   (`--role store`, the only role built; `--dir`, default `node/` in the
   profile; `--listen`, default `/ip4/127.0.0.1/tcp/4002`, loopback, because
   a device reaches a store through a relay (3.5) and a public listener is
   something the operator must ask for (review 2a F3c; it was all
   interfaces); `--max-disk` in GB, default 16). The operator's verbs are
   `concord --node store code | list | find <slot or hash> | rm <allocation>
   | block <hash>` (`find` maps the slot or object hash a takedown report
   names to its allocation, review F11); they act on the disk, which a running
   node reads for every request. The node has no account and asks for no
   passphrase. **Social is off unless `CONCORD_SOCIAL=1`** (`pages.SocialEnv`,
   new here): without it every form of `--node` refuses to start
   (`TestNodeRefusesWithoutSocial`).
2. *The host.* A libp2p blank host over the swarm: TCP, Noise and yamux on
   the listen addresses given, and nothing else: no identify (so no peer is
   told the store's addresses or any build string, and the store serves no
   protocol but its own), no relay client or service, DHT, mDNS, ping, QUIC
   or WebRTC. `libp2p.New` and the basic host were not used: the first brings
   all of those in, the second always runs identify (review 2a F7; this item
   first said "nothing else" of a host that ran identify). One stream
   protocol, `/concord/store/1.0.0`: a request header (4-byte length, JSON, at
   most 4 KiB), then the body, raw; a reply header, then the body, raw. One
   request a stream. Slice 3 adds the relay reservation to the same host.
   **Streams** (fix check 2a, finding 1, and its second round; the blank
   host dropped the basic host's negotiation limit): a stream the store
   accepts must name its protocol within 3 s and send its whole request
   header within 5 s more, or is reset. One peer may hold at most 8
   inbound streams, and one direct address prefix (an IPv4 address, an
   IPv6 /56) at most 16 that have not yet sent a whole header; past that a
   new one is reset at once. On the smallest box (1 GB: the resource
   manager's base table) the transient scope every new stream waits in
   takes 128 inbound streams, so silent streams fill it from 16 peer ids,
   or from 8 direct addresses, and no fewer (`TestStreamCapsOnTheSmallestBox`,
   `TestUnreadyStreamsPerAddress`, `TestIdleNegotiationIsCut`,
   `TestHeaderWaitIsShort`). Round 1 said "one idle connection cannot fill
   the scope"; true, and eight could, so round 2 halved the per-peer cap
   (it was 16) and added the per-address count. What is left is said
   under *What a stranger with many identities can still do*, below. The
   client negotiates under its context's deadline the same way, so a
   silent store does not hold a caller (finding 3).
   **Memory** (review F1, F2; this item first claimed a 128 MiB bound the
   code did not keep): a body's length must fit its verb (none for `get`,
   `heads`, `renew`, `del`, `drop`; at most 1 KiB for `open`; exactly 32 for
   `slot`; at most 5 MiB for `put`), or the stream is reset before a byte of
   body is read. A `put` header carries `SHA-256(body)`, which its
   signature covers, so the store checks the signature, the expiry and the
   slot before it holds a byte of the body; a put that fails is read and
   dropped at the minimum rate, holding nothing, and gets the answer it
   would have had (fix check 2a, finding 2). A body is held in the account
   as it arrives, at most twice what has arrived; a reply is held at the
   object's real size, after the lookup and before its bytes are read. The
   account is 128 MiB in all, and every hold is under up to three keys:
   the peer (10 MiB), what it is for (10 MiB: what an allocation's owner
   writes, what its readers read, or the small bodies of `open` and
   `slot`), and, for a direct connection, its address (an IPv4 address or
   IPv6 /56, 32 MiB). The owner's writes and the readers' reads of one
   page are two keys (fix check 2a r2, finding 2: round 2 held them under
   one, and one reader who knew a slot held its 10 MiB and stopped the
   owner's puts; `TestReadersCannotStopTheOwner`). The table of heads has
   no key of its own; it is held under the asking peer (round 2 held every
   table under one store-wide key, and 21 strangers stalling theirs
   blocked everyone's `heads`; `TestStrangersCannotBlockHeads`). The
   address key is tested from a direct address (`TestAddressKeyIsAttached`).
   A stream that finds no room waits 3 s, then is reset. Peer ids
   are free; allocations are not: this item first bounded only the peer,
   and 13 throwaway identities held the whole account for 3 minutes (fix
   check, measured). Now filling it takes the slots of 13 pages. The
   relayed pool has no key of its own: every session comes through a
   relay, so a bound on the pool would only be a smaller account; the
   relay's per-address budget (3.5) is what holds one client.
   **Time** (F2, F15, fix check finding 2): each step (the header, each
   read of a body, each write of a reply) must move within 15 s; a body
   or a reply must also keep a minimum rate, byte k due 15 s + k ÷ 64 KiB/s
   after it began, so 5 MiB is due within 95 s and one byte per step no
   longer holds a stream; and a whole exchange ends at 3 minutes. So a
   peer pays for what it holds byte for byte, and one that stops or
   crawls is cut off (`TestSlowBodyIsCut`, `TestReplyMinimumRate`,
   `TestDrainMinimumRate`). What a contact who knows a slot can still do:
   ask for an object and read it at the minimum rate, holding its size for
   at most about a minute and a half, within that page's readers' 10 MiB;
   its owner writes through a key of its own. With the 15 s grace a whole
   5 MiB object needs about 54 KiB/s each way.
   **What a stranger with many identities can still do** (fix check 2a r2,
   findings 1 and 3; not closed in this slice, and said here as it is).
   Peer ids cost nothing, and a store that admits strangers to read cannot
   tell one person's ids apart. On the smallest box (1 GB): 16 ids, or 8
   direct addresses, opening silent streams and opening them again as they
   are cut, keep the transient scope full, and while they do a new stream
   from anyone, the owner's included, is refused; 13 ids that each know a
   different page's slot, or 4 IPv4 addresses (a /48 of IPv6) that do,
   hold the 128 MiB account for up to a minute and a half a round, and
   then a read of a 14th page waits 3 s and is refused. Neither leaves
   anything on the disk or reads anything. Through relays, which is how
   every device reaches a store (3.5), the store sees no address, so only
   the per-peer caps apply. What closes it: not slice 2b's tokens (reading
   takes none; this item first said they did), but slice 3's relay budgets (circuits and bytes per client
   address, at the relay) bound how many ids one address can bring
   through; until then an operator who opens a public listener on a small
   box accepts this.
3. *The signed message* is `"concord store request v1" 0x00 ‖ verb ‖ node
   id ‖ slot 16 ‖ name ‖ version 8 ‖ expiry 8 ‖ SHA-256(body)`, verb, node
   id (the libp2p peer id's bytes) and name each with a 4-byte length; slot
   is `SHA-256(signer's key)[:16]`. The body is the credential for `open`,
   `W.pub` for `slot`, the object for `put`, and empty otherwise. The expiry
   must be in the future and at most 15 minutes ahead, so a recorded request
   is dead within 15 minutes wherever it is replayed.
4. *Versions: three counters, as the verb's target has.* The allocation's
   counter: set by `open`, and `renew` and `slot` must carry a version above
   it. A slot's head version: a `head` is taken only at the stored version
   plus one (any version for a slot that never had one), at the head's own
   version, and never at a lower epoch than the stored head. A slot's
   counter for everything else (`put` of a named object, `del`, `drop`): the
   version must be above it, not equal to it; 3.3 says "below the stored
   version", and an equal one would be the replay itself. A writer uses the
   clock in milliseconds; a writer refused as stale is told the stored value.
   A deleted head keeps its version, so no older head can come back.
5. **Deviation: `slot` is signed by `W` as well as `A`.** 3.3 has `slot`
   signed by `A` only. Then anyone with an allocation could take a slot whose
   `W.pub` it merely knows (every contact knows its owner's door slots) on a
   store the owner has not yet written to, and hold it. So the request also
   carries `W`'s signature over `"concord store slot claim v1" 0x00 ‖ node id
   ‖ W's slot ‖ A's slot ‖ version ‖ expiry`.
6. *Names.* An object is `head` or the hex SHA-256 of its bytes; anything
   else is refused. A `head` must parse as a door or a room (`ParseDoor`,
   `ParseRoom`) at the slot it is put in, so it is signed by that slot's key.
   The owner slot's head (slice 4a as built, item 1) is taken too: it parses
   with `ParseOwner`, and has no epoch, so the store records 0 for it.
7. *Life.* An object lives 35 days from its last put; putting the same
   named object again is its touch (the daily refresh). A head is different
   (review F14; this item first said the same of heads, which is false): a
   head is taken only at the stored version plus one, so the same head again
   is `stale`, and the daily refresh must sign a new version of an unchanged
   head, on every store, or the stores drift apart. Versions above 2^62 are
   refused by rule, so no counter is pushed to where it cannot be followed;
   a client takes the next head version from the signed head it reads,
   never from the number in a `stale` reply, which nothing signs. An allocation lives 35
   days from the last signed verb on it or any of its slots; `renew` touches
   the allocation only. Expired things are refused at once and deleted by
   the GC, at start and every ten minutes. An unspent code lives 30 days.
8. *Admission (slice 2a).* The operator mints a code (`store code`,
   `CS1-` and 26 base32 characters, 128 bits), good once and for 30 days.
   The disk keeps `SHA-256(label ‖ secret)` until it is spent, and nothing
   that links a code to the allocation it opened. The code is checked before
   the store says it is full, so only a code's holder learns that (review
   F10); a full store then returns without committing, so the code's spend
   is rolled back and nobody's code is spent. The
   admission is one interface (`Admission`), called inside the transaction
   that makes the allocation. **The token switch** is `CONCORD_STORE_TOKEN=1`
   (`Config.Token`), off by default; on, the store takes only `open` of kind
   `token`, through `Config.Tokens`, which slice 2b provides (below; until
   2b a store with the switch on refused to start). With the token on, the code
   door is closed: a code links a person to an allocation, which is what the
   token exists to stop.
9. *Disk and full.* Each allocation reserves 16 MiB of `--max-disk`, so a
   store holds `max-disk ÷ 16 MiB` allocations. Each object and each slot
   row, a dropped one included, counts 512 bytes against its allocation's
   16 MiB besides its bytes: SQLite's overhead is about 285 bytes a row, so
   16 MiB of tiny objects is at most about twice that on disk (review F5;
   this item first left the overhead out, and 16 MiB of 3-byte objects was
   about 1.5 GiB). A dropped slot's row goes 35 days after the drop.
   `max_page_count` is set from `--max-disk` as the backstop. A full store
   refuses `open` and evicts nothing.
10. *Egress,* as the TURN budget: a UTC day. A `get` is charged before its
    bytes go, to the shared half while it has room, else to the floor of the
    allocation read, else refused, and what is not sent (the reader hung up
    or stopped reading) is given back, so a reader spends what it received
    (review F3b). A floor is the floor pool divided by the allocations live
    at the time of the read, and the floors together never pass the pool,
    so allocations that open and close during a day cannot take more than
    the cap (F4). The cost: a page that opens after a loop has drained the
    pool gets no floor until the next day. `heads` is charged to its tenth
    only. A reply over the reader's cap is a header with the size and no
    body, and costs nothing. **The day survives a restart** (F4; this item
    first kept it in memory, and F1 let a stranger force the restart). A
    clean stop writes the day's three totals exactly, refunds included, so
    any number of restarts count what was served and nothing more
    (`TestEgressExactAcrossRestarts`: 100 restarts). While the store runs,
    the disk holds for each total a mark a step above what is spent (a
    hundredth of its part, never past the part), raised only for the total
    that passed its mark, so the disk sees about a hundred writes a day. A
    store that dies without a clean stop starts from the marks: it counts
    up to a step a total more than it served, toward refusing, and only for
    a run that spent past its loaded mark; a start that serves nothing
    writes nothing. (This item first said a restart "gives back at most a
    hundredth". It took instead: every start raised all three marks, and 97
    restarts of one read each closed the day; fix check 2a, finding 4.)
    Each page's own floor spending is not kept: after a restart a page's
    floor is whole again, and the pool's total holds. Since slice 4a's fix
    rounds, owners' reads of their own slots (a signed `get`, 4a fix round
    F3) are a fourth total: a twentieth of the cap, taken from the
    first-come half, at most twice `AllocBytes` an allocation a day. It is
    on the disk with the other three (the egress row's `own` column, added
    to an older store.db when it opens), so a restart does not give it
    back; an allocation's own share, like its floor, is whole again after a
    restart, and the part's total holds (4a fix round 2, G7). Only a store that
    served something writes its totals when it closes, so an operator's
    command (`store rm`, `store list`…) run beside a running node never
    writes its stale totals over the node's mark; and the node closes its
    host before its store, and the store waits for the streams in flight,
    so a reply cut by the stop is given back before the totals are written
    (fix check 2a r2, finding 5: a command's close put the node's mark
    back, and a get in flight at stop was written as charged in full;
    `TestOperatorCloseKeepsTheNodeMark`, `TestStopClosesTheHostFirst`).
11. *`heads`.* A session is a connection's peer id (a throwaway identity in
    slice 3); one `heads` a minute each, remembered for at most 65,536
    sessions at once; past that the oldest is forgotten, so a flood of
    identities thins the rate and never refuses an honest reader (review
    F9). A request refused for its size is still counted: it ran the query.
    The table names each slot by its `hid` (3.4, review F3a) and is sorted
    by it, so its order says nothing about when slots were written. `since`
    takes exactly `1h`, `6h`, `1d`, `3d`, `7d`, `all`.
12. *Refusals.* A reader, and anyone whose signature does not verify, gets
    one reply, the empty header, for everything. A writer whose signature
    verifies is told `removed`, `stale` (with the stored value), `full`,
    `quota`, `blocked`, `expired` (with the store's clock, so a device with a
    slow clock can say why; review F12) or `refused`. `store rm` keeps the ids of the
    allocation and of its slots for ever, to refuse them and to tell a writer
    who proves the key; the table of heads and readers see only absence.
13. *What a seized store holds,* checked by `TestSeizedStoreHoldsOnlyListed`
    against 6.4, on the disk of a store that is running and again after it
    stops: per allocation `A.pub`, its id, counter and last touch; per slot
    (a dropped one for 35 days after the drop) `W.pub`, its id, allocation,
    counters, the time of a drop, and the version, epoch, time of change and
    16 bytes of the hash of its head; the sealed objects with their hash,
    size and last put; the removed ids, for good; the blocked hashes; the
    hashes of unspent codes; the day's three egress totals; the time of the
    last GC; and the node's
    own key (`node.key`, 0600 in a 0700 directory), which is the node's, not
    any user's. **Erased bytes:** this item first held only for a store
    stopped cleanly (review F8): SQLite's `secure_delete` zeroes freed pages
    in the database file, not the old frames in the write-ahead log, and a
    seizure is not a clean stop. Now every `del`, `drop`, `store rm`,
    `store block` and GC, an `open` (which deletes the spent code and any
    expired allocation under the same key), a head replaced by a newer one
    and a slot taken over from an expired allocation are followed by
    `wal_checkpoint(TRUNCATE)`, as Concord's own store does after deletes.
    The checkpoint runs outside the store's write lock, one at a time, and
    one run covers every erasure asked for while the last one ran (fix
    check 2a r2, finding 4: it ran under the lock, and every head put
    waited up to a second behind any reader; `TestCheckpointOffTheWriteLock`).
    It waits at most 100 ms for readers, so a writer waits at most that
    long behind it; with no reader on the log an erasure leaves the disk
    within a second. When a reader holds it up it is tried again every
    quarter second for a minute, and again at the next erasure or GC
    (`TestErasedBytesLeaveTheDisk`, `TestReplacedHeadAndSpentCodeLeaveTheDisk`;
    the head, the code and the take-over waited for the next GC, up to ten
    minutes, until fix check 2a, finding 6). `A.pub` and `W.pub` are public keys derived
    from `O`: nobody without `O` can tie them to an account. It holds no
    secret key of any user, no account or device key, no address, no session
    or peer id, no code, and no plaintext. SQLite runs with
    `secure_delete`. The operator's own logs are outside this list, as 6.4
    says.
14. *Measured,* before the review 2a fixes, on the builder's PC, not the machine a store will run on
    (the hand-in note has the method): a store alone in its process idles at
    19 MB resident and peaks at 78 MB serving 64 sessions; it serves about
    3,000 room heads (4 KiB) a second to one session and 8,000 to 9,000 to
    16 or 64; 64 KiB pictures at 1,800 a second to one session and about
    7,000 a second (450 to 490 MB/s) to 16 or 64.
15. *Reached through a relay (review 2a F6, done ahead of slice 3).* The
    resource manager limits connections by the first IP of the remote
    address, which for a circuit is the relay's: every session through one
    relay would have shared one address's 8 connections and its rate. A
    relayed connection is counted instead under one pool of its own, and a
    session is then held to the limits per peer (the resource manager's, 16
    inbound streams, and the memory account's keys, item 2). The pool's
    ceiling is the system scope's inbound connections, which bounds it
    anyway: about 64 on a 1 GB box and 320 on 32 GB (this item first said
    1,024, which no box reached; fix check 2a, finding 7;
    `TestRelayedPoolIsTheSystemScope`). There is no idle reaping yet: a
    session held open stays until its peer or the relay closes it. The
    store cannot see a client's address by design; the relay's budget per
    address (3.5) is what holds one client. Direct connections keep the
    per-address limits (8 connections an address). Pool membership is the
    `/p2p-circuit` in the remote address, which the transport sets, not
    the peer. Still for slice 3: a connection manager that reaps idle
    sessions; the circuit client accepts a STOP from any peer, so the store
    must take circuits only from its own relays; the throwaway client host
    refuses any dial that is not a circuit through a listed relay, and the
    store announces only circuit addresses.
16. *The switch and the clock* (review F16, closed in fix 2 of 2a).
    `Open` and `RunNode` check the Social switch themselves, before they
    touch the disk or the network, as `Command` does first
    (`TestOpenAndRunNodeRefuseWithoutSocial`). A clock that moves more than
    an hour between two GC runs (ten minutes apart) holds the GC for six
    hours, deleting nothing and saying why each run, so a clock set ahead by
    mistake does not delete every page before its operator can look; then
    the GC trusts the clock, since a machine that slept for days was not
    wrong (`TestClockJumpHoldsGC`). The time of the last GC is kept on the
    disk (one row), so a store that starts with its clock ahead holds its
    first GC the same way (fix check 2a r2, finding 6: the hold was in
    memory only, and a wrong clock is likeliest just after a boot;
    `TestClockHoldSurvivesRestart`). A restart after a real absence of more
    than an hour holds the GC six hours too, which deletes nothing early.
    Readers and writers use the clock as it is meanwhile, so the pages look
    expired while it is wrong and are there when it is fixed.

**Slice 2b as built: the blind token and its issuer.** Written by the
builder of the token, in the branch that builds it. Where this list and 3.3,
3.5, 5, 6.4 or 9 differ, this list is what the code does, and why.

1. *The scheme.* RSABSSA-SHA384-PSS-Randomized (RFC 9474 §5): SHA-384,
   MGF1-SHA-384, a 48-byte salt, a 32-byte random prefix, in
   `internal/pagestore/blindrsa` (Prepare, Blind, Finalize for the device;
   BlindSign for the issuer; Verify for the store). A public key is refused
   under 2,048 bits or over 4,096, with an even `n`, a padded `n`, or `e`
   even, below 3 or from 2^31. A store makes a 2,048-bit key (Privacy
   Pass's size) on first use, as `token.key` (PKCS #1, 0600) in `--dir`.
   Every vector of RFC 9474 Appendix A passes: A.1 is this variant, end to
   end; A.2 to A.4 share its key and run through the same code with their
   salt and preparation (`TestRFC9474Vectors`).
2. *Constant time.* Every operation on a secret is `filippo.io/bigmod`
   (constant time; already in `go.mod` at the same version, now a direct
   requirement; `go.sum` unchanged). BlindSign is RSASP1 by the CRT exactly
   as `crypto/internal/fips140/rsa` does it, then the check `m = s^e mod n`
   of §4.3 before anything is returned. The blind's inverse: bigmod's
   inverse is variable time, so the device draws `inv` uniformly, and
   `r = inv^-1` is computed as `(inv·u)^-1·u` for a fresh uniform unit `u`,
   so the variable-time step sees only a value independent of `inv`.
   Unblinding is a bigmod multiplication. `math/big` touches public values
   only (the modulus `crypto/rsa.VerifyPSS` takes) and the key's values
   once, at load, when they cross from `crypto/rsa` as fixed-length bytes.
   The coprimality check in Blind is variable time, and runs on the
   blinded message `z = m·r^e`, which is what the issuer is sent anyway
   (gcd(z, n) = gcd(m, n), as `r` is a unit), never on the encoded message
   (review 2b F6). A test sees the values both variable-time steps run on,
   not only their names (`TestVarTimeValues`).
3. *The token.* The device signs, blind, `"concord store token v1" 0x00 ‖
   key id 32 ‖ SHA-256(node id) 32 ‖ period 4 ‖ nonce 32`, with the RFC's
   prefix in front; the key id is `SHA-256("concord store token key v1"
   0x00 ‖ e 4 ‖ n)`, so a token is for one key, and the node id binds it to
   one store (review 2b F8). The `open` credential of kind `token` is `period 4 ‖
   prefix 32 ‖ nonce 32 ‖ signature` (324 bytes at 2,048 bits).
4. *The period* is `floor(unix time / 35 days)`. The store takes a token
   only in the period it names. **Deviation:** 3.3 has the operator sign
   "over a random value and a period", which reads as if the issuer chose
   or saw the period. It cannot: the message is blind. So the period does
   not limit issuance; a code buys exactly one token, whatever period it
   names, and the period's work is to bound the spent set. **The device
   names the period from its own clock** (fix check 2b, N1): every value in
   a token that the operator could choose is one more place to put a
   number of its own, and a store that named each person's period would
   name the person behind each page at `open`, where the period is sent in
   clear, with one key for everyone. `tokenkey` returns the store's time
   only as a check: `Client.TokenKey` refuses a store whose clock is more
   than five minutes from the device's (`ErrStoreClock`), before `issue`,
   so nothing is spent, and returns the device's own period
   (`TestStoreCannotNamePeriod`: a store one, seven or a thousand periods
   ahead, or six minutes off, is refused; a store two minutes past a
   boundary the device has not reached yet gets the device's period in the
   token). The device draws its delay first and names `Period(its clock +
   the delay)`; a store whose clock is right takes it in that period only,
   so slice 3 draws the delay so the spend does not fall within the five
   minutes either side of a boundary. **Not closed:** a token for a far
   period can be bought now and spent then: nothing at `issue` can see the
   period, which is blind. A key per period is the fix, and it is a design
   choice for later (with rotation, item 9).
5. *Issue* is its own verb, `issue`. With the token on, `store code` prints
   a **CS2** code: `"CS2-"` then base32 of secret 16 ‖ the first 16 bytes of
   the token key id ‖ expiry 4 (unix seconds); with it off, a CS1 code
   (secret only), as in 2a. `issue`'s body is the CS2 code's 36 bytes ‖ the
   blinded message; reply = the blind signature. A code that names another
   key, carries an expiry other than the one it was minted with, or is past
   it, is refused and spends nothing (review 2b F1, F9). No key signs it,
   every refusal is the same empty answer, and nothing is learnt but whether
   the code was good. The code is spent in the transaction that signs, so a
   blinded message that is out of range or a signature that fails its check
   spends nothing (`TestIssueSpendsCodeOnce`). **A lost reply** (review 2b
   F5): for an hour after it spent a code, the store answers the same code
   with the same blinded message again, at most three times, with the
   answer it gave, kept in memory, and no new signature (fix check 2b, N3:
   repeats were unlimited, and each was a new RSA signature under the
   store's write lock; `TestIssueRepeatsCapped`). Any other blinded
   message is refused, and so is a request that carries another expiry than
   the one the code was minted with, so nothing is answered past the
   minted expiry. Every answer, first or repeat, is paid from a budget of
   its own, a thousandth of the daily cap, apart from the key's. It keeps,
   in memory only, the code's hash, SHA-256 of the blinded message (a hash
   of a uniformly random value, which links nothing), the minted expiry,
   the count, and the answer (a blind signature, uniformly random to anyone
   without the device's inverse); a restart forgets it. A device killed before
   `Finalize` has lost its inverse (`TokenRequest` cannot be saved yet) and
   needs another code. `tokenkey` returns the public key and the store's
   time. It is one a minute per session, as `heads` is, and paid from a
   budget of its own, a thousandth of the daily cap (about 115,000 keys a
   day at the default), kept in memory only, never from the `heads` tenth
   (review 2b F2: it was paid from that tenth at no rate, and one identity
   emptied it, and so stopped every reader's `heads`, in minutes;
   `TestTokenKeyFloodStarvesNobody`, `TestTokenKeyOwnBudget`). The key
   budget is shared out by address (fix check 2b, F2: one host with a new
   identity for each fetch emptied it in about three minutes): each direct
   address (an IPv4 address, an IPv6 /56) takes at most a 64th of it, and
   every request with no address the store can key on (relayed, or
   loopback) together at most half (`TestKeyBudgetSharedByAddress`); each
   at least one key a day, while the budget lasts (fix check 2b r2, I2: at
   a `CONCORD_STORE_DAILY_GB` of 0.016 or less the 64th rounded below one
   key, and no direct address got any; `TestKeyShareSmallCap`). **What
   still empties it:** 64 direct addresses, or prefixes, with a new identity
   for each fetch; and any one client through relays empties the relayed
   half, which stops relayed fetches of the key for the rest of the UTC
   day. Slice 3's relay budgets bound what one client brings through one
   relay, not through many, and not on a direct dial. What that stops is
   new devices fetching the key from this store that day, and nothing else:
   `issue` is paid from its own budget and does not need `tokenkey`, so a
   device that holds the key, from before or from a contact (checked
   against the code's id), still buys its token, and reading is untouched.
   A device keeps the key once it has it. With the switch
   off, both are refused and codes admit at `open` as in 2a
   (`TestTokenOffNoIssuer`); with it on, a code alone opens nothing, under
   either kind, and is not spent by trying (`TestTokenOnCodeAloneRefused`).
   Issue and open run on one node, so one operator is both issuer and store
   in this build, as 3.3 assumes.
6. *Spent.* Table `spent (hash, period)`, `WITHOUT ROWID` so the disk keeps
   no order of spending to lay beside the allocations; the hash is
   `SHA-256("concord store token spent v1" 0x00 ‖ prefix ‖ message)`. The
   GC keeps a period's rows a period after it ends, and records in
   `tokenfloor` the lowest period whose rows it still has; a token below it
   is refused whatever the clock says. So a clock stepped back across a
   boundary finds the rows still there, and no clock reopens a period whose
   rows are gone (review 2b F4: the rows went as the period ended, and a
   clock six minutes fast, then stepped back, let every token of the period
   open again; `TestClockStepNoDoubleSpend`, `TestTokenPeriod`). A clock set
   ahead by more than a period, and left so past the GC's six-hour hold,
   raises the floor with it, and tokens are refused until real time catches
   up; such a clock deletes the pages anyway. The floor is the token key's
   (fix check 2b, F4): it never falls for one key, and a new `token.key`
   starts it again, which voids every token of the old key anyway; so an
   operator whose clock raised it puts the clock right and makes a new key
   (`TestFloorNeverFallsAndFollowsKey`). Each key the store has taken a
   token of keeps a floor of its own (`keyfloor`), and every GC that drops
   spent rows raises the floor of every such key, since the rows dropped
   may be any key's; so a key put back after another finds its floor where
   it was (fix check 2b r2, I1: key A, then B, then A again, and a token
   spent under A at the start opened a second page; `TestFloorKeyABA`,
   `TestFloorRaisedForEveryKey`). A key never seen before still starts
   from nothing, which is the way back. The floor is raised before the
   rows below it are dropped, in one transaction.
   **No order on the disk** (review 2b F3): `alloc`'s row id was the order
   in which allocations were opened, so the order tokens were spent in, for
   the life of each allocation. Every table that holds a row per page, per
   code or per operator act (`alloc`, `slot`, `removed`, `blocked`, `code`,
   `spent`) is now `WITHOUT ROWID`, keyed by a hash; `obj`, which holds
   blobs of up to 5 MiB and keeps its row id, is given a random one at each
   insert. **In the file** (fix check 2b, F3): a b-tree page keeps its rows
   where they were written, from the end of the page down, and a row that
   is updated at the same size stays where it is; so the raw bytes of a
   page gave the exact order of opening of every allocation on a store of
   up to about 45 pages, after a month of use, though no SQL can see it.
   So the GC, every ten minutes, held or not, writes `alloc`, `slot`,
   `removed`, `blocked`, `code` and `spent` again in one transaction, each
   read in key order, emptied and written back in that order, and rebuilds
   the indexes on `slot` and `obj` (`REINDEX`); `secure_delete`, on for
   every connection, zeroes the pages that held the old order, and a
   checkpoint follows. It does so only when something was written since
   the last (fix check 2b r2, R3: it ran on an idle store too, 144 times a
   day, under the write lock, 8 s on 120,000 objects in a race build); the
   first GC after a start always does; and `Close` does it for what its own
   process wrote, so an operator's command (`store rm`, `block`, `code`)
   leaves no order behind, and a store shut down cleanly keeps no last
   window (fix check 2b r2, I5; `TestReorderOnlyAfterWrites`). A store
   that stops without `Close` keeps its last window until its next start.
   `TestSeizedPagesInKeyOrder` reads those tables and indexes out of the
   raw file: a b-tree of one page must lie wholly in key order; on several
   pages SQLite's rebalance leaves some pages not strictly in key order
   whatever the order of writing, so there at most 65 % of the rows that
   share a page may lie in their order of writing, where 50 % is chance
   (fix check 2b r2, I4; `TestKeyOrderManyPages`). The cost is one pass
   over the small tables and over `obj`'s indexes (about a hundred bytes
   an object) a GC. `REINDEX` sorts, and past its memory (from about a
   thousand objects) SQLite's sorter writes runs of object names, slot ids
   and hashes to temporary files. They go to `--dir/tmp` (0700), unlinked
   by SQLite as they are made, and not to `SQLITE_TMPDIR`, `TMPDIR` or
   `/var/tmp` (fix check 2b r2, R2: they went there at every GC, outside
   `--dir`; `TestReorderTempInsideDir`). Kept in memory instead they took
   74 MiB more for 120,000 objects (measured), so a directory it is. They
   are still not zeroed by `secure_delete` and not counted by
   `--max-disk` (about 22 MiB at 120,000 objects, for the length of a
   reorder); what they held is in free blocks of the volume `--dir` is on.
   The directory is SQLite's, one for the process: a node or a command
   opens one store. SQLite looks at it at each sort and, if it cannot use
   it, goes on to `SQLITE_TMPDIR`, `TMPDIR`, `/var/tmp` without a word
   (box run 2b r3, D2: with `--dir/tmp` removed or made read-only while the
   node ran, the sort files went there and the GC said nothing). So before
   each reorder the store makes `--dir/tmp` again if it is gone and sets it
   0700 again,
   checks a file can be made in it, and names it to SQLite again; after
   the sort it checks the directory is the same one and still writable.
   If either check fails the reorder is rolled back, `dirty` stays set,
   the GC returns the error (the node prints it), and the next GC tries
   again; it never goes on in `$TMPDIR` (`TestTmpBroken`,
   `TestTmpGoneDuringReorder`, `TestTmpTwoStores`). Not closed: the checks
   bracket the sort, they do not hold the directory during it; a
   directory removed and made again within one sort, with the same inode,
   is not seen; and only the reorder is checked, not any other sort. **Where a row's bytes lie** (fix check 2b r2, R1): a
   head is 4 KiB or more, so its bytes are on overflow pages, which a
   growing file takes from its end; written over in place, a head put
   again, and a named object touched each day, kept the pages of its first
   put, and the first overflow page of each head gave the order of
   opening, exactly (100 % of the pairs on stores of 20 to 150 pages after
   30 to 80 days; the row id, the control, about 50 %). Now a row put
   again is written as a new row first, on new pages and under a new
   random row id, and the old row is deleted after, so where a row's bytes
   lie follows its last put, which `put` in SQL shows anyway
   (`TestReputMovesRows`: about 50 % for heads and for pictures touched
   daily). The cost: every put again, a new head or a daily touch, writes
   about twice what an overwrite did (the new pages, and the old ones
   zeroed by `secure_delete`), and needs room for a second copy of the
   object for the moment. A store at `max_page_count` (`--max-disk`) has
   no such room; there, and only there, the row is written over in place
   as before, and keeps the place of its previous put (`TestReputWhenFull`).
   **Not closed:** the rows written since the last GC lie in their order of
   writing until the next, a window of ten minutes; a row of `obj` lies
   where its last put left it, and the few rows that share a leaf lie in
   the order they were last put. **One format, no upgrade.** A
   `store.db` in the shape of an earlier build (slice 2a, or 2b before its
   fix round: tables with a row id in the order of writing, or a
   `tokenfloor` without its key) is refused at open with "store.db is from
   an earlier unreleased build; delete it", read as immutable on its own
   connection before anything is made, so the refused open writes nothing
   and makes no table, `-wal`, `-shm` or `tmp` (`TestOldShapeRefused`). No
   store of those shapes was ever released (Social is off by default and
   2a was never pushed), so the one-time upgrade there was (box run 2b r3,
   D1 and D3: it left the heads' overflow pages in the order of opening,
   and a store with too little disk for it did not start) is gone with
   them, not repaired (`TestNoOrderOnDisk`, `TestObjRowidsRandom`, and
   `TestSeizedStoreHoldsOnlyListed` over every table). No `VACUUM` is run: it writes a temporary copy that
   `secure_delete` does not cover. A full store refuses the open and
   rolls the spend back, as it does a code's (`TestFullStoreKeepsToken`).
   A spent token is refused, across a restart and after its allocation is
   gone (`TestSpentTokenRefused`); a token of another period or another key
   is refused and not spent (`TestTokenPeriod`, `TestTokenOtherKeyRefused`).
7. *What the issuer and the store see.* The issuer sees a code and a
   blinded message, which is uniformly random whatever the token, and
   returns a blind signature; the store sees the token. They share no byte
   (`TestIssuerSeesNoToken`, which also reads a seized store's disk for the
   code, the blinded message, the blind signature and the token's parts and
   finds none). What links them is time and the identity used, which is
   slice 3's.
8. *Seizure.* A seized store also holds the spent hashes of the current
   period and the last, the floor period, and the token key. The key lets its holder mint tokens; it does
   not unblind: blindness holds against the key's holder by construction.
9. *Not closed: one key per person* (review 2b F1, High). Blindness hides
   which token a signature became, not which key made it. An operator that
   changes its store (about thirty lines) can give each person a key of its
   own, sign each code's token with it, and learn at `open` whose token it
   is; nothing the device or the person sees differs. **This build does not
   prevent it.** What is built: the stock store holds exactly one key
   (`token.key`, one PEM block; a file of two is refused); every CS2 code
   names its id; and `Client.TokenKey(ctx, want)` refuses any other key
   (`ErrWrongKey`), so nobody compares 64 hex characters by hand and a
   device may take the key from anyone. That does not stop a dishonest
   operator, who puts a different id in each code. **Required before the
   token switch is offered to people** (§10, slices 3, 4 and 8): contacts
   compare the store's key id automatically, and the key is fetched in a
   session unrelated to issue. Until then the token hides the link from a
   seized disk and from an operator running the stock binary, not from an
   operator who hands out a key per person (3.3, 5 and 8 say so).
   **Rotation** is not built: a new `token.key` refuses every unspent token
   of the old one, and every outstanding CS2 code, which names the old key.
10. *What slice 3 must call.* First, the key, in a session unrelated to
    the one that issues (another throwaway identity and circuit, at another
    time; or a key the device already holds, or a contact's):
    `want, _ := CodeKeyID(code)`, then
    `pk, period, err := Client.TokenKey(ctx, want)`, which refuses any key
    but the one the code names, and a store whose clock is more than five
    minutes from the device's (`ErrStoreClock`); `period` is the device's
    own current period, by its own clock, never the store's. Then, under a
    throwaway identity used only for this:
    `NewTokenRequest(pk, nodeID, spendPeriod)` (`Period(the device's clock
    + its drawn delay)`, worked out by the device, item 4),
    `Client.Issue(code, blinded)`, `TokenRequest.Finalize(blindSig)`; keep
    the token, not the request. If `Issue`'s reply is lost, the same call
    with the same blinded message within the hour gets the same answer, up
    to three times. A device refused at `tokenkey` (its budget spent for
    the day) takes the key from a contact and checks its id against the
    code, as above, and issues all the same.
    After the random delay of up to two days, under the write identity:
    `Client.Open(A, "token", token, version)`. On `full` the token is not
    spent, and it can open on that store later in its period, and on no
    other store. **On `refused` the token is not always spent:** `refused`
    is also the answer when the allocation already exists (an earlier
    `open` committed and its `OK` was lost: the page is open), when the
    store could not write, when the store has gone back to codes, and for
    version 0. So on `refused` the device tries `renew` under `A`: if that
    works the page is open. Otherwise it keeps the token and may try `open`
    again later in its period, and drops it when the period ends.
11. *Measured* on the builder's PC (i9-12900K, one core, `go test -bench`
    in `blindrsa`): at 2,048 bits Blind about 1,000 a second, BlindSign
    1,760, Finalize 42,000, Verify 48,700; at 4,096 bits (the RFC's key)
    170, 260, 4,800 and 4,700.

**3. Reaching a store** (`internal/net`; the relay rule in `cmd/rendezvous`).
Tests: the store's record of a session holds no key or address of the
account; the relay's holds no slot; the throwaway host has no listen address
and no DHT; the relay refuses a circuit to anything not on its list and stops
at an address's budget; store circuits never take one of the 64 ordinary
circuits; the token, write and read identities are three keys and never share
a session; the token key is fetched in a session unrelated to the one that
issues, and taken only if its id is the one the code names; the token is
asked for through the relay and spent after the delay; no read session opens until the Social screen does; `since` takes only
the six spans; with one operator for both, the setting says so. Measured: session-open time and memory on a
phone.

**Required before the token switch is offered to people** (review 2b F1;
slice 2b as built, item 9). Contacts compare a store's token key id
automatically. Every value in a token that the operator supplies is
either checked against something the device knows or compared among
contacts (fix check 2b, F1):

- *The key.* The owner's sealed door or card, which names its stores to its
  contacts, carries next to each store the full 32-byte token key id the
  device took (not the 16 bytes its code named: the operator makes the
  keys, and two keys whose ids share 16 bytes cost about 2^64 hashes to
  find, which splits people into two groups unseen); a contact that holds
  a token for the same store compares the two and is warned on a
  mismatch, as is the owner when a contact's door names another id for one
  of its stores.
- *The period.* Named by the device from its own clock, the store's only
  checked (built, item 4).
- *The node id.* The token is bound to SHA-256(node id), and the device
  dials the node id it was given; an operator can give each person a node
  id of its own (one store identity per person, or one listener under
  many), with the stock binary and one key, and then no two people hold
  the same store and no key comparison fires. The door or card carries
  the store's node id too, and contacts compare which stores they share;
  a device none of whose contacts names its store is told that the set its
  page hides in may be one.

(Slices 4 and 8: the fields in the sealed door or card, the comparisons,
the warnings; slice 3: the key fetched in a session unrelated to `issue`.
Slice 4b built the fields, the comparisons and the warnings: §10, "Slice
4b as built"; slice 8 shows them. The 4b fix round gates the token's
way in code until slice 5 reads contacts' doors: "Slice 4b fix round",
F5.)
Tests: two people given codes that name different keys for one store are
both warned, and so are two keys whose ids share their first 16 bytes; the
same key warns nobody; a person whose store no contact names is told; no
door names a key id or node id in the clear. Until these land,
`CONCORD_STORE_TOKEN` stays an operator's private switch, and the app does
not offer it.

**Slice 3a as built: the device's side of reaching a store.** Written by
the builder of `internal/pagenet`, in the branch that builds it. Where this
list and 3.3, 3.5, 5 or the slice 2b list differ, this list is what the code
does, and why. The relay's rule (a pool for store circuits, budgets per
address) is slice 3b; the tests here use the stock libp2p relay with
unlimited circuits, as the rendezvous runs it today.

1. *A package of its own,* `internal/pagenet`, not a part of `internal/net`.
   `internal/net` holds the account's host, its key, the DHT and identify;
   a package that imports none of them cannot hand a session any of them by
   mistake. The only key a session has is the one it made.
2. *The throwaway host.* Each session is a new host with a new Ed25519 key,
   made for that session and closed after it: a blank host over the swarm
   (as the store's own, 2a item 1), TCP to reach the relay, the circuit
   transport to reach the store through it, Noise and yamux. It listens on
   nothing: the circuit transport is added to dial only (`client.New` and
   `AddTransport`, not `client.AddTransport`, which would listen on
   `/p2p-circuit` and serve the stop protocol). It serves no protocol at
   all, so it runs no identify (no address pushed, no build string), no
   ping and no DHT (`TestThrowawayHostDialOnly`: no listen address, no
   address, no protocol, the relay learns no agent and no protocol; two
   sessions, two keys). Its connection gate takes the relay only directly
   and the store only through a circuit, nobody else, and nothing inbound;
   each of its checks holds alone (`TestGate`). A store is named to the
   device only as `/<relay address>/p2p/<relay>/p2p-circuit/p2p/<store>`
   (`ParsePath`); a direct address, a circuit with no way to the relay, two
   hops, or a relay that is the store itself is `ErrNotRelayed`, and a
   session host given the store's direct address anyway refuses the dial
   at its gate, unseen by the store (`TestDirectDialRefused`).
3. *Three kinds, a key a session.* Token, write and read (`Kind`). 3.5 has
   one identity per purpose; the build is stricter: every session has a
   key of its own, whatever its kind, so two sessions of one kind are not
   linked by key either. The kinds are types: a `WriteSession` has open,
   renew, slot, put, del and drop and no read; a `ReadSession` has get and
   heads and signs nothing; the token's two sessions are internal, one with
   `tokenkey` alone and one with `issue` alone. **Decided: the token is
   spent in a write session, not under a fourth kind.** `open` is signed by
   `A`, and every later write to the allocation is signed by `A` or by a
   `W` that `A` added, so the store links the spend to the page by
   cryptography whatever session carries it; a fourth kind would hide
   nothing and cost a session. What must not carry it is a token session
   (the issue and the spend would then be one moment at the store) or a
   read session (the page's owner would be shown reading). The spend's
   write session is a new key like any other, opened only for it
   (`TestThreeKindsNeverShare`: the whole way from code to reading, five
   sessions, five keys, each kind only its verbs, the store sees exactly
   those keys and each through the circuit).
4. *The token's way* (`StartToken`, `TokenStep`). The code is taken and
   written down; nothing is dialled. The key is fetched in a token session
   used for that alone (`Client.TokenKey`: the code's key id and the clock
   checked), or taken from a contact if its id is the code's
   (`ErrWrongKey` otherwise, at `StartToken`). (The fix round, F3, F8 and
   F10, adds a wait before the fetch, ends every state, and bounds the
   retries.) The issue is put at a random
   time 10 minutes to 3 hours 10 minutes after the fetch, so the fetch and
   the issue are not one moment at the store, and is done in another token
   session with another key; the key's session is closed at the store
   before the issue's opens (`TestKeyFetchUnrelatedToIssue`; a contact's
   key makes no key session at all). A key whose id is not the code's
   stops the way before `issue`, and the code is kept (`TestKeyIDChecked`).
   At the issue the device draws the spend's delay, uniform below two days
   and drawn again while it falls within five minutes of a period boundary
   (2b item 4), names `Period(now + delay)` by its own clock, and spends
   the code. A reply lost on the way is asked for again with the same
   blinded message, each try a session of its own, up to three. The token,
   its period and the spend's time are then written down and the code
   forgotten. Before the spend's time nothing is dialled; a device made
   again from its directory keeps the time (`TestSpendAfterDelay`). At it,
   a write session spends the token at `open`. On `refused` it tries
   `renew` under `A` (2b item 10) and a page found open, or a stale
   counter, is done (`TestSpendRefusedThenRenew`); on `full` or any other
   failure the token is kept and tried again within six hours; past its
   period it is dropped (`ErrTokenLapsed`); on `removed` it is dropped.
   **The state on disk:** one file per store, `token-<store id>.json`,
   0600 in a 0700 directory, replaced whole (written, synced, renamed, the
   directory synced). It holds the code from `StartToken` until the issue
   (at most about 3 h 10 min when the store answers), the key until the
   issue, then the token until the spend (at most two days and the
   retries). A device's disk taken in that window gives the code, or an
   unspent token, to whoever takes it. The allocation key `A` is not kept
   here; slice 4 holds it and passes it to each step.
5. *The clock on every path* (fix check 2b r2, I3). Superseded by the fix
   round, F2: the store states its clock first at `issue` and the device
   checks it before it sends the code; nothing in `issue` carries the
   device's clock. So a device that took the key from a contact, and never
   called `TokenKey`, still has its clock checked before its code is
   spent. `TokenKey` keeps its own check unchanged.
6. *No read before the screen.* A read session is made only by
   `Device.SocialScreenOpened`, the call the Social screen makes when it is
   opened (slice 8); nothing in the package calls it, and making a
   `Device` dials nothing (`TestNoReadBeforeScreen`: a device made, then
   buying its token, opening its page and publishing, opens no read
   session, and the relay sees no connection from it until its first
   step).
7. *`since`.* `Client.Heads` refuses any `since` but the six with
   `ErrSpan` before it dials, so no device request carries a cursor; the
   store still refuses them too (`TestSinceSpans`,
   `TestHeadsSpanRefusedByClient`, and `TestHeadsRateAndBudget` now sends the bad
   spans past the client to see the store's refusal).
8. *One operator.* The text is `OneOperatorText`, "One operator can see
   who reads whose page." **How the device knows:** it cannot learn it by
   cryptography, only by what it is told. `OneOperator(relayOperator,
   storeOperator)` gives the text when the relay's operator, as the
   device's rendezvous list names it, and the store's operator, as the
   store's listing or the person names it, are one non-empty name (case
   and spaces aside); the person may set either (slice 8). A relay that is
   the store itself never gets that far (item 2). An operator who runs both
   under two names is not caught (`TestOneOperatorSetting`).
9. *The store's side, added for these tests and for 3b.* (Changed by the
   fix round, F6, F7, F11.)
   `pagestore.AcceptRelayed(h, relays)` gives the store's host the circuit
   transport and the stop protocol, so it takes relayed sessions (counted
   in its relayed pool, 2a item 15); `pagestore.KeepReservation(ctx, h,
   relay)` holds a reservation and renews it before it expires.
   **Neither is wired into `concord --node` yet:** which relays a store
   uses is the operator's setting, and that is 3b's with the relay rule.
   `Store.Held` lists what the store holds in memory about sessions (the
   sessions whose last `heads` and `tokenkey` it remembers, the memory
   accounts, the key budget's address keys, the issue answers kept); the
   test of item 10 reads it.
10. *What the store records of a session* (`TestStoreRecordHoldsNoAccount`).
    A device whose account has a key and a host of its own, with an
    address and a connection to the same relay, goes the whole way: token,
    open, publish, read. Then nothing the store holds, in `Held`, in its
    peerstore, on its connections or anywhere in its directory, holds the
    account's key (bytes or hex), the account host's peer id or port, the
    ports the sessions used, or (on disk) any session's peer id; every
    connection at the store but the relay's came through the circuit.
11. *Measured on this PC* (i9-12900K, loopback, no race detector;
    `TestMeasureSessionOpen` with `CONCORD_PAGENET_MEASURE=1`): from
    nothing to a session's first answer (a new key, TCP and Noise to the
    relay, the circuit, Noise inside it, one `heads`), over 40 sessions in
    three runs, median 4.3 to 4.7 ms, p90 4.9 to 5.4 ms, the slowest 6.0
    ms. Heap per open session, device, relay and store sides together (so
    an upper bound for the device): 50 to 95 KiB over three runs of eight.
    A phone's figure over a real link is master's to take.
12. **Not closed, and found here for 3b.** *A store behind one relay holds
    at most eight sessions at once.* Every circuit reaches the store as a
    stop stream from the relay's peer id, held open for the circuit's
    life, and the store holds every peer to `peerStreams` (8) inbound
    streams (2a item 2); a ninth session through that relay fails with
    `CONNECTION_FAILED` (measured: eight open, the ninth refused). 3b must
    let a listed relay's peer carry more (the store's limits per peer for
    the relays it reserves at) and test 64. The stock relay also allows
    only 16 circuits per peer (`MaxCircuits`) and, by default, 128 KiB and
    two minutes a circuit, which would cut a session's `get`; the rendezvous
    runs with no limit, and 3b's pool must set its own. *Timing.* The
    fetch, the issue, the spend, the write sessions and the read sessions
    of one device are separate keys, and still arrive through one relay
    from one address; the relay's operator links them by address, and on
    a small store the store's operator can guess by time (5, item 3). The
    random gap and delay blur the token's steps, nothing else.

**Slice 3a fix round** (REVIEW-3a-fable). Where this list and the 3a list
above differ, this list is what the code does.

- F1. *A session takes nothing inbound* (H1). A session's host had the null
  resource manager and yamux's unlimited inbound streams, and the blank
  host negotiates each inbound stream with no deadline, so a relay or a
  store could open streams toward it until the device ran out of memory.
  Now the session's yamux takes no inbound stream (each is reset by the
  muxer), its resource manager blocks inbound streams and connections at
  every scope and holds outbound to 4 connections, 32 streams and 64 MiB,
  and any stream that still reached the host would be reset at once
  (`TestInboundStreamsReset`: 3,000 streams from the relay and 64 from the
  store, the session holds none and the goroutines do not move, and it
  still answers; `TestSessionLimits`, each layer alone).
- F2. *Nothing in `issue` carries the device's clock* (M1, decided). The
  3a `Request.Clock` is gone: with `open`'s expiry (the device's clock plus
  five minutes, signed by `A`) it showed the store the same offset in the
  session that spends the code and the one that spends the token. Now the
  store speaks first at `issue`: after the header it sends a reply header
  whose `Time` is its clock; the device checks it within `TokenSkew` and
  only then sends the code, else resets the stream with the code unsent and
  unspent (`ErrStoreClock`). Every path still checks the clock (item 5,
  I3): `Client.Issue` cannot send a code without it
  (`TestIssueChecksClock`; `TestIssueShowsNoClock`: the request's only
  fields are the verb and the length, and a store that states a clock six
  minutes off, or none, receives not a byte of the body). `open`'s expiry
  still carries the device's clock, to the second; it is no longer matched
  by anything in `issue`.
- F3. *The token's way has a way out of every state* (M2). `StartToken`
  refuses a code past its own expiry (`ErrCodeExpired`), and while the code
  is held the state ends at that expiry, with nothing dialled. The key's
  fetch waits a random minute to hour after the code is typed (L4). The
  issue is put before the code's expiry. A code the store refuses at
  `issue` ends the way (`ErrCodeRefused`), and so does a key whose id is
  not the code's at the fetch or at the issue (`ErrWrongKey`): each is said
  once, the state is gone and the next step is `ErrNoToken`; neither is
  shown to the store again (a store that keeps a key per person gets one
  guess, not one per step). A refused code is not burnt on the device's
  side: the person may give it again. Any other failure of a fetch or an
  issue (no route, the store's clock) keeps the code and backs off: a
  minute, doubled for each failure in a row up to six hours, its second
  half drawn at random. A state file that is damaged, of another store,
  open to others, owned by another user, or a link is reported
  (`ErrStateDamaged`, `ErrStateNotOwned`) and `CancelToken` removes it, as
  it removes any state (`TestRefusedCodeEnds`, the reviewer's 40-day case;
  `TestIssueBeforeCodeEnds`; `TestFailedStepsBackOff`; `TestStateFile`).
  The seizure window of item 4 is now bounded whether or not the store
  answers: the code at most until its own expiry, the token at most until
  its period's deadline.
- F4. *The relay is the device's own* (M4). `New` takes the device's
  rendezvous relays (the caller passes its list) and refuses a path through
  any other (`ErrUnknownRelay`); slices 4 and 5 must pass their list, never
  a relay a path names. A relay is dialled only at `/ip4|ip6/<address>/tcp/
  <port>` at a public unicast address: no DNS name (decided: no resolver is
  asked at a session), no loopback, private, shared (100.64/10), link-local,
  unspecified or multicast address, no other transport, nothing after the
  port (`ErrRelayAddr`). Loopback is allowed only by a variable the
  package's tests set (`TestRelayIsTheDevicesOwn`, `FuzzParsePath`).
- F5. *A session leaves nothing behind* (M5). Closing a session, a failed
  dial, and every error return while a host is made close its peerstore
  and resource manager as well as its swarm (`TestSessionsLeakNothing`: 40
  sessions and 20 failed dials, no goroutine and no address book left).
  A session also ends by itself `SessionLife` (10 minutes) after it opened
  (L8, `TestSessionLife`). Opening a session gives up after `openWait`
  (10 s) all told: hop negotiation, the relay's answer and the store's
  handshake (fix round 3b r2, from the 3a box runs, where a silent relay
  held a device go-libp2p's own minute). go-libp2p's circuit client does
  not stop on the context, so past the wait the session's host is closed.
  The error is `ErrNotReachable`, so the screen can say "not reachable
  now" and try device to device; a caller that gave up first gets its own
  context's error (`TestDeviceGivesUpOnSilentRelay`: never-ack, ack-now,
  ack-late, each 10 s, no goroutine left). The store's own 30 s
  reservation wait is unchanged.
- F6. *The store takes circuits only from its relays* (M3).
  `AcceptRelayed(h, relays)` takes the store's configured relays (an empty
  list is `ErrNoRelays`); a stop stream from any other peer is reset before
  it is read, so a peer on the store's direct listener cannot pose as a
  relay and bring identities into the relayed pool (`TestOnlyListedRelays`:
  refused unlisted, answered listed).
- F7. *The reservation is kept* (L1). `KeepReservation` reserves again at
  once when the connection to the relay drops, backing off from a second
  to a minute while it fails, renews before expiry (halfway for a short
  reservation), and each reservation is bounded: a relay that takes the
  stream and says nothing does not hold it (the bound is about 90 s, not
  30 s: see fix round 2, item R8)
  (`TestReservationKept`: renewals of a 3 s reservation, and a session 3 s
  after the store's connection to its relay dropped;
  `TestKeepReservationSilentRelay`).
- F8. *Spend retries* (L2). The spend's deadline is its period's end less
  the five-minute guard: a spend found at or past it (a device that woke
  late) is dropped (`ErrTokenLapsed`) with nothing dialled, and a retry is
  drawn a minute to six hours later and before the deadline, or the token
  is dropped if less than a minute is left. A spend the store refuses,
  `open` and `renew` both, three times is dropped (`ErrTokenRefused`). The
  token is on disk at most until its period's deadline (`TestSpendRetries`,
  `TestSpendOutcomes`).
- F9. *Disk* (L3). New removes this store's temporary state files a crash
  left (they are named per store). The state is read through one handle,
  not following a link, and checked for owner as well as mode. A lock file
  per store (`flock`, not waiting) makes two processes or two `Device`s on
  one directory take turns: the other is `ErrTokenBusy` (`TestStateFile`,
  `TestStateLock`). The state's file name names the store and it holds the
  next step's time; it is removed by unlink, not overwritten.
- F10. *Timing* (L4). The key's fetch waits `FetchGap` plus a random part
  of `FetchSpread` (1 min to 1 h 1 min) after `StartToken`, so the fetch is
  not the moment the code is typed. The spend's delay has a floor,
  `SpendFloor`, an hour (`TestSpendFloor`). A step found overdue at start
  still runs at once; the caller draws when it next calls.
- F11. *The store forgets sessions* (L5). The store's host removes a peer's
  key, addresses and protocols from its peerstore when its last connection
  ends, and `Held` lists the peerstore's peers (`peer:`), which is the
  relay and the sessions still open (`TestStorePeerstoreForgets`;
  `TestStoreRecordHoldsNoAccount` now checks that no session that is over
  is still held).
- F12. *The counters are the caller's* (L7). `TokenStep(ctx, a, version,
  renewVersion)`: `renew` after a refused `open` uses the caller's counter;
  the package guesses none.
- F13. *Tests.* pagenet has the pre-listen guard pagestore has: `TestMain`
  sets a guard that refuses any listen address but `/ip4/127.0.0.1/tcp/0`
  before a host exists, every test host takes its address from `listenAt`,
  and `TestListenOnlyThroughGuard` holds every test file to that.

**Slice 3a fix round 2** (FIXCHECK-3a-fable). Where this list and the ones
above differ, this list is what the code does.

- R1. *The relay is dialled at the device's addresses* (N1). The relay's
  id is public, so a check of the id alone let whoever wrote a path name
  the device's own relay at a host of theirs and take a TCP connection
  from the device at every session. Now `New(dir, path, relays
  []peer.AddrInfo, now)` takes the device's rendezvous list with its
  addresses, and the device dials the relay only at the list's addresses
  (each through the address rule of R6). A path may name its relay by id
  alone (`/p2p/<relay>/p2p-circuit/p2p/<store>`); a path that names an
  address the list does not give for that relay is refused
  (`ErrRelayNotListed`). (`TestRelayDialledAtListOnly`: the fix check's
  probe; the other host takes no connection.)
- R2. *The clock check at `issue` is not an oracle the device feeds* (N2,
  decided). Each `issue` answers the store one yes or no about the device's
  clock, and the code names the person; the device used to ask again after
  each back-off, 167 times in a code's 30 days. Now a clock miss at `issue`
  is not tried again by itself: the step says `pagestore.ErrStoreClock`
  once, the way pauses (each later step is `ErrClockPaused`, a status the
  Social screen shows: "this device's clock and the store's differ"), and
  only the person's explicit retry (`RetryClock`) asks again. A code is
  taken to a store whose clock is not the device's at most three times; the
  third ends the way (`ErrClockGaveUp`; the code is unspent and may be given
  again). (`TestClockMissPauses`: one `issue` in the step, none in the
  code's 30 days after it, three in all with two retries;
  `TestFailedStepsBackOff`.)
- R3. *Signed expiries are rounded* (N2 and `open`'s expiry, decided). An
  expiry to the second is the device's clock offset to the second in every
  write session, and with a store that lies at `issue` it tied the
  allocation to the person's code. Every signed request the device sends
  with the default expiry (`open`, `renew`, `slot`, `put`, `del`, `drop`)
  now carries the next five-minute mark after its clock plus five
  minutes: its clock plus 5 to 10 minutes (`pagestore.RoundExpiry`,
  `ExpiryMark`). The store's `MaxAhead` stays 15 minutes, so a device
  whose clock is fast is taken up to 5 minutes fast, the same ±5 minutes
  as the clock check at `issue` (`TokenSkew`); a slow one up to 5 minutes
  as before (`TestExpiryOnMark`, which also has the store take devices
  299 s off either way). What is left: a request that lands within the
  device's offset of a mark shows which side of it the clock is on, with
  nothing on the person's side to match it with. **Slice 4 must round the
  room's and the door's head expiry the same way** (they are set by the
  caller and read by every reader): a head expiry of "now + N days" to the
  second is the same mark.
- R4. *The lock names no store* (N3). One lock file for the directory,
  `token.lock`, for every store, made 0600 and never removed (unlinking a
  lock file races with `flock`). Once a token is spent or a code
  cancelled the directory holds only `token.lock` (`TestLockNamesNoStore`;
  `TestStateLock`, which now also has `New` work while another holds the
  lock).
- R5. *A refusal at `issue` is asked again* (N4). The store's refusal does
  not say why: a spent, expired or mistyped code, or a store out of its
  day's `issue` budget, or one failing to sign. The code is kept, asked
  again after a back-off drawn as a spend's retry (a minute to six hours,
  before the code's end), and dropped at the third refusal
  (`ErrCodeRefused`, which no longer guesses the reason).
  (`TestRefusalNotAboutTheCode`: the fix check's probe, a good code at a
  store out of budget buys its token a day later; `TestRefusedCodeEnds`.)
- R6. *The address rule* (N6). A relay address is
  `/ip4|ip6/<address>/tcp/<port>`, the port not 0. Public IPv4 is global
  unicast less 10/8, 172.16/12, 192.168/16, 100.64/10, 0/8, 192.0.0/24,
  198.18/15 (handed out as fake IPs by local proxies and VPN apps) and
  240/4; a v4-mapped IPv6 address is judged as the IPv4 address it maps.
  Public IPv6 is 2000::/3 less 6to4 (2002::/16) and Teredo (2001::/32),
  which leaves out NAT64 (64:ff9b::/96 and /48), v4-compatible addresses
  and site-local fec0::/10 (`TestRelayAddressRule`; `FuzzRelayAddr` and
  `FuzzParsePath` check against an oracle written apart from the rule).
- R7. *Waits stay inside the code's life* (N7). The key's fetch is drawn
  within the first third of what is left of the code's life, the issue by
  halfway from the fetch to the code's end, and the retry after a failed
  fetch or issue before the end (`TestWaitsBeforeCodeEnds`, the fix
  check's probe: a code with 20 minutes left).
- R8. *Smaller things.* A state file with a negative counter is
  `ErrStateDamaged`, not a panic in the back-off (N5;
  `TestDamagedCounters`, `FuzzLoadState`). The reservation bound (Info 1):
  `reserveWait` (30 s) covers the dial and the stream's negotiation; after
  that go-libp2p's `client.Reserve` sets its own 60 s deadline on the
  stream, so a relay that negotiates and then says nothing holds one
  reservation about 90 s. Bounded, and the store backs off and tries
  again. The pagenet listen guard's scan also refuses `libp2p.New(`
  anywhere but the one test helper that adds `listenAt`'s addresses (it
  listens on every interface when given none) and `ListenTCP`,
  `ListenUDP`, `ListenPacket` (Info 4). `full` at spend is not a refusal
  (`TestSpendOutcomes`), and pagestore's own tests now hold that the store
  forgets a session's peer (`TestStoreForgetsSessions`).

**Slice 3b as built: the relay rule and the store's side of it.** Written
by the builder of slice 3b. Where this list and the text above differ, this
list is what the code does.

1. *Where the rule lives.* In `internal/storerelay`, not in
   `cmd/rendezvous`: pagenet's end-to-end tests run the real rule in their
   own process (its loopback test flag is package-internal), and a `main`
   package cannot be imported. `cmd/rendezvous/storepool.go` only reads
   the environment and starts it. Off by default: with
   `CONCORD_STORE_RELAY_NODES` empty the node gets
   `libp2p.EnableRelayService` with the resources it always had, and
   storerelay is never called (`TestStorePoolOffByDefault`, which also
   scans `main.go`). With a list, the host gets no relay service; storerelay
   runs two go-libp2p circuit v2 relays on it: the ordinary one, with the
   same resources, and a store pool. A dispatcher reads the first hop
   message and replays it: a RESERVE from a listed store, or a CONNECT to
   one, goes to the pool; everything else to the ordinary relay,
   unchanged. Settings: `CONCORD_STORE_RELAY_NODES` (comma-separated node
   ids), `CONCORD_STORE_RELAY_DAILY_GB` (default 10),
   `CONCORD_STORE_RELAY_ADDR_DAILY_MB` (default 256). A value that does
   not parse stops the node.
2. *The pool's limits* (`storerelay.Defaults`). Circuits are unlimited in
   go-libp2p's sense (a limited circuit is refused by gossipsub and by the
   store's session), so the pool keeps its own: 64 MiB and 15 minutes a
   circuit (`TestRelayRuleEndToEnd` puts and gets a 5 MiB object, over
   10 MiB through the relay); 256 MiB an address a UTC day; 10 GB the
   relay's day; at most 256 circuits at once, held to the box (item 6: 32
   on the 256 MB reference box), 48 to one store, 8 from one address and a
   quarter of the pool from one network (item 11: 4 and 8 on the
   reference box), 30 CONNECTs an address a minute. At
   an address's or the day's budget no new circuit is taken;
   at the budget and a tenth a live circuit is reset (a circuit is checked
   at every read and write, so the tenth is slack for circuits in flight,
   not credit). Bytes counted are the payload through the relay, both
   ways, without libp2p's framing. The client address is the connection's
   remote IPv4 address, or its IPv6 /64; each circuit is counted and
   charged at its wider networks too: an IPv6 /56 has twice an address's
   circuits and bytes, a /48 four times, an IPv4 /24 four times, the
   circuits never past a quarter of the pool. Off fly a
   remote address that is loopback (the HTTPS door's splice), private,
   link-local or in the carriers' shared range gets no store circuit
   (`clientKey`): it is a proxy, a LAN or a second key for one caller. A
   stated limit, not only a fact: whoever reaches the rendezvous over a
   LAN, a WireGuard link or a tailnet (100.64/10), or through the HTTPS
   door, gets no store circuit at all, and reaches a store only through
   another relay or device to device.
3. *Behind fly.io the pool refuses every store circuit* (deviation). The
   libp2p port (4001) is plain TCP at fly's edge, so the socket's peer is
   the edge, not the client; the brief's "the real client address behind
   PROXY" would mean PROXY headers on 4001, which changes every ordinary
   connection and is barred. With one edge address a per-address budget
   is one budget for everyone, so the node fails closed and prints
   "REFUSING every store circuit" at start (`TestStorePoolBehindFly`). The
   /tls/ws route through Caddy does carry the client's address, but the
   device's address rule (3a fix round 2, R6) dials relays at
   `/tcp/<port>` only. A relay for stores must run off fly, or one of the
   two must change (NEEDS-3b).
4. *Not on the list.* The pool's own ACL takes a reservation only from a
   listed store and a circuit only to one (`TestRefusesUnlistedAtPool`).
   An unlisted peer is untouched: it may still reserve at, and be reached
   through, the ordinary relay under the ordinary relay's limits, as
   before (`TestRefusesUnlisted`). The rule keeps unlisted stores out of
   the pool; it does not stop a NAT'd peer from serving whatever it likes
   over ordinary circuits.
5. *What the relay holds* (against section 5). The listed store ids. For
   each client address key with a store circuit today: bytes today, live
   circuits and when last seen (to the minute), and the same for its /56
   and /48 (an IPv4 /24), in memory only, forgotten at the UTC day's turn
   when it has no live circuit (looked at every minute, store traffic or
   not; a clock stepped back never turns the day), or, past 65,536 entries,
   idle ones least recently seen first; the day's total. `Service.Held`
   lists all of it, and `TestRelayRuleEndToEnd` checks it and the host's
   peerstore hold no slot, heads id or object name. Besides: go-libp2p's
   own peerstore entries for connected peers, and its relay's log lines:
   "new relay stream" (the peer id) and "relaying connection" (the source
   and the store's peer ids) are at Info, which the node does not log at
   its default level; no address in either. Nothing is written to disk.
   The address key is a client address, so for a day the relay knows
   "this address made this many bytes of store circuits"; the table keeps
   no store per address (which stores is in go-libp2p's Info lines only,
   while they are logged). That is section 5's "the relay sees the
   device's address and the store's id", and no more.
6. *The ordinary relay with a list set.* Same resources and limits, but
   started at once rather than by go-libp2p's relay manager on the
   public-reachability event (the node forces public, so the same in
   practice), and without the metrics tracer the manager would add. Both
   relays share the host's resource manager: its `libp2p.relay/v2`
   service scope (256 streams, 128 circuits, on a box of 1 GB or less; go-
   libp2p scales it from there) and its inbound connections (64 there).
   So `storerelay.New` reads both from the host and holds the pool to a
   quarter of the scope's streams (a circuit is two: one in, one out, so
   streams/8 circuits) and of each direction, half its memory, half the
   inbound connections and a quarter of the host's streams (`fit`;
   `Service.Config` is the pool as it runs, and the rendezvous prints it
   at start, with what `fit` read, or "not fitted" when the host's
   resource manager shows no limits): 32 circuits on the reference box,
   64 on 8 GB, 160 on 32 GB (`TestFitByBox`, `TestFitCountsStreams`). A
   store's share is read against go-libp2p's default of 64 relay streams a
   peer, which the resource manager does not show: a host with other
   limits says it in `Config.ServicePeerStreams`. With the pool full the
   ordinary relay still reserves and carries (`TestPoolLeavesOrdinaryItsShare`,
   on the 256 MB box's limits). Store circuits never take an ordinary
   one, nor the reverse (`TestPoolsSeparate`). The ordinary relay is the
   rendezvous's with a list set and without (`TestStorePoolRelayNoList`,
   `TestStorePoolRelayWithList`, `TestOrdinaryUnchanged`: no limit on a
   reservation or a circuit, 17 circuits a peer, 12 reservations an
   address).
7. *The store's side.* `concord --node --relay <multiaddr/p2p/id>,...`
   (off by default): the node keeps a reservation at each
   (`holdReservation`: `KeepReservation`, its first try retried from 1 s
   doubling to 5 minutes), takes relayed sessions from the listed relays only
   (`AcceptRelayed`), and listens on nothing new. Its limits for relayed
   sessions: each session is its own peer, held to 8 streams and the
   per-peer memory as before; a listed relay may hold 256 inbound streams
   (and 256 of the circuit stop protocol), but only stop streams: one of
   its streams that names any other protocol is reset, and at most 32 of
   its streams may be still naming one (`relayUnready`, a quarter of the
   smallest box's transient scope; `TestRelayOnlyStop`). A session through
   a relay with no request for a minute (`relayedIdle`) is closed, which
   ends its circuit at the relay and gives its place back
   (`TestIdleRelayedSessionClosed`, `TestStoreCloseEndsCircuit`). A request
   is a stream on which the store has read a whole, valid request; a bare
   stream, or one reset before it names a protocol or sends a whole
   request, does not count (`TestIdleCloseNeedsARequest`,
   `TestUsedSessionStaysThenGoes`). What
   bounds sessions at once is the system's inbound connections (64 on a
   1 GB box), unchanged, and the relay's 48 a store; the node prints the
   first. `TestRunNodeTakesRelayed` (16 sessions through one relay to a
   real `runNode`), `TestFullStoreThroughOneRelay` (48 in pagenet,
   through the pool).
8. *M2j (3a survivor).* `TestLyingStoreSignature`: a store whose issue
   answer has one byte flipped. The device does not retry it as a refusal:
   the code ends at once (`ErrCodeRefused`), one issue asked, no token
   kept. The mutant that sends it to the retry path is killed.
9. *One operator.* Not wired. The device cannot learn the relay's
   operator from the relay; the setting stays as 3a item 8 put it, slice
   8's.
10. *Measured* on the builder's PC (i9-12900K, no race detector,
    `CONCORD_PAGENET_MEASURE=1 go test -run TestMeasureRelay
    ./internal/pagenet/`, three runs): 121 to 154 sessions a second one
    at a time through one relay to one store, 152 to 306 eight at a time;
    heap in use per open store circuit, 64 open, device, relay and store
    sides together in one process: 19 to 101 KiB over nine samples
    (34, 39, 95; 19, 44, 101; 26, 66, 99), so the relay's share is at
    most that.
11. *Fix round 3b* (review 3b). What a place in the pool costs and who
    can hold it:
    - *A store's places.* go-libp2p's default resource manager holds one
      peer to 64 streams of the relay service, and every circuit to a
      store is one stop stream of the store's, so the pool holds a store
      to 48 (`DefaultMaxPerStore`): 8 are left for its reservation and
      renewal, so circuits held never refuse it (`TestStoreHeldByMany`),
      and 8 for circuits the pool has ended while go-libp2p's relay
      finishes their copy.
    - *Shares, by box* (fix check 3b, N1). `fit` holds an address to an
      eighth of the pool (two at least, 8 at most) and a /24, /56 or /48
      to a quarter (and to its multiple of an address): on the reference
      box (pool 32) an address holds 4 and a network 8, so one network
      never holds more than a quarter of the pool on any box. The fix
      round's "seven addresses, two networks" was true from 8 GB up; on the
      reference box four addresses of one /24 or /48 held the whole pool.
    - *Displacement* (fix check 3b, N1 and N3). When the pool, a store's
      share, an address's or a network's is full, a new CONNECT is not
      simply refused. Inside a full address or network the newcomer takes
      the place of the oldest circuit of its biggest holder (by /56, then
      address), which may be its own: one neighbour behind a shared
      address or in a shared /48 cannot keep the others out on purpose.
      With only the pool or a store full it takes the oldest circuit of
      the biggest holder, by /24 or /48, then /56, then address, if it
      holds at least two fewer where the two part: a holder gives way to
      whoever holds less, never to an equal, so no place goes back and
      forth. A circuit that has carried bytes each way (a session set up)
      is taken only once it is 10 s old; a bare CONNECT, or a session not
      yet set up, at once (`TestOneNetworkCannotHoldThePool`,
      `TestFullPoolDisplaces`, `TestBareConnectHoldsNoPlace`,
      `TestDisplacementRules`, `TestDisplacePerStore`). An address may ask
      for 30 circuits a minute, taken or not, so a displaced holder does
      not win by asking again and again (`TestConnectsPerMinute`). The
      reader whose circuit is taken redials on its next request
      (`TestIdleReadSessionIsClosedAndRedials`); with the pool full that
      redial is itself a newcomer.
    - *What holding costs.* Little, and the store's idle close does not
      change that. A session the store has seen make no request for a
      minute is closed by the store, and the relay ends the circuit when
      the store does, whatever the client does with its side; only a
      stream that carries a whole, valid request resets that minute. That
      returns abandoned places; a holder can still ask for one real thing a
      minute. A circuit on which nothing is said is ended by the store's
      accept timeout (go-libp2p's, 15 s), and is taken by any newcomer that
      holds less in the meantime. What bounds a holder is its share and
      displacement, not a price.
    - *The pool's stop streams* end at the circuit's life and a minute,
      so a store that stops reading does not hold the relay's copy, its
      buffer and its stream after the pool has cut the circuit
      (`TestCutEndsStopStream`).
    - *The dispatcher* attaches a hop stream to the relay service scope and
      reserves the message's memory before it reads, as go-libp2p's relay
      does, so a silent hop stream counts where it did with no list
      (`TestSilentHopStreamsInServiceScope`); its deadline, its answer to
      a message it cannot read and its 4096-byte cap are tested
      (`TestDispatchDeadline`, `TestDispatchRefuses`, `TestDispatchReplays`,
      `FuzzDispatch`).
    - *Left as it is.* Whoever has many /48s (or many IPv4 /24s) has as
      many budgets, and as many shares: a pool full of one circuit each
      from as many networks as it has places refuses a newcomer, since no
      holder holds more than it does. The relay's daily total (10 GB)
      bounds the operator's
      bill, and its price is that whoever spends it first closes the pool
      for everybody until the UTC day turns. Honest neighbours share one
      budget: everybody behind one carrier address is one key (its share
      of circuits, 256 MiB a day), everybody in one /24 or /48 one
      network (a quarter of the pool, four addresses' bytes); a /48 may be
      thousands of phones. Displacement keeps any one of them from holding
      the share against the rest; it does not give them more. Bytes stay at
      four times an address for a /24 or /48 (a /48 at a tenth of the
      relay's day at most); at that, every circuit of the network is cut.
      A clock stepped forward days and then corrected leaves the day in
      the future (the day only goes forward): nothing is forgotten until
      then; a restart clears it. Behind any TCP proxy other
      than fly the remote address is the proxy's, which is private or
      loopback in every set-up we know of, so the pool refuses it; a proxy
      on a public address would be one key for everybody.

**4. Owning a page** (`internal/app`; the sealed table from the branch; the
Notes record).
Tests: post, edit, expire and erase round-trip; an erased post is gone from
the file; pictures are cleaned, scaled and previewed, and the store sees only
padded sizes; two devices post while apart and converge; a device shown an
old owner slot and an old door by a store does not write below its Notes
epoch; a re-pair's Notes record carries the replaced `MemberKeyID`; a wiped store is refilled at the current epoch; the daily refresh runs
with Social closed and nothing else does.

**Slice 4a as built: owning a page.** Written by the builder of slice 4a.
Where this list and the text above differ, this list is what the code does,
and why. Slice 4b adds the store key id and node id to doors and cards, the
contacts' comparisons and the warnings; none of that is here.

1. *The owner slot's head* (`internal/pages/owner.go`, a new format, so no
   slice-1 vector changes): `W_owner.pub 32 ‖ version 8 ‖ expiry 4 ‖ nonce
   24 ‖ XChaCha20-Poly1305(OwnerSealKey(O), nonce, padded body, AD = the 44
   bytes before the nonce, with the 24-byte nonce) ‖ sig 64`, signed by
   `OwnerSigner(O)` over `"concord page owner head v1" 0x00 ‖` everything
   before the signature. Sizes 4, 16, 64 or 256 KiB, nothing else. The body
   is JSON in one encoding (a re-marshal must give the same bytes):
   `{"card": rev, "c": [{"id", "p", "r", "m", "g"}], "i": [{"id", "r",
   "g"}]}`, contacts by id (base64url), pair key, revision, met, gone; items
   by post id with revision and erased. At most 1,024 contacts (twice
   `MaxContacts`, so a table never outgrows the slot while contacts leave
   and new ones come) and 2,048 items. The 256 KiB class is above a room's
   64 KiB because 3.9's "61 KiB at 512" left no room for revisions. No
   epoch: `O`, the epochs and the removed sets come from Notes only (3.9),
   so the head has nothing to carry one for. Vectors in
   `testdata/owner_vectors.json`, computed apart in Python from slice 1's
   `vectors.py`; `FuzzParseOwner`. The store's head check takes it (slice 2a
   item 6).
2. *Pictures get a preview* (**a change to slice 1's model**: `Media.Pv`,
   JSON `pv`, omitted when absent). Slice 4 asks for previews and slice 1
   had nowhere to put one. A preview is a picture of its own, sealed and
   named the same way, so a reader can fetch the small one first and a
   store sees two padded objects, not one. A preview has no preview
   (refused). With no preview the JSON is byte for byte what slice 1
   wrote, and every slice-1 test and vector is unchanged. Pictures go
   through what chat sends pictures through (`cleanImage`, then
   `sizeImage`: metadata out, at most 2,048 pixels a side, re-encoded, a
   preview of 480 for one big enough), JPEG and PNG only, and are sealed
   padded to multiples of 64 KiB (`TestPagePictures`).
3. *The owner reads its own heads in the write session*
   (`pagenet.WriteSession.GetOwn`, **a change to slice 3a item 3**, which
   gave the write session no read). 3.6 rule 2 needs the device to read its
   own doors and owner slot before it publishes, and 3.9 said it would find
   them in the table of heads. `heads` is a reader's verb, in a read
   session; asked from the write session, or from a read session at the
   moment of writing, it would tie the two. `GetOwn` takes the slot's
   signing key, so it can only name slots the device holds the key of, and
   sends one `get` (`TestWriteSessionReadsOnlyItsOwn`). The owner's side
   never opens a read session (`TestPageAppOpensNoReadSession`).
4. *The Notes record* (`page_record`, over Notes only, from the account's
   own devices only, ignored with Social off): `O`, the time the page was
   made, and per ring the epoch, the removed set, the UTC day the epoch
   started, and the `MemberKeyID` of every pair key a re-pair replaced;
   and the page's stores (at most three, as paths). Two devices that each
   made a page before hearing of the other keep the earlier one, whole; the
   other's posts go into it at its next publish. Within one page a ring's
   higher epoch wins; one epoch with two removed sets is the fork of 3.6,
   healed at `e + 1` with `pages.Merge`; replaced key ids and stores are
   united. A device that is ahead of a record it receives sends its own.
5. *Expiries.* A room's and the owner slot's head expire at
   `RoundExpiry(now + 35 days)`, on a five-minute mark (slice 3a R3). A
   door expires 36 days after the UTC day its epoch started: on a day mark,
   so on a five-minute mark, and the same on every device of the epoch.
6. *Versions.* A head is put at the version of the head read from that
   store in the same session plus one; on a slot with no head, above the
   highest door version this device put anywhere for that ring, so a reader
   who saw one store's door is not shown a lower version on another.
   `stale` on a head: read again, merge, write again, three times at most.
   The allocation's and each slot's counter is the clock in milliseconds;
   a `stale` on one of those moves this device's counter up to the store's
   number and tries once more. That number is never a head's version (2a
   item 7).
7. *Merging what another device wrote* (3.9). Posts are keyed by id; the
   owner slot carries every post's revision (unix ms) and every erase's;
   the later revision wins, an erase at or above a post's revision erases
   it, and a post the slot does not list yet counts as its own time. A post
   past its life is never merged back. Contacts: the later revision wins.
   Pictures of a post taken from another device are fetched with it, so any
   device can put them back. Erases are kept 70 days (twice the store's
   ceiling) and then forgotten.
8. *Never below the Notes epoch* (3.6 rule 1, `TestPageOldHeadsNoWriteBelowEpoch`).
   Nothing read from a store lowers or raises an epoch. A door of this page
   at a higher epoch than the record holds stops the device from writing
   that ring (`ErrPageBehind`) until Notes brings it the epoch. A door of
   the record's epoch with another removed head is a fork: no door is
   written over it (slice 6 heals). A store that shows an old door or an old
   owner slot gets heads at the record's epoch only.
9. *A re-pair* (`TestPageRepairRecordCarriesReplaced`): the new pair key
   goes into the contact table, the old key's `MemberKeyID` into both
   rings' record, both rings start a new epoch, and the record goes to
   Notes before anything is published. Every door passes the record's
   replaced ids; on `ErrReplacedKey` no door is written for that ring until
   the owner slot brings the new key. Taking the note itself is slice 7.
10. *A wiped store* (`TestPageWipedStoreRefilled`). A head this device put
    that is missing means the store lost everything; it is all put back
    (`TestPageLostSlotsPutBack`). A
    refused `slot` means the allocation is gone: the store is marked as
    needing a code (`ErrPageNeedsCode`), nothing more is sent to it, and
    `PageAddStore` with a new code opens it again and puts the whole page
    back at the record's epochs, pictures and owner slot included. `removed`
    marks the store removed; nothing is put there again.
11. *Old rooms go early.* Once the door of a ring's current epoch is on a
    store, the device drops the rooms of earlier epochs there. 6.4 said a
    store holds the previous room for its remaining days; with this it
    holds it until the new door is written.
12. *The daily refresh* (3.3, `TestPageDailyRefresh`). At a random time on
    the next UTC day: posts past their life go, a ring whose epoch started
    30 days ago starts the next, the record goes to Notes, and each store
    gets one write session: renew, read its own heads, put back whatever is
    missing, and put again every head and object last put a week or more
    ago (heads at a new version). The timer looks once a minute; it does
    nothing else, opens no read session, and with Social off returns at
    start (`TestPageOffDoesNothing`).
13. *The token* is wired but not offered: a store's token way is started
    and stepped with the A of that store passed to each step (slice 3a item
    4); nothing exported calls it until slice 4b.
14. *What a seized device holds* (this account's side of 6.4). In the
    profile's sealed page tables (Khwarizmi's `internal/store/pages.go`,
    kept as 11.2 says, less the reader's picture cache): `O` and the whole
    record, every kept post and the sealed pictures of kept posts, the
    contact table with pair keys, each store's path and what was put there
    (slot ids, object names, versions), and the id and revision of each
    erase (fix round 3, H1: every erase while the owner slot has room, not
    70 days). All of it under the profile's store key, padded,
    with no row order. What is erased, expired or replaced is gone from the
    file and its log: the log is emptied after every erase, every expiry
    and every publish (`TestPagePostEditExpireErase` checks the sealed bytes
    of every row that went). The pagenet token state is as slice 3a left it.


**Slice 4a as built, fix round.** Written by the builder of the 4a fix
round, after the blind review (`REVIEW-4a-fable.md`). Where this list and
the 4a list above differ, this list is what the code does. Items marked
**deviation** change a format or protocol of an earlier slice.

- F1. *Revisions are a hybrid clock* (review H2). `pageRev` is
  `max(now ms, self.Clock, the revision replaced) + 1` and raises
  `self.Clock`; every revision merged from a store raises it too. An erase,
  an edit, a card and a re-pair are always above what they act on, whatever
  the clocks of the devices. An erase is final: a tombstone drops the post
  whatever its revision, a tombstoned id is never taken again, one id is
  never both a post and a tombstone, and loading the table heals a device
  that already holds both (the post row goes). `pageOwnerBody` leaves a
  tombstoned id out of the items, and an error building one head no longer
  stops the deletes after it. Why: a wall clock lets a fast sibling's post
  outrank a later erase, and the device then wedged for good.
- F2. *Removed sets are always merged* (H1, replaces 4a item 4's "higher
  epoch wins"). Per ring: a higher epoch whose set already holds the merge
  is taken; a lower one whose set this device's holds is answered; one
  epoch with one set takes the earlier `Start` (L7); anything else (a fork,
  or a higher epoch missing a removal) heals at `max(e) + 1` with the
  merged set, and Notes is told. A record that adds a replaced key at an
  epoch this device has already written a door for (`self.DoorAt`) starts
  the next epoch (L7). Why: a sibling's higher epoch threw this device's
  removals away, and a removed contact read again.
- F3. *A refused read is not a lost store* (M1). **Deviation (slice 2
  protocol, slice 4a item 3):** in a write session `GetOwn` now sends a
  `get` signed by the slot's key (the `Key` and `Sig` fields that writes
  already carry). The store checks the signature and that the key's id is
  the slot, and then answers a missing object with the new writer code
  `absent` and a lookup or memory failure with the new code `busy`; a
  reader's unsigned `get` still gets the one plain refusal for both. The
  owner's own reads are paid from a budget of their own, twice
  `AllocBytes` a UTC day per allocation, in memory only, apart from the
  heads, shared and floor parts that readers spend. On the device only
  `absent` for a head this device put means the slot is gone; anything else
  keeps the head's version and writes at the next one. An object goes
  again only after a put refused as if its slot were not there (or a head
  shown absent). Why: anyone who could name a door could make the owner
  believe the store was wiped, and readers could spend the egress the
  owner needs to write.
- F4. *A revision is bound to its content* (M2). **Deviation (4a owner
  format):** each owner item may carry `"h"`, 8 bytes of a labelled digest
  of the post's content, and the body `"ch"`, the same for the card;
  neither on an erased item. A post read from a room counts at its listed
  revision only if its hash matches; otherwise it counts as older than the
  revision (`min(At ms, rev - 1)`). Two copies at one revision are decided
  by the higher hash (posts) or the higher encoding (contacts), so every
  device picks the same. A ring the session did not write lists the
  revisions it read, and when the owner slot was not read the slot is left
  as it is. Why: an old room with a new owner slot brought back text from
  before an edit.
- F5. *A device asks before it makes a page* (M3). **Deviation (4a Notes
  record):** the `page_record` frame may carry `pageAsk` or `pageNone`; the
  record has `used`. A device with no record asks Notes and waits (20 s)
  until one sibling sends the record, every sibling says it has none, or
  the wait ends with every silent sibling unlinked; otherwise
  `ErrPageAsking`. A sibling answers any record not equal to its own. A
  used page (a store or a contact) beats an unused one; only between two
  of a kind the earlier birth, then the lower `O`. The losing record is
  kept in a row (`lost`, the newest four), never overwritten. Why: one
  device with a wrong clock replaced the page every contact follows.
- F6. *Slice 7's new `O`, designed, not built* (M3). When an unlink draws
  a new `O`, the record gets `retired`: a list of `{O, at}` for the pages
  this account has left, signed into the record like the rest and kept a
  year. A record whose `O` is in this device's `retired` list never wins,
  whatever it holds; a record that retires this device's `O` wins over it
  and moves this device's posts across at the next publish. `retired` is
  only ever united, never shrunk, so an old device that comes back is told
  its page is gone rather than raising it again. The unlinked device is
  not sent the new record (slice 7 must stop `pageTellNotes` while a
  revoked device still sits in Notes, review note). Nothing of this is in
  4a.
- F7. *Counters do not show the clock* (M4). The allocation's and each
  slot's counter is `Seq + 1`, seeded once from the five-minute mark of the
  first write times 1000. A `stale` reply moves `Seq` up to the store's
  number, but never more than 2^32 above where it was. Why: a counter to
  the millisecond put back the clock offset that slice 3a R3 took out of
  expiries.
- F8. *Tombstones are pruned by their time* (L1). A tombstone's time is its
  revision; it goes 70 days after that, and one read back from the owner
  slot past its life is not learned again. A device away longer than that
  drops the kept posts the owner slot no longer lists (its own posts since
  its last sync stay). The owner body drops the oldest tombstones first to
  fit its size class.
- F9. *Old text leaves the device* (L2). After every publish only the
  sealed chunk objects of the current content stay, in the table and in
  `Chunks`; the rest are scrubbed. Chunk objects are named by what they are
  sealed from, so an unchanged chunk keeps its object and its name (L5),
  and one read from a sibling's room is adopted under the same name (L10).
- F10. *A picture the scaler refuses is refused* (L3, `ErrPagePicture`),
  and so is one over the largest side; nothing is clamped.
- F11. *Maxima fit* (L4). **Deviation (4a owner format):** at most 1,536
  owner items (was 2,048), so 1,024 contacts and 1,536 items with every
  flag and hash fit 256 KiB. A post, an edit and a merge each check the
  chunk count; past it the post is refused, or the posts just merged go
  again, oldest first. A contact past the table's maximum is refused, not
  cut by sorted id.
- F12. *What the store can tell* (L5): see 5 item 1, now stated.
- F13. *Versions* (L6): a head goes at `max(read, last put here, floor) +
  1`; a store that shows a head below one this device put there is flagged
  (`PageStoreView.Rollback`).
- F14. *A failed scrub retries* (L8): `PageScrub` arms the store's
  checkpoint retry when it cannot empty the log.
- F15. *The lane table* (L9): `page_record` is `laneOwn`.
- F16. *Idle devices do not rewrite each other* (L10). A head read in the
  session whose content is what this device would write is adopted, not
  put again; a door compares epoch, expiry, notice and both heads.
- F17. *Two locks* (L11). One lock (`pub`) is held for a whole publish; the
  table lock (`mu`) is let go around every network call, so `PagePosts`,
  `PagePicture` and `PageStores` never wait on a store. Records and asks go
  to one worker with a queue of 16, not a goroutine each. A record adds a
  store only while the page has fewer than three.

**Slice 4a as built, fix round 2.** Written by the builder of the second
4a fix round, after the blind fix check (`FIXCHECK-4a-fable.md`, N1-N8).
Where this list and the two above differ, this list is what the code does.
The decisions are the lead's; each says why.

- G1. *Each store's head at its own stored version plus one* (N1; replaces
  F13 and 4a item 6's "above the highest door version this device put
  anywhere" for a slot whose head is read). The store's rule is unchanged
  (slice 2a: a head only at the stored version plus one). A head read in
  the session goes at that version plus one; with none read (missing, or a
  refusal), at the last version this device put in that slot of that store
  plus one; only a slot this device never put a head in on that store goes
  above the highest door version it put anywhere. Versions are kept per
  store and per slot (`pageStore.Heads`). A store that shows a head below
  what this device last put there went back (a restore from a backup, or a
  store that keeps an old head on purpose): it is flagged
  (`PageStoreView.Rollback`, for the settings; a new code clears it), and
  healed in the same publish: every head at its stored version plus one,
  every object put again, and the pictures of erased posts that its old
  rooms still name deleted. Why: F13 signed `max(read, last put, floor) +
  1`, which the store must refuse wherever the two differ; a page with two
  stores, or on a restored store, then took no new contact, post or erase
  there, for good. A reader who saw a higher door version on one store may
  see a lower one on another; readers refuse a lower version of a head
  they have seen, which is what they should do with a store that went
  back. Tests: `TestPageR2TwoStoresVersionsDiffer`,
  `TestPageR2RestoredStoreHeals`.
- G2. *Nothing leaves a device on absence* (N2; replaces F8's "a device
  away longer drops the posts the owner slot no longer lists"). A post or a
  picture leaves a device only by an erase (a tombstone, from this device
  or read from an owner slot) or by its own expiry. A tombstone is
  forgotten 70 days after the erase's time (its revision); one read back
  from an owner slot past that is not learned again, and reading one does
  not renew its date (L1, by the erase's time alone). `LastSync` is gone.
  Why: the absence rule let a store that served an old owner slot make the
  owner's device destroy its own posts and pictures, and deleted a post
  that never got out. The cost, stated: a device closed for more than 70
  days that still holds a post erased meanwhile puts it back at its next
  publish; the owner erases it again. Tests:
  `TestPageR2OldOwnerSlotKeepsPosts`, `TestPageR2UnpublishedPostKept`.
- G3. *Records go quiet* (N3; replaces F5's "answers any record not equal
  to its own"). A record's lists are canonical: replaced key ids sorted
  with no duplicate; stores one path a store (the lowest), sorted, the
  first three of the union of what the device held, heard and uses. A
  device answers a record only when its merge differs from the record it
  received, so a record that adds nothing gets no answer. Why: lists in
  arrival order, and each device keeping the first three stores it had,
  made two devices answer each other for ever, a Notes frame each time.
  Tests: `TestPageR2RecordsGoQuiet` (five stores between two devices, and
  replaced keys heard in two orders: quiet within two rounds),
  `TestPageR2AnswerOnlyWhenAhead`.
- G4. *The ask waits 60 s, then the page is made* (N4; replaces F5's
  `ErrPageAsking`). A device with no record asks Notes and waits until one
  sibling sends the record, every sibling says it has none, or 60 s pass;
  then, with no record, it makes its page. A fork that follows (a silent
  sibling that had a page after all) is settled by the winner rule of F5:
  a used page wins, the losing record is kept (`lost`). Why: one silent
  sibling (Social off, an older build, a phone in a drawer) stopped the
  device from ever making its page. Tests: `TestPageAskBeforeMaking`,
  `TestPageR2SilentSiblingForkSettles`.
- G5. *No page before Notes* (N8). A device that cannot tell its siblings
  (no Notes group yet, no MLS, leaves it cannot read) makes no page:
  `ErrPageNoNotes`; once it has joined, G4's wait applies. Why: "cannot
  tell" was taken for "no siblings", so a freshly linked device made a
  page without asking. Test: `TestPageR2NoNotesNoPage`.
- G6. *Counters: a ceiling by the clock* (N5; replaces F7's 2^32). A
  `stale` reply moves a store's counter up to the store's number, but never
  past the five-minute mark of (this device's clock plus a day) times 1000,
  and never down, so never below the mark it was seeded from. Why: every
  device seeds from the mark of its own first write, so a sibling linked
  months later counts far above; the 2^32 step (49.7 days) made the old
  device fail posts and refreshes for days. A store still cannot push the
  counter past the ceiling, however often it lies. Tests:
  `TestPageR2SiblingCounterFarAbove` (linked 400 days later),
  `TestPageR2CounterCeiling`.
- G7. *Own reads inside the cap* (N7; F3's "memory only" is gone). See the
  limits table and slice 2a item 10: a twentieth of the cap, from the
  first-come half, on the disk with the day. Why: own reads were outside
  the cap (up to twice the disk a day) and a restart gave them back.
  Test: `TestOwnReadsInsideDailyCap`.
- G8. *A ceiling on merged revisions* (N6). A revision read from an owner
  slot (a post's, an erase's, a contact's, the card's), or a post's time
  in a room that the slot does not list yet, more than a day above this
  device's clock is refused: not merged, counted (`RefusedRevs` in the
  page's own row), and the hybrid clock is not raised by it. Why: one
  revision at the top of the range, from any holder of `O`, wrapped the
  next revision below zero and wedged every device that read it. A
  sibling's clock up to a day fast is still merged (F1). Tests:
  `TestPageR2RevisionCeiling` (`MaxInt64`),
  `TestPageR2MergedRevisionRaisesClock`.

**Slice 4a as built, fix round 3.** Written by the builder of the third
4a fix round, after the second blind fix check (`FIXCHECK-4a-r2-fable.md`,
residuals (a) and (b), P1-P8). Where this list and the three above
differ, this list is what the code does. The decisions are the lead's;
each says why.

- H1. *An erase is kept while the owner slot has room* (residual (a);
  replaces G2's and F8's "a tombstone is forgotten 70 days after the
  erase", and 4a item 7's "kept 70 days"). There is no age test: a
  tombstone is kept, and learned from an owner slot, however old. Each
  tombstone keeps the expiry of the post it erased (`exp`, on the device
  only). Only when the device's tombstones and posts together are more than
  `MaxOwnerItems` does it forget tombstones, oldest erase first, and only
  those whose post would have expired by now anyway; the owner slot, when
  it cannot list them all, leaves those out first, then the oldest. Why: a
  device closed for more than 70 days put the erased post back, with its
  picture, to every contact and to the device that erased it, and nothing
  told the owner; an old tablet opened after three months is normal. A
  device back after any time now reads the erase and erases. **Cost (L1
  partly back):** the owner slot (sealed under `O`) and a seized device
  keep the id and time of every erase, not 70 days of them (see item 14);
  the device's tombstones of posts with no expiry are never forgotten, so
  that list grows with the erases (an id and two times each). Left over: more
  than about 1,500 items (posts and erases) while a device is away pushes
  the oldest erases of expired posts out, and those posts are gone anyway.
  This also closes **P6**: an erase made with the date far behind is not
  past any life when it is made, so it holds. Tests:
  `TestPageR3AwayDeviceErasesOnReturn`, `TestPageR3GoneKeptWhileRoom`,
  `TestPageR3SlowClockEraseHolds`, and `TestPageFixTombstoneNeverForgotten`
  changed to match (90 days on, the tombstone is kept and listed).
- H2. *Merged revisions up to half the range* (P1; replaces G8's "more
  than a day above this device's clock"). A revision read from an owner
  slot, or a post's time in a room, above `pageRevCeiling` (2^62, about
  146 million years of milliseconds) is refused and counted, and raises no
  clock; anything below is merged, however far ahead of this device's
  clock. Why: with the one-day test, one act made while a device's date
  was more than a day ahead (refused by the store, published when the date
  was right) split the devices: the sibling refused the erase, the edit or
  the contact for as long as the date had been off, and wrote back over
  it. Half the range is all G8 was for (N6: a revision at the top wrapped
  the next below zero); a revision of 2^62 leaves room for 2^62 more.
  Tests: `TestPageR3FastClockOnceMerged` (erase, edit, a contact a week
  later, 30 days ahead), `TestPageR3RevisionCeilingEachKind` (a contact,
  the card, a post's time; one 30 days ahead merged), and
  `TestPageR2RevisionCeiling` (`MaxInt64`, N6) still passes.
- H3. *One version line across stores: the climb* (P2; amends G1). The
  device keeps, per slot, the highest version it has put on any store
  (`self.headHigh`). A head goes on a store at G1's version (read + 1, or
  last put there + 1, or for a slot with no head the floor + 1, where the
  floor now includes that highest version). When the version it went at is
  below the highest, the device puts it again at stored + 1, and again,
  until it is at or above the highest, at most `pageClimbMax` (16) extra
  puts a session in all; what is left goes on at the next session (a store
  whose head is below the highest counts as due). Rooms after a wipe climb
  too: a slot new to the store (after a wipe and a new code) starts above
  the highest. A head the store lost from a slot it keeps goes at the last
  put there + 1, since the store keeps the slot's version (slice 2a: an old
  head cannot come back), and climbs from there. "At or above", not
  "above": two stores in step stay in step with no extra put; "above"
  would make them climb each other every session. The store's rule (a head
  only at stored + 1) is unchanged. Why: G1 gave each store its own
  version line, and slice 1's reader, as written, refuses a door or a room
  below the one it saw last: after a heal, or a failover to a second store
  that missed a few door changes (6.3), the reader refused the page. Now a
  reader takes the healed or the second store at once. Tests:
  `TestPageR3ReaderTakesHealedStore`, `TestPageR3ReaderFailoverToSecondStore`
  (both with slice 1's `AssemblePage` and its `Seen`), `TestPageR3ClimbBounded`
  (about 40 versions behind: 16 extra a session, done in later sessions),
  `TestPageR3RoomAfterWipeAboveSeen` (more versions behind than one
  climb: taken at once), `TestPageR3LostHeadClimbsBack`.
- H4. *The losing page of a fork leaves its stores* (P3; amends G4 and
  F5's `lost`). When a fork settles against this device's page, each of
  its stores that held anything of the losing page keeps the losing `O`
  and its room slots (`pageStore.Lost`); at the next publish, before
  anything else, the device drops there, with the allocation's `A` it
  holds, the losing page's owner slot, picture slot, both doors and every
  room slot; a drop refused or already done counts as done, one that fails
  stays for the next publish. Why: the losing page stayed on its store
  with its posts and pictures, and an erase made after the merge never
  reached it; a contact who read it there kept reading the erased post.
  Not closed: only the device that held the losing page's store rows can
  drop it; the winning device never had its `A`. A store of the losing
  page that the losing device never comes back to keeps it until it
  expires (35 days after its last put). Test: `TestPageR3ForkLoserDropped`
  (the post, then the picture, gone from the losing page's store).
- H5. *Own reads: a floor per allocation, and held chunks not read again*
  (P4; amends G7). **Store:** each live allocation keeps a floor of the
  own part, half the part over the live allocations, the way readers keep
  one per page: an allocation's own read is refused when it would take the
  part into what the other allocations' floors still need (their floor less
  what they have used of it). One owner reading in a loop no longer spends
  every owner's part for the day; with one allocation live it may use the
  whole part. **Device:** an older chunk of a room is read only if the
  device does not already hold it: its name is its hash, and a held blob
  whose sha256 is the name is used as is. Why: one owner (or 45 at the
  default cap) could stop every owner's own reads for the day, and a long
  page read every older chunk again each session, a large share of its
  own budget. A long page (156 posts, 300,000 letters) now reads under
  100 KB of its own in a daily refresh of the sibling (limit asked: 360
  KB). Tests: `TestOwnFloorPerAllocation`, `TestOwnColumnAddedToOldStore`
  (pagestore), `TestPageR3HeldChunksNotReadAgain`,
  `TestPageR3OwnPartSpentSiblingErases` (another account's page spends
  its share on a real store; the sibling still erases). The checker's
  second P4 probe ends by forcing every own read busy through a test hook;
  no device can pass that without writing at versions it has not read,
  which G1 forbids. That step is by design.
- H6. *A seed from a date ahead is dropped* (P5; amends G6). A store's
  counter seed is kept only once a write on that store has been taken
  (`pageStore.SeqOK`). A write refused `expired` (the request's date
  outside the store's window) before any was taken on that store drops
  the seed, so the next write, with the date right, seeds again. Why: a
  first write with the date 400 days ahead seeded the counter from that
  date; the store refused it, but the seed stayed and the sibling's
  counter, seeded from the right date, was stale there until the dates
  met. Chosen over the half-range ceiling of H2 because a counter has to
  stay near the sibling's, not just below a wrap. Test:
  `TestPageR3SeedFromFastClockDropped` (400 days ahead).
- H7. *The Rollback flag clears* (P7; amends G1's "a new code clears
  it"). The flag clears with a new code (as before) and also at the end of
  a session that read every head it put on that store back at or above
  what it put, with nothing unknown and no head of its own missing, and
  that did not find the store gone back in that session. Why: only a new
  code cleared it, and on a healed store `Open` is refused (the allocation
  is open), so the flag stayed for good; the settings would show a healed
  store as rolled back for ever. `PageStoreView`'s comment says the same.
  Test: `TestPageR3RollbackFlagClears`.
- H8. *`ErrPageNoNotes` says what to do* (P8, by reading). The message now
  says "open Notes on this device, then try again": page code never makes
  Notes, so "try again shortly" was true only if Notes came by itself. The
  two cases of P8 (an unlinked device with no Notes; a rival Notes copy on
  a linked device that makes the page with no ask) need real services and
  are in the box pack. A page made from a rival copy settles as G4's fork
  does, and H4 now takes the losing page off its stores.
- H9. *Residual (b) is accepted* (FIXCHECK-4a-r2 (b)), worded as the
  checker gave it: after a rollback, a picture erased after the backup
  leaves the healed store 35 days after it was last put, so at most 35
  days after the backup; an old epoch's room brought back by the restore
  likewise (readable only by those who held that epoch's row, the same
  class as the backup itself). G1's "the pictures of erased posts that
  its old rooms still name deleted" holds for rooms the device still
  names.
- H10. *Mutants that survived round 2 are pinned:* G3b (a store's path is
  the lowest, `TestPageR3StoreTwoPathsLowest`), G3e
  (`TestPageR3RecordFromOldBuildIsCanonical`), G3f
  (`TestPageR3OwnOldRecordCanonical`), G8b-d
  (`TestPageR3RevisionCeilingEachKind`), G7a (an old store.db is given the
  own column, `TestOwnColumnAddedToOldStore`, from a fixture without it).

**Slice 4a as built, fix round 4.** Written by the builder of the fourth
4a fix round, after the third blind fix check (`FIXCHECK-4a-r3.md`, Q1-Q3
and its test gaps). Where this list and the four above differ, this list
is what the code does. The decisions are the lead's; each says why.

- I1. *Two revision lines* (Q1; amends H2). A sibling's revision is still
  merged up to `pageRevCeiling` (2^62) and refused only above it, but the
  hybrid clock follows a merged revision only up to `pageRevMerge` (2^61):
  `pageSaw` stops there. An act that replaces a revision above that line
  is still above it (at most at the ceiling, where it ties and the content
  hash picks one for every device) and lifts the clock only to the line.
  Why: one revision at the ceiling, written by a holder of `O`, raised
  every device's clock to it, so every later act of every device was above
  the ceiling and each sibling refused it: the devices split for good. Now
  the clock stays 2^61 acts below the refusal line. Cost: an act over an
  item written exactly at the ceiling ties with it, so the hash, not the
  act, decides that one item (an erase still wins: erases are final). A
  device whose clock was already pushed past the ceiling before this round
  is not pulled back. Tests: `TestPageR4CeilingEdgeHoldsDevices` (the
  checker's `TestFc3CeilingEdgeSplitsDevices` passes),
  `TestPageR4EditAboveMergeLine`.
- I2. *Each allocation's own reads are on the store's disk* (Q2; amends
  N7 and P4's floor). A new table, `ownuse` (allocation id, UTC day,
  bytes), WITHOUT ROWID and reordered with the others, holds each
  allocation's own reads of the day as a mark a step (a hundredth of the
  own part) above its use, written when the use passes the mark, and
  exactly at a clean stop, as the day's totals are. Only today's rows are
  loaded; the first write of a new day drops the rest. Why: the own total
  was on disk and each allocation's use was not, so after a restart the
  same UTC day the store kept every floor whole, and an owner who had read
  nothing was refused its own head until midnight; and the restart gave
  each owner its `ownDaily` budget back. Cost: a seized store holds, for
  the current day only, which allocations read their own slots and about
  how much (the `alloc` table already holds each allocation's last touch).
  A store that dies errs by at most a step an allocation, toward refusing
  that owner. Tests: `TestOwnUseSurvivesRestart`,
  `TestOwnUseMarksWithoutClose` (the checker's
  `TestFc3OwnFloorLostOnRestart` passes); `TestSeizedStoreHoldsOnlyListed`
  lists the new table.
- I3. *A held chunk's presence is asked* (Q3; amends H5). An older chunk
  this device holds by name is still not read. Its presence is asked with
  an own read of max one byte: the store answers its size and sends and
  charges nothing, or says absent. On absent the chunk is put again at
  this publish; the room head is left as it is. Why: with no read, a store
  that lost a chunk got it back only at the weekly put, and its readers
  could not assemble the page for up to six days. Cost: one small request
  per older chunk per session, no egress. Tests:
  `TestPageR4LostChunkPutAtNextPublish` (the checker's
  `TestFc3LostChunkWaitsForWeeklyPut` passes: 0 of 10 bad days),
  `TestPageR3HeldChunksNotReadAgain` (now counts only the bytes the store
  sends: a presence read sends none).
- I4. *A kept erase is kept at its UTC day* (the check's small extra;
  amends H1). A tombstone's revision and time are rounded down to the
  day, when made here and when learned. Why: an erase is final whatever
  its revision, so its millisecond protects nothing, and a seized device
  or a holder of `O` learned every erase time to the millisecond. Tests:
  `TestPageR4ErasedKeptToTheDay`, `TestPageR4LearnedEraseKeptToTheDay`.
- I5. *The fork drop and the Rollback flag are pinned* (the check's test
  gaps L2, L5, L6, R3-R5). A drop the store does not take now leaves the
  losing page listed and the next publish drops it
  (`TestPageR4ForkLoserDropRetried`); the owner slot and both doors are
  dropped, not only rooms and pictures
  (`TestPageR4ForkLoserOwnerAndDoorsDropped`); the flag holds through a
  session with an own head missing, one with a head not read, and one that
  read no head (`TestPageR4RollbackFlagHolds`). No code change: these
  were test gaps.

**Slice 4b as built: the store's key id and node id in every door, what a
contact compares, the warnings, the token's way offered.** Written by the
builder of slice 4b. Where this list and the text above differ (the block
"Required before the token switch is offered to people", 3.3, 3.4, 5 and
8), this list is what the code does, and why. Items marked **deviation**
change a format of an earlier slice.

1. *The notice has a format* (**deviation, slice 1**; `internal/pages/notice.go`).
   Slice 1 sealed the notice and gave it no content; 3.4 said it holds "the
   owner's current stores and reach". Version 1 is the stores: `0x01 ‖
   count 1 ‖ (node length 1 ‖ node ‖ token key id 32) × count`, the claims
   sorted by node then key id, strictly rising, at most 8, a node id of 1 to
   64 bytes (a libp2p peer id's bytes), a key id of zeros for a store that
   admitted the page by code. One list has one encoding (`EncodeNotice`,
   `ParseNotice`, `Door.Stores`), so two devices with one record seal one
   door. The door's layout, sizes, labels and nonce are unchanged. **Old
   notices:** an empty notice names no store (every door slice 4a wrote);
   any other body that does not start with version 1 is refused,
   `ErrNotice`, because slice 1 defined no content, so the only other
   notices ever built are test vectors, and reading one as stores would be
   a guess. The slice-1 door vector (notice `"stores: alpha, beta"`) still
   builds, parses and opens byte for byte; only its notice is refused as a
   store list (`TestNoticeOldVectorRefused`). New vectors in
   `testdata/vectors.py` (`notice_v1`, `door_v1_sha256`,
   `notice_v1_nonce`: one node named twice with two key ids that share their
   first 16 bytes, one with zeros), computed apart from the Go
   (`TestNoticeVectors`); `TestNoticeOneEncoding`; `FuzzParseNotice` (what
   parses re-encodes to itself) and `FuzzParseDoor` now reaches
   `Door.Stores`. Reach (rendezvous, device keys) is not in version 1;
   slice 7 adds it as version 2. Why a notice and not the `Card`: 3.4 puts
   the stores in the notice; both rings' doors carry it, and the card
   ring's door has a row for every contact, so "the door or the card" of
   the block above is the card ring's door. The `Card` JSON is what a
   person shows of themselves, and a second copy there could disagree with
   the door's and would need comparing too.
2. *Both doors name the record's stores* (`pageNotice`). Every door names
   each store of the Notes record with every token key id the record holds
   for it, or zeros. A sibling that holds the same record seals the same
   notice and writes no door over it: the door's digest and `doorSame` take
   the notice (`TestPageDoorNamesStores`). The key ids and node ids are
   only in the sealed notice: no head on the store holds either, nor half
   of either (`TestPageDoorNamesNoKeyInClear`, `TestNoticeNamesNothingInClear`).
3. *The record carries the key ids* (**deviation, 4a record**): `keys`, a
   list of `{"n": node id, "k": 32-byte key id}`, canonical (sorted by node
   then key, no duplicate, at most 8), united between devices like the
   stores (G3: a record that adds nothing gets no answer). The device whose
   token way opens the allocation puts its key id in (`pageKeyTaken`;
   **changed in the fix round, F4:** it is named at a refresh soon after
   the fetch, before the spend; and F6: keys are tied to the record's
   stores, each with its time, the newest kept). Two
   keys for one node are kept and both named: two of the account's devices
   were given different keys there, and the notice says so rather than pick
   one (`TestPageRecordKeysMerge`). A record with a key that is not a node
   id and 32 bytes, or more than 8, is refused whole
   (`TestPageRecordKeysRefused`).
4. *A contact's door* (`PageContactDoor(contact, slot, door)`; slice 5's
   reader calls it with each door it fetches). The door is parsed (its
   signature by the slot's key), refused past its expiry, opened with the
   pair key held for that contact (`ErrNoRow` otherwise), its notice read,
   and the stores it names replace what that contact's doors named. **"A
   node id must not change without the owner's signed record," decided:**
   a contact's stores change only by a door signed for that contact's door
   slot, opened with the pair key, at a version above the last taken from
   that slot. An older door, which a store can serve again, changes nothing
   (`ErrPageOldDoor`); so do an altered door, a door under another slot, a
   door with no row for the pair key, and an expired one
   (`TestPageOldDoorChangesNothing`). On the owner's side a store's node id
   is its id in the page's tables and comes only from the Notes record; the
   token is bound to that node id and the session authenticates it (3a
   item 2). **Changed in the fix round (F1, F2):** this item first said up
   to 4 door slots a contact are remembered, each with its own floor, and
   that only that contact can make a door that opens with the pair key. The
   pair key is held by the contact and by this account, so this page's own
   doors opened with it too. Now they are refused, a contact's door slots
   are bound at its first two doors, and the version floor is per contact,
   across both slots; with that, only the contact can make a door that is
   taken.
5. *The comparisons and the warnings* (`PageWarnings`, `PageWarning{Kind,
   Store, Text, Contacts}`). Over the record's keys, this device's token
   ways (`pageStore.Key`) and each contact's latest door (contacts in the
   table and not gone). Full 32-byte ids are compared, never 16 bytes. Each
   kind has one fixed text:
   - `key-mismatch`: a store of this page is named with another key id, by
     a contact's door or by another of the account's devices. "Another page
     names a different token key for one of your stores. Its operator may be
     giving each person a key of their own, and could then tell which page
     is yours. Your token for this store waits until you go on or cancel
     it." Both people are warned, each when it reads the other's door, and
     so are two keys whose ids share their first 16 bytes; the same key
     warns nobody (`TestPageKeyMismatchBothWarned`).
   - `key-split`: two contacts' doors name different key ids for a store
     this page holds no key for. "Two of your contacts were given different
     token keys for one store. Its operator may be giving each person a key
     of their own, and could then tell their pages apart."
     (`TestPageKeySplitWarned`)
   - `key-changed`: a contact's later door names another key id for a
     store than an earlier one did. "A contact's store changed its token
     key. Stores do not change keys yet, so its operator may be giving out
     keys one person at a time." Kept while the contact names that store
     (`TestPageKeyChangedWarned`). Rotation is not built (2b item 9); when
     it is, this warning needs the rotation's signed notice to tell the two
     apart.
   - `store-alone`: no contact's door names a store this page holds a token
     key for. "None of your contacts names this store. There, your page may
     hide among no other pages at all." (`TestPageStoreAloneTold`.)
     **Changed in the fix round (F3):** this item first counted a contact
     admitted there by code as naming the store. It names no key, so it no
     longer counts, and the text now says nobody can check the key.
   - `key-unknown`: the token's way holds a token whose key id it cannot
     say (a state written before 4b). "This store's token cannot be checked
     against your contacts, so it is not used. Cancel it and ask the store's
     operator for a new code." (`TestPageTokenKeyUnknownHeld`)
6. *No silent use of a token on a mismatch.* Before every step of a
   store's token way, the timer asks the way for its key id
   (`pagenet.Device.TokenKeyID`). Before the key is fetched there is
   nothing to compare (the fetch spends nothing). Once it is known, a
   `key-mismatch` holds the way: no step is taken, so neither the issue nor
   the spend, and `PageStoreView.Held` says why
   (`TestPageTokenHeldOnMismatch`). The person may go on with that key
   (`PageTokenGo`; another key later, of the way's or named by anyone,
   holds it again: fix round F9) or cancel the way
   (`PageCancelToken`). `store-alone` and `key-split` hold nothing: they
   tell. Cost, stated: a contact that lies in its own door can hold this
   device's token way on that store; the person sees the warning, the
   contact who caused it, and decides.
7. *The token path export, decided.* The block above and 4a item 13 say
   the token way is not offered until these checks land, and name no
   call. It is offered as `PageAddStore(path, code)`: a CS2 code (a store
   whose token is on) starts the token's way (`pagenet.StartToken`) and
   dials nothing; the timer takes each step when due and while nothing
   holds it, and the page goes on the store once the allocation is open
   (`TestPageTokenStepsWithoutMismatch`). A CS1 code admits by code as
   before. Not offered: a key taken from a contact (`StartToken`'s
   `contactKey`), which needs the key in the grant (3.7, slice 5).
8. *pagenet keeps the key id with the token* (**deviation, slice 3a token
   state**): the token does not carry its key's id, and the key was
   forgotten at the issue, so the state now keeps `key_id` from the issue
   to the spend. A state that holds a token and no key id is
   `ErrStateDamaged` to `TokenKeyID`, and the app holds that way
   (`TestTokenKeyIDKept`).
9. *Behind the Social switch.* `PageAddStore`, `PageContactDoor`,
   `PageWarnings`, `PageTokenGo` and `PageCancelToken` refuse with Social
   off, and the timer steps no token and dials nothing
   (`TestPageSocialOffToken`, the switch given as a getenv func).
10. *What a seized device holds, added* (item 14 above): each contact's
    stores as its last door named them (node ids and key ids), the version
    last taken from each of its door slots, and the key ids that changed;
    the record's key ids. All under the profile's store key; kept across a
    restart, and a contact marked gone is neither compared nor read
    (`TestPageClaimsKept`).
11. *Not closed.* The comparisons need contacts' doors, which slice 5
    reads; until it calls `PageContactDoor`, every token store is
    `store-alone`, which is true. A node id given to each person (3.3's
    second operator trick) is caught only as `store-alone`: nobody else
    names that node. An operator that gives every person both their own
    key and their own node id is told to each person as `store-alone`,
    never as a mismatch. Slice 8 must show these warnings before the switch
    is offered to people; until then `CONCORD_STORE_TOKEN` stays the
    operator's private switch, as the block above says.

**Slice 4b fix round: what the blind review found, and the fixes.**
Review: `REVIEW-4b.md` (0 high, 4 medium, 6 low). Where this list and items
1-11 above differ, this list is what the code does. Each item: the finding,
the decision, why, and the test.

- **F1 (M1). The rollback floor is per contact, across every slot.** A
  contact has two doors (card and page ring) with two version counters, and
  what the contact names is one list, replaced by whichever door was taken
  last. With a floor per slot, a store could serve the older door of the
  ring the reader had not read yet (a door stays good up to 36 days) and
  move the contact's stores back, which erased a `key-mismatch` or a
  `key-changed`. Now a door is taken only if its version is above the
  highest this device took for that contact from any slot; a door at or
  below it, from either slot, changes nothing (`ErrPageOldDoor`), and the
  same door again is no news. Cost: a contact's door of the lower-numbered
  ring is not taken until its version climbs past the other; both doors
  carry the same notice (item 2), so the higher one says all of it.
  `TestPageCrossSlotRollback` (the review's probe, plus the other ring's
  door at the same version).
- **F2 (M2). A door is taken as a contact's only if it is the contact's.**
  The row key has no direction and both sides hold one pair key, so this
  page's own card or page door opened as a contact's, and the contact then
  "named" this page's own stores and keys, which silenced `store-alone` and
  any `key-mismatch` from it. Now: a slot that is a door slot of this page,
  of either ring, or of a page that lost to it (`lost`), is refused
  (`ErrPageOwnDoor`). The contact record (`pageClaim.Doors`) holds the
  contact's door slots, bound at the first two doors of the contact's that
  open with the pair key (card and page ring; a slot is bound even when
  its door is not above the floor). A door that opens with the pair key
  from a third slot is a different signer: it changes nothing
  (`ErrPageDoorMoved`) and the contact is shown as `key-changed`, with an
  empty `Store` (`pageClaim.Moved`, kept). Since only the contact and this
  account hold the pair key, and this account's doors are refused, only
  the contact can make a door that is taken: the sentence in item 4 is now
  true. A contact that makes a new page (a new owner secret) shows as
  `key-changed` until slice 5 gives a way to bind its new slots.
  `TestPageOwnDoorRefused`, `TestPageDoorSignerPinned`.
- **F3 (M3). A zeros entry does not count as naming the store.** A contact
  admitted to the store by code names no key id; detecting a per-person
  key needs at least one real key id to compare with. With none, a store
  this page holds a token key for is `store-alone`, and its text says so:
  "None of your contacts names this store with its token key, so nobody can
  check yours. There, your page may hide among no other pages at all." A
  by-code contact still never holds the way (zeros are not another key).
  `TestPageStoreAloneTold`, `TestPageTokenStepsWithByCodeContact`.
- **F4 (M4). A way's key is named before the spend, not at the fetch.**
  Item 3 named the key only when the way opened the allocation (the
  spend), so two people whose ways ran at once both spent unwarned. Now,
  when this device's way first says its key id (after the fetch step, or
  before any step), the key is given a time a random 10 to 70 minutes
  later (`pageKeyNameAfter`, `pageKeyNameSpread`), the page's next refresh
  is brought to that time if it is later, and that refresh puts the key in
  the record, and so in every door it writes. Why this window: not at the
  fetch, so a door rewrite is not the token session's moment at the store;
  before the earliest spend (the issue is at least 10 minutes after the
  fetch and the spend at least an hour after the issue), so contacts whose
  ways run at the same time see each other's key before either spends, and
  each one's hold fires on a mismatch. The refresh is the ordinary refresh,
  brought forward. A way that ends before its time names nothing; the
  spend still names the key if the refresh has not. Stated cost: a store
  operator who watches both the token sessions and door rewrites sees a
  rewrite within the hour after a fetch; the doors go to every store the
  page uses, and a page does not publish to a store whose token way is
  under way. `TestPageInFlightKeysNamed`. The review's probe for M4
  publishes the door at the fetch, which this decision rules out; it still
  fails, by design.
- **F5 (L6, and store-alone and the per-person node id).** `store-alone`
  does not hold the token: holding on it would make tokens unusable for
  every early user. Instead the token's way is behind a code gate,
  `pageTokenWayOffered` (false), which slice 5 sets once this build reads
  contacts' doors: until then `PageAddStore` with a CS2 code is refused
  (`ErrPageTokenNotYet`) and no step of a way already under way is taken.
  `store-alone` stays a warning that tells, shown for as long as it holds.
  What it protects: it tells a person that nobody can check their store's
  key, so a per-person key, or a per-person node id (nobody else names that
  node), is not taken as checked. What it does not: it holds nothing, and
  a person whose store no contact names is told exactly what a person given
  their own key and node id is told. `TestPageTokenWayGate`.
- **F6 (L1). The record's keys are tied to its stores.** A key for a store
  the record does not name is dropped (`fitKeys`), so a record of keys for
  stores the page does not use cannot evict this page's key. Each key
  carries when it was named (`pageKey.At`, `"t"` in the record; two copies
  keep the later), and past 8 the newest key of each store is kept first,
  then the newest of the rest, never the lowest by sort. A record that
  names more than 8 is still refused whole on input. `TestPageRecordKeysFitted`
  (the review's probe, and an overflow).
- **F7 (L2). The notice's claims are sorted before the cut**, so the cut is
  the first 8 in the one order on every device. With F6 and at most three
  stores, it cuts only when the keys fill the notice and a store has none.
  `TestPageNoticeSortedBeforeCut`.
- **F8 (L3). Claims age.** What a contact's door named counts for 35 days
  after it was taken (`pageClaimLife`; a page writes a new door at least
  every epoch, 30 days). A contact whose doors stopped coming, or whose
  newer doors a store withholds, then names nothing: it no longer silences
  `store-alone` nor holds a way. The signer warning (F2) stays.
  `TestPageClaimsAge`.
- **F9 (L5). After `PageTokenGo`, a key named later holds again.** The
  person goes on past the keys named then (`pageStore.KeyOKWith`); a third
  key, from any contact or sibling, holds the way again, and so does a new
  way (`pageStartToken` clears the choice). `TestPageTokenGoThenNewKeyHolds`,
  `TestPageTokenNewWayHoldsAgain`.
- **F10 (L4). pagenet does not spend a token whose key id it cannot say.**
  `TokenStep` refuses a token with no 32-byte key id (`ErrStateDamaged`)
  and keeps the state for `CancelToken`: the app's hold is no longer the
  only guard. `TestTokenStepNoKeyIDRefused` (no key id, and 16 bytes).
  The key id also survives fetch, issue and spend with the device made
  again from its directory before each step, against a real store over
  loopback (`TestTokenKeyIDAcrossRestarts`).
- **F11. Tests for the review's surviving mutants:** a hold from a
  sibling's key in the record (`TestPageTokenHeldBySiblingKey`), a by-code
  contact while a way is pending (F3's test), a stale choice when a new way
  starts (F9's), a door at exactly its expiry (`TestPageDoorExpiryNow`),
  the notice parser with a claim twice and with nine well-formed claims
  (`TestNoticeOneEncoding`), and a key id of the wrong length (F10's).
- **F12. FuzzParseDoor stalled after about 2,000 runs** (also on eabad6f7).
  Cause: the fuzz target, not the parser. The target fuzzed a whole door,
  which parses only at the four `DoorSizes` (5.8 to 37 KiB). Each input
  that found new coverage was handed to Go's minimizer, which removes
  bytes; every removal moved the input off a door size, lost the coverage,
  and cost a signature, so each minimization ran its whole
  `-fuzzminimizetime` (60 s), during which the fuzzer shows 0 execs/s.
  (With `-fuzzminimizetime 50x` the same target ran at ~12,000 execs/s.)
  The target now fuzzes a patch over a real door (which door, which size,
  where, what bytes), so inputs stay small and minimize; every door of a
  listed size is still one patch away. `ParseDoor` and the door format are
  unchanged. 90 s: about 1.07 million execs, no stall.

**5. Connecting and reading.**
Tests: the pair key matches on both sides and differs with any changed frame;
a recorded handshake with the X25519 secrets revealed does not yield it; a
code redeems once; an older head is refused after a newer one; per-contact
meters hold against a hostile publisher (the branch's red-team cases).
Measured: opening a page, and a day's bytes, on a phone over a shaped link,
against section 7.

**Slice 5 as built: connecting and reading.** Written by the builder of
slice 5. App-level API and tests; no UI (slice 8).

*Connecting* (`internal/app/page_connect.go`, `internal/pages/grant.go`,
`internal/net/pagepair.go`).

1. *The exchange.* `PageCodeMake(mode)` mints a page code (Khwarizmi's CP1
   codes, kept); `PageCodeRedeem(ctx, code, camera)` dials the minting
   device (the code's peer id and addresses) on a new libp2p protocol,
   `/concord/page-pair/1.0.0`, and runs four framed JSON messages on one
   stream (each at most 24 KiB, one minute in all): (1) the scanner's KID,
   mode, challenge, ML-KEM-768 encapsulation key and X25519 key; (2) the
   issuer's challenge and proof, the ciphertext, its X25519 key and its
   grant sealed under `P`; (3) the scanner's proof and grant; (4)
   `PairAck(P)` once the issuer has added the contact. `P =
   pages.PairKey` over every value of messages 1 and 2, both peer ids,
   the ML-KEM secret, the X25519 secret and the code's secret. Messages
   decode strictly (unknown fields refused, one encoding). The protocol is
   registered only while Social is on (`TestPagePairOffNotRegistered`); no
   new listener (it rides the host's). Tests: `TestPairKeyMatchesAndBindsEveryFrame`,
   `TestPairRecordedX25519Revealed`, `TestPairRefusesBadKeys`,
   `TestPagePairKeyBothSides`, `TestPagePairStream`.
2. *A code redeems once.* The issuer spends the code when the scanner's
   proof checks, whatever follows; a code in an exchange is not given to a
   second scanner (`ErrPairBusy`); past its life it is refused by the
   issuer's clock. Codes live in memory only (at most 8; a restart forgets
   them). `TestPageCodeRedeemsOnce`.
3. *Who.* Each grant carries its sender's credential (the bare account key
   or a device certificate); it must belong to the device at the other
   end of the stream (`credentialBoundToPeer`), else `ErrPairCred`. The
   contact's id is SHA-256 of its account key. One's own code is refused.
   "Met" holds only for a meet code, and on the scanner's side only when
   read by camera (§10 item 18). `TestPageConnectRefusesOthersCred`,
   `TestPageConnectMet`.
4. *The grant* (a new format; no slice-1 format changes): JSON, padded to
   8 KiB, sealed under a key from `P` and the sender's role. It holds the
   credential, both door slots, the pictures' slot, at most 3 stores (the
   record's paths), the token keys the sender's ways hold for them (each a
   store's node id and its blind-RSA key, at most 1 KiB), and the reach (at
   most 8 rendezvous nodes; no PQ advert yet: slice 7). `TestGrantSealOpen`,
   `FuzzOpenGrant`.
5. *contactKey.* `pageStartToken` hands a contact's copy of the store's
   key (from any live contact's grant) to `pagenet.StartToken`; a key whose
   id is not the code's is dropped (`ErrWrongKey`) and the way fetches its
   own. `pagenet.Device.TokenKey` gives the key a way took, for one's own
   grant. `TestPageTokenContactKey`, `TestTokenKeyForTheGrant`.
6. *Connecting again is a re-pair* (N3). A contact already in the table
   that connects by code again gets the new pair key and grant
   (`pageRepairWith`); the claim is made anew (its bound slots, `Moved`
   and `Seen` go; the keys it named, their ages and the meter stay), and the
   read cache forgets it. `TestPageConnectAgainRebinds`, `TestPageRepairRebinds`.
7. *Slots bound from the grant* (N4). A contact connected by code is bound
   to the slots its grant gave from the start; a door from any other slot
   (a stale page made with the same pair key) is `ErrPageDoorMoved`.
   `TestPageGrantBindsSlots`.

*Reading* (`internal/app/page_read.go`).

8. *Only from the screen.* `PageScreenOpen`/`PageScreenClose` are the
   screen's calls; `PageContactPage(ctx, contact, ring)` and
   `PageContactPicture` refuse while it is shut (`ErrPageScreenShut`).
   Read sessions (`pagenet.SocialScreenOpened`, throwaway identity) are
   opened lazily by the first read of a store while the screen is open, one
   per store, and closed with the screen. No timer, refresh or publish opens
   one, and no other app file names one. `TestPageReadOnlyFromScreen`.
9. *The highest across stores.* (As first built: every store's door and
   room head on every read. The fix round replaced it with one store per
   read and a daily compare: see "Slice 5 fix round", M4 and L1.) Every
   door read goes to `PageContactDoor` (so 4b's comparisons run on real
   reads), with the page last taken as `Last`: an older room is
   `pages.ErrStale`. A failing store is passed over for the next. `Seen`
   is kept per ring in the claim. `TestPageReadHighestAcrossStores`,
   `TestPageReadDoorsCompared`, `TestPageReadPicture`.
10. *Through one's own relay.* A store a contact names through the
    contact's relay is read through each of this device's own rendezvous
    relays in turn (the store's id kept): a device never dials a relay a
    path names (§5). `TestPageReadThroughOwnRelay`.
11. *The meter.* Every byte fetched for a contact counts against that
    contact's day, 64 MiB (`pageReadDaily`); each get asks the store for
    at most what is left, and a store sends nothing above the max asked,
    so a hostile publisher costs at most its day (as first built a body
    refused by its hash was not counted: fix round, H1). Past it, no get is made
    (`ErrPageMeter`) until the next day; other contacts read as before. The
    meter is kept in the claim. `TestPageReadMeterHoldsAgainstHostilePublisher`.
12. *The cache* is the last page read per contact and ring, in memory only
    (`PageContactCached`).

*The conditions before the token's way, and the gate.*
Every condition below is built and tested. The gate is **false** all the same:
the token's own review found more (below, "Before the token's way is
offered"). Tests open it with `pageRuntime.tokenWayOpen`.

13. **N1.** A claim keeps a union of the non-zero keys its doors named,
    each with its own age (`pageKey.At`, the last door that named it): a
    door served by any store, older or newer, cannot take a key out within
    its 35 days. `TestPageCrossStoreRollbackKeepsKey`, `TestPageClaimKeyAgesAlone`.
    One contact naming two keys for one store is `key-changed`, not
    `key-split` (a split is between contacts).
14. **N2, the choice.** A CS2 code is refused while the page has no other
    store that holds it now (`ErrPageTokenAlone`), and a way's step is held
    (`key-unnamed`, told) until a publish has put a door naming the way's
    key on another store (`pageStore.KeyShown`; since the fix round, L7,
    only once that door is read back from the store and names the key). While held, the refresh
    comes within the hour (`pageUnnamedRetry`). `TestPageTokenAloneRefused`,
    `TestPageTokenWaitsForDoor`.
15. **N5.** In `pageDue` the refresh (which names due keys and publishes)
    comes before the token steps; a step whose naming is due and not done
    is held. The naming window (10 to 70 min after the fetch) ends before
    the earliest spend (`IssueGap + SpendFloor`), tied by a test.
    `TestPageSpendAfterNameAfterSleep`, `TestPageNameWindowBeforeSpend`.
16. **L2, the rest.** The notice takes each store's newest key (or zeros)
    first, then the newest of the rest, cut to 8, then sorted.
    `TestPageNoticeFairCut`.
17. **The fix check's survivors**: m07 `TestPageClaimLifeBoundary`, m15
    `TestPageFitKeysKeepsEachStore`, m16 `TestPageCanonKeysKeepsLaterAt`,
    m19 `TestPageStartTokenClearsStale`, m24 `TestPageNamedAtExactlyKeyAt`,
    m26 `TestPageSecondWayBroughtAfterRefresh`, m29
    `TestPageEndedWayNamesNothing`. pageDue's re-bring of the refresh now
    runs once, after the steps (the one after the refresh was redundant
    with it, which is why m26 survived).
18. **N6.** `FuzzParseRoom` fuzzes a patch over a real room, as
    `FuzzParseDoor` does. No parser or format change.

*Deviations, with the why.*

- D1. *The grant is kept on the device that connected, not in the owner
  slot.* The owner slot's class has no room for one 8 KiB grant per
  contact. Until slice 7 carries grants to siblings over Notes, only the
  connecting device reads that contact's page; a sibling's read is
  `ErrPageNoGrant`, and so is a contact added before this build ("connect
  again by code").
- D2. *Codes and the read cache are in memory only.* A restart forgets
  codes not yet redeemed and pages read; nothing secret about a code is
  written down.
- D3. *The scanner adds the contact only after the issuer's ack*, so a
  failed exchange leaves the issuer with a contact the scanner lacks; the
  next connect by code is a re-pair and mends it.
- D4. *No PQ advert in the reach yet* (slice 7, with the direct path).
- D5. *Held-chunk batching is not built.* The check is one `has` round
  trip per held chunk per publish; batching needs a store verb for many
  names, a store protocol change, so it is left for a store round.
- D6. *Each read fetches every store's room head* (one metered get each,
  at most 3) before choosing, so equal doors do not hide a newer room.
  **Withdrawn in the fix round (M4):** one store per read.
- D7. *Residual of N2*: a store whose code leaves under ~20 min may see
  its spend before the key's naming time; the hold covers the key being
  in no door, not its age. **Closed in the fix round (L7):** the spend
  waits for the key in a door read back from another store.
- D8. *4a leftovers stay open.* H4 (the winning device cannot drop the
  losing page: only a holder of the loser's `A` can, and carrying `A` in
  the Notes record is a record format change) and H1 (erases of endless
  posts past the owner slot's 1,536 items live only on devices). Slice 5's
  design gives no clean way to either; slice 7 (Notes) is where `A` can
  travel.
- D9. *Not measured*: opening a page and a day's bytes on a phone over a
  shaped link (§7). It needs a phone; it is in NEEDS-5.

*Who learns what during a read* (against §5; rewritten in the fix
round). **Per read**, one store learns it: the contact's store of the day
(drawn at random among the contact's stores not benched, kept until the
UTC day turns), from a read session under a throwaway identity, sees which
slots were read (the contact's door, room, older chunks, pictures), when,
and their sizes. A second store learns of a read only when the first failed
for it. **Per day**, each other store of the contact sees at most one get
of the contact's door (the daily compare), over a session of its own, at a
random time within five minutes of the day's first read or at the screen's
close (see "Slice 5 fix round 2"). Over a screen visit a store sees the
part of the reader's follow set whose store of the day it is. The **relay** learns
that this device opened a circuit to that store, when and how many bytes
(§5, unchanged): one circuit per read, plus one short one a day per other
store; only this device's own relays are used. The **contact** learns
nothing from a read. **At connect** the contact learns this device's peer
id and credential, the grant (door slots, pictures' slot, stores, token
keys, reach) and whether the code was met in person; the relay carrying
the code's circuit sees the two peer ids pair (§5, "Connecting").

*Slice 5 fix round (review 5), the decisions and the why.*

- **H1. Charge what was read.** `pagestore.Client.Get` now says how much
  body crossed the wire for a get it refuses: a `*pagestore.ReadError`
  with `N` (0 for a refusal, the whole body for an object whose hash is
  not its name, which is now `pagestore.ErrMismatch`, not `ErrRefused`).
  `pageGet` charges a reply its length, an `ErrTooBig` nothing (refused
  from the header, no body sent), a `ReadError` its `N`, and any other
  error all it asked (`min(max, left)`), since the bytes it cost cannot be
  known. Why: the meter counted `len(nil)` for a body read and refused,
  so a lying store was never metered. `TestRV5MeterCountsRefusedBodies`
  and `TestRV5ClientReportsRefusedBody` (the review's probes),
  `TestPageReadMeterCountsRefusedBody`, `TestPageGetCharges`,
  `TestClientChecksHash`.
- **M2. Ask for the kind's size; bench a store that lies.** A door get
  asks at most the largest door size (`maxDoorHead`, about 37 KiB), a
  room head or older chunk the largest room size (64 KiB), a picture 5
  MiB. A store whose reply this device refuses (a hash mismatch, a reply
  larger than its kind can be, a door or room that does not parse or
  open) is benched for that contact until the UTC day turns, and the
  contact's other stores are read. Why: one store's junk spent the
  contact's whole day, so its honest stores went unread too.
  the review's `TestRV5OneStoreBurnsContactsDay`, `TestPageReadJunkStoreDoesNotBurnDay`,
  `TestPageReadHighestAcrossStores`.
  The bench is in memory: a restart lets a benched store be asked again,
  bounded by the meter, which is kept.
- **M3. Revoked credentials are refused.** `pageGrantAccount` refuses a
  grant whose credential is a device certificate revoked by anything this
  device has seen (`leafRevoked`), on both sides: the issuer on the
  scanner's grant, the scanner on the issuer's (`ErrPairCred`). Why: §3.8
  takes a re-pair only from a device not revoked, and slice 5 made
  connecting again a re-pair. The review's `TestRV5RevokedDeviceRepairs`,
  `TestPageConnectRefusesRevoked`. Not built: showing a re-pair to the
  person (slice 8's screen).
- **M4. One store per read.** As in "Who learns what during a read"
  above. A read tries the store of the day, then the others not benched
  in a random order, only on failure; a read that a second store served
  makes it the store of the day. 4b's cross-store compares still need the
  other stores' doors: once a day per contact, at a random time within
  five minutes of a read while the screen stays open
  (`pageCompareSpread`), the ring's door is fetched from each other store
  not benched and handed to `PageContactDoor` (`pageCompare`); nothing is
  assembled; a screen closed first leaves it for the next visit. Never
  every read. What it costs: a store of the day that serves the newest
  door with an older room (it withholds a post) is shown until it fails or
  the day turns, which is no worse than that store withholding alone.
  `TestPageReadOneStorePerRead`, `TestPageReadDailyCompareCatchesMismatch`,
  the review's `TestRV5ReadTouchesOneStore`.
- **L1. Failover keeps the newest door this read verified.** A door that
  parses under the contact's door key and that `PageContactDoor` takes (or
  that has no row for this device) raises the read's floor; a store tried
  after it is not shown below it (`pages.ErrStale`), and a shut-out door
  seen now shows nothing older. `TestPageReadFailoverKeepsVerifiedFloor`
  (the review's probe with the store of the day set; the probe as written
  depends on which store is drawn: with the older store drawn, the read
  verifies no newer door and shows the older page, which is M4's
  withholding case, not L1).
- **L2. The page-pair leak.** The handler is registered only while the
  switch is on and this device holds a live code (`pagePairSync`): at
  `PageCodeMake`, and removed when the last code is redeemed or passes its
  life (a timer at the next code's end). With no live code identify names
  no Social protocol and a stream for it gets libp2p's stock "protocol not
  supported"; the scanner then says the code is no longer open
  (`ErrPairNoCode`). An unknown KID while a code lives still answers
  `unknown`: stated in §5. `TestPagePairListensOnlyWithLiveCode`,
  `TestPagePairUnhandled` (internal/net), `TestPagePairOffNotRegistered`.
- **L3. The union is capped** at 16 keys a contact (`maxClaimKeys`): all
  the latest door's (a notice names at most 8) and as many again from
  earlier doors, newest first, at most 2 a store. One other key for a
  store is enough for a mismatch and two for a change, so no warning an
  honest contact can give is lost, and a contact naming 8 new keys in
  every door cannot grow its claim or `pageWarnings`. `TestPageClaimKeysCapped`.
- **L4. A refused door is not shown.** A door `PageContactDoor` refuses,
  other than `ErrPageOldDoor` (a door of the other ring may be older than
  one taken and still this ring's newest), is skipped; a grant naming this
  page's own door slots or pictures' slot is refused at connect
  (`ErrPairOwnSlots`). `TestPageReadSkipsRefusedDoor`,
  `TestPageConnectRefusesOwnSlots`.
- **L5. Reads follow the notice.** A contact's stores are those its latest
  door taken names (by the grant's path for a store the grant names, else
  through the grant's relay, falling to this device's own); before any
  door, the grant's. `TestPageReadFollowsNotice`. Relocation itself
  (mailbox, every store dead) stays slice 7.
- **L6.** `TestPageNoticeSortedBeforeCut` asserts the fair cut, and is the
  same for six orders of the record's stores. Passes 20 of 20.
- **L7. The spend waits until the key is shown.** No spend until a door
  read back from another store names the way's key: after a publish to a
  store not under a token's way, the card door is read back (an owner
  read) and its notice opened, and only a key it names is `KeyShown`. The
  hold is on the spend alone (`TokenSpendNext`, new in pagenet): the fetch
  and the issue run as before, so the door's rewrite is still not the
  token session's moment (4b M4). A spend that comes before the naming
  time (a contact's key skips the fetch, so the issue is at once) brings
  the naming to now. This closes D7. `TestPageSpendWaitsForKeyShown`.
- **L8. Parallel reads reserve.** `pageGet` takes what a get may cost
  from the meter before it, and gives back what it did not cost after.
  `TestPageGetReservesMeter`. A re-pair or a removal keeps the meter in
  memory (`pageReadForget` drops the pages shown, the store of the day and
  the bench, not the meter): a get in flight charges the meter it
  reserved from, and a meter taken again from the claim would lose that.
  `TestPageForgetKeepsMeterInFlight`.
- **L9.** "Connecting" in §5 states what the connect step shows a relay.
- **Mutant gaps** (review 5): m03 `TestPageSeenKeepsNewer`; m04 and m10
  `TestPageRepairForgetsAndKeepsMeter` (a re-pair drops the pages shown
  and keeps the meter, in the claim and in memory); m05
  `TestPageReadDropsDeadSession`; m12 `TestPageClaimLegacyKeyAgesWithClaim`;
  m15 `TestPageContactTokenKeySkipsGone`.

*Slice 5 fix round 2 (fix check 5), the decisions and the why.*

- **M-1. A short visit does not lose the compare.** At `PageScreenClose`
  a daily compare set and not yet run runs before the screen shuts and
  its sessions close; it is marked as fired, so its timer firing later
  runs nothing. Why: with one store a read, the cross-store check (N1)
  that the token gate rests on ran only from the compare, and a visit
  shorter than its 0 to 5 minute delay dropped it; on 68f702cf the read
  itself caught it. What it costs: the other stores learn the time of the
  close instead of a random time near a read (§5 says so). The close may
  take up to a minute (one get per other store, each over its own
  circuit). `TestPageCompareRunsAtClose`, the check's
  `TestFC5CompareLostOnShortVisit`.
- **M-2. The compare has its own session.** Each compare get opens a read
  session to its store (`pageReadOpen`), under its own throwaway identity,
  and closes it after that one get. It never rides the screen's read
  session. Why: on the shared session a store that is one contact's store
  of the day linked that read to every other contact whose compare it
  served, so over a day every store saw the whole part of the follow set
  it hosts, which §5 said it did not. §5 is rewritten to what is built.
  `TestPageCompareOwnSession`, the check's `TestFC5CompareSharesReadSession`.
- **M-3. The day's choice is kept across a restart.** The store of the
  day (`Sticky`, `StickyDay`) and the day the compare ran (`CmpDay`) are
  in the contact's claim, written by `pageMeterSave` with the meter, and
  read back when the read state has none. The bench stays in memory, as
  documented in the fix round. A re-pair starts a new claim and drops
  both, as it drops them in memory. Why: phones restart apps often, and
  each restart drew another store and re-armed the compare, so "kept until
  the UTC day turns" and "one get a day" did not hold.
  `TestPageStickyKeptAcrossRestart`, the check's `TestFC5StickyLostOnRestart`.
- **L-a. No partial get.** A get asks its kind's size or is not made: with
  less than that left of the contact's day, `ErrPageMeter` and no get. A
  reply refused from its header (`ErrTooBig`) is charged all it asked, and
  the store is benched. Why: a store may push up to a stream window of
  body before the reset (112 KiB against a 64 KiB ask, the check's
  `TestFC5TooBigInFlight`), and at the meter's end a too-big store was
  asked again on every read, uncharged and never benched. Under one kind's
  size of a day may go unused. The wire window itself is the transport's,
  so `TestFC5TooBigInFlight` still shows the bytes; they are now charged
  the ask and come at most once a store a day. `TestPageGetNoPartial`,
  `TestPageGetCharges`, `TestPageGetReservesMeter`, the check's
  `TestFC5TooBigAtMeterEnd`.
- **L-b. The floor outlives the read.** A read starts its floor at the
  door version taken for the ring's slot (the claim's `Doors`), as well as
  the ring's `Seen`: a door below it is `ErrStale`. Why: after a read
  refused below the newest door it verified, the next read showed the
  older store's page (against §6.2). `TestPageReadFloorFromTakenDoor`, the
  check's `TestFC5FloorForgottenNextRead`; `TestPageReadStaleBeforeRoom`
  (a door of the floor's version from an older epoch is refused before its
  room is asked).
- **L-c. A get that never left costs nothing.** `pagestore.Client.Get`
  returns a `ReadError` with `N` 0 when it fails before its request is
  written (no stream, the protocol refused, the header not taken). A
  failure after the request still says nothing, so it is charged the ask.
  Why: a picture whose stream could not even open cost 5 MiB of the day.
  `TestClientGetUnsentCountsZero`.
- **L-d. Switching Social off takes page-pair down.** `pagePairServe`'s
  switch-off branch calls `pagePairSync`, so the handler goes at the next
  exchange, not at the code's end. In production the switch is fixed for
  the life of the process. `TestPagePairOffUnregisters`.
- **L-e. Mutant gaps.** f07, f16, f17, f18 `TestPageReadBenchesBadReply`;
  f09 `TestPageBenchedNotKeptAsStore` (with M-3 a benched store kept as
  the store of the day would be the first store asked after a restart);
  f14 `TestPageReadStaleBeforeRoom`; f22 `TestPageCompareRunsAtClose`;
  f24, f25 `TestPageRepairDropsStoreAndBench`; f28, f29
  `TestPageClaimKeysCapOldPerStore`; f32 `TestPageGetRefundSameDay`.
  This round's own: a compare that refuses a door benches its store
  (`TestPageCompareBenchesBadReply`); a claim's store of another day is
  not taken after a restart (`TestPageStickyKeptAcrossRestart`).
- **A close ends only its own visit.** The compares at a close may take up
  to a minute, and a person can open Social again before that. The visit's
  read sessions end at once, the compares run, and the screen is shut only
  if it was not opened again; a second close of the same visit leaves the
  first to finish. `TestPageCloseLeavesReopenedScreen`.
- **A compare that reached no other store has not run.** Nor has one whose
  minute ran out. With the day now kept in the claim, counting it would
  leave the whole day without the check the token spend rests on. The next
  visit runs it again, so a store can see more than one door get a day when
  another was out of reach. `TestPageCompareReachedNoneRunsAgain`.
- **What a close still shows.** A visit shorter than five minutes runs all
  its compares together at the close. Each is its own session, but a store
  that serves several of the reader's contacts sees their door gets seconds
  apart, through one relay, and can guess they are one reader. Spreading
  them would need the device to work after the screen is shut, which it
  does not do.

**6. Epochs.**
Tests: after a shut-out the removed contact's keys open nothing sealed later,
at the store or from a recording; every remaining reader follows with one
request; the 30-day epoch runs with no removal; two devices racing one epoch
on two stores leave identical bytes; two devices with different removed sets
produce a fork that a reader detects and that heals by highest counter; a
contact let back in reads from that epoch and not the ones between; the stale
device case behaves exactly as 3.6 says, the removing device names the
unconfirmed one, and the stale one warns under the 14-day rule; every door a
device writes passes the replaced key ids it holds from Notes, and on
`ErrReplacedKey` it writes nothing until its contact table has the new key.

**7. Notes and the direct path.**
Tests: an owner who moves stores is followed through the notice in a
surviving door, with no mailbox deposit made; with every store dead the same
news goes by mailbox, no faster than the trickle; a contact's unlinked
device, keeping its files, opens nothing after the next epoch, including
from a door written by an owner device that got the new epoch from Notes
before the new pair key from the owner slot (that device writes no door
until it has the key: `TestRepairStaleTableWritesNoDoor`, end to end over
two owner devices); a re-pair key already in the table is refused; a re-pair from
the revoked device is refused; after the owner unlinks a device, that device
opens nothing a contact has read its note for; with every store unreachable,
a reader fetches a page from the owner's device, dialling under a throwaway
key; a removed contact and a stranger get the same silence there; and no
timer dials a rendezvous relay (his test, kept).

**8. The surface.** Core commands on the bridge, the same for desktop and
Android; the screens over them, with before and after shots. Tests: bots are
denied every page method; app lock denies by default; the shells hold no
page logic.

**Before the token's way is offered.** `pageTokenWayOffered` is false: a CS2
code is refused and no way is stepped. The review of the RFC 9474 code found
the signature scheme right (the RSABSSA-SHA384-PSS-Randomized variant, all four
vectors of the RFC's appendix, one signature a code, no double spend) and these
faults around it. Each is closed, or put before the person, before the gate
opens.

1. *The counter tells when the code was typed.* `pageTokenStep` draws the
   allocation's counter at the first step, seeded from that minute, and the
   token's `open` carries it days later. The store can match it with the time
   of the code's `issue`. No counter may be drawn before the spend.
2. *A clock more than five minutes off at `issue` strands the way:* the app
   takes it for ended, the code stays in pagenet's file, and it cannot be added
   again or cancelled.
3. *A second device writes to the store under A before the spend,* since the
   record names the store and not that a token is on its way.
4. *A contact's grant that names another key than the code's* is passed over
   without a word. It is the best sign there is of a key made for one person.
5. *The compare finds a per-person key only where the proof is already here.*
   The first person on a store, and one given a node id of their own, are told
   `store-alone` and not held.
6. *Slot ids are the same on every store.* Two stores that compare, or an
   operator who is a contact, can tell whose allocation it is with no help
   from the token. That is the design of the slots; the person must be told
   before they use a token.
7. Small: a held way's code outlives its deadline on the device; a contact's
   malformed key ends the way instead of being passed over; pagenet's token
   file is not sealed; steps overdue after a sleep run in one burst; one client
   can use up the relayed key budget.

**Later, each through the gate on its own:** lists; hiding a shut-out;
offline code redemption; guild use of the store.

**Slice 6 as built: shutting out and letting back** (`internal/app/page_shut.go`,
the bridge's `social_shut.go`, three screen parts). No format, store protocol,
relay or gate change.

1. *The act.* `PageShutOut` and `PageLetBack` raise the contact's counter and
   the epoch in both rings (6.1 named the page ring only). The act and "a
   publish is due now" are one write to this device's file, made before
   anything is sent. The record then goes to Notes and the page is published;
   what did not land is retried by the ordinary refresh, within the hour.
2. *Landed.* A device remembers, per store, the removed head of the door last
   served and, per act, the heads made with the act in force. A store has the
   change when both rings' doors it serves are among them, read back after the
   put. "Shut out" is not shown until every store that could serve an older
   door has it: all but one that removed the page, one the page was never on
   for want of a token, and one that has needed a code for longer than a door
   lasts.
3. *Not heard.* The act lists the account's other devices; each leaves the
   list when a record from it holds the act. The screen names the rest.
4. *Undone.* A merge that reverses an act made on this device raises a warning
   until the person acts again or keeps the result. It is read from the record
   (`pages.Flipped`'s cases), so it survives a restart. Of two pages made
   apart, the winner takes the loser's shut-outs as soon as it has the loser's
   record, whether or not that device ever takes the winner over. Counters of
   two pages say nothing about which act was the later: someone the loser held
   out and the winner lets in is shown as undone, once.
5. *Stale device* (3.6, "The case that remains"). With other devices, no
   record from one for 14 days, and no store showing its own door at this
   device's epoch or later, a post, an edit or a new card is held
   (`social-unheard`) and goes only with an explicit yes. Every store that
   answers is read, not the first: one that missed the act still serves this
   device's own door. A door of this epoch with another removed set, on any
   store, is a fork and not hearing. The device writes it down: its own next
   epoch goes over that door at the store, and it must still ask then. The
   note goes when a record with that removed set arrives, or with the person's
   yes. A post already queued still goes out on its retry.
   *Read before write, on every store.* An account with other devices and more
   than one store reads its doors on all of them before it writes the first.
   What any of them shows, a later epoch or a fork, holds the ring back on
   all: no room and no door. So a device that has not heard gives a new post to
   a shut-out contact only if no store it can reach has the act.
6. *Fork.* The reader's read path returns `ErrFork` before the pre-read door
   check can raise its floor to either branch, keeps the last good page, says
   "forked", and follows the heal at `e + 1`.
7. *A shut-out contact* is not read, their key claims hold no token spend,
   and a new code does not let them back. A let-back contact reads what is on
   the page from the new epoch, posts made while they were out included; the
   screen says so before the act.
8. *A full removed set* cannot take another entry and would fail open, so the
   contact is disconnected instead and their pair key refused. The set stays as
   it was, so the epoch moves on by 64 and not by one: a device that has not
   heard and starts the next epoch by its own clock does not come to the same
   secret. Another device has confirmed the act when its record refuses the key.
   It takes 1024 people connected and shut out by hand to get here; a contact
   cannot add an entry.

---

## 11. What exists, and what Khwarizmi built

### 11.1 Concord primitives used

| Primitive | Where | Use here |
|---|---|---|
| Node design: separate process, sealed objects, operator limits | `docs/GUILD-NODES.md` §1.1, §1.5, §6.5 | The store |
| Circuit relay at the rendezvous | `cmd/rendezvous`, DESIGN §5.3 | The hop between a device and a store |
| Mailbox, hybrid envelope | `internal/mailbox`, `internal/mbxseal` | The seal for notes; the carrier when no store is alive |
| Hybrid combiner | `internal/hybrid` | The pair key |
| Sealed, content-addressed blobs | `internal/app/attach.go` | Pictures |
| Picture cleaning, scaling, previews, bounded decode | `internal/imgmeta`, `internal/imgscale` | Unchanged |
| Sealed store, `secure_delete` | `internal/store` | The local page table |
| Device certificates and revocations | `internal/identity`, `unlink.go` | Re-pair |
| Notes self-group | `internal/app/dm.go` | `O`, epochs, removed sets |
| The TURN daily budget | `cmd/rendezvous/turn.go` | The model for the egress cap |

There is no page engine on `main`. "Page values" is the web page's own
settings; the archive's pages (`chronicle.go`) are the closer relative.

### 11.2 Khwarizmi's branch, judged

**Kept:** the code as the only way in, single use, with "met"; the page as
state; the sealed table and erasure that leaves the file; random ids; padded
frames; and from the reviews, refusal from the header, counting before
reading, a whole-reply deadline, one transaction per applied reply, one
decode per picture, no timer dialling a rendezvous relay, and meters on what
a contact can make a device fetch. His device-to-device path is the floor of
3.10, serving sealed objects instead of computed views. His red-team cases
become regression tests wherever the attack still exists.

**Not kept:** the owner's devices serving every view as the only path (each
picture once per contact, nothing while offline); the retry timer; a page
contact counting as a known contact everywhere (revocations now travel as
sealed notes, so the reason is gone and the presence fan-out is not wanted);
the reply lane; and a second picture cleaner beside the one `main` has.

**From his boards study:** the fetch from a throwaway identity is adopted
(3.5). The relay rule is adopted in a narrower form (3.5). The public door
that hands strangers' streams to a local program is not: a store serves
sealed bytes itself and hands nothing on.
- Social build: cross-check the Go RFC 9474 impl against Kismet's RSABSSA test vectors (ZahakJ/kismet packages/kernel/test/rsabssa.test.ts); vectors and design only, no code.
