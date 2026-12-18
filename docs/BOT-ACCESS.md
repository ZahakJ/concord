# Bot access: default-deny

A design, not yet built. It answers a request from the Workshop: a bot should
read a channel only if somebody let it into that channel. Today it is the
other way round. A guild is one MLS group, a bot is a member of it, and a
member reads every channel that is not restricted (`DESIGN.md` §7.7).

The verdict is at the end of §1, the mechanism in §3, and the proposals that
came with the request are judged one by one in §12.

## Contents

1. What is asked, and the verdict
2. Threat model
3. Mechanism
4. Governance
5. Commands and interface
6. Migration and mixed versions
7. Unmarked bots
8. The audit view
9. Agents and direct messages
10. Slices, tests, and what a model should prove
11. Open questions for the owner
12. Appendix: the proposals, judged

---

## 1. What is asked, and the verdict

**The ask.** Bot access becomes default-deny: an account the owner has marked
as a bot (`bot_mark`) reads a channel only if that channel's access allows
it.

**Is it worth doing?** Yes. A bot is a program on somebody's machine, often
with a language model and a network connection behind it. What it can read,
its host, its logs, its model provider and anyone who can inject a prompt
into it can read too. Its job usually needs two or three channels. Today the
only way to hold it to those is to restrict every other channel by hand and
never forget one; `CHANNEL-PANELS.md` §12.1 already records that "one
forgotten channel undoes it". Least privilege should be the resting state.

**Adopt the goal, adapt the mechanism.** The sketch that came with the
request gives every open channel its own §7.7 key once a guild has a marked
bot. That is correct and it is the simplest thing to explain, but its cost
grows with channels times members and is paid on every human join and leave,
not only when a bot comes or goes (§3.2). The design here keeps §7.7's
machinery and its sender rule and changes what a key is for: one key per
*audience* (the members, plus a given set of bots) instead of one per
channel. Guilds usually have one to three audiences, so the cost stops
depending on the number of channels.

**In one paragraph.** The owner signs one record, `bot_access`, that says
"bots are denied by default" and lists, for each bot, the channels it may
read. While the guild has a marked bot, every message is sealed under the
key of its channel's audience before it enters the guild's MLS envelope, and
a bot holds only the keys of audiences it belongs to. Nothing changes in a
guild until its owner signs the record, and nothing changes on upgrade.

**What it does not do**, stated before anything else: it does not hide
metadata (§2.2), it does not bind an account the owner never marked (§7),
and it takes nothing back that a bot has already received.

---

## 2. Threat model

### 2.1 What a marked bot can read today

A marked bot is a guild member in every cryptographic sense. In a guild with
no restricted channels it holds the epoch secrets and so has, or can ask
for:

| What | How it gets it |
|---|---|
| Every message in every open channel, with edits, deletions, reactions, pins, polls, threads and forum posts | live, in the MLS group |
| The history of those channels from before it joined, as far back as any member keeps it | history sync serves any member |
| Files and attachments of open channels | the blob's key rides in the message; the ciphertext is served to guild members |
| Panels and their cells | `panel_cell` frames, and panel sync |
| Typing, delivery and read receipts | side topics and guild-meta frames, in the clear to members |
| Voice: who sits in which voice channel, and the call signalling of open channels | voice topics. The headless binary has no media stack and refuses the calls, but a modified one that holds the signalling can join a call in an open channel and hear it |
| The member list: accounts, account keys, device peer ids, profiles, nicknames, activity and presence, stories | roster, `profile` and `activity` frames |
| Members' network addresses, and when each is online | it is a peer in the guild's gossip mesh |
| The governance log: roles and who holds them, bans, kicks, mutes, every channel's access record, every bot mark | `gov_op` frames; the log is the guild's |
| The channel list: names, topics, categories, forum tags and banners, thread titles, events and RSVPs, emoji, saved GIFs | guild-meta frames classed public in `chanaccess_lanes_test.go` |
| Imported archives | owner-signed, public to members |

It reads no direct message it is not in. Those are other groups.

A restricted channel that keeps bots out (§7.7) takes away the first six
rows for that channel and nothing else. Its name, its existence, its access
record and the titles of its threads stay visible, and so does the traffic:
a sealed frame names its channel in the clear and MLS names its sender, so a
bot shut out of a channel still learns who posted there, when, and roughly
how much.

### 2.2 What default-deny changes, and what stays visible

With the design of §3 in force, a marked bot that the owner has granted
nothing reads no message, file, panel, receipt, typing signal or call
signalling in any channel.

It still sees everything in the last five rows of the table: members,
addresses, presence, the governance log (which now includes the list of
which bot reads what), the channel list and thread titles, events, and
imported archives. Those lanes are public to members by an earlier decision
and this design does not reopen it. Typing and voice presence, which travel
on per-channel topics, are sealed. Traffic itself stays visible: a channel's
messages are published on that channel's own topic, which any member can
derive, so a bot that listens on a topic it may not read still learns that
the channel is active, when, how much, and from which members' devices. A
sealed frame names its audience and not its channel (§3.4), but that hides
the channel only on the lanes all channels share (guild meta, sync), not on
a per-channel topic.

### 2.3 What it stops when the operator controls the bot's device

Assume the worst about the bot's machine: the operator has every key the
bot's account holds and runs a modified binary.

- **Stopped.** Reading anything sealed for an audience the bot is not in.
  That is a matter of which keys were wrapped to its account. No behaviour
  of the bot's binary enters into it. Posting where it cannot read is
  stopped too: it has no key to seal with, and an unsealed frame from an
  account that may not see the channel is dropped by every honest receiver.
