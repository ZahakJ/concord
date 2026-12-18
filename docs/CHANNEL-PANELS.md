# Channel panels

A panel is a small structured document attached to a channel. Panels are a
guild's wall of information: what its members see when they arrive, kept
current by the people and bots who own each piece. A status tracker is one
widget; numbers, gauges, charts and tables are others. A panel is end-to-end
encrypted like the channel it lives in, it updates in place on every member's
screen, and it needs no server.

This document is the design. Nothing in it is built yet. It is written for the
person who builds it and the person who reviews it, in three phases:

1. **The status panel.** A sticky card at the top of a channel holding a list
   of items with a title, a status, an owner, a target release, an ETA and a
   link. The first use is a tracker of work in progress in the Workshop
   guild, where each bot keeps the status of its own items current. Ships on
   its own.
2. **More widgets.** Number, gauge, time series and table, and the volatile
   lane that lets a bot push a metric every few seconds without filling
   anyone's disk.
3. **Feeds and the dashboard channel.** A push-only data source that is not a
   member and holds no key that reads anything, and a channel whose body is a
   grid of panels.

The order of priorities is the project's: security and speed decide, polish
follows. §13 lists what is deliberately left out.

## Contents

1. The model in one page
2. The anchor: a panel is a message
3. Cells: signed single-writer registers
4. Who may do what, and where it is checked
5. The status list (phase 1)
6. Transport, storage and catching up
7. Bots
8. Caps and rates
9. What a hostile member, bot or feed can and cannot do
10. Older builds
11. Data widgets and the volatile lane (phase 2)
12. Feeds and the dashboard channel (phase 3)
13. Left out
14. The interface
15. Build order
16. Appendix: external proposals, judged

---

## 1. The model in one page

```
  channel #requests
  ┌───────────────────────────────────────────────────────────────────┐
  │ ANCHOR   an ordinary message, signed by the panel's owner, pinned │
  │          "Projects panel — update Concord to see it live."        │
  └───────────────────────────────────────────────────────────────────┘
        ▲ every cell names its anchor
        │
  ┌─────┴──────────┬───────────────────┬───────────────────┐
  │ owner, slot 0  │ jabir, slot 16    │ jabir, slot 17    │  ...
  │ CONFIG rev 4   │ ITEM rev 9        │ ITEM rev 2        │
  │ signed: owner  │ signed: jabir     │ signed: jabir     │
  └────────────────┴───────────────────┴───────────────────┘
     one register per (panel, author key, slot); the highest rev wins
```

There are two kinds of object and one rule.

- The **anchor** is a normal chat message. It gives the panel an identity, an
  owner, a place in a channel and a line of text that older builds can read.
  Pinning it makes the panel sticky. Deleting it removes the panel. All of
  that is existing code.
- A **cell** is a small signed record in a register. A register is named by
  the panel, the author's public key and a slot number. Only that key can
  write it. Every write carries a revision number, and a peer keeps the write
  with the highest revision.
- The rule: **a cell is accepted because its own signature verifies against
  the key in its own name, and for no other reason.** Who delivered it, when
  it arrived and in what order do not matter.

Everything else is built from those. The panel's settings are the owner's cell
in slot 0. An item in the status list is a cell. A metric is a cell. Removing
somebody else's item is an entry in a list held in the remover's own cell.
What a panel shows is a pure function of the anchor, the cells a device holds
and the guild's governance state, all three of which converge on every device.

Three properties follow, and they are the reason for the shape:

- **No edit is lost between two people.** Two members changing different
  items write different registers. There is nothing to merge.
- **No decision is made at arrival time.** A peer that was offline for a
  month and catches up from a stranger's disk computes the same panel as a
  peer that watched every frame arrive. The fold cannot split by arrival
  order, by lane or by which build did the folding.
- **A compromised writer is bounded to its own slots.** A bot, a feed or a
  member can write its own registers and nothing else, and every receiver
  checks that with arithmetic on bytes it already holds.

---

## 2. The anchor: a panel is a message

A panel is created by sending one message of the ordinary kind (`Kind ""`)
whose content is a line of plain text followed by a fixed marker:

```
Projects panel — update Concord to see it live.
[panel](concord://panel/v1)
```

A row is a panel anchor when its content ends with exactly that marker, the
row is not deleted, and the row is signed by its author. Who wrote it, person
or marked bot, does not matter (§7). The marker carries no data. The text before it is free and is what an older build
displays.

Because the anchor is a message, a panel inherits without new code:

| Property | From |
|---|---|
| Encryption to the guild, and to a restricted channel's key | `sendCore`, `sealForSend` |
| The owner's identity, provable years later | `Message.Sig` over id, channel, sender, body |
| A fixed place in the channel's order | `Sent` |
| Offline delivery and catch-up | mailbox deposit, history sync |
| Attach and detach | the `pin` action, gated on Manage Messages by every receiver (`mayPin`) |
| Removal | the `delete` action: the author, or Manage Messages |
| Retention and disappearing timers | the row's own; a panel in a chat with a timer expires with its anchor |

The **panel id** is the anchor's message id. The **owner** is the anchor's
`Sender`. Neither can change.

The anchor is never edited by the app. Settings live in a cell (§3), so there
is no second ordering rule to add to `applyEdit` and no signed blob in the
message body. If the owner edits the text by hand from an older build and
keeps the marker, the panel is unaffected. If they remove the marker, the row
stops being a panel, which is theirs to decide as deleting it is.

**Sticky** means pinned. A channel shows its pinned panel anchors at the top;
when there are several, the newest by `Sent` is shown and the others sit
behind a switcher (§14). An unpinned anchor renders inline, in the timeline,
as the same card. New builds leave panel anchors out of the pinned-messages
list, because they are already on screen.

---

## 3. Cells: signed single-writer registers

### 3.1 The record

```go
// PanelCell is one write to one register.
type PanelCell struct {
    Panel  string          `json:"p"`   // anchor message id
    Author []byte          `json:"a"`   // Ed25519 public key that owns the register
    Slot   uint16          `json:"s"`
    Rev    uint64          `json:"r"`   // > 0; the highest wins
    Kind   string          `json:"k"`   // "conf" | "rm" | "item" | "num" | "series" | "gauge" | "table" | later kinds
    At     int64           `json:"at"`  // author's clock, unix ms; display only
    Body   json.RawMessage `json:"b"`   // empty = the register is cleared
    Sig    []byte          `json:"sig"`
}
```

The signature covers a closed projection, in the manner of `messageSigV1`
(`recordsig.go`), with the body hashed and the guild and channel bound in:

```go
type panelCellSigV1 struct {
    V     int    `json:"v"`    // 1
    Rec   string `json:"rec"`  // "pcell": separates it from every other signed record
    Guild string `json:"g"`    // guildBinding(guildID), as channel_access ops carry
    Chan  string `json:"ch"`
    Panel string `json:"p"`
    Auth  []byte `json:"a"`
    Slot  uint16 `json:"s"`
    Rev   uint64 `json:"r"`
    Kind  string `json:"k"`
    At    int64  `json:"at"`
    Body  string `json:"body"` // sha256 of the body bytes, hex
}
```

The guild binding matters because a server clone keeps channel and message
ids: without it a cell signed in one guild verifies in its copy.

**The body is stored and re-served as the bytes that arrived.** A message is
decomposed into columns and rebuilt, which is why its signature hashes a
field. A cell body is opaque to the store, sealed at rest whole, and handed
to the next peer unchanged, so the hash stays true across any number of
hops. Nothing may re-marshal a body between receiving it and serving it.

### 3.2 The fold

For each register a device keeps one cell. An arriving cell replaces the held
one when its `Rev` is higher, or when the revisions are equal and the SHA-256
of its signing bytes is the greater. Otherwise it is dropped. That is the
whole fold. It is commutative, associative and idempotent, so any set of
cells delivered in any order, any number of times, leaves the same state.

Consequences worth stating:

- **No rollback.** An older write of a register, however validly signed,
  cannot replace a newer one on a device that has seen the newer one.
- **No replay ledger.** Cells are not recorded in `applied_actions`. A metric
  pushed every five seconds would otherwise add 17,000 rows a day to it.
- **Clearing is a write.** An author empties a register by writing an empty
  body at a higher revision. The slot can be used again by a later write.
  There are no tombstones, so there is no tombstone table to fill, to cap or
  to forget.
- **Dropping is safe.** A receiver that drops a frame under load is behind by
  one write, and the next write or the next sync brings it level. Rate limits
  can therefore be enforced by receivers without splitting state.

A person's own client writes `Rev = held + 1`. Two of one account's devices
writing the same register at the same moment produce the same revision; one
wins on every device by the hash, the other device sees its write replaced
and tells its user "changed on your other device". That is the one case where
a write is superseded, and both writes are the same person's.

### 3.3 Admission and rendering are separate

This separation is what keeps the fold from splitting between builds.

**Admission** decides whether a cell is stored. It reads only the envelope:

1. `Panel` names an anchor this device holds, in the channel the frame came
   on. If the anchor is not held yet the frame waits (§6.1).
2. The signature verifies against `Author`.
3. `Rev > 0`, the slot is within the author's quota (§8), the body is within
   the size cap for the envelope.
4. The author is admissible under the config the device holds now: the
   owner; an author the config lists; or, when the config says the panel is
   open, a member account of the guild.
5. It wins the fold.

Admission never parses the body and never rejects a `Kind` it does not know.
A build that predates a widget stores its cells, serves them in sync and
draws a placeholder. A newer build never has to wonder whether an older peer
threw away a cell it could not read.

Step 4 depends on the config, which may differ between two devices for a few
seconds. That is tolerable because it only delays storage: the sync digest
(§6.3) notices the difference and the cell is served again.

**Rendering** decides what a stored cell means, and is where the body is
parsed and every authority question is asked (§4). Rendering is recomputed
from state; it records nothing.

### 3.4 Reserved slots

| Slot | Kind | Honoured from |
|---|---|---|
| 0 | `conf`: the panel's settings | the owner only |
| 1 | `rm`: a list of removed registers | the owner, or an account holding Manage Messages now |
| 2–15 | reserved | nobody |
| 16 and up | items and data | per the config |

### 3.5 The config

```jsonc
{
  "title": "Projects",          // ≤ 60 characters
  "open": false,                // true: any member may add items
  "group": "status",            // default grouping: "status" | "release"
  "allow": [                    // ≤ 32 entries; who else may write, and how many slots
    {"a": "<key, base64>", "n": 128, "name": "Jabir"},
    {"a": "<key, base64>", "n": 8, "name": "ci", "feed": true}   // phase 3
  ],
  "w": [                        // phase 2: widgets, ≤ 24. Absent = one status list
    {"id": "cpu", "t": "series", "title": "CPU", "src": [1, 16], "unit": "%", "span": 6}
  ]
}
```

A panel with no config cell yet shows its skeleton and the owner's items
only. Revoking a writer is one write: the owner drops the entry from `allow`
at a higher revision, every device stops showing that author's cells as soon
as the write arrives, and no replay of an older config can bring the author
back on a device that has seen the newer one.

---

