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
| `slot(A.pub, W.pub)` | `A` | at most 12 slots in an allocation |
| `put(W.pub, name, …)` | `W` | the slot is in a live allocation; for `head`, version is the stored one plus one and the epoch does not fall; quota; the hash is not blocked |
| `del(W.pub, name, …)`, `drop(W.pub, …)` | `W` | as above |
| `get(slot, name)` | nobody | the egress account; answers with the size first |
| `heads(since)` | nobody | `since` is one of six fixed spans; one a minute per session, from its own tenth of the cap |

**Admission.** A token is a blind signature by the store's operator over a
random value and a period (RFC 9474; one period is 35 days). The operator
hands a person a code. The device asks for the token through the relay, under
a throwaway identity used for nothing else, and presents the code. It spends
the token under a different throwaway identity after a random delay of up to
two days; until then the page is served device to device. The operator
knows which code it honoured, so which person, and not that person's address.
It cannot tell by cryptography which allocation that person opened. On a
store of N pages that hides one among N, and section 5 says how little that is
when N is small.

Until the token scheme has had its review, a private build admits by the code
alone: the store then knows which person opened which allocation.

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
| Egress | `CONCORD_STORE_DAILY_GB`, default 30, no unlimited setting | a tenth is for `heads`; of the rest, half is divided equally into a floor per live allocation and half is first come. The default is three times the load of 1,000 users in section 7 |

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

**A door head** (5.7, 10.3, 19.5 or 38 KiB for 64, 128, 256 or 512 rows, with its notice):

    W.pub 32 ‖ epoch 4 ‖ SHA-256(T)[:16] ‖ version 8 ‖ expiry 4 ‖
    rows ‖ sig 64
    row  = tag 8 ‖ AEAD(k, S ‖ room slot)            8 + 48 + 16 = 72 bytes
    tag  = HKDF(P, "row"  ‖ door ‖ e ‖ SHA-256(T))[:8]
    k    = HKDF(P, "wrap" ‖ door ‖ e ‖ SHA-256(T))

Rows are sorted by tag and filled to the class with filler rows derived
from `O`, the ring, `e` and `T`, which look random to everyone else. A row is
the one exception to the random nonce: its nonce is fixed at zero, which is
sound because each `k` seals exactly one plaintext, `S` and the room slot
being functions of the same inputs as `k` (3.6). Slice 1 has a test that no
`k` is ever used for a second plaintext.

A door also carries, after the rows, a **notice** of at most 1 KiB sealed
under `HKDF(S, "notice")` (the owner's current stores and reach), and may
name one object of **sealed notes** (3.8).

**A picture** is a sealed blob named by the hash of its ciphertext, padded to
a multiple of 64 KiB, in a blob slot that has no head. Pictures go through
the existing cleaner, scaler and previewer unchanged.

**The table of changed heads.** One entry per slot whose head changed in the
span asked for: `slot 16 ‖ version 8 ‖ SHA-256(head)[:16]`, 40 bytes. A device
always asks for the whole table. `since` is one of 1 hour, 6 hours, 1 day,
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
  never take one of the 64 circuits that carry people behind NAT. Each
  client address (a /64 for IPv6) has a daily byte budget for store circuits,
  and the relay has a daily total; the per-circuit allowance is set well
  above a session's needs so an honest session is not cut. A stranger looping
  `heads` spends its own address's budget at the relay and the `heads` tenth
  at the store, and nothing else.
  This is the third of the asks in Khwarizmi's boards study, narrowed: the
  destination is a listed store, not an arbitrary host, and nothing reaches a
  user's device through it.

The relay's operator sees the device's address, that it uses that store, when
and how many bytes. The store's operator sees a throwaway key arriving from
the relay, and slots. Section 5 is exact about each.

If a device's rendezvous and its store are run by the same person, the app
does not pretend. It says, in Social's settings: "One operator can see who reads
whose page." DM-METADATA §2 sets the same rule for its second node.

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
most 37 KiB) and the ring's text.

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
has a newer contact, its door has one more row and the higher version. Two devices that hold different `T` for the
same `e` derive different secrets and different rooms. A reader that meets two
doors with one epoch and two different `SHA-256(T)` knows it is a fork, reads
both, and waits. Each owner device, on learning the other's record, moves to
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
code shown in person. Two additions to the same two frames. The scanner sends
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
  one and has no row from then on.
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
| A key tree for O(log N) rows | At 512 the whole table is 37 KiB |
| A reference store run by the project | A new party that sees metadata for everyone, and a host of content the project answers for. A member's node is neither |
| Relocation by mailbox as the normal path (revision 2) | A thousand deposits from one address to a thousand tags is the contact list, to the rendezvous |
| One throwaway session for everything (revision 2) | The store sees the owner of one page read the others |

---

## 5. Who learns what

The relay is the rendezvous. The store is a member's node. Different people
run them.

**The store's operator learns:**

1. For each slot: that it exists, the time and padded size of every write,
   and how often and when it is read. It cannot tell a post from an edit, an
   erase or a refresh. It can tell that a picture was added, to within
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
4. **Whom it admitted.** A member who runs a store gave each code to a person
   it knows. The blind token hides which of its N allocations is whose, and
   no more: with N pages it is one among N, and the operator can narrow it by
   when a page first appeared (hence the delay before spending), by its size
   class, and by when it is written. On a store of five friends this is close
   to knowing. A person who needs it not to be known runs their own store.

It does not learn any address of a user, any account or device key by
cryptography, any content, card or name, or who is shut out.