- **Not stopped.** Keeping, copying or publishing what it was allowed to
  read. Keeping what it received before the rule was turned on, or before
  a grant was withdrawn. Reading everything in §2.2. Reading whatever a
  member forwards to it.
- **Out of reach.** An operator who does not declare the account a bot and
  whom the owner does not mark. To the guild that account is a person
  (§7). Default-deny is a rule about marked accounts.

So the adversaries this is built for are the ordinary ones: an honest bot
on a host that gets compromised; an agent talked into leaking by a message
it was shown; a model provider or a bridge's far side that sees whatever
the bot sees; an operator who was admitted as a bot in good faith and is
curious. Against each, the loss is bounded to the channels the owner chose.
Against a member who lies about being a person it does nothing, and the
defence there remains a restricted channel that names its readers.

---

## 3. Mechanism

### 3.1 What cannot be avoided

Every member of an MLS group holds the epoch secret, so nothing sealed only
for the group is hidden from a bot in it. To keep a member from reading
some content, either that content is encrypted under a second key the
member lacks, or the member is not in the group. Every option below is one
of those two.

**The layering.** Both keys sit inside the guild's MLS group. A grant, a
sealed frame and everything else of this design travel as MLS application
messages, so nobody outside the group sees a byte of them, and the group
keeps its own forward secrecy and post-compromise recovery against the
network. The inner key, a channel's or an audience's, has one job only: to
separate the group's members from each other, so that a member holding every
epoch secret still cannot open what was sealed for an audience it is not in.
That is why a wrap needs no forward secrecy of its own (a member removed
from the group loses the outer layer at the next epoch), and why the cost
of an inner key is counted in members, not in network observers. The design
is sound for that reason, and only for that one: the inner layer is never
asked to protect anything against someone outside the group.

### 3.2 Options

Costs are for a guild of N people and C channels. One §7.7 wrap is 48 bytes
plus the recipient's fingerprint, about 73 bytes in a grant; minting costs
one X25519 operation per recipient, measured at 37 µs each on a desktop
(74 ms for 2,000), and opening one's own wrap takes 68 µs. Sealing a 1 KB
message under a key already held takes about 1 µs, so the cost of every
option is in distributing keys, not in using them.

**A. A key per channel** (the sketch). Each open channel is treated as
"everyone except bots" and gets a §7.7 key wrapped to the N people.

- Security: sound. It is §7.7 with the rule that a channel with no record
  denies bots.
- Cost: the sender rule uses a key only if its recipients equal the allowed
  set exactly, so *any* join or leave retires every key in the guild, and
  each channel mints again at its next send: C × N wraps per membership
  change, and again every seven days for rotation. Threads have keys of
  their own, so an active forum multiplies C. At N = 50 and C = 30 that is
  110 KB of grants per change, which nobody will notice. At N = 2,000 and
  C = 40 it is 5.8 MB and three seconds of minting, per join, delivered to
  every phone. The existing limits (64 grants a burst, then one every two
  seconds per minter; 1,024 grants and keys a guild) were sized for a few
  restricted channels and would be hit.
- Adding a bot costs nothing (it is in no allowed set). Granting it a
  channel or removing it re-keys the channels it was in.
- Complexity: lowest. Almost no new code beyond the default.

**B. A key per audience** (recommended). Channels are grouped by which
marked bots may read them. The *audience* of a channel is the people of the
guild plus that set of bots, and there is one key per distinct set. Most
guilds have the empty set ("no bots") and one or two more.

- Security: the same rule as A, with one key shared by channels whose
  readers are the same accounts. Sharing loses nothing: a key separates
  those who hold it from those who do not, and for channels with identical
  readers that line is the same line. A bot granted some channels holds
  the key of exactly the audiences it is in, never the "no bots" key.
- Cost: A × N wraps per human leave or removal, where A is the number of
  audiences in use, typically 1 to 3: 146 KB at N = 2,000 and A = 1. A
  human join can cost one wrap per audience (§3.5). Marking a new bot
  costs nothing after the first. Granting a bot a channel moves the channel
  to another audience and costs nothing if that audience already has a
  key. Withdrawing a grant costs nothing either: the channel moves to a
  key the bot never held. Removing a bot from the guild re-keys the
  audiences it was in.
- Complexity: moderate. A second grant form and a new frame header, behind
  the chokepoints §7.7 already has (`channelSeal`, `openChannelFrame`,
  `sealSide`, `sealMetaFor`, the sync and panel sealers).

**C. A second MLS group for the people.** The guild keeps its group; a
second group holds everyone but the bots, and the "no bots" key is that
group's exporter secret, new at every epoch.

- Security: the best of the four. No wraps, forward secrecy and recovery
  from MLS itself, cost logarithmic in N.
- Cost: every admission and removal commits twice. Two commit logs to
  sync, two places for a fork, two epochs that can disagree about who is
  in.
- Complexity: high, and in the part of Concord where the hardest bugs have
  been (commits, forks, a frozen guild). Not now. It is the path for
  guilds of thousands, and B is written so that the source of an audience
  key is one function: wraps today, an exporter later, with nothing above
  it changing.

**D. The bot is not a member.** It holds no epoch secret; members' nodes
carry the allowed channels to it, as a feed's pushes are carried in
`CHANNEL-PANELS.md` §12.

- Security: default-deny by construction, and the only option that hides
  the metadata of §2.2.
- Cost: the bot hears nothing unless a carrier is online; a second
  encryption lane with no forward secrecy; and every bot command that
  assumes membership (roles, moderation, history, files, panels) has to be
  rebuilt over it or dropped, which breaks the rule of `BOTS-PARITY.md`
  that a bot can do what a person can.