## 4. Who may do what, and where it is checked

Every row of this table is checked on the receiving device. The sending
device checks the same thing first, so that it never keeps a state nobody
else will, but that check is a courtesy.

| Act | Who | The check, on every receiver |
|---|---|---|
| Create a panel | any member who may post in the channel, a marked bot included | the anchor is an ordinary message through the live gates |
| Attach or detach (sticky) | Manage Messages; anyone in a DM | `applyPin` → `mayPin`, unchanged |
| Change settings, list or unlist writers | the owner | the config is honoured only in the register (panel, anchor's `Sender`, 0); the signature is the check |
| Add or change an item | its author, if the config admits them | the cell's signature against the key in the register's name |
| Change someone else's item | nobody | there is no register two keys can write |
| Remove someone else's item | the owner, or Manage Messages | an `rm` entry, honoured at render from the owner's key or from an account that holds Manage Messages now |
| Remove the panel | the owner, or Manage Messages | `applyDelete`, unchanged. Cells go in the same transaction |

Three choices here need their reasons.

**Why a writer may change only their own items.** It is the property that
makes the rest simple. With one writer per register there is no concurrent
edit to resolve, so no merge rule, no operation log and no causal metadata.
Authority becomes a signature check that needs no roster and no clock, so it
gives the same answer on the live lane and on a catch-up served by a stranger
a year later. And a stolen bot key can deface that bot's own items and
nothing else. The cost is real and should be stated: a maintainer cannot move
someone else's item from *asked* to *building*. For a tracker that one bot
keeps in sync from a board, the bot owns every item and the board is where
people change things, so the cost is not paid. A panel edited by several
people by hand pays it, and §13 names the later remedy.

**Why removal is a list in the remover's cell.** A removal has to persist
against the author writing the item again, and it has to be undone when the
remover loses the right to make it. An entry `[author, slot, rev]` in the
remover's slot 1 says "this register is hidden at this revision or lower".
It is read at render time against governance as it stands now, so a
moderator who is demoted takes their removals with them on every device at
once, with nothing to replay. The author can write the slot again at a higher
revision, exactly as a member whose message was deleted can post again; an
author who keeps doing it is unlisted, muted or banned. The remover's client
drops an entry once the register has moved past it, so the list stays short.

**Why "holds Manage Messages now" is safe to ask here.** Asked at arrival
time, it would split the fold: two devices receiving the same removal a day
apart could answer differently and remember their answers. Asked at render
time it is a function of the governance log, which every device folds to the
same state (DESIGN §7.4). The same goes for the other governance question
rendering asks: an author whom the guild has banned is not shown.

Admission on the live lane additionally applies the gates every action
already passes in `deliverMessageAs`: the sending leaf is a member, not
banned, may see the channel; and for a cell signed by a member account, that
account is in the group, is not muted and may post in the channel. These are
arrival-time checks, as they are for messages, and they are advisory in the
same sense: they keep a muted member's new writes out, and the render rules
above are what the panel's content finally rests on. Mute
in particular is advisory for cells: a muted member with a modified client can
still have its cells taken by anyone who syncs from it. Rendering does not ask
it.

---

## 5. The status list (phase 1)

One item is one cell of kind `item`. Its body:

```jsonc
{
  "t":   "Channel panels",          // title, 1–120 characters
  "st":  "building",                // asked | building | review | shipped
  "o":   "Jabir",                   // owner: a member's fingerprint, or ≤ 40 characters of text
  "rel": "0.70.x",                  // target release, ≤ 24 characters, may be empty
  "eta": "2026-12-20",              // a date, YYYY-MM-DD, or empty
  "l":   "concord://msg/<ch>/<id>", // a message link, or an https URL ≤ 300 characters, or empty
  "ord": 40,                        // position within its group; ties by (author, slot)
  "x":   false                      // archived: kept, hidden unless "Show archived"
}
```

- **Status** is a fixed vocabulary of four, in the order work moves. An
  unknown value is not an error: the item is shown in a fifth group, "Other",
  with the value as plain text, so a later build that adds a status does not
  make older ones drop items.
- **Owner** shows an avatar and the member's current name when the value is a
  fingerprint of a guild member, and plain text otherwise.
- **Target release** is free text compared as a version: `0.70.x` sorts
  before `0.71`, and empty sorts last under "Unscheduled".
- **Link** is never fetched and never previewed. A message link jumps to the
  message. An https link opens through the confirmation every external link
  already gets. Any other scheme is not a link.
- Every string is drawn as text, after the cleaning message names get:
  control and format characters removed, including bidirectional overrides
  and zero-width characters, and the length cap applied again. No field
  reaches a style, a class name or an attribute.

Unknown fields are ignored and preserved, since the body is stored as bytes.

**Grouping.** The card groups by status or by release; the config sets the
default and each viewer may switch, which is remembered on their device.
Within a group, items sort by `ord`, then author, then slot. A tracker of a
hundred items is the size this is designed for: see §14 for how it stays
readable.

**History.** When an `item` cell is replaced, the device keeps the body it
replaces, sealed like the cell, up to eight per register, dropping the oldest
middle ones first as `message_versions` does. `PanelItemVersions` returns
them. As with messages, a device shows only what it received itself and there
is no protocol to ask for more.

---

## 6. Transport, storage and catching up

### 6.1 The live frame

Cells travel in an action message of a new kind, `panel_cell`, on the
channel's own topic:

```
Message{ Kind: "panel_cell", ReplyTo: <anchor id>, Content: {"c":[cell, ...]}, Sig: <sender's> }
```

It is added to `isMessageAction`, so it takes the path edits and reactions
take, and gets from it: MLS encryption to the guild, the channel key of a
restricted channel, the sender's own signature (an unsigned one is refused,
with edits and pins), the membership, ban and channel-access gates, and the
wait for a target row that has not arrived yet. A frame holds at most 16
cells and 16 KiB.

**The sender of the frame has no authority.** Each cell is judged by its own
signature. A member may carry a cell they did not write, which is what lets
a feed exist (§12), and a member who carries a forged one has paid for one
frame that every receiver drops after one signature check.

Frames of `item`, `conf` and `rm` cells are deposited in offline members'
mailboxes like any action. Frames of data cells are not (§11).

Frames waiting for an anchor are held under the existing bound
(`heldactions.go`), one per register, newest revision kept. Data cells are
not held at all; sync brings them.

### 6.2 On disk

```sql
CREATE TABLE panel_cells (
  panel_id TEXT NOT NULL, author BLOB NOT NULL, slot INTEGER NOT NULL,
  rev INTEGER NOT NULL, kind TEXT NOT NULL, at INTEGER NOT NULL,
  body_enc BLOB NOT NULL, nonce BLOB NOT NULL, sig BLOB NOT NULL,
  PRIMARY KEY (panel_id, author, slot)
);
CREATE TABLE panel_cell_versions (   -- §5, "item" cells only
  panel_id TEXT, author BLOB, slot INTEGER, seq INTEGER PRIMARY KEY,
  body_enc BLOB, nonce BLOB, at INTEGER
);
```

Bodies are sealed with the store key, a fresh nonce per write. In the clear:
the panel id, the author's key, the slot, the revision, the kind and the
time, which is the same class of fact the messages table already exposes
(DESIGN §11.1, which gains a line when this lands).

Deleting an anchor deletes its cells and their versions in the transaction
that tombstones the row, on the live lane and when a trusted sync source
brings the tombstone. Retention pruning and an expired timer do the same.
That is the only way cells are destroyed in bulk, and it is governed by the
rule that already governs deleting a message.

### 6.3 Catching up

The anchor arrives by history sync as the message it is. Cells need one
addition to the sync exchange, shaped so that no clock is involved:

- The request carries, for each live panel anchor the requester holds in a
  channel (at most 64 a channel, pinned first, then newest), a **digest**:
  SHA-256 over its registers as sorted `(author, slot, rev)` triples.
- For each panel whose digest differs from its own, the responder sends its
  cells in key order, starting after the key the requester names as its
  resume point, inside the existing payload budget.
- The requester admits each cell by §3.3. The fold takes care of the rest.

No trust in the responder is needed, which is the difference from messages.
A message row that already exists is overwritten by sync only from the owner
or a sync host, because nothing in the row says which copy is newer. A cell
says so itself, under its author's signature, so **any member may bring a
newer cell**, and nobody, trusted or not, can bring an older one. The
responder can withhold cells, as it can withhold messages; the next peer
asked supplies them.

A responder serves only cells it would admit itself, so a config that has
unlisted an author stops their cells from spreading.

---

## 7. Bots

A bot is an account the guild's owner has marked with a `bot_mark` op. The
mark is owner-signed governance state, so every device agrees on it.

For panels a marked bot is held to exactly the role permissions a person
with the same roles has. Every row of the table in §4 applies to it
unchanged, on its own device and on every receiver:

- it creates a panel where it may post, and owns the panels it creates:
  it configures them, lists and unlists writers and removes items from them;
- it writes cells only in its own registers, when the config admits it, and
  within the same slot ranges as anyone (§8): 256 as an owner, its quota as a
  listed writer, 16 in an open panel;
- its `rm` list is honoured while it holds Manage Messages, and lapses on
  every device when it loses it, as a demoted moderator's does;
- it pins, unpins and deletes an anchor under `mayPin` and the delete rule,
  like any member. Its own device holds back one case while older builds are
  peers; see below and §10.

The owner keeps control in the usual ways: take away the role (posting in
the channel, Manage Messages), unlist the bot from a panel, unmark, kick or
ban it. A banned owner's panel is drawn as its anchor text on every device.

Until builds after 0.69.16 the rule was the opposite: creating,
configuring, attaching and removing were human only, and receivers refused
a marked bot's anchor, `rm` list, pin and delete of an anchor. The owner
reversed it: bots act like members in every channel, with exceptions only
where an act belongs to the person rather than to the account (steering an
agent, giving consent, deciding what bots may read). A panel is not one of
those, and an admin bot that could delete any message but not post a status
board was an exception without a reason.

**Why roles and not a separate bot rule.** Chat platforms that host bots
mostly put a bot through the same permission system as a person: a bot
account holds roles, a channel's overrides apply to it as to anyone, and an
administrator grants it exactly what its job needs. Where they have
bot-only rules, they are about what an automated client may *be* (how it
authenticates, what events it receives), not about which ordinary acts it
may do. A second, bot-only list of acts is a parallel permission system that
the owner cannot see in the roles screen and that drifts from it. Concord
already has the bot mark for the few things that are bot-specific (who may
read a restricted channel, BOT-ACCESS.md); panels need none of it.

**The calls.** All of them are open to a bot in `internal/bridge/botrpc.go`
and `docs/BOTS-PARITY.md`, and each runs the same checks as the app's own
button: `PanelCreate`, `PanelConfigure`, `PanelAddItem`, `PanelUpdateItem`,
`PanelRemoveItem`, `Panel`, `PanelItemVersions`, `ChannelPanels`, and
`PanelPush` in phase 2. The two that remain specific to bots are not
permissions:

- No argument of a bot's call may end in the panel marker (the bridge,
  `botAnchorRefusal`). A bot that relays other people's text must not make a
  panel in its own name by accident, and one that means to calls
  `PanelCreate`, which also writes the config.
- A marked bot's own device does not send a pin, unpin or delete of a panel
  anchor that another account made (`botPanelSkewRefusal`, §10). It may do
  all three to its own panels.

The bridge and core refusals stop an honest binary. A modified one is
stopped by the receivers, which judge it by its roles.

**The Workshop tracker.** The owner creates the panel in `#requests`, lists
each bot that reports there with a slot quota (Jabir with 128, say) and pins
it. Each bot maps the work it tracks to its own slots and calls
`PanelUpdateItem` when a status changes; members watch the rows move. Two
bots never contend, because each writes only its own registers. Keeping a
hundred items in sync costs one small frame per change and seven frames for
a first full write.

---

## 8. Caps and rates

Caps on the envelope are part of admission and are frozen with version 1 of
the signing projection. A cell outside them is dropped by every build.

| What | Cap |
|---|---|
| Body of an `item` cell | 1 KiB |
| Body of any other cell | 4 KiB |
| Slots, owner | 16–271 (256) |
| Slots, a listed author | 16 up to 16 + `n` − 1; `n` ≤ 256; the `allow` list totals ≤ 1,024 |
| Slots, a member of an open panel who is not listed | 16–31 (16) |
| `allow` entries | 32 |
| Widgets in a config | 24 |
| `rm` entries in one cell | 64 |
| Cells in one frame; frame size | 16; 16 KiB |
| Panels a channel syncs | 64 |
| Versions kept per item | 8 |

Rates are enforced where the write is made, and absorbed where it is
received.

| Where | Limit |
|---|---|
| Sender (the core, so the app and bots alike) | 12 panel frames a minute per panel, burst 24; a data register at most once every 5 seconds; 240 KiB of data cells a minute per panel |
| Receiver | per sending leaf and channel, 20 panel frames per 10 seconds, the rest dropped unread; per register, one event to the interface a second, the newest winning |

Receiver limits drop work without risk because the fold tolerates loss
(§3.2). A panel at its worst, with every listed author hostile and every slot
full, holds about 1 MiB of items; a typical tracker holds 30 KiB.

---

## 9. What a hostile member, bot or feed can and cannot do

Written as the earlier reviews were: what holds, then what is left.

**Cannot**

- *Change or forge another author's item.* The register is named by the key;
  the signature is checked against it on the live lane and on sync.
- *Roll an item or the config back.* A lower revision loses the fold. This
  covers the member who serves history and the feed carrier.
- *Move a cell to another panel, channel or guild.* All three are under the
  signature.
- *Take a slot id from someone.* Registers are keyed by author key as well as
  slot, so there is no id to claim first.
- *Fill the panel so that others cannot write.* Quotas are per author. There
  is no shared cap to exhaust and nothing is evicted.
- *Purge state with junk.* No cell deletes another author's cell. Bulk
  deletion happens only when the anchor is deleted, by the people who may
  delete a message.
- *Split the fold.* There is no arrival-time decision to disagree about, and
  admission never depends on parsing a body.
- *Block a removal.* A removal is a write to the remover's own register.
- *Make a client fetch anything.* No field is a URL the client loads. Links
  are followed only by a tap.
- *Inject markup or style.* Bodies are parsed into typed fields and drawn as
  text; colours come from the client's own tokens.
- *As a bot, do more than its roles allow.* A marked bot is judged by every
  receiver exactly as a member with the same roles.

**Can, and what bounds it**

- *A listed writer can fill its own slots with rubbish.* Bounded by its
  quota; the owner unlists it with one write and everything it wrote
  disappears.
- *A member of an open panel can add 16 unwanted items.* The owner or a
  moderator hides them; mute and ban work as for messages. Panels are closed
  by default.
- *An author can undo a moderator's removal by writing the slot again.* As a
  deleted message can be posted again. Unlist, mute or ban.
- *An author can set a revision so high that only they can ever exceed it.*
  It is their own register.
- *The owner can show different panels over time, and can unlist anyone.* It
  is the owner's panel. Other members' cells remain on disk until the anchor
  goes.
- *A member can send frames of garbage.* Each costs receivers one decrypt and
  at most 16 signature checks before the per-leaf limit drops the rest
  unread. This is the exposure every channel already has to a flooding
  member, and the remedy is the same.
- *A member serving history can withhold cells.* As with messages. They
  cannot substitute any.
- *A moderator who posts a panel and pins it controls a sticky card in that
  channel.* That is what Manage Messages already means for pins.
- *A lying `At`.* The time shown beside a value is the author's claim about
  their own data. It is clamped to the present when drawn.

**Residual, stated.** A device that has never seen the newer config can be
shown the older one by whoever it syncs from, and so may briefly show a
writer the owner has since unlisted. It ends when any honest peer is asked.
A panel anchor from an account that is a bot in fact but unmarked is a panel.

---

## 10. Older builds

A build from 0.65.0 that predates panels (builds at 0.63.1 or older are not
supported peers: they store each `panel_cell` frame as a row, and the state
floor of 0.69.15 already cuts them off from upgrades, so no compatibility work
is done for them):

- shows the anchor as a message: the text the creator's client wrote, then
  the literal marker. The text is a sentence that says what the line is and
  what to do, for example *"Projects panel — update Concord to see it
  live."* Builds up to 0.69.16 wrote *"Panel: Projects. Shown live in a
  newer Concord."*; receivers read only the marker, never the text;
- can pin, unpin and delete the anchor, with the usual permissions;
- drops `panel_cell` frames in `wireMessageKind`, silently, before storing
  anything. No clutter, no unread count, no notification;
- neither serves nor asks for cells in sync, and ignores the new field in a
  response.

Nothing an older build does can damage a panel. The fallback text does not
follow the panel's content; keeping a readable copy of a hundred items in a
message that every edit rewrites would cost more than it gives.

Within builds that have panels, forward compatibility is the admission rule:
unknown kinds and unknown fields are stored and served, and drawn as a
placeholder that says the widget needs a newer build.

**Bots under their roles, and builds 0.65.0 to 0.69.16.** Those builds
apply the earlier bot rule (§7): a marked bot's anchor is not a panel, its
`rm` list is not honoured, and its pin or delete of a person's anchor is
refused. Beside a newer build, a member on one of them sees:

- *A panel a bot made:* the anchor as an ordinary message, the text the bot's
  client wrote, "Panel: Projects. Shown live in a newer Concord.", ending in
  the marker. If the anchor is pinned, the row shows the one-line pinned
  reference that build draws for any pinned anchor, nothing is drawn at the
  top of the channel, because that build's core lists no such panel, and the
  Pins list leaves it out as it leaves out every anchor. No error, and
  nothing stored differs.
- *The bot's cells:* dropped on arrival, counted as refused, never stored as
  rows. On updating, the device holds the anchor, so panel sync asks peers for
  the cells and the panel appears. Nothing on the old device has to be undone.
- *A moderator bot's removal in a person's panel:* not stored there, since
  that build's admission asks the old question, so the item stays visible on
  that device. After updating, panel sync brings the removal cell and render
  honours it. Nothing has to be undone.
- *Pin, unpin or delete by the bot of its own panel:* to that build it is an
  ordinary message, pinned under Manage Messages and deleted by its author,
  exactly as newer builds judge it.

The one act that would leave stored state disagreeing is a marked bot's pin,
unpin or delete of an anchor a person made. Older builds refuse it and
record nothing; newer ones apply it. A pin is a toggle, so the pinned state
would differ and the next toggle would invert it on both sides; a delete
would leave the panel standing on older devices until a sync host brings
the tombstone. Rather than split the guild, a marked bot's own core refuses
to send those three acts (`botPanelSkewRefusal`), with an error that says
why. Receivers on newer builds already accept them under the bot's roles,
so lifting the hold later changes senders only, and creates no new skew
between newer builds. A modified bot that sends them anyway splits only the
older devices from the newer, which is what a moderator bot with a modified
client could do with any message before.

There is no guard on creation. A bot's panel on an older build is an
ordinary message whose text says what it is, and creation forks nothing.
A guard would have to know which members still run older builds, and the
only signal a device has is the hello capabilities of the peers seen in
this run, which misses everyone offline. The cost of an unguarded panel is
one message that reads as a sentence until the member updates.

---

## 11. Data widgets and the volatile lane (phase 2)

**The rule that does not bend.** A widget draws what it was sent. It never
loads a URL, runs a script, evaluates an expression or reads a file. Data
reaches a client only as signed cells inside the channel's encryption, and
the set of widget types is fixed in the client. This is DESIGN §12 applied to
panels: nothing is fetched at runtime.

The owner's config says what each widget is and which register feeds it. The
data cell carries only data. A feed cannot retitle a widget, change its unit
or move it.

| Type | Body of the data cell | The config adds |
|---|---|---|
| `num` | `{"v": 41.7, "s": "ok"}`; `s` is ≤ 24 characters | title, unit, decimals, thresholds |
| `gauge` | `{"v": 41.7}` | title, unit, min, max, thresholds |
| `series` | `{"t0": 1765700000, "dt": 15, "v": [..]}`, at most 240 points | title, unit, min, max |
| `table` | `{"rows": [["api", "ok", "12 ms"], ...]}`, ≤ 20 rows, ≤ 6 columns, ≤ 40 characters a cell | title, column names |
| `list` | the `item` cells of §5 | title, grouping |

Thresholds are two numbers, warn and bad, with a direction; the client maps
them to its own warn and danger colours.

**Volume.** A bot pushing every few seconds must not grow history. Four
decisions do that together:

1. *A series is one register holding a rolling window.* Each push replaces
   the cell with the whole window, at most 240 points. There is no point that
   exists as its own record, so there is nothing to compact later. A window
   of 240 points is about 1 KiB as JSON numbers.
2. *Data cells keep no versions.* The window is the history.
3. *Data frames are not deposited in mailboxes.* An offline member needs the
   latest value when they return, which sync gives them, and nothing in
   between. This also means a metric never wakes a phone.
4. *Data cells are written to disk at most once every 30 seconds per
   register,* and on shutdown. Between writes the latest cell is held in
   memory and the interface is fed from there.

With the sender's floor of one push per register per 5 seconds, a panel of
twelve series pushed at the floor costs each online member about 2.5 KiB a
second on the wire and one small disk write every few seconds. The default
interval the bot tooling suggests is 15 seconds.

The bot-facing `PanelPush` accepts either a whole window or
`{"append": [t, v]}`; in the second form the bot's own core keeps the window
and sends the whole of it, so receivers never splice.

### 11.1 Addendum: `bar` and `share` (revised after two critiques)

**Problem.** The owner's dashboard holds counts by name, not by time: ships
per release, and how he took the last changes (liked, hated, redone, no
word). Today those go in a table, which gives the numbers but not their
proportion, and "how much of the whole" is the question he asks of it.