**The relay's operator (the rendezvous) learns:** the address of each device
that opens a store circuit, to which store, when, and how many bytes each
way. So it knows who uses Social, which store they use, and roughly when
someone posted a picture. It does not learn any slot. It learned every
device's address already.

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
that opaque slots changed and when. A former contact knows the door it used
to read, so it sees when that ring starts an epoch, and on a store with few
pages it can guess which new slot is the new room and from then on see when,
not what, the owner posts. A busy store hides it among others. Stated, not
fixed.

**A contact learns** the owner's device keys and rendezvous nodes (in the
reach), the audience's size class from the door, and that the owner has a
note for somebody when a notes object appears.

**Against today.** A DM deposit names both peer ids to the rendezvous
(DM-METADATA §1.4). Khwarizmi's design names both peer ids to any relay
carrying the pair and tells the owner who read. Here no single operator holds
a pair while a store is alive, and the owner is told nothing, except on the
direct path of 3.10.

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
touch. Whatever logs the operator chose to keep.

What opens it: a current ring secret, which is on the devices of the owner
and of each current reader. So a store's disk together with one reader's
unlocked device yields what that reader could already see, back to the start
of the current epoch and no further on the store's side. A kept post is
re-sealed into each new room, so its text is always under the current secret
only. A kept picture's ciphertext stays while it is kept; its key is only in
the current room.

The disk does not hold: any key, any account or device key, any address of a
user (those were at the relay), or the contact list. The owner slot holds the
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
| A new epoch (monthly, or a removal) | 5.7 KiB door + the ring's text | 10.3 KiB + text | 38 KiB + text |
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
| A followed ring's new epoch | one door, 5.7 to 38 KiB | the same | the same |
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
| Reads in a loop | Spends the shared egress and then that page's floor on that store, for that day. Other pages keep theirs; this page has its other stores and the direct path; removal ends it |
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
| Links a page to the person it admitted | One among the N it admitted, narrowed by timing; section 5 |
| Links a page's owner to what that device reads | The write and read sessions are separate; it can guess from their timing on a small store |

**A malicious relay.** Sees who uses the store and how much. Cannot read or
alter the session inside the circuit. Can refuse, which is visible.

**A stranger.** Cannot write without a token. Can read only slots it has
names for. Can fetch the table of heads, which is opaque, once a minute a
session, until its address's budget at the relay is spent; that spends the
`heads` tenth at the store and no page's floor. Gets silence from a device on
the direct path.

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
2. **Which blind signature.** There is no implementation in `go.mod`.
   *Recommend RFC 9474* (blind RSA): it needs only `crypto/rsa` arithmetic
   and has test vectors. It is new cryptographic code and gets its own review
   before a public release. Private builds admit by code alone until then.
   **Open.**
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

**3. Reaching a store** (`internal/net`; the relay rule in `cmd/rendezvous`).
Tests: the store's record of a session holds no key or address of the
account; the relay's holds no slot; the throwaway host has no listen address
and no DHT; the relay refuses a circuit to anything not on its list and stops
at an address's budget; store circuits never take one of the 64 ordinary
circuits; the token, write and read identities are three keys and never share
a session; the token is asked for through the relay and spent after the
delay; no read session opens until the Social screen does; `since` takes only
the six spans; with one operator for both, the setting says so. Measured: session-open time and memory on a
phone.

**4. Owning a page** (`internal/app`; the sealed table from the branch; the
Notes record).
Tests: post, edit, expire and erase round-trip; an erased post is gone from
the file; pictures are cleaned, scaled and previewed, and the store sees only
padded sizes; two devices post while apart and converge; a device shown an
old owner slot and an old door by a store does not write below its Notes
epoch; a wiped store is refilled at the current epoch; the daily refresh runs
with Social closed and nothing else does.

**5. Connecting and reading.**
Tests: the pair key matches on both sides and differs with any changed frame;
a recorded handshake with the X25519 secrets revealed does not yield it; a
code redeems once; an older head is refused after a newer one; per-contact
meters hold against a hostile publisher (the branch's red-team cases).
Measured: opening a page, and a day's bytes, on a phone over a shaped link,
against section 7.

**6. Epochs.**
Tests: after a shut-out the removed contact's keys open nothing sealed later,
at the store or from a recording; every remaining reader follows with one
request; the 30-day epoch runs with no removal; two devices racing one epoch
on two stores leave identical bytes; two devices with different removed sets
produce a fork that a reader detects and that heals by highest counter; a
contact let back in reads from that epoch and not the ones between; the stale
device case behaves exactly as 3.6 says, the removing device names the
unconfirmed one, and the stale one warns under the 14-day rule.

**7. Notes and the direct path.**
Tests: an owner who moves stores is followed through the notice in a
surviving door, with no mailbox deposit made; with every store dead the same
news goes by mailbox, no faster than the trickle; a contact's unlinked
device, keeping its files, opens nothing after the next epoch; a re-pair from
the revoked device is refused; after the owner unlinks a device, that device
opens nothing a contact has read its note for; with every store unreachable,
a reader fetches a page from the owner's device, dialling under a throwaway
key; a removed contact and a stranger get the same silence there; and no
timer dials a rendezvous relay (his test, kept).

**8. The surface.** Core commands on the bridge, the same for desktop and
Android; the screens over them, with before and after shots. Tests: bots are
denied every page method; app lock denies by default; the shells hold no
page logic.

**Later, each through the gate on its own:** lists; hiding a shut-out;
offline code redemption; guild use of the store.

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