- Complexity: highest. Rejected for bots. It stays the right answer for a
  program that only pushes data: that program should be a feed, which
  holds no decryption key at all.

| | Stops a marked bot reading | Per human leave | Per human join | Per bot add | Old builds | New code |
|---|---|---|---|---|---|---|
| A. per channel | content | C × N wraps | C × N | 0 | builds with §7.7 read it | least |
| **B. per audience** | content, and which channel a frame is for | A × N wraps | A × N, or A with §3.5 | 0 | need the new build | moderate |
| C. second group | as B | log N | log N | 0 | need the new build | most of the MLS path |
| D. not a member | content and metadata | 0 | 0 | a carrier | bot features rebuilt | a second transport |

**B is chosen.** A is what to fall back to if B's review finds a flaw: it
is B with every channel its own audience.

### 3.3 The rule

The fold (`chanaccess.go`) gains one record and one gate.

The record is the guild's `bot_access`: whether bots are denied by default,
and for each bot a list of channels, each with the time from which the bot
may read it (0 for all of its history), or the single entry "every
channel".

The gate is asked of a channel and an account:

1. An account that is not marked as a bot passes. A mark held from an
   earlier reign counts as a mark.
2. The owner passes.
3. With no `bot_access` record in the log, every account passes. This is
   today's behaviour, and it is what an upgrade leaves in place.
4. If the record is held (the guild changed owner and the new owner has
   not signed it again) or the owner is disputed, no bot passes.
5. If the record says bots are allowed by default, every account passes.
6. Otherwise a bot passes for a channel the record grants it, for every
   channel if the record says so, and for a thread whose parents are all
   granted to it.

Reading is then what it is today, and the gate as well:
`CanSee′ = CanSee ∧ gate`. A channel's own record still applies, so a
channel that keeps bots out keeps out a bot the table grants, unless the
channel's record names that bot. The new rule can only narrow who reads.
That is the property the tests and the model hold it to (§10).

**Threads, and why only signed parentage counts.** A thread has no grant of
its own, so for the gate "this is a thread of a granted channel" lets a bot
in. Channel records are unsigned, and a forged one could present a private
channel as a thread of a granted one. The gate therefore believes only the
two kinds of parentage a member cannot forge: a thread id that names its
parent (`domain.NewThreadID`), and the owner's `thread_bind`. An older
thread the owner has not bound is closed to bots until it is, and the
owner's client binds the threads of a channel when it grants that channel.
This is the same unsigned record that holds the `a3-sync-gates` branch
back. When channel type, parent and lock time become signed governance,
the binding step can go; nothing here waits for that.

**When a channel is sealed.** A channel is sealed when it is restricted by
its own record, as now, or when some marked bot fails the gate in it. Both
are read from owner-signed ops alone. Neither the roster nor bans and
kicks enter into it, because a ban is a moderator's op and can be
backdated: if a backdated kick of a bot could switch sealing off, a former
moderator could open the guild to a bot that is still in the group. The
consequence is that a guild whose bot has left stays sealed until the
owner unmarks it or turns the rule off, which under B costs one grant per
membership change.

A guild with the rule on and no marked bot seals nothing and pays nothing.
Sealing starts with the owner's first mark, which is signed before the
commit that admits the bot (§7).

### 3.4 Keys, grants and frames

- An **audience** is named by the hash of the sorted fingerprints of the
  marked bots that pass the gate in a channel. Its members are the roster's
  accounts that pass `CanSee′` there. A channel restricted by its own
  record is its own audience and keeps its per-channel key, with the gate
  applied to its allowed set.
- A **grant** is §7.7's grant with an audience id where the channel id
  was. The sender rule is unchanged in substance: a node seals under a key
  only if, by its own fold and roster at that moment, every account the
  key was ever wrapped to is in the audience, every account in the
  audience has a wrap, and the minter is in it. If it holds no such key it
  mints one. An account that declares itself a bot and that the owner has
  not decided on is left out of every audience, as §7.7 already leaves it
  out of channels that keep bots out.
- A **frame** names the audience and the key, and carries the channel id
  inside the ciphertext. A receiver opens it, reads the channel, and drops
  the frame unless that channel belongs to that audience by its own fold
  and the sender may post there. Putting the channel inside keeps it
  out of the shared lanes; on the channel's own topic the topic already
  names it (§2.2).
- **Rotation, complaints, waiting for the log, caps and rate limits** are
  §7.7's, counted per audience.
- **History** is served only to a requester that passes `CanSee′`, and for
  a bot only rows dated at or after the time its grant gives. The filter
  runs on the member that serves, over rows it holds, so the bot's device
  has no say in it. The responder seals under a key wrapped to the
  requester alone. Today it mints for the whole allowed set to serve one
  peer, which at N = 2,000 is 146 KB to answer a single request.
- **Everything else** that asks "may this account read this channel"
  already asks `canSeeChannel`: mailbox deposits, blob scope, voice
  admission, panel sync, typing topics. They take the gate with no change
  of their own.

Some code asks `channelRestricted` to mean "this channel has a limited
readership, so refuse the feature": peeking into a voice channel,
publishing one channel into another, mapping an imported archive onto a
channel. Those must not start refusing in every channel of a guild with a
bot. The builder splits the predicate in two: *restricted* (the channel's
own record) and *sealed* (restricted, or gated), and classifies each
caller. Publishing channel X into channel Y is allowed when every bot that
reads Y also reads X.