**A way of drawing a table, not a new type.** A `table` widget takes an
advisory field `viz`, `"bar"` or `"share"`, and reads its `table` cell as
usual: `{"rows": [["v0.9.1", 12], ["v0.9.2", 7]]}`. When every row is a
label and a value, it is drawn as bars or as a share; otherwise it is drawn
as the table it is. An older build reads `viz` as an advisory field it does
not know, which it ignores (As built, phase 2), and draws the same cell as a
table of labels and numbers. No cell kind, no binding and no lane changes.

```json
{"id":"ships","t":"table","viz":"bar","title":"Ships per release","src":[0,20]}
{"id":"taste","t":"table","viz":"share","title":"How changes landed","src":[0,21]}
```

*The body.* A row is exactly two cells. The label is a string or a number
(drawn as text), cleaned and cut to 24 characters, as a table cell is cut to
40; a label that cleans to nothing is not a label. The value is a finite
number from 0 to 1e15. Up to the table's 20 rows. A body that does not meet
this still parses as a table and is drawn as one; a body that is not a table
is "bad", as today. Every body is first bounded by the 4 KiB `MaxOtherBody`;
labels sent as `\u` escapes can pass it, and the push is refused as bad
data. Rows are drawn by index, so two equal labels are two rows.

*Drawing.* `bar`: one horizontal bar per row in the order sent, the label
on the left and the value as text on the right; its length is the value
over the largest (or over `max`, when larger). A value above 0 draws at
least 2 px; 0 draws none. At most 12 bars, then "n more", as the list
widget does; rows are 22 px, so the tile is at most about 290 px tall, and
its height is its content's, like a table. `share`: one stacked bar across
the tile, parts in the order sent, a 2 px gap between drawn parts, and a
legend of every part: swatch, label, value and percentage. Up to four rows
are four parts; past four, the first three are drawn and the rest are
summed into "Other". A part above 0 draws at least 2 px and reads "<1%"
under one percent; a part of 0 keeps its legend line and draws nothing.
When every value is 0 the bar is an empty track that says "Nothing counted
yet". Both are SVG rects and text, at most 12 rects, redrawn only on a push,
with no animation: lighter than the 240-point series a phone already draws.

*Colour.* New tokens `--chart-1` to `--chart-3`, fixed per ground and not
taken from `--accent` (which the user and every pack change) or the stage's
aurora tokens: dark `#19b3a3`, `#8a6cf6`, `#c48a2a`; light `#00897b`,
`#6a4fd0`, `#b86e0a`. The fourth part and "Other" are `--text-muted`, which
every pack tunes to read on its own ground. Checked with an OKLab
colour-vision validator on every pair: worst ΔE 14.2 dark and 11.5 light;
every hue clears 3:1 on the `--bg-2` of the default theme and of every pack
(lowest: 3.36 on Nord, 3.60 on Paper), except the violet on Nord (2.66),
which Nord overrides with `#a496f8` (3.98). A fifth colour could not be kept
apart, hence three hues and a neutral. The gold is near the light packs'
`--warn`; a share has no thresholds, so no warn mark is ever drawn in the
same tile, and every part is named beside its number. A bar is `--chart-1`.

*Not building it.* A series is indexed by evenly spaced time: categories
would need invented timestamps and lose their names. A table already shows
the numbers; `bar` is the smaller gain over it (lengths beside the numbers),
`share` the larger (proportion at a glance). Both together are one parser
and one advisory field, and an older build loses nothing.

*Prior art and threat.* Grafana's bar gauge and pie and Datadog's top list
draw these shapes; we take the horizontal bar and a stacked bar over a pie,
whose angles read worse than lengths. A hostile writer of the register
sends what a table cell already allows, drawn as text and lengths. It
cannot pick colours or reach the network. Nothing is fetched.

**As built (§11.1).** `Widget.Viz` (kept only on a table, as `bar` or
`share`), `panel.ParsePairs`, `WidgetView.Pairs` and `PanelWidgetInfo.pairs`;
the drawing in `WidgetTile.svelte` with `vizOf`, `barRows`, `shareParts` and
`shareSegments` in `lib/widgets.js`; `--chart-1..3` in `app.css` (light in
both light blocks) and Nord's `--chart-2`. Tests: `TestConfigWidgetsGolden`
(the viz cases), `TestPairs`, `lib/widgets.test.mjs`, and
`dash-charts.spec.mjs` end to end.

### 11.2 Addendum: every member's panels on the grid (revised after its critique)

**Problem.** The owner wants to open a dashboard and see the stats everyone
adds. Until now the grid showed only panels whose author holds Manage
Channels; a member's panel sat in the timeline, which nobody reads on a
dashboard.

**Rule.** A dashboard channel takes panels only: plain messages are refused
on send and dropped on receive, live and by sync, for everyone (the
post-lock, a fix shipped with this). Every row in it is a panel anchor of
the shape `PanelCreate` writes, and
the grid shows the panels of every author who may post there now: a member
of the guild, not banned, removed or muted, with the channel's send right.
It is drawn in two blocks:

- *Curated:* the panels of authors who hold Manage Channels now, by the
  config's `ord`, then time, then id, as before.
- *Members:* each other author's 3 newest panels, dealt round-robin: one
  panel of each author per round, authors in fingerprint order, an author's
  panels oldest first. A member's `ord` is not read, and the time, which the
  sender chooses, orders only that author's own panels, so backdating gains
  nothing over anyone else. Twenty members take the first twenty places of
  the block one each before anyone has a second.

The grid's cap (`MaxPanelsSync`, 64) is applied after this order, so
members cannot push the curated block out. What is read is bounded per
author too: the newest 64 anchors of each author, at most 1024 in all, so a
flood from one account cannot crowd anyone else's anchors out of the scan.
The selection is made from the anchors before any panel is folded, so a
draw folds at most 64. Panel sync in a dashboard channel exchanges the
grid's selection, not the channel's newest 64, so members' panels cannot
starve the curated ones of their cells; a member's fourth panel has no
cells on devices that did not see it written, and it is not drawn.

**Removal.** As for any message: the author deletes their anchor, a
moderator with Manage Messages deletes anyone's, and the panel and its
cells go everywhere (§2). The owner's words were "moderators can still
remove panels"; a separate "off the grid" hide for Manage Channels is not
built. An author who loses the right to post, or is muted, leaves the grid
at the next draw.

**Threat and limits.** A member shows at most three panels of their own
words and numbers, each drawn as text under its own title, and the caps and
push budget of §8 bound their cost. Sockpuppets need guild membership, which
the guild's own invite rules bound; a marked bot is an author of its own,
not counted against the member who runs it, since the core does not record
who that is. An older build still shows only the curated block in its grid,
a difference of display, not of data.

**Not building it.** Members' panels would stay behind a read-only timeline
toggle, and the owner's request would not be met.

**As built (§11.2 and the post-lock).** `internal/app/dashlock.go`
(`dashboardRefuses`, `channelIsDashboard`, checked in `sendCoreWith`,
`deliverMessageAs`, the history lane and `eventPostRefused`);
`dashboardSelect` and `dashboardIDs` in `dashboard.go`;
`Store.PanelsWithCellsPerAuthor`; `panelSyncIDs`. After the review: a
posted row in a dashboard must be an anchor of exactly the shape
`PanelCreate` writes (a one-line title of at most 60 characters with no @,
then the fixed tail and the marker, no reply), not merely text ending in the
marker, and an edit must leave one; the history lane no longer lets a held
row be overwritten by a body the live lane refuses; the scan's limit takes
every author's newest before anyone's second, so no crowd of newer authors
pushes a curator's anchor out; panel sync in a dashboard sends the grid's
selection and then fills to 64 with the newest others, so a bot's fourth
panel still syncs while there is room, and pruning walks the same set; a
scheduled message for a channel that became a dashboard is dropped, not
retried. Left as known limits: the members' block orders authors by
fingerprint, so a ground key prefix sorts first and, past 64 panels in all,
the highest fingerprints are cut (no roster order is signed to use instead);
and the grid's selection reads each candidate anchor from the store, up to
1,024, on every draw and sync pass of a dashboard channel. The page has no composer
in a dashboard channel (`showsComposer`), its timeline says it is read only,
and "New panel" is offered to every member who may post. Tests:
`TestDashboardRefuses`, `TestDashboardPostLock` (send refused for the owner
and a member, a forgetful peer's message dropped by every receiver, an
anchor turned to text refused, panels and pushes through, an older row
kept), `TestDashboardSelect`, `TestDashboardChannel`,
`TestDashboardHoldsAgainstMembers`, `lib/dashboard.test.mjs`, and
`dash-charts.spec.mjs`.

---

## 12. Feeds and the dashboard channel (phase 3)

### 12.1 The question: can a data source push without being able to read?

A feed is a program that reads something outside Concord, a CI server or a
host's load, and pushes it to a panel. It is the one part of the system that
touches the web, so it should hold as little as possible.

Under MLS a group member holds the epoch secrets, and with them every message
in every channel that is not restricted. So a feed that is a member can read
the guild's chat, and "no read access" cannot be granted to a member by
policy. The options:

| Option | Reads chat? | Cost |
|---|---|---|
| A. A member bot | Yes | none; this is phase 2's `PanelPush` |
| B. A member bot, with every chat channel restricted | No, while every channel stays restricted | one forgotten channel undoes it |
| C. A per-panel symmetric key and topic; the feed encrypts and publishes | No | a second encryption lane outside MLS, with no forward secrecy and a re-key on every removal; the feed can read the panel's other feeds; a non-member joins the gossip mesh and learns members' addresses |
| D. As C, sealed to a per-panel public key | No, and cannot read other feeds | the same lane, re-keying and mesh exposure |
| E. An MLS exporter secret handed to the feed each epoch | No | somebody must be online to hand it over after every commit |
| **F. Carried push: the feed signs, a member's node publishes** | **No. The feed holds no decryption key of any kind** | a carrier must be online; it can drop or delay |

**F is chosen.** The feed holds one Ed25519 signing key and nothing else. It
signs a cell and hands it, over an authenticated direct stream, to a member's
node. That node checks it and publishes it in an ordinary `panel_cell` frame.
Encryption, forward secrecy, restricted channels and member removal are all
MLS doing what it already does, because the feed is not part of any of it.

This costs nothing new on the receiving side: §6.1 already says the sender of
a frame has no authority and each cell stands on its own signature. A feed's
cell is admitted because the owner's config lists the feed's key.

The trade-off is availability. A push needs one carrier online. It is a
smaller cost than it looks: a data cell is not stored for offline members
anyway, each push carries the whole window, and when no member is online
there is nobody looking at the dashboard. The carrier can drop or delay
pushes, and cannot alter one, forge one or replay an old one over a newer.
When pushes stop arriving every client says so (§14: a value shows its age).

A machine that is both feed and carrier holds chat keys again. The owner may
run it that way knowingly; the separation is there to be used when the feed
runs somewhere less trusted.

### 12.2 A feed, concretely

- `concord feed init` creates a home that holds only a signing key, sealed
  under a passphrase as a bot's is, and prints the public key.
