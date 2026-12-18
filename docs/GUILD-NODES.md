# Guild nodes

This is the design for letting a guild grow past what its members' own
devices can carry: thousands to tens of thousands of members, years of
history, and tens of gigabytes of files. The guild's owner names one or more
**nodes**, machines that stay on (his own computer, a rented machine, a
friend's), and they hold the guild's history and files, deliver messages,
serve a new member everything on the first day, and keep the guild reachable
when no member is online.

One rule governs all of it. **A node adds capacity and availability, never
trust.** The default stays peer-to-peer and a guild with no nodes works as it
does today. A node holds ciphertext it cannot open, cannot produce a message
any client will accept, and has no say in who is a member or who is the owner.
The worst a node can do is refuse to serve, and the design makes a refusal
visible and routes around it.

This document also replaces the queued design for guild media storage:
replicated media hosts, previews on every device, per-device caps, an optional
bucket the owner brings, and renditions of large video.

It was written with Benzene in mind (about 700,000 messages, 47 channels,
about 17,000 files totalling 16.5 GB, already imported as an archive) and
with guilds a hundred times that size as the test of whether it scales.
Sections marked **[security review]** decide who can read, who is believed,
or what a machine outside the guild learns. They are reviewed before they are
built. Nothing here is built yet, and every figure marked *estimate* is to be
replaced by a measurement in the slice that names its test (section 9).

Related documents: `docs/DESIGN.md` (sections 6, 7 and 11 above all),
`docs/DISCORD-BRIDGE.md`, `docs/MIGRATION-DISCORD.md`,
`docs/PERSONAL-INVITES.md` and `docs/RENDEZVOUS.md`.

## Contents

0. The design in one page
1. Roles: what a node does and what it holds
2. Encryption at scale
3. Replication and sharding
4. Trust and authority
5. Privacy
6. Performance targets
7. Running a node
8. Interplay with the bridge, linking and personal invites
9. Build order
10. Open questions for the owner

## 0. The design in one page

1. **A node is not a member.** It has a key of its own and no account, no
   seat in the guild's MLS group and no channel key. It is named in a list
   that only the guild's owner can sign. Removing it from the list ends its
   role.
2. **Everything a node stores is sealed before it arrives,** and everything a
   client takes from a node is checked against something the node cannot
   make: an author's signature, a content address, or the owner's signature.
3. **History kept on nodes is sealed under guild keys, not under MLS
   epochs.** An MLS ciphertext can be opened once, by devices that were in the
   group at that epoch, so it is useless as an archive. A guild key is a
   symmetric key every current member holds, handed to each account in a
   signed grant, replaced when someone is removed. This is the scheme
   restricted channels already use (`internal/chanseal`), widened to the
   whole guild.
4. **A large guild stops using one MLS group for its content.** Past a few
   thousand devices the cost of the ratchet tree falls on every phone at
   every join and every removal (section 2). A large guild keeps a signed
   membership log and guild keys, and members fetch only their own share of
   each. Small guilds keep MLS exactly as it is.
5. **Text is on every node, files are spread.** Message logs are small, so
   every node holds all of them. Files are placed on two or three nodes each
   by a rule any client can compute from the signed list, so there is no
   directory to trust or to lose.
6. **A node cannot roll back quietly.** Each node signs the head of every log
   it serves. Members remember the heads they saw and pass them to each other
   inside sealed messages. Two heads that contradict each other are a proof,
   and the owner's dashboard shows it.
7. **Members meet a node under an identity used only for that guild.** A
   node sees an IP address, a per-guild pseudonym and traffic volumes. It
   does not see account keys, names, the roster or channel names.
8. **Transcoding happens on the sender's device.** A node never sees a frame.
   The sending client makes the smaller renditions before sealing.
9. **Running a node is one command,** and adding it to a guild is pasting one
   code. The owner can do everything else from any of his devices, the phone
   included.

Two limits are stated here once. A node operator learns the metadata in
section 5 and no design removes all of it. And hosting the whole history for
every new member means the history is as private as the least careful current
member: that is a property of a guild of ten thousand people, not of nodes.

## 1. Roles: what a node does and what it holds

A node can take four roles. The owner turns each on or off per node; the
default is all four.

### 1.1 Storage

The node keeps sealed files and serves them by content address.

| Object | What it is | Who can check it |
|---|---|---|
| Attachment blob | One-piece sealed picture or file up to 25 MiB (`internal/app/attach.go`) | Anyone: the id is the SHA-256 of the ciphertext |
| Large-file chunk | 1 MiB sealed chunk of a file up to 64 GiB (`internal/filecrypt`), with its manifest | Anyone: the manifest lists each chunk's hash and the file id is the manifest's hash |
| Archive page | Sealed page of an imported archive (`internal/app/chronicle.go`) | Anyone, against the owner-signed manifest |
| Preview, poster, rendition | Smaller versions made by the sender (section 3.7) | As a blob or a large file |

The node holds no file key. Keys travel inside message bodies, which the node
cannot open. A node can therefore serve a wrong byte only to have it thrown
away, and it cannot tell a holiday photo from a spreadsheet. It knows each
object's size and how often it is fetched.

### 1.2 History serving

The node keeps the guild's message history as append-only logs, one per
**lane**. A lane is a channel, a thread, the guild's state log (governance
operations, profiles, emoji, the link table) or the key log (grants,
section 2). The node knows a lane by a 16-byte id derived from the guild's
group id by a hash it cannot invert, the same way gossip topics are named
today.