### 3.5 A join without a re-key (later, optional)

A person who joins is entitled to the key: history is served to them
anyway. So a join need not retire a key. Any member of the audience may
publish an *extension*, the same key wrapped to the newcomer alone, and the
sender rule reads a key's recipients as the union of its grant and its
extensions. This gives a member no new power: one who holds a key can
already hand it to anyone, and honest senders still refuse a key that was
ever wrapped to an account outside the audience. A join then costs one wrap
per audience instead of N. It is a separate slice, built if measurements in
a large guild ask for it.

### 3.5a Future work: a ratchet on a human leave (not built)

At N = 2,000 a human leave costs one fresh key per audience wrapped to
every remaining member (§10 has the measurements). A large guild could
instead ratchet the audience key on a leave: every remaining member derives
the next key from the current one and the MLS epoch the leave commits, so
nothing is wrapped. The departed member cannot follow, since it lacks the
new epoch. The cost is a collusion window: a member still in the group can
hand the departed one each new epoch's secret, and the inner key would
follow; re-wrapping closes that, ratcheting does not. It is left for a
guild that measures the re-wrap as too slow.

### 3.6 Receiving what was not sealed

§7.7 drops an unsealed message in a restricted channel, because the
channel's readers agreed to read only under its key. For a channel that is
sealed *only* by the gate, that rule would make people lose each other's
messages in exactly the cases that are not attacks: a member on an older
build, or a device that has not folded the owner's first mark yet. The
harm in those cases is already done when the message is sent, since the
bot received it; dropping it at the receiver protects nobody.

So in a gate-only channel an unsealed message from an account that passes
`CanSee′` is accepted and stored with a flag saying it was sent
unprotected. The interface marks such a message, and the audit view (§8)
counts them. A channel restricted by its own record keeps the strict rule.
Likewise a device accepts an audience grant whether or not it thinks the
guild is sealed yet. A grant decides what its holder can open. Whether to
*send* under it is still judged against the device's own fold.

To keep the window small, a device that applies a commit adding an account
runs a governance round before its next send, and waits for it at most
three seconds, the bound §7.7 already uses when a grant names a head it
has not folded.

---

## 4. Governance

**Who decides.** The guild's current owner, alone, for the reason §7.7
gives for channel access: the log has no order beyond what signers claim,
so a moderator's op can be backdated after a demotion, and for access a
backdated op is a leak. The owner's signature cannot be made by anyone
else. A bot is let in by name and never by role, so the documented
residual of role rules (a former moderator backdating a role grant) does
not reach bots.

**Signed how.** One new op type, `bot_access`, in the existing fields of
`govOp`: the canonical record in `Name`, the guild binding in `Color`, a
version in `Seconds`, as `channel_access` does. A new type is safe on the
wire (older builds fold it to nothing and relay it byte for byte); a new
field would not be. The record replaces the previous one whole, so turning
the rule on and granting each bot its channels is a single op and there is
no moment between them. It is refused in replay unless canonical, bound to
this guild, signed by the owner of the day, and within caps: 64 bots, 256
channels a bot, 48 KB.

**Handover and dispute.** `bot_access` is cut by a handover like every
access fact: held, not counted, until the new owner signs it again, and
while it is held no bot passes the gate. The new owner's client re-signs a
table it already held when it folded the handover, by the existing
re-signing path, and lists one that arrived with or after the handover for
the owner to keep or discard. A former owner's late op can therefore close
channels to bots until it is discarded, and can never open one.

**Guilds that cannot use it.** Guilds created before 0.61 fold no access
ops, because their owner is not pinned by the group id. The rule is
unavailable there and the screen says so, as the channel editor does.

**A bot cannot grant itself.** Only the owner's key signs the op. In
addition the call that issues it is closed to bots at the bridge (§5), so
an honest bot binary running on the owner's own account cannot be told to
do it by a message.

---

## 5. Commands and interface

The client stays a view over core calls. Every decision below (who passes,
what would change, what is pre-filled) is computed by the core and
returned as data; no client carries a rule of its own.

| Call | Does | Bots |
|---|---|---|
| `BotAccess(guildID)` | the record as folded; each bot's name, owner, mark, whether it declares itself, whether it is in the guild, the build its devices were last seen on; whether the guild is sealed; how many people were last seen on a build that cannot read sealed channels; and, when no record exists, a suggested one (§6.1) | `call` |
| `SetBotAccess(guildID, record, baseVersion)` | signs a new record; refused if the folded version is not `baseVersion`, so two devices of the owner cannot overwrite each other unseen | human only: which bots read which channels is a person's decision |
| `MemberAccess(guildID, fingerprint)` | the audit query of §8 | `call` |
| `ChannelAccess` (existing) | gains the bots that can read the channel and why | as now |
| `MarkBot` (existing) | unchanged; marking an account that is not yet a member is how the owner approves a bot ahead of its admission | as now |
| `InviteCode` (existing) | gains an optional "for a bot" (§7) | as now |

`docs/BOTS-PARITY.md` and `internal/bridge/botrpc.go` take the new rows.
None of these joins `docs/STABLE-API.md`. The stable calls do not change.
A message row gains one optional field, "sent unprotected", which a lite
client may ignore.

**The interface**, as three places and one mark:

- **Guild settings, Bots.** One row per bot with its owner and a summary
  ("reads 3 channels", "reads every channel", "reads nothing"). Opening a
  bot shows the channel list as a checklist, and for a newly ticked
  channel the choice "from now on" or "including earlier messages". Saving
  shows what changes before it signs, as the channel editor does.