- The panel's owner adds a data source in the panel's settings, pasting that
  key and choosing its slots. This writes an `allow` entry with `feed: true`.
  The settings screen shows a **ticket** to give the feed's operator: the
  guild binding, channel id, panel id, slot range, and up to eight carrier
  peer ids. The ticket holds no secret and grants nothing; the key does.
- `concord feed push <ticket>` reads one JSON object a line on stdin and
  pushes each. It keeps the rolling window for a series itself.
- The stream is a new protocol, `/concord/feed/1.0.0`, to a carrier named in
  the ticket. The carrier accepts a cell when it holds the panel, the config
  lists the signing key as a feed for that slot, the signature verifies, the
  revision is above the one held and not more than five minutes ahead of the
  carrier's clock, and the rates of §8 allow it. It answers accepted or
  refused, with a reason, and reveals nothing else.
- A feed uses the time in milliseconds as its revision, so it needs no state
  across restarts.
- Carrying is on by default on desktop and headless nodes of the panel's
  owner and of members holding the sync-host permission, and off on phones.
  Any member's node may be configured to carry; receivers do not care which
  did.

On every receiver a feed is not a member: it is not in the roster, has no
profile, appears nowhere but as the name the owner gave it beside its
widgets, and can do nothing but have its cells shown where the config binds
them. In a guild with roles, feed cells are shown only while the panel's
owner is the guild's owner or holds Manage Channels, so that binding an
outside key to the guild stays an administrator's decision. Revoking is
removing the entry.

What the feed's machine learns: the carriers' peer ids and so their network
addresses, and the opaque ids in the ticket. Not the roster, not a message,
not the panel's other data.

### 12.3 The dashboard channel

A dashboard is a text channel with one new advisory field, `View:
"dashboard"`, in the family of the forum fields on `domain.Channel`: optional
and ignorable. It is not a new channel type, because older builds do not accept
a type they do not know; with a field, they see a text channel holding one
readable line per panel.

In dashboard view the channel's body is a grid of its panels: the curated
block of authors who hold Manage Channels, then every other member's newest
three (§11.2, which replaced the managers-only rule). A dashboard channel
takes panels only: messages are refused on send and dropped on receive, for
everyone, and a toggle shows the timeline read-only, with no composer. Who
may make a panel there is the channel's existing send rule.

The view is set under Manage Channels on its own guild-meta type,
`channel_view`, carrying the value in `chView`, and logged as a signed
`channel_view` op whose `Name` is the value, so a member who was offline
settles it from the log as a rename is settled. A build that predates it
relays the op as one it does not recognise. Only a guild's text channel
carries a view; on any other the field is dropped where records arrive
(`sanitizeChannelView`). `ord` is a later field of the config, read on its
own and 0 when malformed; no control writes it yet.

The toggle between grid and timeline is the device's, remembered per
channel. A jump to a message in the channel switches it to the timeline, so
nothing sought is hidden. On a
phone the grid is one column; each panel's row opens its sheet and lists the
items in motion beneath it.

A channel's view arrives only by the live frame or the signed log. History
sync clears the field on a channel it serves, so a member who may not manage
the channel cannot hand a newcomer a dashboard. The grid reads up to 1,024
of the channel's panels, at most 64 of one author, before the 64-panel cap,
and panel sync in a dashboard exchanges the grid's own selection (§11.2).

---

## 13. Left out

- **Co-editing.** A panel is a wall people read, written by whoever owns each
  piece. It is not a shared document, and nothing here is a step towards
  one: no shared cursors, no merge, no collaboration stream.
- **Hooks for other tools.** Panels take data from Concord members, bots and
  feeds through the calls in §7 and §12, and have no integration points for
  outside suites.
- **Editing someone else's item.** The remedy, when a hand-edited panel
  needs it, is a signed delegation in the author's own register ("this key
  may write my slot's status"), which keeps the single-writer rule. Not
  before a real panel needs it.
- **Assignment by claim.** See the appendix.
- **Per-panel status vocabularies and custom columns.** The body is opaque to
  storage, so these can arrive without a protocol change.
- **Fetching missed versions from peers,** as for messages.
- **Irregular time series, annotations, alert rules, widget-to-widget
  maths.** A feed computes; a widget draws.
- **Drag-to-reorder across writers.** `ord` belongs to each item's author.

---

## 14. The interface

The aim is a surface that looks engineered: dense, quiet, exact. Colour is
used for state and nowhere else. All values below are the tokens in
`frontend/src/app.css`.

### 14.1 The panel, desktop

The panel is drawn as a list, not as a box. Pinned, it is a band under the
channel header and above the message list, on the feed's own ground, inset
16 px, closed by one `--hairline` rule; it does not scroll with the
messages. There is no card surface, border, shadow or radius, and nothing in
it is a pill or a chip. Colour means status and nothing else.

- **Header row, 44 px.** The title in `--display-font`, 15 px, weight 600;
  beside it, in 12 px `--text-muted`, how far along it is in words: `2 of 8
  shipped` (the per-status counts are its tooltip; an empty panel says
  nothing here). Right-aligned: the grouping as two words, `Status` and
  `Release`, the one in force in full ink at weight 600; an overflow menu;
  and a chevron that collapses the panel.
- **The rule.** Under the header, across the panel's width, one 2 px line
  divided in segments proportional to the item counts: asked in
  `--border-strong`, building in `--warn`, review in `--aurora-2`, shipped
  in `--accent`, with 2 px gaps. It is the progress and the header's
  underline at once. Empty, it is a `--hairline` line.
- **Collapsed** the panel is the header and the rule. That is its resting
  state after the first visit; whether it is open is remembered per channel
  on the device.
- **Expanded** the body opens below, to at most 46 % of the viewport,
  scrolling inside with a 16 px fade at the bottom edge.

**Status marks.** An item's status is a 14 px drawn mark (`PanelStatus`): an
open ring for asked, a ring half filled for building, three-quarters filled
for review, a filled disc with a tick for shipped, each in its status colour.
A list can be read by shape as well as by hue.

**Groups.** Each group has a 28 px sticky heading inside the scroller: its
status mark at 12 px, the label in 12 px weight 600, and the count in
`--text-muted`. Clicking it folds the group; the fold's chevron shows on
hover and while folded. *Shipped* is folded by default, as are releases that
are entirely shipped. Grouped by release, the label is the release in
`--mono-font`.

**Rows, 32 px,** one line each, on a grid of
`20px minmax(0,1fr) 132px 72px 64px` with 12 px gaps, and a 24 px column for
the link:

1. the status mark;
2. the title, 13 px `--text`, one line, ellipsis; *shipped* titles are
   `--text-muted`;
3. the owner: a 16 px avatar and the name in 12 px `--text-muted`, ellipsis;
4. the target release, in `--mono-font` 11.5 px `--text-muted`, as text;
5. the ETA, 12 px, tabular figures, right-aligned: `Dec 20`, or `3d` when
   within a week; `--warn-text` when past and not shipped;
6. the link, a 13 px glyph.

When grouped by release the release column shows the status label instead,
in the status colour, so no column repeats its group heading.

A row has no ground, at rest or under the pointer; hovering underlines its
title. A row is a button: it opens the item's detail (desktop: a 340 px
popover anchored to the row; phone: inside the sheet) with the full title,
every field, the author, the time of the last change and the versions kept.
A person's own rows offer **Edit** and **Delete** there, as text; the owner
and moderators see **Remove**. The popover and the overflow menu float over
the feed, so they are the two things here that are surfaces.

**The picture behind a row.** When a row's link points at a message
(`concord://msg/<channel>/<message>`), the detail shows that message's first
two image attachments above the fields, in the flow and without a frame; a
tap opens the app's image viewer. Nothing is stored on the item: the pictures
are read from this device's copy of the linked message (the page already
loaded, else the channel's newest page and up to four pages before it). A
message this device does not hold, one that was deleted, or one in a channel
the account is not in is a single line of `--text-muted` text, never an
error.

**Width, not device.** The layout follows the panel's own width (a container
query at 520 px), not the window's. Narrower than that, a row is two lines,
the title and then owner, release and ETA under it; the grouping words move
into the overflow menu; and the form's fields stack two to a line. So the
same panel is a table when pinned over a channel, a two-line list as a tile
of a dashboard grid, and the phone sheet's list.

A hundred items are a hundred light rows. The list is not virtualised; it
is rendered with keyed updates so that one changed cell touches one row.

**Real-time.** When a cell arrives the row updates in place. The row takes
an `--accent-soft` wash that fades over 600 ms; if the status changed, the
row moves to its new group with a FLIP transition of `--dur-move`. The
rule's segments and the counts change without animation.
`prefers-reduced-motion` removes the wash and the movement.

**Empty and loading.** With no config yet, three skeleton rows at 40 %
opacity. With no items, one line in `--text-muted`, "Nothing tracked yet.",
and for someone who may write, an "Add item" text action beside it.

**Add and edit.** The form is the row being written, on the panel's own
ground: the title on a rule at 15 px; the status picked from the four marks
with their names; then Owner, Release, ETA and Link, each a small label over
a field that is a rule and nothing else, the rule taking `--accent` while it
holds the caret. Cancel and Add are text.

**Several pinned panels.** The title becomes a menu listing them; the panel
shows one at a time.

**Inline.** An unpinned anchor draws the same panel in the timeline at the
message's position, at most 560 px wide, expanded, without the collapse
chevron.

**New panel.** The dialog asks for the title on a rule, in the display face,
and under it draws what is about to be made: the title as typed, the rule,
and one row in each of three states.

### 14.2 The panel, phone

Full width on the feed's ground. Collapsed it is a 44 px row: the title, the
words (`2 of 8 shipped`), the chevron, and the rule under them. Tapping
anywhere on it opens a **bottom sheet** (`BottomSheet`) at 70 % height that
holds the list; the panel does not expand in place, so the message list
never jumps.

In the sheet a row is at least 48 px on two lines: the first holds the
status mark and the title at 15 px; the second, in 12 px `--text-muted`,
holds owner, release and ETA. The grouping words and an add control are
pinned to the top of the sheet. Tap targets are at least 40 px.

Right-to-left layouts mirror the grid; the rule keeps its order of states
and reverses direction.

### 14.3 The dashboard grid (phase 3)

- **Desktop.** A 12-column grid, 12 px gaps, row height 88 px, 16 px page
  padding, no header chrome beyond the channel's own. A widget's `span` is
  3, 4, 6 or 12 columns; its height is 1 row for `num` and `gauge`, 2 for
  `series`, and content height for `table` and `list`. Panels follow one
  another; each panel's title is an 11 px uppercase label above its widgets,
  not a box around them.
- **Tile.** `--bg-2`, 1 px `--hairline`, `--radius-md`, 12 px padding, no
  shadow. Top line: the title in 11 px uppercase `--text-muted`, and at the
  right the value's age in `--mono-font` 11 px (`12s`, `4m`).
- **Number.** The value in `--display-font`, 32 px, weight 600, tabular
  figures; the unit after it at 14 px `--text-muted`. Below, the status text
  if any. A threshold state colours a 2 px bar on the tile's leading edge in
  `--warn` or `--danger`, and the value in `--warn-text` or `--danger-text`;
  the tile's ground does not change.