An entry in a lane is one record sealed under the guild key (or, in a
restricted channel, under that channel's own key): a message, or an action on
one (edit, delete, reaction, pin). Inside the seal the record carries its
author's signature, which is what a reader trusts. The node appends entries,
numbers them, and serves ranges. It can drop or delay an entry. It cannot
alter one, write one, or attribute one.

Why the node holds this: so that a member who was away for a month, or who
joined today, catches up from a machine that is on, in one round trip, with no
limit of 200 messages per channel and no need for another member to be awake.

### 1.3 Fan-out

The node keeps one stream open to each attached member device and pushes new
entries down it as they arrive. A sender hands a message to its node once, and
the node delivers it to everyone attached, and to the other nodes.

The peer-to-peer lane does not go away. Devices that can afford it (desktops,
by default) stay in the gossip mesh for the guild's topics and exchange
messages directly, and nodes join the same mesh as bridges. A phone in a guild
of ten thousand does not join the mesh; it attaches to a node. So a node that
withholds a message is bypassed by the mesh and by the other nodes, and a
guild whose nodes all vanish falls back to the mesh.

Fan-out carries two things that are never stored: typing notices, and call
signalling. They are forwarded to attached devices and dropped.

For guilds that keep MLS, the fan-out role includes a **commit register**:
one slot per epoch, first write wins. A member about to publish a membership
commit writes it to the slot first and publishes only if it won. Two
authorised members committing at once is what forks a guild today (DESIGN.md
7.5); the register turns that into one of them retrying. The commit is stored
sealed under the guild key, because a commit in the clear names the devices
being added. A node that gives the same slot to two commits has signed two
receipts that contradict each other (section 4.5).

### 1.4 Presence relay

The node keeps, in memory only, the latest **presence beacon** of each
attached device: a small sealed record, signed by the member, saying *online*
or *idle* with an expiry a few minutes ahead. It serves them to members who
ask. The slot a beacon sits in is a keyed hash of the member's account key
under a key derived from the guild key, so members can find each other's
slots and the node cannot tell whose slot is whose.

A node can hide a beacon (the member looks offline) or serve one again until
it expires. It cannot make one.

### 1.5 What a node is not

- **Not a sync host.** A member holding the sync-host permission
  (`PermSyncHost`) is a trusted member machine: it reads everything, and its
  word may overwrite another member's copy of a row. A node never gets that
  power. Whatever it serves is checked by signature.
- **Not a rendezvous.** The rendezvous helps any two peers find and reach each
  other and belongs to nobody's guild. A node may run on the same machine. It
  is a separate process with a separate key.
- **Not a place for bots or the bridge to borrow keys from.** A bridge or a
  bot running on the same machine is a member in its own right, with its own
  process and its own seat, and the trust screen says so (section 8.1).

## 2. Encryption at scale

### 2.1 What one MLS group costs at 10,000 and 50,000 members

A Concord guild is one MLS group with one leaf per member *device*, and its
only commits are additions and removals (DESIGN.md 7.2). Take 1.5 devices a
member: 15,000 leaves at 10,000 members, 75,000 at 50,000. The figures below
are *estimates* from the wire format of suite `0x0001`; slice E0 measures
them on the vendored library.

| Cost | 15,000 leaves | 75,000 leaves | Who pays |
|---|---|---|---|
| Ratchet tree a joiner must receive (0.3 to 0.5 KB a leaf, parents included) | 5 to 8 MB | 25 to 40 MB | Every joiner, on every device, before the first message |
| Leaf signatures a joiner verifies | 15,000: about 1 s on a desktop, several on a phone | 75,000: about 5 s on a desktop, 20 s or more on a phone | Every joiner |
| A removal commit, worst case | about 1.3 MB | about 6 MB | The remover computes it; **every device downloads and processes it** |
| Group state held in memory and rewritten as the epoch moves | tens of MB | over 100 MB | Every device, phones included |

The third row needs explaining, because MLS is known for removals that cost
log n. That holds when most members have recently sent an update of their own
keys, which fills in the inner nodes of the tree. Concord's members never do:
only a handful of accounts ever commit. The inner nodes away from those few
paths stay empty, and a removal must then encrypt the new secret to nearly
every leaf separately, about 84 bytes each. That is over the 1 MiB frame at
15,000 leaves. Making every member send periodic updates would repair the
tree and would cost every device a commit to process for every other
member's update: tens of thousands of commits a week.

Three more costs do not show in a table:

- **Every device processes every commit, in order, with no gaps.** A busy
  guild of 10,000 sees hundreds of joins and leaves a day. A phone that was
  off for a fortnight replays thousands of commits before it can read
  anything.
- **There is no merge** (DESIGN.md 7.5). More moderators admitting people
  means more forks, each healed by re-admitting the losing side.
- **A joiner cannot read anything sealed before it joined.** That is MLS
  working as designed, and it is the opposite of what a community wants from
  a new member's first day. Today members re-seal old messages for each
  other at the current epoch; a node cannot.

MLS is a good fit for the guild Concord was built around, tens to hundreds of
people who mostly know each other. It is a poor fit for a crowd.

### 2.2 Options

**A. Keep one MLS group and tune it.** Batch commits, add the commit
register, have members send updates. The tree download, the per-device
commit processing and the unreadable past all remain. Useful up to a few
thousand devices and no further.

**B. Sender keys.** Each sender has a ratcheting key per channel and hands it
to every member pairwise. A sender's first message costs one wrap per
member, and so does every sender's next message after any removal: with 500
active senders in a guild of 10,000 a single ban triggers five million wraps.
Lurkers cost nothing, which is attractive, but the removal case is the one
that matters in a public community.

**C. Guild keys in generations, with lazy membership.** One symmetric key for
the guild at a time, wrapped once per member *account* in a signed grant,
replaced when a member is removed or after a set time. Channels derive their
keys from it; restricted channels keep keys of their own. Members do not hold
the roster or the grant: each fetches its own wrap, with a short proof that
it belongs to the grant the minter signed. A join costs one wrap. A removal
costs one wrap per remaining account, computed by one device and stored on
nodes, and costs every other device about a kilobyte.

**D. A hybrid: MLS for the staff, guild keys for the crowd.** Keep a small
MLS group of the owner and moderators for the governance traffic that needs
forward secrecy most, and use C for content.

### 2.3 Recommendation

**C, as a mode a guild enters, with A below the threshold and D left as a
later refinement.**

- A guild with no nodes and under about 2,000 devices stays exactly as it is.
- A guild with nodes uses guild keys **for what nodes store** from the first
  day, whatever its size (section 2.5, stage 1). Live traffic stays in MLS.
- A guild the owner switches to **large-guild mode** uses guild keys for live
  traffic too, and its MLS group is retired (stage 3). The app proposes the
  switch at 2,000 devices and asks again at 5,000. The threshold is set by
  the E0 measurements, not by this paragraph.

What is given up, said plainly:

| Property | Small guild (MLS) | Large-guild mode |
|---|---|---|
| Outsiders, relays and nodes cannot read | Yes | Yes |
| A removed member cannot read what is sent afterwards | Yes, from the removing commit | Yes, from the next key generation: at once for a ban or a kick, within the rotation window for someone who left on their own |
| A message is attributable to its author and cannot be forged | Yes (leaf signature, and the author's signature) | Yes (the author's signature, which every message already carries) |
| Forward secrecy within an epoch (a stolen device key does not open captured traffic from earlier the same epoch) | Yes | No. A stolen guild key opens everything sealed under that generation and, where the owner lets new members read the past, every generation before it |
| The group agrees on exactly who is in it, as a cryptographic fact | Yes, the ratchet tree | The signed membership log, folded by every device that holds it; a phone that fetches only its own wrap relies on the devices that fold all of it (section 2.4) |
| A new member can read the past | Only what members re-seal for it | Yes, if the owner allows it |

The loss of forward secrecy is real and is the price of the feature the owner
asked for. A guild whose nodes serve the whole history to every newcomer has
already decided that the past is readable by anyone who is a member now. What
the design still guarantees is that being a member is the only way in.

### 2.4 Guild keys, grants and the membership log **[security review]**

> **Before this is built:** the wrap below (X25519 from the account key) is
> open to a quantum computer, and these wraps sit on nodes beside the history
> they open. [POST-QUANTUM.md](POST-QUANTUM.md) §5.5 replaces it with a
> hybrid wrap (ML-KEM-768 and X25519, 1,136 bytes a wrap against 48) to a
> grant key each account publishes in its `admit` entry. Nothing else in this
> section changes.

**The key.** A guild key is 32 random bytes with a generation number.
Channel keys are derived from it by HKDF over the channel's id, so one
generation covers every open channel. Sealing is XChaCha20-Poly1305 as in
`chanseal`. Records stored on nodes are sealed with a nonce derived from the
key and the record, so the same record sealed twice gives the same bytes and
a node stores it once.

**The grant.** A grant hands one generation to the accounts on the roster. It
is the `chanseal` grant with a different shape for scale:

- The minter fixes the roster it is granting to: the account keys of the
  membership log's fold at a named head, in sorted order, *n* of them. It
  computes **R**, the Merkle root over those keys.
- It wraps the key once per account (X25519 from the account key, one
  ephemeral key for the whole grant, ChaCha20-Poly1305: 48 bytes a wrap) and
  computes **W**, the Merkle root over the wraps *in the same order*.
- It signs `{guild, generation, log head, n, R, W, previous grant, time}`.

A member fetches the signed header, its own wrap and the proof that the wrap
sits at its position under W: about a kilobyte at 50,000 members. A device
that holds the whole membership log (every desktop, by default) recomputes R
and checks it. Because W has exactly *n* positions aligned with R, a minter
cannot wrap the key to an extra account without either adding that account
to the membership log, where everyone sees it, or taking an existing member's
position, in which case that member cannot open its wrap, says so
(`chan_key_bad`, as today), and devices stop using that key.

No scheme stops a member from handing the key to a friend. This one makes the
set of accounts *granted* the key equal to the set the log names.

**Who mints.** In a small guild, any member who needs a key and has none, as
restricted channels do today. In large-guild mode, the owner and accounts
holding manage-members, because a grant for 50,000 accounts is 2.4 MB of
wraps on every node and a member able to mint at will could fill the disks.
Two valid grants for the same roster do not fork anything: a message names
the generation and grant it was sealed under and any holder of that key reads
it. This is the practical gain over a ratchet tree: there is nothing to
merge.

**Rotation.** A new generation is minted when an account is banned or kicked
(at once), when accounts have left on their own (batched, within a day by
default), and after seven days regardless. One device computes one X25519
operation per account: about half a second for 10,000 accounts on a desktop,
*estimate*.

**Reading the past.** By default each grant also carries the previous
generation's key sealed under the new one, so a member holding the current
key can walk back to the first. The owner can instead cut the chain, for the
whole guild or from a date: *"New members can read: everything / only what is
sent after they join."* A member removed and later re-admitted is a new
member for this purpose.

**The membership log.** In large-guild mode, who is a member is a signed log
and no longer a ratchet tree. Its operations are `admit` and `remove`, signed
by the owner or an account holding manage-members, and `leave`, signed by the
account leaving. It is folded in the same deterministic order as the
governance log (DESIGN.md 7.4), is subject to the same rules (a ban is
matched by account, the owner cannot be removed), and travels sealed in the
guild's state lane. Devices that hold all of it check every grant against it.
Devices that do not (a phone in a guild of 50,000, by default) hold their own
`admit`, check their own wrap, and are told when a device that does hold it
raises an alarm.

The weakness of governance by claimed order applies here too: a moderator
demoted on Tuesday can sign an `admit` dated Monday. The cure is the one
restricted channels reached (DESIGN.md 7.7): a grant names the log head it
was computed against and only the fold at that head counts, and the owner's
client re-mints after any demotion.

**Devices.** A wrap is to an account, and every device linked to the account
opens it. The count that matters is accounts, where MLS counted devices.

### 2.5 Migration from the current scheme

Each stage is useful alone and none of them breaks a guild that stops there.

| Stage | Change | Who must update | What members notice |
|---|---|---|---|
| 0 | Today: one MLS group; restricted channels on `chanseal` keys | | |
| 1 | **Guild keys for node copies.** When a guild gets its first node, the owner's client mints generation 1 and sends the grant through MLS. Each client, after sending a message as today, also deposits the same signed record on a node, sealed under the guild key. | Members on older builds still send and read; their messages reach the nodes when any updated member deposits a copy | Catch-up is fast and a new member sees the past |
| 2 | **Grants at scale.** The Merkle form of the grant, fetched lazily from nodes. Restricted channels with large allowed sets use it too. | Updated builds; older builds keep the flat grant up to its size limit | Nothing |
| 3 | **Large-guild mode.** The owner signs `guild_mode` naming the last MLS epoch and the head of the membership log, which until then is derived from the commits. From that point live messages are sealed under the guild key, admissions are `admit` operations, and the MLS group receives no more commits. | Everyone. The switch screen counts the members last seen on a build that cannot follow, as the channel-access editor does, and the owner chooses when | Joining takes seconds; nothing else |
| 4 | New guilds created by the migration wizard for a large community start in large-guild mode | | |

The switch at stage 3 is one-way. Going back would mean admitting every
member to a fresh MLS group, which is the cost the mode exists to avoid.

Stage 1 also changes what a delete means on a node. A node cannot read a
tombstone, so a delete, like an edit, reaction or pin, is deposited as a
signed action record in the lane, and the node is asked to drop the entry it
replaces by the device that deposited it or by a moderator's ticket
(section 4.3). Which action kinds already carry their actor's signature is
the first audit of slice H2; those that do not must gain one before a node
may serve them.

### 2.6 Public guilds

Some guilds admit anyone with the link. Two things follow.

First, encryption there protects against a narrower set of readers: anyone,
the node's operator included, can join and read the open channels as a
member. What still holds is everything else. The operator reads as a visible
member, not silently from the disk; restricted channels stay closed to it;
and nothing it stores can be altered or forged.

Second, admission should not need a moderator awake. An **open invite** is a
key pair. The owner signs its public half into the membership log with a use
limit and an expiry, and each new grant carries a wrap to it. The link
carries the private half. Whoever opens the link unwraps the guild key, signs
their own `admit` with the invite key and deposits it on a node. Nobody else
has to be online. The cost is exactly what the words say: the link is a key
to the guild until it expires or is withdrawn, and a ban on an account does
not un-teach the link to a person who holds it; withdrawing the invite and
rotating does. The use limit is enforced by the fold (admissions past it
count for nothing), which stops seats and not reading. Open invites are a
late slice and get their own review. Personal invites are a different thing
and keep their host (section 8.3).

## 3. Replication and sharding

### 3.1 Two classes of data

| Class | Examples | Size for Benzene | Placement |
|---|---|---|---|
| Logs | Lanes, the key log, grants, state snapshots | Tens of MB | **Every node with the history role holds all of it** |
| Files | Blobs, chunks, archive pages, renditions | 16.5 GB | **Each on R nodes with the storage role** |
| Previews and posters | 480-pixel previews, video posters | Hundreds of MB, *estimate* | Every storage node |

Text is small enough that sharding it would buy nothing and cost a lookup. A
guild of ten million messages is about 5 GB of padded entries, still within a
single modest disk. Lanes can be sharded later by the same rule as files if a
guild outgrows that.

### 3.2 Placement

For a file with id *x*, each storage node *n* in the signed list scores
`SHA-256(x ‖ node key)` scaled by the node's weight, and the R highest hold
it (highest-random-weight hashing). Every client and every node computes the
same answer from the list alone. When a node is added or removed, only the
files whose top R changed move: about 1/N of them.

Weights come from the capacity the node's operator offers and the owner
accepts. A node with 200 GB takes twice the share of one with 100 GB.

A large file is placed chunk by chunk, so a 4 GB video is spread over all
nodes and its chunks are fetched from several at once. Its manifest is
treated as a log object and is on every node.

### 3.3 How many copies

| Storage nodes | R | Survives |
|---|---|---|
| 1 | 1 | Nothing on the node's side; members' devices and the owner's computer are the other copies |
| 2 | 2 | Either node |
| 3 or more | 2 by default, 3 if the owner chooses | Any one node (R = 2) or any two (R = 3) |

Recommendation: R = 2 for files and every node for logs. A third copy of
20 GB costs little; a third copy of 2 TB is a real monthly bill, and the
owner chooses.

A guild with one node shows this on its dashboard: *"One node holds the only
always-on copy of 16.5 GB. Add a second node, or keep all media on this
computer."* The second option is the existing desktop setting
(PERSONAL-INVITES.md 5.7), and a desktop that has done it counts as a copy.

Erasure coding (for example six data shards and three parity) would halve the
overhead of R = 3. It needs nine or more nodes to mean anything and makes
repair and partial reads harder. It is not planned; guilds with one to five
nodes are the case to serve.

### 3.4 Writing

A sender seals the file and uploads each object to the first of its R nodes
that answers, which acknowledges once the object is on disk and verified. The
receiving node forwards to the other R − 1. The message that references the
file is sent when at least one node has acknowledged every object; the
composer shows *"Uploading… 3 of 12 MB"* and then *"Stored on 2 nodes"* in the
message's details. If no node answers, the file is sent as it is today, from
the sender's device, and uploaded when a node returns.

Uploads are charged to the uploader's ticket (section 4.3): by default 2 GiB
a day per account and 500 MiB per file, both the owner's to set.

### 3.5 Repair

Nodes repair among themselves without the owner.

- **Inventory exchange.** Every ten minutes each pair of storage nodes
  compares, for the ranges they share, a hash over the sorted ids in each of
  256 buckets, and fetches what one of them lacks. Logs are reconciled the
  same way by lane and time range. Whatever arrives is verified by its
  content address or its position under a signed head, so one node cannot
  poison another.
- **Standing in.** If a node that should hold an object has not answered for
  an hour, the next node in that object's ranking takes a copy. An extra
  copy of ciphertext is always safe. Readers walk the ranking until a node
  has the object, so a file with a dead primary is one extra round trip
  away.
- **Audits.** Any holder of an object can challenge a node that should have
  it: a nonce, answered by `SHA-256(nonce ‖ object)`. Nodes audit each other
  on a rolling sample that covers every object about once a week, and the
  owner's client samples too. A failed audit is repaired from another copy
  and counted on the dashboard.
- **Bit rot.** A node re-hashes its own objects on the same weekly cycle and
  treats a mismatch as a missing object.

The safety property, to be model-checked in slice R2: *from a state where
every object has at least one verified copy on a live node, no sequence of
list changes and repairs that the owner's client permits reduces any object
to zero copies.*

### 3.6 Nodes leaving, dying, and moving a guild

| Event | What happens | What the owner sees |
|---|---|---|
| A node is unreachable for minutes | Readers use the other copies. Attached members move to another node within seconds. | An amber dot. No alert for the first ten minutes. |
| Unreachable for an hour | Other nodes stand in for its share. | *"Sami's PC has been unreachable since 14:02. Its files are being copied to the other nodes."* |
| Unreachable for three days | Nothing more happens on its own: only the owner changes the list. | *"Remove Sami's PC, or keep waiting?"* |
| The owner removes a node cleanly | The node is marked *leaving*: it takes no new writes, the others pull its share, and it is dropped from the list when every object it held has R copies elsewhere. | A progress line, then *"Safe to switch off."* |
| A node is full | It refuses new objects, which then land on the next node in rank. | A warning at 80 per cent, with the two ways out: raise its limit or add a node. |
| The owner removes the last node | The guild returns to peer-to-peer. | A confirmation that says what stays where: text on every device; files only where a device kept them; and an offer to pull everything to this computer first. |
| A node's disk is lost but its key survives | It comes back empty and repairs from the others like a new node. | *"Catching up, 40 per cent."* |
| A node's key is lost or stolen | The owner removes it. A stolen key gives the thief what the node had: ciphertext and metadata, and the power to refuse. | Section 4.4. |

**Moving a guild** from one machine to another is add, wait, remove, and the
app offers it as one action: *Move to another node*. It adds the new node,
shows its catch-up, marks the old one leaving when the new one holds
everything, and removes it when that is safe. Members notice nothing, because
they follow the signed list.

### 3.7 Media: previews, caps, renditions and buckets

This section is the guild media storage design.

**Three sizes of every picture and video, made by the sender.**

| Size | What | Where it lives |
|---|---|---|
| Placeholder | About 30 bytes of blurred colour, carried inside the message itself | Wherever the message is |
| Preview or poster | The existing 480-pixel preview and video poster (DESIGN.md 11.3) | Every storage node; on each device within its cap |
| Full | The picture as sent, or the video's renditions | R nodes; on a device only when opened or kept |

A channel of photos therefore draws at once from the messages alone, fills in
with previews from the nearest node, and fetches a full picture only when it
is opened or shown large. The archive importer makes the same placeholders
and previews for imported files, on the owner's computer, where the plain
files already are.

**Renditions without a node seeing a frame.** A node holds no key, so it
cannot transcode, and the design does not hand it one for the purpose. The
sending device does the work before sealing:

- A video over 50 MB or over 4 Mbit/s gets a 720p rendition (H.264 and AAC,
  about 2.5 Mbit/s, index at the front so it plays while it loads), made with
  the platform's hardware encoder. A phone on battery saver, or a device with
  no hardware encoder, skips it and sends the file as it is.
- The original is kept and sent too when the sender chose *Send original*.
  Otherwise the rendition is what is sent, as a picture is scaled today.
- A second, 360p rendition is made only on desktops, for members on metered
  connections.
- Each rendition is a large file of its own, named in a rider after the file
  token, in the form previews and posters already use. A build that does not
  know the rider plays the first file.

Because a large file is chunked, a player fetches the megabytes it is playing
and seeks without downloading the rest.

A **rendition helper** (a member-side bot that fetches a video, makes
renditions and posts them) is possible and is not recommended now. It is a
member, it sees the plain video as any member does, and a machine that runs
it is no longer a ciphertext-only machine (section 10, question 9).

**Per-device caps.** Today a device keeps a 1 GiB attachment cache, evicted
least recently used. With nodes:

| Setting | Phone default | Desktop default |
|---|---|---|
| Media kept on this device, all guilds | 1 GiB | 5 GiB |
| Per guild: *Previews only / Recent (30 days) / Everything* | Recent | Recent |
| Fetch full pictures automatically | On unmetered connections | Always |

One new rule makes eviction safe: a device drops its copy of a file from a
guild with nodes only after a node has answered an audit for it. A device
never evicts the last known copy.

**A bucket the owner brings.** An owner who would sooner pay for object
storage than for a large disk gives a node a bucket to keep its files in:
`concord --node set-store`, which asks for the endpoint, the bucket and the
credentials at that machine's terminal. The node then keeps logs on its own
disk and files in the bucket. What the bucket provider sees is ciphertext
objects under names that are a keyed hash of their ids, so the same file in
two guilds does not show as the same object, and their sizes. It sees the
node's address and not the members'. The credentials stay on the node. A
bucket counts as one copy however many nodes point at it.

A later option lets members fetch large files straight from the bucket
through short-lived links the node signs, which takes the traffic off the
node and shows members' addresses to the provider. It is off unless the
owner turns it on, and the trust screen names the provider when it is.

## 4. Trust and authority **[security review]**

### 4.1 Keys

| Key | Held by | Used for |
|---|---|---|
| **Node key** (Ed25519) | The node, in its sealed store | Its transport identity; signing heads, receipts and health reports |
| **Service key** (Ed25519) | Every device of the owner, derived from the account seed, the guild id and a counter | Signing the node list and issuer certificates. Nodes know the owner by this key only. |
| **Issuer key** | Each device of the owner and of each account holding manage-members | Signing tickets and revocations |
| **Pseudonym key** | Each member device, derived from its device key and the guild | Its identity towards this guild's nodes and nowhere else |

The service key exists so that a node never learns the owner's account key
and never has to read the governance log to know whom to obey. The owner's
client publishes it to members in a `node_authority` operation that only the
current owner may sign, held across a handover exactly as channel-access
operations are (DESIGN.md 7.7).

### 4.2 The node list

The list is one signed record: a version number, the guild's opaque tag, and
for each node its key, addresses, roles, weight and state (*joining*,
*serving*, *leaving*); then R, the quotas, the issuer certificates and the
oldest build the nodes may run. The owner's label for a node (*"Sami's PC"*)
is not in it. Labels live in the sealed state lane.

It reaches the two audiences by two paths, as the same bytes:

- **Nodes** get it from the owner's client or from each other, check the
  service key's signature, and accept only a higher version.
- **Members** get it as a `node_list` operation in the governance log,
  honoured only from the current owner, and stored as the bytes that were
  signed (the raw-bytes rule of `chronicle.go`). A member never takes a list,
  or a node, on a node's word. A joiner gets the current list and the service
  key with the join response, from the member who admitted it.

### 4.3 Tickets

A node must know whom to serve without knowing who anyone is. A **ticket**
is a statement signed by an issuer key: this pseudonym key may use this
guild's nodes, in this class, until this date.

| Field | Meaning |
|---|---|
| Pseudonym key | The device's key for this guild's nodes |
| Group | A random value shared by one account's devices, so quotas count per account |
| Class | *member*; *limited* (a page budget, section 8.3); *moderator* (may ask a node to drop any entry); *owner* |
| Expiry | 90 days; renewed at 60 by any issuer who is online |
| Serial | For revocation |

A member's client asks for its ticket over the guild's own sealed lane, so
the request and the answer are invisible to the node. A removal is followed
by a revocation, signed by the remover's issuer key and sent to every node.
Without a ticket a node serves nothing and accepts nothing.

What a ticket is not: a key. A person holding a ticket and no guild key gets
ciphertext. So the damage from a ticket issued wrongly, by a moderator
demoted an hour ago for example, is bounded to traffic and disk quota until
the owner's client, on folding the demotion, signs a list without that
issuer.

### 4.4 Handover, and removing a node

**Removing a node** is a new list. Members stop using the node as soon as
they fold it. The node still holds what it held: ciphertext, and the metadata
it gathered. If the removal was for cause, the owner's client offers to
rotate the guild key, which does nothing about what the node already has and
does make any member key it later obtains useless for new traffic.

**Handing the guild to a new owner.** The old owner's client signs, with the
old service key, a succession naming the new one, at the moment it signs
`transfer_owner`. Nodes follow it. Members do not need it: they take the new
service key from the new owner's `node_authority` operation.

**An heir claiming the guild** has no cooperation from the old owner. Members
follow the heir at once, from the log. Each node keeps obeying the old
service key until its operator runs `concord --node adopt` with a code from
the new owner, because the node cannot read the log and has nobody else's
word to take. Until then members treat the node's list as stale and use it
only for reads they can verify. The dashboard walks the new owner through the
adoptions.

A former owner who signs a false succession can make a node obey him. Members
will not, since the log decides for them, so what he gains is a node that
refuses the real guild: a refusal of service and nothing more.

### 4.5 A node that misbehaves

| The node… | What stops or exposes it |
|---|---|
| serves altered bytes | Content addresses and author signatures. The object is discarded and fetched elsewhere, and the failure is counted. |
| invents a message | It has no member's signing key and no guild key. |
| withholds a message | The gossip mesh and the other nodes deliver it. Each author numbers their messages and names the hash of their previous one, so a hole in one author's sequence shows as soon as a later message arrives. |
| withholds the newest messages | Signed heads, compared across nodes and against what peers report (below). |
| serves an old state as current | The same. A head carries the node's signed time and count. |
| rolls a lane back | A device remembers the last head it saw from each node. A later head from that node must extend it, shown by a short consistency proof. One that does not is proof of a rollback. |
| shows different histories to different members | Members carry the heads they saw inside their own sealed messages. Two heads signed by one node for the same count with different roots are proof of equivocation. |
| gives one commit slot to two commits | Two signed receipts for one slot. |
| claims to hold files it has lost | Audits (section 3.5). |
| keeps what it was asked to delete | Nothing. A node can keep ciphertext. It stays sealed, and a removed member cannot use it without the node's help and a key from before their removal. This is stated on the trust screen as a limit. |
| refuses everyone | Nothing needs to. That is the failure the design allows. |

**Heads.** For each lane a node keeps an append-only Merkle tree over the
entries in the order it received them, and signs `{lane, count, root, time}`
whenever the lane grows and at least once a minute. Each node has its own
order; nodes agree on the *set* of entries, by reconciliation, and not on a
sequence. What members display is ordered by the signed timestamps inside the
messages, as today.

**Gossip.** Every message a member sends carries, inside the seal, the most
recent head it holds for that lane from each node it is attached to (about
80 bytes a node). Receivers compare. A node cannot see these, strip them or
fake them. A device that sees its node's head fall more than 30 seconds
behind what peers report for another node asks the other node for the
difference, and marks the slow one *behind*.

**Evidence.** Proof of rollback or equivocation is two statements signed by
the node's own key. The device that finds one posts it to the guild's state
lane, where every client verifies it independently. The node is then shown as
*Misbehaving* to everyone, clients stop preferring it at once, and the owner
is asked to remove it. A member cannot frame a node, because the evidence is
the node's own signatures.

### 4.6 What the review must settle

- That no path lets a node, or a holder of a stolen node key, cause a client
  to accept a record, a list, a grant or a ticket.
- That the grant's position rule (section 2.4) leaves no room for an
  unlisted reader.
- That the service key's handling across `transfer_owner`, `claim_heir` and
  a disputed owner matches the rules for access operations, including the
  closed-until-confirmed behaviour.
- That a revoked or demoted issuer is bounded as section 4.3 claims.
- The formal models: the placement safety property (section 3.5), and the
  head and evidence protocol (no honest node can be shown to have
  equivocated; a rollback seen by any honest device that had the earlier head
  is provable).

## 5. Privacy

### 5.1 What a node learns

A node operator is assumed to be curious and to keep logs.

| A node sees | Why | Can it be reduced? |
|---|---|---|
| **The IP address of every device attached to it**, and when | It is the other end of the connection | Only by the member: a relayed or tunnelled connection. A member may also refuse nodes (section 5.4). |
| **A pseudonym per device**, stable for the guild, and which pseudonyms belong to one account | Tickets and quotas | The pseudonym is not the account key, and is different at every guild. The grouping could be dropped at the cost of per-device quotas. |
| **How many accounts and devices the guild has**, roughly, and when each is online | Tickets, connections | No. |
| **How many lanes there are, and how busy each is** | It stores them separately so that history can be paged | Lane ids are opaque. Merging lanes would force every member to download every channel. |
| **Which pseudonym deposited an entry or uploaded a file, when, and its padded size** | It accepts the write | Batching and padding blur it (section 5.3). The author's name is inside the seal. |
| **Which pseudonym fetched which old page or file** | It serves the read | Live traffic is not affected: every attached device receives every lane. History and files are fetched by id, and a node sees that. |
| **Who can read a restricted channel, as a set of pseudonyms**, if they page its history | As above | Partly: see 5.3. |
| **The size of the roster at each key generation** | The grant has one wrap per account | No. |
| **Which position in a grant a device asked for** | It serves the wrap | Yes: bucketed fetches (5.3). |
| **That an entry mentions a given pseudonym** | A background device registers a mention tag so that it can be woken for a mention (section 6.1) | A device can decline to register one and learn of mentions when it is next in the foreground. |
| **When a moderator revokes a ticket** | It must stop serving it | No. |
| **Its own guilds, if it serves several**, and devices at the same IP across them | One machine, one operator | Use different nodes for guilds that must not be linked. |

### 5.2 What a node does not learn

Message text, file contents, file names and types, reactions, who wrote what,
account keys, display names, avatars, channel and thread names, roles,
permissions, who the owner is beyond a service key, the governance log, the
link table of a migrated guild, and anything about a guild it does not
serve. Voice and video do not pass through it.

### 5.3 Mitigations

- **A separate transport identity.** A member device dials a guild's nodes
  from a small dial-only endpoint whose key is the pseudonym key, not from
  its ordinary Concord endpoint, whose peer id is its account's public
  identity. This is the difference between a node seeing "an IP and a
  pseudonym" and seeing "this account is in this guild". Its cost is one
  extra lightweight endpoint per guild with nodes, measured in slice P1.
- **Padding.** Entries are padded to 256, 512, 1024, 2048 bytes and so on by
  doubling. Large-file chunks are already a uniform 1 MiB. Blobs are padded to
  the next of sixteen steps per doubling, which hides exact sizes at about
  three per cent overhead.
- **Batching.** A node forwards what it received in the last 50 ms as one
  frame, so arrivals and deliveries are harder to pair off. The owner can
  raise the window to 500 ms, traded against latency.
- **Everyone receives everything live.** An attached device is sent every
  lane, restricted channels included, whether or not it holds their keys.
  Which channel is open on screen is never visible.
- **Bucketed lookups.** A device asking for its wrap, or for presence slots,
  asks for the whole bucket the item falls in (one sixty-fourth of the
  set), so a node learns a bucket and not a position.
- **Paging ahead.** A client fetching history asks for whole fixed ranges and
  the ranges either side, which blurs the exact place a member is reading.
- **No account lookups at all.** There is no request a node can answer about
  an account, because it holds no account keys. "Is this person a member of
  this guild" cannot be asked of it.

What is not attempted: hiding IP addresses, hiding that a device is online,
or cover traffic. Private information retrieval for history would hide which
page is read; at these sizes it costs more bandwidth and CPU than a small
node has, and is left as research.

### 5.4 The trust screen

A member sees this once when a guild they are in gains its first node, when
they join a guild that has nodes, and whenever they open **Guild → Nodes**.
It is drawn from the owner's signed records by the member's own client, so no
node and no bridge can alter it.

> **Benzene uses 2 nodes**
>
> Nodes are machines chosen by the owner, Mira. They keep this guild's
> history and files available and deliver messages when people are offline.
>
> **They can't** read messages or files, post as anyone, or change who is in
> the guild or who runs it. Everything they hold is encrypted on your device
> first.
>
> **They can see** your IP address while you are connected, when you are
> online, how much you send and fetch, and an ID that stands for you in this
> guild only. They don't get your account, your name or the member list.
>
> If a node stops working or misbehaves, the worst it can do is stop
> serving. Concord checks each node against the others and tells you.
>
> *Rented machine, Frankfurt* · run by the owner
> *Sami's PC* · run by Sami
>
> [ Use nodes ]   Connect only to members directly

Choosing **Connect only to members directly** keeps that device out of every
node's sight. It then gets what the mesh and other members can give it, as
in a guild with no nodes, and the screen says what that means for this
guild: *"History and files will load only while members who have them are
online."*

Further lines appear only when true:

- *"New members can read this guild's whole history."*
- *"This node's machine also runs the guild's bridge, which can read the
  channels it mirrors."* (section 8.1)
- *"Large files may be fetched directly from a storage provider chosen by
  the owner, which then sees your IP address."* (section 3.7)
- *"A node was removed for misbehaving on 3 May."*

## 6. Performance targets

Targets are for a node of 2 vCPU and 4 GB on a 1 Gbit/s port, members on the
same continent, a guild of 10,000 members with 5,000 devices attached. Each
has a test named in section 9. The resource figures are *estimates*.

### 6.1 Message fan-out

| Measure | Target |
|---|---|
| Sender's device to an attached device on screen, median | 200 ms |
| The same, 99th percentile, at a burst of 20 messages a second | 1 s |
| Sender's device to a device on another node | add 100 ms |
| Messages lost by an attached device during a burst | none; a gap in the node's numbering is refetched within 2 s |

Arithmetic: a padded entry with framing is about 600 bytes. One message to
5,000 devices is 3 MB out. A busy guild averaging one message every two
seconds sends 1.5 MB/s, about 4 TB a month, if every attached device takes
every body. So **a device in the background is sent heads and no bodies**: a
16-byte counter per lane every few seconds, and the entries when it comes to
the foreground or when an entry carries its mention tag (a keyed hash of the
mentioned account under the guild key, which the device registers with the
node and the node cannot turn back into an account). With a
third of attached devices in the foreground the same guild uses about 1.3 TB
a month.

### 6.2 A new member's first screen

| Measure | Target |
|---|---|
| From opening an invite to the landing channel drawn with its last 50 messages, names and avatars: desktop, broadband | 2 s |
| The same on a phone on mobile data | 4 s |
| Bytes needed for it | under 500 KB |
| Independent of the guild's size | Yes, by construction |

What is fetched, in order: the node list and heads (1 KB); the device's wrap
and proof (1 KB); the owner-signed state snapshot, which is the guild's
profile, channels, roles and emoji index without the roster (50 to 200 KB);
the last 50 entries of the landing lane (30 KB); profile cards for their
authors (about 150 KB). The member list, the rest of the lanes and the
archive follow in the background in the order PERSONAL-INVITES.md 5.2 sets.

A state snapshot is signed by the owner or a moderator and names the log
head it was folded at. A phone trusts it as it trusts the owner. A desktop
replays the logs behind it in the background and says so if they disagree.

### 6.3 History, the member list and search

| Measure | Target |
|---|---|
| One page of 100 messages from a node, 95th percentile | 300 ms |
| Scrolling back at reading speed | never waits: two pages are fetched ahead |
| Catch-up after a week away, 50,000 new messages | 10 s on broadband; the open channel is current in 1 s |
| Whole text history of Benzene to a new device | under 1 minute on broadband |
| Member list: first screenful in a guild of 50,000 | 500 ms; the names index (about 2 MB) follows in the background |

Search stays on the device, because a node cannot read. A desktop holds the
whole text and searches all of it. A phone in a very large guild holds a
window (a year by default) and says so under the results: *"Searching the
last 12 months on this phone."* The search index of PERSONAL-INVITES.md 5.4
applies unchanged.

### 6.4 Media

| Measure | Target |
|---|---|
| Placeholder | drawn with the message, no fetch |
| Preview after scrolling into view, 95th percentile | 300 ms |
| Video: time to first frame after pressing play | 1.5 s |
| Large-file throughput | the slower of the member's link and the sum of R nodes' uplinks |
| Upload of a 25 MB file to *"Stored on 2 nodes"* on a 20 Mbit/s uplink | 15 s |

### 6.5 What a node needs, and what it costs

| Guild | CPU | RAM | Disk | Traffic a month | A small rented machine, typical list price late 2026 |
|---|---|---|---|---|---|
| Benzene: hundreds of members, 17 GB | 1 vCPU | 1 GB | 40 GB | under 200 GB | 5 to 8 USD |
| 10,000 members, 200 GB of files | 2 vCPU | 4 GB | 250 GB, or 40 GB and a bucket | 1 to 4 TB | 15 to 30 USD a node |
| 50,000 members, 2 TB of files | 4 vCPU | 8 GB | 100 GB and a bucket | 5 to 20 TB | 40 to 80 USD a node, and 10 to 50 USD for the bucket |

The prices are orders of magnitude from memory of common offers. The owner's
dashboard never quotes a price; `docs/RENDEZVOUS.md` is the place for how to
choose a machine.

Where the numbers come from: memory is dominated by connections, budgeted at
64 KB each (5,000 attached devices: 320 MB); CPU by transport encryption of
fan-out, which at 3 MB a message is small beside what one core can seal in a
second; disk by files. If measurement shows the transport's cost per
connection well above the budget, the member-to-node stream moves to a
leaner framing on the same port. That decision belongs to slice F1.

A node enforces its own limits whatever the list says: `--max-disk`,
`--max-rate` and `--max-members` are the operator's, and the owner sees them
as the capacity on offer.

## 7. Running a node

The owner's standard for this part is that it has no gaps: no step that
needs a search engine, no state the dashboard cannot explain, no message that
says less than it knows.

### 7.1 `concord --node`

A fourth headless mode beside `--status`, `--serve` and `--bot`. It has no
account: its data directory holds a node key, sealed logs and files, and
nothing a person would recognise.

| Command | What it does |
|---|---|
| `concord --node install` | Sets the machine up as a node: a dedicated system user, the data directory, a hardened systemd unit, the firewall rule if a known firewall is active, and automatic updates. Starts the node and prints its node code. Run as root, once. |
| `concord --node` | Runs a node in the foreground from `CONCORD_HOME`. What the unit runs. |
| `concord --node code` | Prints a fresh node code for the owner of another guild to paste. |
| `concord --node status` | One screen: reachable or not and why, guilds served, disk, attached devices, traffic, version. |
| `concord --node set-store` | Moves file storage to a bucket (section 3.7). |
| `concord --node adopt <code>` | Accepts a new owner after an heir's claim (section 4.4). |
| `concord --node leave <guild>` | The operator's own exit: stops serving a guild after offering its share to the other nodes. |
| `concord --node uninstall` | Stops, removes the unit, and deletes the data only when asked a second time. |

### 7.2 On a rented machine

Two commands, the second of which is the only one that does anything:

```sh
curl -fsSLO https://github.com/ZahakJ/concord/releases/latest/download/concord-linux-amd64
chmod +x concord-linux-amd64 && sudo ./concord-linux-amd64 --node install
```

The exact file names are whatever `docs/RELEASING.md` publishes when the mode
ships. The installer checks its own signature against the release key built
into every Concord binary before it changes anything, and then prints:

```
Concord node installed.

  Reachable:  yes, directly (203.0.113.7, port 4002, TCP and UDP)
  Disk:       74 GB free. This node will use up to 60 GB.
  Updates:    automatic

Paste this node code in Concord: Guild settings → Nodes → Add a node

  CN1-7KQ2-M4XD-…-9TZP

It works once and for 24 hours. For another: concord --node code
```

If the machine is not reachable the installer says which of the usual three
causes it found (a provider firewall, a local firewall, a port in use) and
what to change. It does not print a code for a node nobody can reach without
saying so.

The unit follows the rendezvous unit in `docs/RENDEZVOUS.md`: a dedicated
user, `StateDirectory`, `ProtectSystem=strict`, `ProtectHome=yes`,
`PrivateTmp=yes`, `NoNewPrivileges=yes`, `Restart=always`. The node needs its
data directory, one port, and nothing else from the machine.

**Updates.** A node checks for a signed release as the desktop app does
(`internal/bridge/selfupdate.go`) and installs it within a day. Before
restarting it asks the guild's other nodes; it waits if one of them is down
or mid-restart, so a guild's nodes never update at the same moment. A node
serves members one release older and one newer than itself. The owner's
dashboard shows each node's version and offers **Update now**. An operator
who prefers to update by hand sets `--no-auto-update`, and the dashboard then
shows *"Updates by hand"* against that node and warns when it falls two
releases behind.

### 7.3 On the owner's own computer, or a friend's

**This computer.** *Guild settings → Nodes → Add a node → Use this computer.*
The desktop app starts the node as a child process, as it will the bridge,
with its own data directory under the app's. No terminal. The app says what
this is worth: *"This computer will serve Benzene while it is on and Concord
is running. For a guild that is always available, add a machine that stays
on."*

**A friend's machine.** The friend runs the install, or presses **Host a
node for someone** in their own desktop app, and sends the owner the node
code, over Concord for preference. The friend is the node's operator: he
sets how much disk and traffic it may use, can stop at any time, and learns
what section 5.1 lists. The trust screen names him.

A phone cannot be a node.

### 7.4 The owner's screen

**Guild settings → Nodes**, the same on desktop and phone. It talks to the
nodes directly from whichever device it is opened on and needs no other
device of the owner's to be on.

**Adding.** One field: *Paste a node code.* The app dials the node, checks
its key against the code, and shows what it found before anything is signed:

> **Add this node to Benzene?**
> Reachable directly · 74 GB free, offers 60 GB · version 0.74
> Name it: [ Rented machine, Frankfurt ]
> Run by: (•) me  ( ) someone else: [ ]
> It will hold a full copy of the history and about half of the files
> (8.3 GB). Catching up will take about 25 minutes.
> [ Add node ]

After **Add node**: a row with a progress line, *"Catching up: history done,
files 3.1 of 8.3 GB"*, then *"Serving."* Members' clients start using it when
it is serving and not before.

**The dashboard.** One line at the top that is always a whole sentence:

- *"Benzene is safe on 2 nodes. Every file has 2 copies."*
- *"Benzene is on 1 node. Add a second so that a failure loses nothing."*
- *"1,204 files have one copy while Sami's PC is unreachable. Copying them
  now: about 20 minutes."*
- *"No node is reachable. Members are connecting to each other directly."*

Then one row per node:

| Shown | Example |
|---|---|
| Name and operator | Rented machine, Frankfurt · you |
| State | Serving · Catching up 62% · Behind by 40 s · Unreachable since 14:02 · Full · Leaving 80% · Updates by hand · Misbehaving |
| Disk | 31 of 60 GB |
| Attached now | 212 devices |
| Traffic this month | 84 GB |
| Last checked | Files verified 2 days ago, none missing |
| Version | 0.74 · up to date |

A row opens to its history (when it was down, what was repaired), its roles,
its limits, and three actions: **Move its data to another node**, **Remove**,
**Update now**. Every state has a line saying what it means and what, if
anything, to do. *Misbehaving* opens the evidence in words: *"On 3 May at
14:02 this node gave two members different versions of #general. Concord
kept both signed statements. Remove it."*

**Removing.** *"Remove Sami's PC? Its files will be copied to the other
nodes first (about 12 minutes). Members will not notice."* If the node is
unreachable: *"Sami's PC cannot be reached. Every file it held has a copy on
another node. Remove it now?"*, or, when that is not true, the count of files
that would be left with no always-on copy and where the other copies are.

**Alerts** reach the owner as a notification on every device he has, in
words, at most one per node per state change, and never for a blip under ten
minutes.

### 7.5 What members see

Almost nothing, by intent. The trust screen (section 5.4) once. A quiet line
in a message's details, *"Stored on 2 nodes."* A line in the channel header
only when something is wrong for them: *"Connecting to members directly:
this guild's nodes are unreachable."* **Guild → Nodes** shows any member the
list, each node's state and the trust text, without the owner's controls.

### 7.6 Microcopy rules

- Say *node*, never *server*, in the guild's own screens. A node is described
  as *a machine that stays on*.
- State what is true now and what will happen next, with a number: a size, a
  count or a time.
- Never show a hash, a key or a peer id outside **Details**.
- No screen waits on a spinner without saying what it is waiting for and for
  how long.
- Errors name the cause and the next action: *"This code was already used.
  Ask for a new one: `concord --node code`."*

## 8. Interplay with the bridge, linking and personal invites

### 8.1 The bridge

`concord --bridge` (DISCORD-BRIDGE.md 1.1) needs a machine that stays on, and
so does a node, so they will often share one. They stay two processes with
two data directories, and the difference between them is the point: **the
bridge is a member and reads the channels it mirrors; the node is not and
reads nothing.** `concord --node install --with-bridge` installs both units
and then runs the bridge's own setup.

Consequences:

- The trust screen adds its line about that machine (section 5.4). Whoever
  has root on it can read what the bridge reads. An owner who wants a
  ciphertext-only machine runs the bridge elsewhere.
- The bridge deposits mirrored messages on nodes like any member, and
  uploads mirrored files to them. Its own pool of pinned files
  (DISCORD-BRIDGE.md 6.3, 20 GiB by default) is then a staging area: a file
  is unpinned once a node has answered an audit for it.
- The bridge's status record is in the state lane, so the status page loads
  from a node when the bridge's machine is down, and says how old it is.
- A bridge is the natural holder of an issuer key on an always-on machine,
  which keeps ticket renewals flowing while every person is offline. It is
  offered as a switch in the bridge's settings, off by default, because it
  gives the bridge's machine the power to issue tickets.

### 8.2 Linking

The link table of a migrated guild (MIGRATION-DISCORD.md 2) is guild state,
sealed, and nodes carry it without reading it. Three things improve and none
of the decisions move:

- A claim is deposited in the state lane and waits there. The owner's client
  finds it when it next comes online, from any device, with no need for the
  claimant to be online at the same time.
- A newly linked member's old messages are in the archive pages the nodes
  hold, so *Take me there* works with no member online.
- Confirming and unlinking remain the owner's signatures. A node cannot link
  anyone to anything.

### 8.3 Personal invites

Redemption stays with the invite host (PERSONAL-INVITES.md 4.6): one named
device that holds the registry of codes. A node cannot hold the registry,
which is secrets, and this design does not change a reviewed mechanism to
make it try. What nodes add:

- **A queue instead of a failed dial.** When the host is not reachable, the
  joiner's client deposits its redemption request on a node, sealed to the
  host's key. The joiner sees *"You're in line. Benzene's host will let you in
  when it is next online, and Concord will tell you."* The host drains the
  queue when it starts. The request is as authentic as a direct one, since
  the proof inside it binds the host's key.
- **The archive, at once.** After admission the priorities of
  PERSONAL-INVITES.md 5.2 are served by nodes: the join response names them.
  The owner's machine stops being the first and only source of 660 pages.
- **A stronger brake for unconfirmed links.** PERSONAL-INVITES.md 5.3.1
  limits an unconfirmed account to the pages it reads (60 an hour, 150 in
  all), counted by each serving peer separately, so the bound multiplies by
  the number of holders. With nodes, an unconfirmed account is issued a
  *limited* ticket, the owner's client marks archive pages as such when it
  uploads them, and the nodes share one counter per ticket. The ticket is
  replaced with a *member* ticket on confirmation. Members who also hold
  pages keep their own counters as now.
- **A host that is always on.** The invite host can be a headless process of
  the owner's on the node's machine. Like the bridge it is then a member
  process on that machine, with the same line on the trust screen, and
  moving the host there is the export and import PERSONAL-INVITES.md 4.6
  describes.

Open invites (section 2.6) are a separate mechanism for public guilds and
never carry an archived identity.

## 9. Build order

Small slices, each shippable, each with its tests named. **[SR]** marks a
slice that is reviewed for security before it is built and again before it
ships. Tests that start real peers are skipped under `-short` and run in the
nightly integration job, as the repository requires.

### 9.1 The first useful slice: one always-on node for Benzene

Slices N1 to N4 together. One node, on a rented machine or the owner's
computer, holding Benzene's archive pages and all its files, with the owner's
screen and the members' trust screen. No new cryptography for content: every
object in this slice is already sealed and content-addressed today. After it,
a member who joins at 3 a.m. gets the archive and every picture with no other
member online. Live history joins it with H1 and H2.

| Slice | What | Tests |
|---|---|---|
| **N1 [SR]** | Node key and sealed store; `concord --node`; node codes; the service key and `node_authority`; the signed node list as a governance operation and as bytes for nodes; tickets, classes, revocation; the per-guild pseudonym endpoint | `TestNodeListOnlyFromCurrentOwner`, `TestNodeListHeldAcrossHandover`, `TestNodeListRawBytesRoundTrip`, `TestTicketRefusedAfterRevocation`, `TestTicketFromRemovedIssuerRefused`, `TestNodeServesNothingWithoutTicket`, `TestPseudonymDiffersPerGuild`, `TestNodeNeverSeesAccountPeerID` |
| **N2** | Blob, chunk and archive-page storage on a node; clients upload on send and ask nodes first on fetch; quotas; the owner's *Send everything to the nodes* for an existing archive | `TestNodeBlobRoundTrip`, `TestNodeRejectsWrongHash`, `TestClientDiscardsAlteredBlob`, `TestFetchFallsBackToMembers`, `TestUploadQuotaPerAccount`, `TestArchivePagesServedWithOwnerOffline` (integration), `TestLargeFileResumesAcrossNodeRestart` |
| **N3** | Guild settings → Nodes: add by code, the dashboard for one node, remove; the trust screen and the opt-out | `nodes-add-by-code.spec`, `nodes-dashboard-states.spec`, `nodes-trust-screen.spec`, `TestOptOutDialsNoNode`; screenshots of every state read by a person |
| **N4** | `--node install`, the unit, reachability diagnosis, signed self-update, `status`, `uninstall` | `TestInstallerVerifiesSignature`, `TestInstallIsIdempotent`, `TestUnitHardeningFlags`, a container job that installs, enrols, reboots and checks the node is serving |

### 9.2 History on a node

| Slice | What | Tests |
|---|---|---|
| **E0** | Measurements only: the vendored MLS library at 1,000, 15,000 and 75,000 leaves (join size and time, removal size and time, memory) | `BenchmarkMLSJoin`, `BenchmarkMLSRemove`, with results recorded in this document |
| **H1 [SR]** | Guild keys, generation 1 through MLS, the flat grant, rotation on removal, the chain to earlier generations and the cut (migration stage 1) | `TestGuildKeyGrantMatchesRoster`, `TestGrantWithExtraRecipientNeverUsed`, `TestRemovedMemberCannotOpenNextGeneration`, `TestNewMemberWalksBack`, `TestHistoryCutStopsWalk`, `TestDeterministicSealDedupes` |
| **H2 [SR]** | Lanes on a node; the audit of which actions are signed, and signatures added where missing; deposit after send; catch-up from a node; authors' message chains; drop requests | `TestNodeEntryNeedsAuthorSignature`, `TestForgedEntryFromMemberRefused`, `TestCatchUpFromNodeAlone` (integration), `TestAuthorChainShowsHole`, `TestDropOnlyByDepositorOrModerator`, `TestOldBuildMessagesReachNodeViaPeer` |
| **H3 [SR]** | Signed heads, consistency proofs, heads carried in messages, evidence records, the *Behind* and *Misbehaving* states | `TestRollbackIsProved`, `TestEquivocationIsProved`, `TestHonestNodeCannotBeFramed`, `TestStaleNodeMarkedBehind`, and the model of section 4.6 |
| **H4** | State snapshots; the first-screen path; history paging with look-ahead | `TestFirstScreenUnder500KB`, `first-screen-timing.spec` against section 6.2, `TestSnapshotDisagreementReported` |

### 9.3 Delivery

| Slice | What | Tests |
|---|---|---|
| **F1** | Attached mode: the stream, batching, padding, heads-only for background devices, nodes bridging the gossip mesh; the load generator | `TestFanout5000Attached` against section 6.1, `TestNoLossUnderBurst`, `TestBackgroundDeviceGetsHeadsOnly`, `TestMeshCarriesWhenNodeWithholds` |
| **F2** | Presence slots and beacons; typing and call signalling through nodes | `TestPresenceSlotUnlinkableWithoutGuildKey`, `TestBeaconExpires`, `TestTypingNeverStored` |
| **F3 [SR]** | The commit register for guilds that keep MLS | `TestConcurrentCommitsOneWins`, `TestDoubleReceiptIsEvidence` |
| **F4** | Wake for phones: a node asks the rendezvous for a contentless wake by an opaque handle the device registered | `TestWakeCarriesNoGuildOrSender` |

### 9.4 More than one node

| Slice | What | Tests |
|---|---|---|
| **R1** | Placement, R copies, forwarding on write, reading down the ranking | `TestPlacementSameOnEveryClient`, `TestListChangeMovesAboutOneNth`, `TestReadSurvivesOneNodeDown` |
| **R2 [SR]** | Inventory exchange, standing in, audits, leaving, *Move to another node*; the model of the placement safety property | `TestRepairRestoresR`, `TestStandInAfterAnHour`, `TestAuditCatchesLostObject`, `TestLeaveNeverDropsLastCopy`, `TestMoveGuildEndToEnd` (integration) |
| **R3 [SR]** | Handover and heir: succession, `--node adopt` | `TestSuccessionFollowed`, `TestFalseSuccessionOnlyDeniesService`, `TestHeirAdoption` |
| **R4** | The dashboard for several nodes; rolling updates; alerts | `nodes-dashboard-multi.spec`, `TestNodesNeverRestartTogether` |

### 9.5 Media

| Slice | What | Tests |
|---|---|---|
| **M1** | Placeholders in messages; previews on every node; the importer's previews for archives | `TestPlaceholderInSignedBody`, `TestOldBuildIgnoresPlaceholder` |
| **M2** | Per-device and per-guild caps; evict only what a node has proved it holds | `TestNeverEvictLastKnownCopy`, `TestCapHonoured` |
| **M3 [SR]** | Renditions on the sending device; the rider; playback by chunk | `TestRenditionRiderShape`, `TestOldBuildPlaysFirstFile`, `TestRenditionSkippedOnBatterySaver`; the review covers the encoder reading hostile video |
| **M4 [SR]** | Bucket storage for a node; later, direct links | `TestBucketObjectNamesKeyed`, `TestBucketCredentialsNeverLeaveNode` |

### 9.6 Large guilds

| Slice | What | Tests |
|---|---|---|
| **E1 [SR]** | The Merkle grant, lazy wraps, bucketed lookups (stage 2) | `TestWrapProofVerifies`, `TestGhostPositionDetected`, `TestDisplacedMemberRaisesAlarm` |
| **E2 [SR]** | The membership log; `guild_mode`; live traffic under guild keys; retiring the MLS group (stage 3) | `TestMembershipLogMatchesCommits`, `TestBackdatedAdmitDoesNotCount`, `TestModeSwitchIsOneWay`, `TestGuildOf50000Simulated` (nightly) |
| **E3 [SR]** | Open invites for public guilds | `TestOpenInviteAdmitsWithNobodyOnline`, `TestWithdrawnInviteCannotReadNextGeneration` |
| **P1 [SR]** | A privacy pass over the whole: what a node's logs contain after a scripted week, compared line by line with section 5.1 | `TestNodeLogContainsOnlyDocumentedFields` |

Section 8 needs no slices of its own beyond: the queue for personal invites
(with H2), the limited ticket (with N1 and N2), and `--with-bridge` (with the
bridge).

## 10. Open questions for the owner

Each has a recommendation. Nothing in N1 to N4 waits on any but questions 3,
5 and 12.

1. **When does a guild leave MLS?** *Recommendation:* keep MLS under 2,000
   devices; propose large-guild mode there and again at 5,000; never switch
   on its own. Confirm the numbers after E0.
2. **Can new members read the past by default?** In a guild with nodes,
   *recommendation:* yes, the whole history, with the owner able to cut it;
   said on the trust screen. This is what gives up forward secrecy
   (section 2.3).
3. **Should members meet nodes under a per-guild identity,** at the cost of
   an extra endpoint per guild on each device? *Recommendation:* yes, from
   N1. Retrofitting it later means every node has already seen every account.
4. **How many copies?** *Recommendation:* history on every node, files on
   two, three offered.
5. **May friends run nodes?** *Recommendation:* yes, named on the trust
   screen as the operator, with the limits in their hands.
6. **May a member refuse nodes?** *Recommendation:* yes, per guild, with the
   cost stated.
7. **Open invites that admit with nobody online** (section 2.6).
   *Recommendation:* build last, for public guilds only, after its own
   review. Personal invites keep their host.
8. **The bucket.** *Recommendation:* behind a node first; direct links later
   and off by default.
9. **Transcoding.** *Recommendation:* renditions on the sender's device
   only. No rendition helper until members ask for one, because it puts a
   reader on an always-on machine.
10. **Node updates.** *Recommendation:* automatic and rolling by default; an
    operator may opt out and the dashboard says so.
11. **Upload limits in a guild with nodes.** *Recommendation:* 500 MiB a
    file and 2 GiB a day per account by default, the owner's to change.
12. **Benzene's first node: where?** *Recommendation:* a small rented
    machine with 40 GB of disk as the always-on copy, and *Keep all media on
    this computer* on the owner's desktop as the second. Add a second node
    when R1 and R2 ship.
13. **One node, several guilds?** *Recommendation:* yes; the operator issues
    one code per guild and sets each guild's share. No public directory of
    nodes.
14. **Ticket issuing while everyone is offline.** Tickets last 90 days, so
    this matters only for a guild whose every moderator is away for two
    months. *Recommendation:* offer the bridge's machine as an issuer
    (section 8.1), off by default.
15. **A staff MLS group beside guild keys** (option D). *Recommendation:*
    not now. Revisit if moderators' channels in large guilds need forward
    secrecy that restricted channels do not give.