- **Channel settings, Access.** A line "Bots that read this channel", with
  the same toggles seen from the channel's side.
- **Admitting a bot.** The dialog names it as a bot and asks which
  channels it starts with. The default is none.
- **In the channel header**, the bots that can read this channel, so
  people know who is listening before they write.

---

## 6. Migration and mixed versions

### 6.1 Guilds that already have bots

The owner's own bot and the bridge's mirror bot read channels today and
would stop working if the rule simply arrived.

- **An upgrade changes nothing.** With no `bot_access` op in the log the
  gate passes everyone (§3.3, rule 3). No build signs one on its own, in
  any guild that already has a bot.
- **The owner is told once.** In a guild with a marked bot and no record,
  the Bots screen shows what is true today: "these bots can read every
  open channel", by name.
- **Turning it on is one op, pre-filled.** `BotAccess` returns a suggested
  record so that nothing breaks. For each bot it lists the channels it has
  posted in (from this device's history), the channels where a panel lists
  it as a writer, for the bridge every room it bridges (it must read a
  room to post into it), and for a paired agent the channels its owner
  allowed it to answer in. Those are granted with all history, since the
  bot already holds it. The owner edits the list and signs. Grants and
  rule are one record, so no device ever folds the rule without the
  grants.
- **A bot on an old build is named, not broken silently.** A bot whose
  build cannot open audience grants would go deaf everywhere, including
  where it is granted. The screen names such a bot and holds the Save
  button until it has been seen on a build that can, or the owner
  overrides in words.
- **What an honest bot does when it loses a channel.** It drops the keys,
  leaves the channel's topics and deletes the channel's history, as §7.7
  has it do when the owner excludes it by name. If the owner grants the
  channel again, sync serves the history again from the time the grant
  says. It deletes nothing while the record is merely held or disputed.

### 6.2 New guilds

Decided by the owner: opt-in only. A new guild signs nothing at creation,
and no build makes deny the default anywhere. Bots read as any member does
until the guild's owner signs a `bot_access` record that turns deny on, and
the existing per-channel "keep bots out" rule of a restricted channel goes
on working as it does today. Nothing in the mechanism depends on deny being
the default: with no record, rule 3 of §3.3 passes everyone.

### 6.3 Old clients

The rule is a narrowing, so a build that does not know it computes a wider
set: it thinks the bot may read. What follows from that, by build:

| Build | Reads sealed messages | Its own messages | What its user sees |
|---|---|---|---|
| Knows the rule | yes | sealed | everything |
| Has §7.7, not the rule (0.69.6 up to the release before this) | no: it holds the channel for open and refuses the grant | unsealed; bots read them; others show them, marked | its own posts and other old builds' posts; nothing from updated members |
| Before §7.7 | no | as above | as above |

For a person on an old build, turning the rule on makes the guild go
mostly quiet until they update. That cannot be softened from the new side,
because the old build does not know what it is missing. Three things keep
it from being a surprise:

1. **Two releases.** The first ships everything that reads: the fold, the
   audience grants, the tolerant receiver, and `chanSeal: 2` in hello.
   Nothing issues the op (a switch like `CONCORD_CHANNEL_ACCESS`, off).
   The second turns issuing on. By then self-update has moved most devices.
2. **The count.** Before signing, the owner sees how many members, and
   which, were last seen on a build that cannot read sealed channels. It
   is the same count the channel editor shows today.
3. **Nothing is lost between people who updated.** What an old build
   posts is still shown to everyone, marked as unprotected (§3.6).

An old build's post in a gated channel is readable by every bot in the
guild. That leak lasts until the device updates. It is visible on every
message it applies to, and the audit view counts it.

### 6.4 Sync, mailboxes and hosts

A member on an old build that serves history serves what it holds to any
member that asks, a bot included: it does not know the rule. What it holds
of a gated channel is every unsealed row, and that is not only what the
bots already received. A bot admitted after the rule was signed, or granted
a channel "from now on", can ask an old build for the channel's whole
earlier history and be given it. The from-time and the gate are enforced by
the members that know the rule and by nobody else, so they hold fully only
once no member is on an old build. The count the owner sees before signing
(§6.3) is the measure of this as well. A
build that knows the rule serves a gated channel only to a requester that
passes `CanSee′`. Mailbox deposits and blob serving already filter by
`canSeeChannel`. A bot that holds the sync-host permission serves only
channels it can read, as today.

---

## 7. Unmarked bots

A bot that is not marked is, to every device, a person. This is the limit
of the whole design and it cannot be engineered away: an account is a key,
and Concord has no way to tell whether a person or a script is using it.
What can be done is to make the honest path mark every time, and to make
the dishonest path a deliberate act by someone with standing in the guild.

**What already happens.** `concord --bot`, `concord --bridge` and paired
agents declare themselves in their profile and in the join request. The
owner's client marks a declared bot before the commit that adds it. Until
the owner has decided, every honest sender leaves a declared bot out of
wraps.

**What this design adds.**

1. **Mark before admit, for everyone.** With the rule on, an honest client
   that is not the owner's does not admit a declared bot the owner has not
   marked. The request waits, shown to the owner as "a bot is asking to
   join", and the owner's mark (which can be signed for an account not yet
   in the guild) releases it. Without this, the first bot of a guild,
   admitted by a moderator while the owner is away, would arrive before
   any mark exists and so before anything is sealed.
2. **A bot invite.** The owner can make an invite that says "for a bot".
   Whoever redeems it is marked before admission, whether or not it
   declares itself. The bot documentation tells operators to ask for one.