- **Gauge.** A 270° arc, 6 px stroke, track `--bg-3`, value in `--accent`
  or the threshold colour, with the number at 22 px in its centre.
- **Series.** A line of 1.5 px in `--accent` with an area beneath it fading
  from 14 % to nothing; no grid; minimum and maximum labelled in 10 px
  `--mono-font` at the right edge; the last value as a number at the top
  right. Hover shows a hairline and the value at that point. A new push
  slides the line left by one step over `--dur-move`.
- **Table.** Rows of 28 px, 12 px text, column names in 11 px uppercase,
  hairlines between rows; a cell reading exactly `ok`, `warn` or `bad` is
  drawn as a dot of the matching colour.
- **Stale.** A value older than three times its usual interval dims to 55 %
  and its age turns `--warn-text`. A dashboard never shows an old number as
  if it were current.
- **Phone.** Two columns; `num` and `gauge` take one, everything else two.
  Row height 80 px. The channel header collapses on scroll.

Charts are drawn as inline SVG by the client's own code. No charting library
is fetched and none is needed for five shapes.

---

## 15. Build order

Small slices, each landing with its tests. Slices 1–7 are phase 1 and ship
together as the status panel; the security review comes after slice 4 and
again before release.

**1. The cell.** `PanelCell`, the signing projection, the fold, envelope
caps. Pure code, no store.
Tests: signing bytes are stable against a golden vector; a changed panel,
channel, guild, slot, revision, kind or body fails verification; the fold is
order-independent (property test over permutations and duplicates); equal
revisions resolve by hash on both sides alike; revision 0, an oversize body
and an out-of-quota slot are refused; an unknown kind is accepted.

**2. Store.** `panel_cells`, `panel_cell_versions`, sealed bodies, cascade
with the anchor.
Tests: the body read back is byte-identical; a lower revision does not
overwrite; versions cap at eight and keep first and last; deleting,
expiring and pruning an anchor leave no cell and no version
(`secure_delete` test in the manner of `deleteremnants_test.go`); the
database file holds no title in the clear.

**3. Live lane.** The `panel_cell` kind, admission, events to the page.
Tests, peer-ingest, two and three nodes:
- a cell for another author's register, signed by the sender's own key
  under the other's name, is refused, and the same forged cell inside a
  history-sync response is refused;
- a cell re-signed for another channel or another guild is refused;
- an unsigned frame is refused;
- a frame from a removed, banned or channel-excluded leaf is dropped;
- a cell from an unlisted author is not stored; after the owner lists them
  it is, by sync;
- an older config replayed after a newer one changes nothing;
- cells arriving before their anchor apply when it arrives;
- 10,000 junk frames from one leaf leave state unchanged and are dropped
  unread past the limit.

**4. Authority at render.** The panel view: config, admitted authors, `rm`,
bans, bot marks.
Tests: two members writing different items at once both appear on a third;
a removal by the owner hides the item on every node, and a removal by a
demoted moderator stops hiding it on every node with no further message; a
marked bot's anchor is a panel and its `rm` list is honoured while it holds
Manage Messages; unlisting hides an
author's items everywhere; the view is identical on a node that watched
live and one that joined afterwards and synced from an ordinary member.

**5. Sync.** Digest, key-order stream, resume.
Tests: a node offline through fifty writes converges in one exchange; a
truncated response resumes; a responder serving older cells changes
nothing; a responder omitting cells is corrected by the next peer; an older
build in the exchange is unaffected.

**6. Calls and bots.** `PanelCreate`, `PanelConfigure`, `PanelAddItem`,
`PanelUpdateItem`, `PanelRemoveItem`, `Panel`, `PanelItemVersions`; the
bridge table and `BOTS-PARITY.md`.
Tests: the parity tests pass with every panel call open to bots; a bot with
the right to post creates, configures and removes, and other members' nodes
accept it; a bot without it is refused at its device and on every receiver,
a forged anchor and config included; its slots stay within the quota; its
own device refuses `DeleteMessage` and `PinMessage` on another account's
anchor (§10); the sender rate limit
answers with an error rather than sending; a full write of a hundred items
lands on a peer.

**7. The card.** Sticky and inline card, groups, detail, phone sheet,
older-build fallback text.
Tests: unit tests for grouping, version-order sorting of releases, ETA
formatting and string cleaning; an end-to-end run where a bot moves an item
and a second client's row changes group without reload; before and after
screenshots, desktop and phone, with 0, 8 and 100 items; a pre-panel build
in the guild shows the fallback line and no extra unread.

**8. Volatile lane (phase 2).** No mailbox deposit, no versions, coalesced
disk writes, `PanelPush`.
Tests: a thousand pushes leave one row, no version, no mailbox envelope and
no growth in `applied_actions`; the value survives a restart; an offline
member receives the latest window by sync.

**9. Widgets (phase 2).** `num`, `gauge`, `series`, `table`, in the card and
inline.
Tests: each body's parser against malformed, oversize and hostile input; a
build without a kind draws the placeholder and still serves the cell; a CSP
test that the widget code makes no request.

**10. Feeds (phase 3).** `concord feed`, the ticket, `/concord/feed/1.0.0`,
carrying.
Tests: a feed's home holds no MLS state and no store key; a pushed cell
appears on a third member; the carrier refuses an unbound key, a slot
outside the range, a revision from the future and an over-rate push; a
carrier that alters a cell produces one every receiver refuses; removing the
entry stops display everywhere and stops the carrier accepting; feed cells
vanish when the panel's owner loses Manage Channels.

**11. Dashboard channel (phase 3).** The `View` field, the grid, phone
layout, staleness.
Tests: an older build sees a text channel; a non-administrator's anchor is
not in the grid; screenshots at both sizes with a full grid; a stopped feed
shows as stale within three intervals.

---

## 16. Appendix: external proposals, judged

These came from outside the owner's asks, by way of another project's
tracker. They are not requirements. Each is judged on whether it makes
panels better for Concord in general.

| Proposal | Verdict | Reason |
|---|---|---|
| Writers may add and change only their own items, enforced by a per-item signature every receiver checks | **Adopt** | It is the design's central rule (§4): single-writer registers remove the need for any merge and make authority a signature check that survives sync. Adopted for people as well as bots. |
| The owner or an administrator may remove any item and may not edit it | **Adopt** | Falls out of the same rule; removal is a list in the remover's own register (§4). |
| Bots get only add and update; creating and deleting panels is human only | **Adopted, then reversed** | Built that way in phase 1 and enforced on receivers from the bot mark. Reversed by the owner after 0.69.16: a bot is held to its roles as a person is (§7), and the skew with older builds is handled in §10. |
| A different field list: id, ask, requested-by, assignee, result link | **Adapt** | The fields are the owner's: title, status, owner, target release, ETA, link. "Ask" is the title, "assignee" the owner, "result link" the link, and the id is the register. Requested-by is left out of version 1; unknown fields are preserved, so it can be added without a protocol change. |
| A different status vocabulary: waiting, building, live, done | **Reject** | The owner's asked, building, review, shipped fits a release tracker, and one fixed vocabulary keeps the progress strip and grouping meaningful. An unknown status is shown, not dropped, so a later per-panel vocabulary stays possible. |
| Approval requires a human tap | **Reject for now** | A panel records state; it does not gate anything. Where a status must be set by a person, that person's key should own the item, which the design already allows. |
| One pipeline updates only its own items through its own bot | **Adopt** | Nothing to add: it is a listed writer with its own slots. |
| Compare-and-set claim of an item, earliest signed timestamp wins | **Reject** | The claimer signs the timestamp, so the claimer chooses it. |
| The same, ordered by causal order, lowest hash between concurrent claims | **Reject for version 1; possible later** | Concord's messages carry no causal order, so "made after seeing" would need new metadata on every claim. And a bare lowest hash is cheap to grind: a claimant varies any field and keeps the smallest. A per-panel salt does not help, because the claimant knows it. An ungrindable tie-break has to be fixed before the claim is made, for example the hash of the item's current signature with the claimant's key, which the claimant cannot vary without a new account. More to the point, the design has a simpler answer already: an item has one writer, so its author assigns it, and two people who ask at once are resolved by the one key that can write the field. The owner's tracker, written by one bot from a board, has no race to settle. |
| Everything stays inside Concord's end-to-end encryption | **Adopt** | True of every part, including feeds, which reach members only through a member's MLS frame (§12). |

---

## As built (phase 1, slices 1–4)

Where the design above was silent or had to be adjusted, this is what was
built and why. Code: `internal/panel` (pure: cell, projection, fold, config,
admission, view), `internal/store/panels.go`, `internal/app/panels.go`,
`internal/app/panelsync.go`.

- **The body travels as bytes, base64 in JSON,** not as `json.RawMessage`.
  `encoding/json` compacts and HTML-escapes an embedded `RawMessage` when it
  marshals one, so a body that was not already in that form would change at
  the first re-serve and fail verification at the next hop. As bytes, what
  arrives is exactly what is stored and served. The projection is unchanged:
  it hashes the body bytes. Golden vectors freeze the signing bytes and the
  wire form.
- **An `rm` entry is an object,** `{"a": key, "s": slot, "r": rev}`, in
  `{"rm": [...]}`. Entries naming slots below 16 are ignored; more than 64
  entries remove nothing.
- **Slot 1 is admitted** from the owner, or from an account that holds Manage
  Messages now and is not a marked bot. Rendering asks again. A cell refused
  because the mark or the role had not arrived yet is brought later by sync.
  (The bot exception is gone after 0.69.16; see "Bots under their roles".)
- **The bot mark is also asked at admission:** no cell is stored for an anchor
  whose author is a marked bot. Rendering asks again. (Gone after 0.69.16.)
- **An author keeps its own cells** in data slots (16–271) even when the
  config its device holds does not admit them yet. Rendering shows them only
  once a config admits them, and a responder serves only what it would admit,
  so nothing is shown or spread early; but a writer listed after writing, or
  whose listing sits across a fork, still has the cell for sync to bring.
- **A banned author's cell is refused** on both lanes, as well as hidden at
  render.
- **A config that fails its caps is no config:** the panel shows its skeleton
  and the owner's items. A key listed twice counts at its first entry.
- **The live frame** is counted against its sending leaf, and checked against
  the 16 KiB cap, before the message signature or any cell is read.
- **Cells ahead of their anchor** are held as cells, each verified first, one
  per register with the newest kept, at most 256 in all and 64 per sending
  account, for two minutes. The anchor's arrival on either lane admits them
  through the whole of admission again.
- **Events to the interface** are debounced per panel, once a second, after
  the newest change (`OnPanel`). The interface reads the whole view again; a
  hundred items is cheap.
- **Item fields.** Cleaning removes every control and format character,
  zero-width joiners included. The owner field takes up to 64 characters, so a
  fingerprint fits. A body that does not parse, or whose title is empty after
  cleaning, is not shown. A non-item kind is shown as a placeholder.
- **An unlisted member's cells on an open panel** are shown only while that
  account is a member.
- **Sync arrived with slice 3**, because slices 3 and 4 test it. The request
  says it takes cells (`pno`) and lists, per panel held, the digest and a
  resume key (`pn`). The answer carries cells in key order (`cells`) within
  192 KiB and the room left under `syncSealedCap`, and names the panels it cut
  short (`pcut`); the requester resumes after the last cell it received, kept
  in memory per peer. The responder re-admits each cell under its current
  config before serving. **Restricted channels' cells are not served by sync
  yet**: they reach members by the live lane and the mailbox until slice 5
  seals them under the channel key, as rows are.
- **Forks (DESIGN §7.5).** Frames sent on a losing branch are unreadable on
  the other side for good. Nothing about a panel depends on them: every
  author keeps its own cells, a re-welcome keeps the store, and the digest
  sync moves whatever one side holds that the other lacks, items, configs and
  removals alike. Two devices of the owner writing the config on two branches
  produce the same revision, and the hash decides it on every device.
  Permission changes fail closed in the meantime: a removal counts only from
  an account that holds Manage Messages in the governance this device has
  folded, and a writer counts only while this device's config lists it. Tested
  by `TestPanelCellsSurviveAFork`. Until slice 5 the same holds for restricted
  channels only through the mailbox, so a cell in a restricted channel whose
  frame was lost to a fork waits for that slice.

### After the review of slices 1–4

- **The sync digest names writes, not revisions.** Each register enters the
  digest as (author, slot, rev, tie), the tie being the SHA-256 of the cell's
  signing bytes, which is what the fold compares at equal revisions. §6.3
  gives (author, slot, rev); with that, two devices holding different writes
  of one register at one revision digest alike and never exchange the winner.
- **The digest covers only what a device would serve.** A cell held but not
  servable is in no answer, so it is in no digest.
- **Cells whose author has lost its standing are dropped,** when a config is
  stored and before each sync request: an unlisted author's, a slot past a
  shrunken quota, a member's who left an open panel, a banned account's, the
  removals of someone who no longer holds Manage Messages. This replaces the
  line in §9 that other members' cells remain on disk until the anchor goes.
  A device keeps its own account's cells. If an author's standing
  returns, its cells return from its own device by sync. Until they do, a
  device that dropped revision 9 will take revision 5 from a peer that only
  ever had 5; it is corrected when the author's device is next asked.
- **A cut-short answer names at most sixteen panels:** the one cut in the
  middle, and those the requester was resuming that found no room. `More` says
  the rest. A resume point is dropped as soon as an answer from that peer does
  not name its panel.
- **The receive limiter is one table per guild.**

### After slices 5–7

- **The config is read through a frozen v1 parser** (`ParseConfig`): exact
  keys, `title`, `open`, `group` and `allow` with today's checks; a v1 field
  of the wrong type voids the config; every later field (`w` in phase 2) is
  decoded on its own and one that fails is ignored by itself. `name` and
  `feed` inside an allow entry are advisory in the same way. A golden list of
  accepted and refused bodies (`TestConfigGolden`) is what later builds keep.
- **The envelope is frozen by a golden table** (`TestEnvelopeGolden`). A later
  kind takes the 4 KiB cap and never another.
- **An unverified row is not an anchor.**
- **A panel stands while its owner does.** Rendering asks that the anchor's
  author is a member of the guild now and not banned; otherwise the anchor is
  drawn as the text it is.
- **Sync, slice 5.** Restricted channels' panels are digested, served and
  pruned like any other, but only between two devices that may both read the
  channel by this device's fold (and whose key heads are clear, as for rows);
  their cells travel in `scells`, sealed under a current channel key with the
  grant that opens it, and the requester takes a restricted channel's cells
  only from that seal, judged against the account whose MLS leaf encrypted the
  payload. A requester names, in `pskip`, up to 64 panels whose cells it
  dropped from that peer's answers for want of the anchor, kept per peer while
  the anchor stays missing; the responder skips them. Each stored cell keeps
  its tie beside it, so a digest reads no body but the config's.
- **Calls, slice 6.** Every write is checked first against what receivers
  check (the mute, the send right, standing under the config held), applied
  here, and queued; a refused write is an error and nothing is sent. Writes
  to one channel leave in frames of up to sixteen cells, the newest per
  register, at most 18 frames per 11 seconds per channel, inside every
  receiver's 20 per 10; this replaces §8's per-panel 12 a minute with a burst of 24.
  More than 512 cells waiting in one channel is an error. A hundred items
  added one call at a time land on a peer in about a second and a half.
  `ChannelPanels(channelID)` lists a channel's panels for the card.
- **No revision goes through the page.** `Panel` returns no revisions;
  `PanelRemoveItem(channelID, panelID, author, slot)` names the register by
  the author's key in base64 or its fingerprint, and reads the revision from
  the store. A write at the last revision is an error rather than a wrap.
- **Bots** are refused `PanelCreate`, `PanelConfigure` and `PanelRemoveItem`
  at the bridge, and `PinMessage` and `DeleteMessage` when the target is an
  anchor this device draws (`IsPanelAnchor`). (Replaced after 0.69.16; see
  "Bots under their roles".)
- **The card, slice 7** (`PanelCard.svelte`, `PanelStrip.svelte`,
  `lib/panels.js`). Built to §14 with three changes the app's design rules
  require: labels are sentence case at `--fs-small`, weight 600, rather than
  11 px uppercase; reduced motion is keyed on `:root[data-motion="reduced"]`
  (Appearance › Motion) rather than the media query; and the progress strip's
  segments resize without a transition, because the motion tokens move only
  transform and opacity. A pinned anchor in the timeline is a one-line
  reference ("pinned at the top of the channel"); an unpinned one is the card
  inline; a row the core does not treat as a panel falls back to its text. The
  core sends a `panel` event, at most once a second per panel, and the card
  reads the whole view again. Before/after shots and the live check that a row
  another member's core moves changes group on a second page without a reload
  are `scripts/e2e/specs/shots-panels.spec.mjs`. Not done: a run beside a
  build from before panels (the fallback line and no extra unread) — §10's
  argument stands on `wireMessageKind`, which drops the frame before storage.

### After the final review

- **A frame is bounded by bytes as well as by count.** The sender fills a
  frame with up to sixteen cells of one panel and stops at 16 KiB, the cap
  every receiver drops a frame over. Sixteen items with a link each are past
  it; counted only, such a frame was never sent and its cells reached others
  by sync alone.
- **A write that cannot be queued is not kept.** The queue's room is asked
  before the cell is stored, so the error for a full queue is true: nothing
  was written here, and a caller that tries again writes once. One own write
  runs at a time, from the choice of a slot to the queue, so two calls at once
  never take one slot or one revision.
- **The sender's window is a second longer than the receiver's,** and a frame
  is counted once it has left, so two bursts that arrive closer together than
  they were sent still fit in one receiver window.
- **A sealed channel's grant is counted.** The grant that opens a restricted
  channel's cells names everyone allowed in the channel and can be hundreds
  of kilobytes, outside the cells' byte budget. The answer is measured again
  after each channel is sealed in, and a channel that would take it past what
  the transport carries waits for the next round.
- **Only a well-formed panel id is remembered.** The requester checks a
  cell's envelope before anything else, so `pskip` holds ids of at most 64
  characters. A row that is held but is no panel on the requester (deleted,
  unproven, a marked bot's) is named in `pskip` like a row not held.
- **Finding a channel's panels starts from the cells,** not from the
  channel's messages, which sync would otherwise read through for every
  channel on every pass.
- **Bots and anchors.** The bridge judges an anchor in the channel its row is
  in, whatever channel the bot names. No argument of a bot's call may end in
  the marker, so `SendMessage` and `EditMessage` are not `PanelCreate` by
  another name. `PurgeMessages`, for people and bots alike, leaves panel
  anchors: a panel goes by a delete of that one message.
- **The Pins tab and its count** leave out a pinned panel anchor, as the
  pinned-messages list does.
- **§10, as far as it is checked.** `TestPanelFrameIsNeverARow` holds the two
  facts the argument needs on this side: `panel_cell` is an action, and it is
  not a kind history sync carries. On a build before panels `wireMessageKind`
  is "a synced kind or an action that build knows", which a `panel_cell` frame
  is neither, so it is dropped before storage. That is by reading the earlier
  build's code; a run beside such a build is still not done.

### Bots under their roles (after 0.69.16)

The owner reversed the phase 1 bot rule (§7). What changed, by place:

- **Bridge** (`internal/bridge/botrpc.go`): `PanelCreate`, `PanelConfigure`
  and `PanelRemoveItem` moved from `humanOnly` to the open list.
  `botAnchorRefusal` keeps only the marker check on message text; it no
  longer looks at pin and delete targets.
- **Core, sending** (`internal/app/panelcalls.go`, `guild.go`): `PanelCreate`
  no longer refuses a marked bot; posting in the channel is the check, as for
  a person. `PanelRemoveItem` asks Manage Messages alone. `PinMessage` and
  `DeleteMessage` call `botPanelSkewRefusal`, which refuses a marked bot's
  pin, unpin or delete of an anchor another account made, for §10.
- **Core, receiving** (`internal/app/panels.go`, `guild.go`): `panelAnchor`
  no longer refuses a bot's anchor, `panelMayRemove` no longer refuses a
  bot's `rm` list at admission or at render, and `applyPin` and
  `applyDelete` no longer call `panelTargetGuarded`, which is removed.
  Everything else a receiver checks is unchanged: the live lane's send gate
  for the anchor and for every cell, the signature, the slot ranges, bans.
- **What the send gate does not cover.** It is an arrival-time check on the
  live lane, for a bot as for a person (§4). History sync does not ask it of
  a signed row, and panel sync does not ask it of a cell. So a modified
  client whose account may read a channel but not post in it can still have
  its anchor and config taken by a device that catches up from it. That was
  already true of a person's modified client; it is now true of a marked
  bot's, whose anchor was no panel on any lane before. The tests exercise
  the live lane only. Closing it would mean asking the send right when the
  panel is drawn, for everyone.
- **What the sender's hold does not cover.** `botPanelSkewRefusal` judges
  the row this device holds, in the guild of the row's own channel, by the
  rule 0.69.16 receivers apply. A target the bot does not hold is not
  judged, and neither is a bot that has not yet folded its own mark; both
  are sent, and older devices that hold the anchor refuse them.
- **Tests:** `TestBotPanelsUnderRoles` covers the sender and the receivers
  with and without the role, forged anchors, configs and removals, slot
  bounds, pins and deletes, and a role taken away.
  `TestPanelAuthorityAtRender` and the bridge's panel tests now assert the
  new rule.

No test runs beside a 0.69.16 build. The §10 behaviour of older builds is by
reading their code: `panelAnchor`, `panelMayRemove` and `panelTargetGuarded`
as they stood in 0.69.16, and the card's fallback in `Message.svelte`.

## As built (phase 2: data widgets and the volatile lane)

Code: `internal/panel/widget.go` (the `w` field, the data bodies, binding
at render), `internal/store/panelvolatile.go` (coalesced disk writes),
`internal/app/panelpush.go` (`PanelPush`, the floor, the budget),
`frontend/src/WidgetTile.svelte`, `SeriesChart.svelte`, `WidgetGrid.svelte`,
`lib/widgets.js`, and the grid in `DashboardView.svelte`.

- **The `w` field** is a later field of the frozen v1 config, decoded on its
  own (`ParseWidgets`): a value that is not a list, or a list of more than
  24, is no widgets and the config stands. Each entry is read on its own.
  `id` (1 to 24 of `a-z0-9-_`), `t` (kind-shaped) and, for a data widget,
  `src` are required; an entry without them is dropped, and so is a repeated
  id. Every other field is advisory and read as absent when it fails its
  check: `title` (40), `unit` (12), `dec` (0 to 6), `min` and `max` (finite,
  dropped together unless min < max), `th`, `span` (3, 4, 6 or 12, else 3 for
  num and gauge and 6 for the rest), `iv`, `cols` (6 of 24), `group`. A null
  is absent. A widget type this build does not know keeps its place and is
  drawn as "Needs a newer Concord". `TestConfigWidgetsGolden` holds the
  accepted and refused shapes.
- **`src` is `[writer, slot]`**: writer 0 is the panel's owner, k the
  config's k-th allow entry, slot 16 or above. A list takes no `src` (every
  item), `[writer]` or `[writer, lo, hi]`.