3. **Marking later.** The owner can mark any member at any time. From
   then on it is denied and the audiences re-key without it. What it read
   before stays read, and the screen says so.

**Limits.**

- A modified bot binary that does not declare itself, redeeming an
  ordinary invite, is admitted as a person. Nothing detects it. Hints such
  as "this account has only ever been seen headless" come from the
  account's own hello and can be forged, so they are not offered as
  evidence.
- A moderator on a modified client can admit a declared bot without the
  owner's mark. Other members cannot refuse the commit without forking the
  group. That moderator could also simply forward the channels.
- An operator can hold a second, unmarked account. That is a hostile
  member, not a bot, and the defence is a restricted channel that names
  its readers.
- Only the owner unmarks. A bot cannot unmark itself, and a mark from an
  earlier reign still counts.

---

## 8. The audit view

Asked for alongside the access change: a page per agent or bot that shows
what it can read and where it has posted. It is one small slice after the
access slices, and all of it is computed on the viewer's device. Nothing
new is sent to anyone.

**The query.** `MemberAccess(guildID, fingerprint)` is generic: it answers
for any member, and the bot page is one rendering of it. It returns, per
channel of the guild:

- `read`: whether the account passes `CanSee′`, and why: granted (with the
  "from" time), every channel, open to all, the channel's own rule,
  denied, held;
- `send`: whether it may post;
- `posted`: how many of its messages this device holds in that channel,
  and the time of the latest;
- `unprotected`: how many messages in the channel this device holds that
  were sent unsealed while the channel was gated (§3.6);
- `known`: false when the viewer cannot read the channel itself, in which
  case the counts are unknown, not zero.

A second call, the same query over every guild the viewer shares with the
account, gives the page for an agent that is in several.

**What the page can honestly say, before and after.**

- *Before the rule is on in a guild*, the reading list is already exact as
  a statement of ability: a marked bot can read every channel except those
  whose own record keeps it out. The page says that sentence and lists the
  exceptions. It is exact, but the list is of every channel.
- *After*, the list is the owner's signed grants, and is as exact as the
  fold: what the bot's account holds keys for.
- Either way it shows what the account *can* read, not what it *did* read.
  Concord does not record reads, and a receipt is the reader's own claim.
- The counts are of this device's history. They miss what retention has
  dropped and what was never synced here, so the page says "at least".
  Deleted messages are not counted.
- It covers guilds. Direct messages are §9.

**Opening a channel from the page** shows it filtered to that account's
messages. The filter exists: `SearchMessages` takes `from` and `in`. The
page calls it with an empty query.

The page is open to every member about every member, since it is computed
from what the viewer already holds. A bot may call the query too.

---

## 9. Agents and direct messages

**The proposal.** The audit view cannot see a direct message an agent is in
when its owner is not. So: by default an agent accepts a direct message or
a group only if its owner is a member, and the owner may allow named people
beyond that.

**What exists.** A paired agent already does the first half. `concord
agent` leaves every chat its owner is not in, except its pairing chat and
its own notes (`keepToOwner`, `cmd/concord/agent.go`), and answers only
where its owner said. There is no allowlist: today the owner's presence is
the only way in.

**Is "owner" defined for every bot?**

- *A paired agent:* yes. The owner is the account that founded the pairing
  chat and approved the agent, and the agent stores it.
- *The bridge:* it has an operator (the guild's owner started it, and it
  serves one guild) and no pairing. It has no use for a direct message at
  all, so its rule is simpler: it accepts none.
- *A plain `concord --bot`:* no. It has an operator and a list of
  permitted commands, and nothing in Concord says whose it is. Many such
  bots exist to be written to directly. The rule does not apply to them.

**Enforcement.** The agent's own binary does the accepting and the
leaving. An operator with a modified binary skips it and nothing in the
protocol notices: a direct message is a group of its own, and nobody
outside it learns that it exists. So this is a default of the honest
runtime. It is not a boundary. For the owner's own agents that is enough,
because the owner runs the binary. For somebody else's agent it is their
word. The claim that the audit view becomes "complete by construction" is
true only of the first kind, and the page must say which kind it is
showing.

**What it breaks.** For paired agents, nothing that works today. For plain
bots it would break their main use, which is why it is not extended to
them.