- **Thresholds are `th: [warn, bad]`**; the direction is their order: warn ≤
  bad means higher is worse, otherwise lower is worse. A series is judged by
  its last point.
- **`iv`** is how often a value is expected, in seconds; a value older than
  three of them is stale (§14.3). Without it a series uses its own `dt` and
  anything else 15 s, the interval §11 suggests.
- **Data bodies** are parsed strictly (`ParseData`): one JSON object, no
  trailing data, numbers finite. `num` and `gauge` need a number `v`; `s` is
  cleaned to 24 characters. A `series` needs an integer `t0` ≥ 0, an integer
  `dt` from 1 to 86,400 and at most 240 points, each a number or null (a
  gap). A `table` has at most 20 rows of at most 6 cells, each a string, a
  number or a boolean, drawn as cleaned text of 40 characters. Unknown fields
  are ignored and kept, as for items.
- **Rendering binds a widget to its register** under the same authority as
  an item: a register that is unlisted, past its quota, banned or removed is
  "empty"; a cell of another kind than the widget is "kind"; a body that
  does not parse is "bad". Data cells no widget names are not placeholders.
- **Feeds (§12.2) are drawn only while the panel's owner holds Manage
  Channels** (the guild's owner does), on every device, at render: an allow
  entry with `feed: true` that is not the owner's own key is hidden
  otherwise. **The feed protocol itself is not built**: no `concord feed`,
  no ticket, no `/concord/feed/1.0.0`, no carrying. A data source today is a
  member (the owner's own device, or a listed bot), phase 3 option A.
- **The volatile lane.** A frame never mixes data cells with others
  (`nextPanelFrame`), and a frame of data cells only is not deposited in any
  mailbox (`panelFrameIsData`, in `sendCoreWith`). Data cells are not held
  for an anchor that has not arrived. They keep no versions. On disk a data
  register is written at most once every 30 s (`PanelDataWriteGap`): the
  first write of a register goes to disk at once, later ones are held in
  memory and every read of the panel (`PanelCell`, `PanelCells`,
  `PanelTriples`, and so the view, sync and the digest) sees the held cell
  in place of the row. A pass every 5 s writes those due, and `Close` writes
  all. Every write of a register goes through `PutPanelCell` one at a time,
  so the held cell and the row never race; a held cell whose row has gone
  (the anchor deleted, the register pruned) is neither read nor written.
- **The sender's floor** is per register: a push goes to the queue at once
  when the register last left 5 s ago or more; otherwise it waits, replacing
  any push already waiting, and leaves when the 5 s have passed. It is stored
  and drawn here at once either way. **The budget** is 240 KiB of data bodies
  a minute per panel, counted when the push is accepted; past it the push is
  an error and nothing is written.
- **`PanelPush(channelID, panelID, slot, kind, dataJSON)`**, open to bots and
  to the page's own `/rpc`, so the owner's device can push to its own panels
  as a listed bot does to its registers. `{"append": [t, v]}` with an
  optional `"dt"` (default 15) keeps the window in this core: the point goes
  to step round((t − t0) / dt); a later step fills the steps skipped with
  gaps; an earlier step within the window replaces that point; a point
  before the window is an error; a silence longer than the window starts a
  new one at t; a new `dt` starts a new window; past 240 points the oldest
  go and `t0` moves on.
- **`PanelConfigure` takes `widgets`**, checked as receivers will read them
  (a widget they would drop is an error here), and keeps the held list when
  the field is absent, as it keeps `ord`, so the settings sheet does not wipe
  a dashboard. An empty list makes the panel a status list again. Settings
  over 4 KiB are an error that says so.
- **`Panel` and `DashboardPanels` return `widgets`**, each with its config,
  state, the register's author, its time (never past now), its threshold
  level and its parsed data; a list widget carries its items.

**The grid, as built (§14.3), with the app's design rules.** The range labels of a series are `--fs-micro` (11 px), the floor the app sets, not 10 px. Labels are
sentence case at `--fs-small`, weight 600 (the panel's in `--text`, a
tile's in `--text-muted`), as slice 7 did. A panel of widgets is no box: its
title is a label over its tiles, and the panel spans the sum of its widgets'
spans, at most 12, with its tiles on the page's own columns through
`subgrid`, so the tiles of panels side by side line up; panels pack densely.
A status-list panel in the same grid is its card, as before. **Rows are
112 px, not 88**: a 32 px value with its status line under it and the tile's
top line does not fit in 88 at the app's type sizes. A number or gauge is
one row even beside a taller table or list; a series is two. Narrower than
640 px, and on a phone, the grid is two columns at 104 px: num and gauge
take one, everything else both. A gauge's stroke stays 6 px at any size. A
series' new push slides the line by the steps it moved; reduced motion
(`:root[data-motion="reduced"]`) removes it, as it removes the panels' own
movement. A list shows ten items and says how many more. The age ticks once
a second while the page is visible. One `panel` event reloads that panel
only, not the wall. A pinned or inline card of a panel with widgets draws
them (`WidgetGrid`) in place of its rows, on its own width.

**Tests.** `internal/panel`: `TestConfigWidgetsGolden`,
`TestWidgetAdvisoryFields`, `TestWidgetLevel`, `TestDataBodies` (malformed,
oversize, hostile), `TestRenderWidgets` (binding, authority, feeds), and the
data kinds in `TestEnvelopeGolden`. `internal/store`:
`TestPanelDataIsVolatile` (a thousand pushes, one row, no version, one disk
write, the newest read back and kept across a restart),
`TestPanelDataFlushAndCascade`. `internal/app`: `TestPanelPushVolatile`
(three nodes and a late joiner: refusals, the floor, no mailbox deposit,
nothing in `applied_actions`, sync to a member who was not there),
`TestPanelPushAppend`, `TestPanelFramesKeepTheirLane`. Frontend:
`lib/widgets.test.mjs`. End to end: `dashboard-widgets.spec.mjs` (six
panels, nineteen widgets, a listed writer, a live push, stale dimming, the
shots) and `perf-dashboard-widgets.spec.mjs`. Not done: the CSP test that the
widget code makes no request (§15 slice 9); the e2e asserts no charting
script is loaded, and the widget code has no fetch, but no CSP report is
read.

### After the review of phase 2

- **One lock order in the store: the held data cells, then the database.**
  `DropPanelRegisters` held the write connection while it waited for the
  held cells, and `FlushPanelData` and `PutPanelCell` the other way round,
  which could deadlock. It now takes the held cells first, as they do. The
  flush writes everything due in one transaction. Readers copy the held
  cells of their panel before they open a query, so none holds a pooled
  connection while it waits. `TestPanelDataLockOrder`.
- **An append never jams.** A window that would pass the 4 KiB a cell
  holds drops its oldest points, moving `t0` on, until it fits; 240 points
  at full precision are past it. Appended values are kept exact, so a
  counter reads as it was sent (the review's fix first cut them to six
  significant digits, which turned 1234567 into 1234570). A point more than
  a day ahead of the device's clock is refused.
- **A data cell's revision is at least the time in milliseconds.** Data
  cells reach disk at most every 30 s, so after an unclean exit (a crash, a
  killed process, power) a device holds an older revision of its own
  register than its peers do, and has lost the pushes of up to the last
  30 s. Counting on from the revision on disk, its next pushes would lose
  the fold on every peer until they passed the lost ones; from the clock they
  win at once. A clock set back below the revisions held counts on by one,
  as before. Items and configs are written to disk at once and are not
  affected.
- **Widgets follow their writer.** A widget names its writer by its place in
  the allow list, so rewriting the list without widgets (the settings sheet)
  would have bound a widget to whoever took the place. `PanelConfigure` now
  moves each widget to its writer key's new place and drops a widget whose
  writer is no longer listed. Given widgets, a writer number past the list is
  an error.
- **This build keeps what it does not know in a widget.** A rewrite without
  widgets carries the held `w` entries as their bytes, adjusting only `src`.
  Fields a later build adds to a widget survive this build's settings
  sheet. Unknown fields at the top of the config are still not kept, as in
  phase 1.
- **An outside key is a feed, flag or not.** At render a listed key that is
  not a member account of the guild is drawn only while the panel's owner
  may bind keys (Manage Channels), whether or not its entry says
  `feed: true`: the flag is advisory, and binding an outside key is the
  administrator's decision either way.
- **A slot is an item's or a widget's.** `PanelAddItem` skips the slots the
  config's widgets read for the caller, `PanelPush` refuses a slot that
  holds one of the caller's items, and `PanelUpdateItem` a slot that holds
  the caller's data.
- **A queued write is replaced only by a newer one,** so a push released
  from the floor cannot overtake a fresher push already queued.
- **The budget counts what leaves.** Pushes replaced inside the floor cost
  nothing; a push is refused only when what has left in the last minute and
  this one would pass 240 KiB.
- **The grid** reads the whole wall again when a panel's config changes its
  order, title or widgets (`Panel` now returns `ord`); falls back to the
  panel's own columns where `subgrid` is not supported; and draws a table's
  `ok` dot in `--presence-on` rather than `--ok`, which is ink in the
  default theme. A series or gauge whose range reaches ±1.8e308 is computed
  in halves and draws without NaN.

**Older builds (§10), for widgets.** A build with phase 1 only:

- reads a config with `w` as before, the field being a later one, and draws
  the panel as its status list: the owner's and listed writers' items, and
  the data cells counted as registers it cannot draw;
- stores and serves data cells, live and by sync, like any later kind at
  the 4 KiB cap, but keeps no in-memory copy, so on those devices each
  arriving push is a disk write. It has no `PanelPush`, so it sends none;
- **drops `w` if its owner saves the panel's settings there**, since that
  build writes the config from its own fields: the widgets disappear on every
  device until the owner configures them again from a newer build. Data
  cells are untouched and reappear with the widgets.

Builds before panels see the anchor's text, as before.