**The allowlist, and its metadata.** If it lived anywhere shared (the
profile, a guild's log) it would publish who the owner lets talk to their
agent. It should be a control line in the pairing chat (`dm allow
<fingerprint>`, `dm deny`), stored by the agent beside its channel policy.
Then the list exists in two places, the owner's devices and the agent's
directory, and travels only inside a two-party encrypted chat. The cost
that remains is that the agent's host holds a short list of the owner's
contacts.

**Can the owner see an agent's direct messages?** Not by reading them
through Concord: the owner is not in the group and holds no key, and that
should not change. But the end-to-end promise of such a chat never
excluded the agent's operator, who holds the agent's device and so its
plaintext. Two honest things follow. A chat with a declared bot should
say so in its header: "This is a bot. Whoever runs it can read this chat."
And the agent can *report* to its owner, over the pairing chat, the chats
it is in (who is in each, and how many messages), with no content. The
audit page shows that list under "reported by the agent", apart from the
part the viewer's own device computed.

**Verdict: adapt.**

- Keep the default as it is for paired agents, and put it under test.
- Add the allowlist as control lines, private to the pairing chat.
- Add the report, and show it as a report.
- The bridge declines every direct message and group.
- Do not apply it to plain bots, and do not describe it as enforcement.

It is slice 7.

---

## 10. Slices, tests, and what a model should prove

Each slice lands on its own and leaves the tree shippable. Slices 1 to 4
are security code and take the security review before they merge.

**1. The fold.** `bot_access`: canonical parse and caps, the gate, signed
thread parentage, the cut at a handover, held and disputed states, the
re-signing path. `CanSee′` behind the existing `CanSee` callers. No
issuing.
*Tests:* the table of §3.3 case by case. A property test over random op
logs: for every account and channel `CanSee′` implies `CanSee`; adding any
op not signed by the current owner never adds a bot to any channel; a
handover never widens. A forged channel record that calls a private
channel a thread of a granted one admits nobody. A bot's own `bot_access`,
a moderator's, a former owner's backdated one, one lifted from another
guild the signer owns: each folds to nothing or to a held record.

**2. Audience keys.** The grant and frame forms, the sender rule, sealing
decided from owner ops only, the tolerant receiver and the unprotected
flag, the governance round after an add, the two predicates (restricted,
sealed) with every caller classified, serving grants wrapped to the
requester, `chanSeal: 2`.
*Tests:* three nodes with a bot, as `restrictedTrio` does today: the bot
opens nothing in an ungranted channel on any lane (message, file, typing,
receipt, voice signalling, panel cell, sync, mailbox), and
`chanaccess_lanes_test.go` fails on a lane nobody classified for the
gate. *Adversarial:* a grant that names the bot in an audience it is not
in is never used to send; a minter outside the audience; a frame whose
inner channel is not in its audience; a frame replayed under another
audience's header; a bot posting unsealed where it cannot read; a bot
asking sync for an ungranted channel, and for rows before its "from"
time; a backdated kick of the bot by a former moderator does not unseal;
a flood of audience grants stays inside the caps. A benchmark at 2,000
members: one leave, one join, one rotation.

**3. Admission.** Mark before admit for non-owners, the pending request,
the bot invite.
*Tests:* a moderator's client holds a declared bot until the owner's mark
arrives; a bot invite marks an account that declared nothing; the first
bot of a guild never receives an unsealed message from an updated device.

**4. Commands, interface, migration.** The calls of §5, the suggested
record, the build counts, the screens, then issuing on in the second
release.
*Tests:* end to end with a real `concord --bot` and the bridge: upgrade
changes nothing; the suggested record keeps both working; un-granting a
channel stops delivery and the bot's copy is deleted; granting it again
brings history back from the chosen time. A mixed-version run with one
node pinned to the previous release: its posts appear marked, it reads
nothing sealed, and nobody else loses a message.

**5. The audit view.** `MemberAccess` and the page (§8).
*Tests:* counts against a seeded history; `known: false` for a channel
the viewer cannot read; the page makes no network call.

**6. Join extensions** (§3.5), if the benchmark of slice 2 asks for it.
*Adversarial:* an extension to an account outside the audience taints the
key for every honest sender.

**7. Agents and direct messages** (§9). The allowlist lines, the report,
the bridge's refusal, the header line on a chat with a declared bot.

**What a later formal model should prove.** Model 3 (`docs/formal/README.md`)
is planned to cover `bot_mark` and agent pairing; this belongs in it. With
the owner's seed never revealed:

- *Secrecy under the gate.* A message an honest, caught-up sender seals
  for channel c is not known to a marked bot B unless the log holds a
  `bot_access` of the current reign granting B that channel (or every
  channel), or the owner unmarked B, or the seed of an account in c's
  audience was revealed.
- *No self-grant.* B is in no audience without an op signed by the owner
  of the day. This holds with B's own seed and any moderator's seed
  revealed.
- *Narrowing.* Every state reachable with the rule is one where each
  account reads a subset of what it reads without it.
- *The cut.* An op signed by a former owner after the handover never adds
  B to an audience.
- *Mark before admit.* If the honest owner admitted a declared bot, its
  mark precedes its first epoch.
- *The sender rule with extensions.* Whenever an honest node sends under a
  key, every account that key was ever wrapped to is in the audience by
  that node's fold.
- *Parentage.* No channel record, by any member, makes B pass the gate in
  a channel it was not granted.

And, kept in the suite as attack traces so that a change which hides them
fails the run: an unmarked bot reads everything; a device that has not
folded the first mark sends one message the bot can read; an old build's
messages are readable by every bot; B learns who is in the guild and when
they are online.

---

## 11. Open questions for the owner

1. **New guilds: deny from creation?** Decided: no. Opt-in per guild, never the default. Bots act
   like any member in every channel, with the exceptions the owner makes:
   the per-channel "keep bots out" rule, and a `bot_access` record the
   owner signs for the guild. No build signs one by default (§6.2).
2. **Offer "every channel" at all?** It keeps a trusted bot working with
   no upkeep, and it is today's behaviour for that bot, including in
   channels made later. Recommended: keep it, as an explicit per-bot
   choice the audit view shows in words, and use it in the suggested
   record only if the owner asks.
3. **A newly granted channel: from now on, or with its history?**
   Recommended default: from now on.
4. **Old builds.** Hold the switch until every member has been seen on a
   build that reads sealed channels, or let the owner override after
   seeing the count? Recommended: show the count and let the owner decide,
   as the channel editor does.
5. **The owner's own guilds.** When to turn it on in the Workshop, and
   which channels the owner's bot and the bridge keep. The suggested
   record will propose the ones they use.
6. **Imported archives** stay readable by every member, bots included.
   Changing that is a separate decision about archives.

---

## 12. Appendix: the proposals, judged

These came through the Workshop's request channel. Each is judged on
whether it makes Concord better in general.

| Proposal | Verdict | Reason |
|---|---|---|
| Bot access is default-deny: a marked bot reads a channel only if that channel allows it | **Adopt** | Least privilege as the resting state. Today safety depends on remembering to restrict every channel (§1). |
| Once a guild has a marked bot, every open channel gets a §7.7 key, and bots get no wrap | **Adapt** | Sound, but it costs channels × members on every human join and leave (§3.2 A). The same rule with one key per audience costs the same whatever the number of channels (§3.2 B). Sealing starting with the first mark is kept. |
| A re-key whenever a bot is added or removed | **Adapt** | Adding a bot needs none, since it starts in no audience. Removing one re-keys only the audiences it was in. The larger cost was the one not mentioned: people joining and leaving. |
| Marking at admission matters, since an unmarked bot reads everything | **Adopt**, with its limit stated | Mark before admit for every honest client, and a bot invite (§7). An operator who lies is a hostile member, and no rule about bots reaches them. |
| A per-agent page: what it can read, how much it posted per channel, tap to filter | **Adopt** | One generic local query and a view over it (§8). Exact about ability, "at least" about counts, silent about what was actually read. |
| An agent accepts a direct message or group only if its owner is in it; the owner may allow named people | **Adapt** | Paired agents already leave chats without their owner. Add the allowlist privately and a report from the agent. It is a default of an honest runtime, not enforcement, and it does not fit bots that have no owner (§9). |
| With that rule the audit view is complete by construction | **Reject as stated** | Complete only for an agent whose binary the viewer trusts. The page separates what the device computed from what the agent reported. |

---

## 13. As built: slices 1 to 4

What the code does where the text above left a choice, or where it differs.

- **Opt-in.** No build signs `bot_access` on its own, a new guild included
  (§6.2, §11 question 1). Issuing is behind `CONCORD_BOT_ACCESS=1` in this
  release; reading, sealing and the tolerant receiver ship on.
- **Audience ids** hash the guild id with the bots, so one guild's "no bots"
  audience is never another's in the key tables, which are keyed by scope.
  Audience grants are `V: 2` with wrap and frame labels of their own; an
  audience frame starts `00 'C' 'S' 02`. Builds that know only `V: 1` refuse
  both.
- **The receiver's rule** for an audience frame takes the frame when its
  channel is in that audience by this node's fold, or when every account the
  key was wrapped to may read the channel. The second clause keeps messages
  from being lost while a widening change (a new grant) propagates; a
  narrowing change can still drop frames from a sender that has not folded
  it, as §3.4 says.
- **History** for a gated channel is served under one key per answer,
  wrapped to the requester alone and kept by neither side. A restricted
  channel is still served under its channel key, as before.
- **From-time moved earlier** on a channel a bot still holds: the honest
  bot drops its copy and its sync marks for that channel, and the next sync
  serves it again from the new time.
- **The governance round after an add** runs only where it can matter: the
  device knows a bot rule, or the account that came in is a bot by mark or
  by its own word. Elsewhere joins behave as before.
- **Mark before admit** for a committer that is not the owner: the request
  is refused with a reason, the guild is told (`bot_asks`, a public
  guild-meta lane), and the owner's devices list it. The bot asks again once
  marked; nothing is queued on the committer.
- **The bot invite** is its own call (`BotInviteCode`), a `CB1` code that
  only the owner's device can honour, one use, seven days. An unknown or
  spent token is refused rather than served as an ordinary invite. A client
  that strips the token is an ordinary joiner, the limit §7 states.
- **The unprotected flag** is kept in a table of its own rather than a
  column, so message rows keep the layout the secure-delete scrub is
  measured against.
- **Review, before merge.** Four changes. (1) A grant for an audience
  this node's fold does not have is kept only if it wraps a key to this
  account, names no more recipients than twice the roster and a small
  slack, and at most eight such grants are held per guild, the oldest
  going first. Without that, the tolerance of §3.6 let any member make
  every device of any guild, one that never signed the rule included,
  store up to 1,024 grants of 512 KB each. (2) A sync request names the
  keys its sealed frames are waiting for (`needKeys`), and a responder
  that holds such a grant, wrapped to the requester, sends it; a frame
  that starts waiting starts a catch-up, at most one per guild in ten
  seconds. A grant is published once, so a device that was offline when
  a key was minted used to read every message under it up to a minute
  late, by history sync, for as long as that key stayed in use. (3) The
  first copy of a member's profile, when it comes from a third party's
  sync answer, no longer carries that party's word that the member is a
  bot. The sender rule leaves an undecided declared bot out of every key,
  so under the rule one member could cut a person off from the messages
  of every device it reached first. (4) §2.2
  and §6.4 said more than is true about traffic on per-channel topics and
  about what an old build serves; both now state the limit.
- **Known and left.** A member with a modified client can seal a message
  for a subset of a channel's readers, in a gated channel as in a
  restricted one. The others receive the row later from any member that
  holds it, by sync, so the split is one of timing. A former owner can
  still sign a `bot_access` dated inside their reign; after the handover
  it is held, which closes the guild to bots until the new owner signs,
  the same hold a backdated `channel_access` causes for a channel. While
  the owner is unverified or disputed, any member's `bot_access` op has
  that effect on the devices in that state. The pending list of bots
  waiting for the owner is capped at 64 per guild and never expires an
  entry the owner has not decided on.
- **Not built here:** the audit view (slice 5), join extensions (slice 6),
  agents and direct messages (slice 7), and the bridge in the end-to-end
  test: the suggested record covers its rooms (from the bridge policy), but
  the spec runs a real `concord --bot` only.
