# The Discord bridge

This is the design for keeping a Discord server and a Concord guild in step
while both are in use. `docs/MIGRATION-DISCORD.md` moves a server once: the
history arrives as an archive and the people link themselves to it. That
leaves a gap in time. Until the last member has moved, people still talk on
Discord, and a guild that shows none of it looks abandoned on the day it
opens. The bridge closes that gap in two steps. The **mirror** carries
everything said on Discord into Concord, continuously, starting where the
import stopped. The **two-way bridge**, turned on channel by channel, also
carries what is said in Concord to Discord, so the two rooms are one
conversation.

It was written for Benzene (about 700,000 messages, 47 channels, 20 GB of
files, already imported) and nothing in it is specific to Benzene.

Sections marked **[security review]** decide who may be shown as whom, what
leaves end-to-end encryption, or how untrusted bytes are read. They are
reviewed before they are built. Nothing here is built yet.

## 0. The design in one page

1. **A bridge is a member.** It is a bot identity of its own, invited like any
   bot, marked as a bot, and named as the guild's bridge by a record only the
   owner can sign. It reads the channels it is let into and no others. Kicking
   it stops it.
2. **It runs in a process of its own, on a machine the owner chooses.** The
   Concord binary gains a mode, `concord --bridge`. The desktop app starts it
   as a child process, or the owner runs it on a machine that stays on. The
   Discord bot token lives in that process's sealed store and nowhere else.
   The process that holds the owner's account key never opens a connection to
   Discord, and no member's client ever does.
3. **A mirrored message is an ordinary live message with an origin.** The
   bridge sends it; a signed field says which Discord message and which
   Discord author it stands for. Clients draw it under the Discord author's
   name with a Discord mark, and honour that field only from the bridge the
   owner named.
4. **Message ids are derived, not remembered.** The Concord id of a mirrored
   message is a keyed hash of the Discord message id. Sending the same
   Discord message twice produces the same Concord message, so a crash, a
   restart or a replaced machine cannot make a duplicate.
5. **The archive is the cursor.** Every archived message carries its Discord
   id, so the bridge reads the point to continue from out of the archive
   itself. Benzene continues from its last imported message with no gap and
   no overlap.
6. **Nothing leaves Concord unless the sender's own client marked it.** A
   message is relayed to Discord only from a channel the owner declared
   two-way, and only if the client that sent it showed its user the label
   and set the outgoing mark. A client too old to show the label cannot set
   the mark.
7. **What members are told comes from the owner's signed record,** not from
   the bridge. The label on a bridged channel, the notice when it is turned
   on and the list of what is mirrored are drawn by each client from guild
   state. The bridge cannot hide them.

Two limits are stated here once. A bridge cannot make Discord private: what
is relayed to Discord is held by Discord in plain text. And no design stops a
member from copying a channel elsewhere by hand or with a silent bot; what
this one guarantees is that the declared bridge relays only what was marked,
and that every client shows what was declared.

## 1. Who runs it, and where the token lives

### 1.1 The bridge process

`concord --bridge` is the headless core with a bot identity, as `concord
--bot` is, plus the bridge runner (section 4) and one network adapter. It has
its own data directory, keystore and passphrase. One data directory is one
bridge, and one bridge serves one guild and one Discord server.

It does not use the JSON bot interface of `docs/BOTS.md`. That interface
cannot create channels, roles or emoji, and a mirrored message needs a field
it does not carry. The runner calls the core in process. The bridge is
otherwise a bot in every sense the guild knows: it declares itself one, the
owner's client marks it, and a channel that keeps bots out keeps it out.

There are two ways to run it, and the wizard offers both.

| | On this computer | On another machine |
|---|---|---|
| Who starts it | The desktop app, as a child process, with the app | The owner, with `concord --bridge`, under whatever keeps services running there |
| Data directory | `<CONCORD_HOME>/bridges/<guild id>/` | `CONCORD_HOME` on that machine |
| Passphrase | Random, kept in the owner's sealed store, handed to the child on a pipe | `CONCORD_PASSPHRASE`, as for a bot |
| Token entry | Pasted into the wizard, passed to the child on a pipe | Typed at that machine's terminal: `concord --bridge setup` reads it without echo |
| Live when | The app is running on that computer | That machine is up |

A phone cannot host a bridge. A phone can do everything else: read the
status, pause, resume and change which channels are mirrored, because those
are records the owner signs from any of his devices (1.3) and the bridge
obeys when it sees them. No screen on a phone waits for an answer from the
host; it shows what the host last reported and when.

### 1.2 Why not the owner's own account

The owner's key would be simpler to build on: it can already create channels
and sign archives. We do not use it for the mirror, for four reasons.

- A bridge that is the owner holds the key to every channel. A bridge that is
  a bot holds only the keys of channels it was let into, and that is enforced
  by the channel encryption of DESIGN §7.7, not by the bridge's good conduct.
- The machine that stays on is the machine most likely to be a rented one. It
  should hold a bot's key, not the key that owns the guild.
- Members can see a bot, open its card and read what it may read. They cannot
  see a second role played by the owner's account.
- The rule "honour an origin only from the named bridge" needs a sender that
  is not also a person who chats.

The cost is that the bridge cannot sign an archive, since only the owner
can. Section 5.3 shows where that matters and what is done about it.

### 1.3 Two records: the policy and the status **[security review]**

**The bridge policy** is guild state, signed by the effective owner, carried
on the meta topic and in sync like the link table, stored and verified as raw
bytes, newest `seq` wins:

```json
{ "v": 1, "guild": "<full guild id>", "seq": 7,
  "bridge": "<account pubkey of the bridge member>",
  "net": "discord", "space": "<discord server id>", "spaceName": "Benzene",
  "state": "on",
  "rooms": [ { "channel": "<concord channel id>", "remote": "<discord channel id>",
               "mode": "mirror", "local": false, "since": 1797120400 } ],
  "auto": "ask",
  "signer": "…", "signerKey": "…", "sig": "…" }
```

`state` is `on`, `paused` or `off`; `off` carries `offAt`, the time the owner
turned the bridge off. A room's `mode` is `mirror` or `twoway`, or `ended`
with an `until` time once it has been stopped (9.6). `local` says
whether members may post in a mirror-only channel (7.4). `auto` says what
happens to a channel created on Discord later: `ask`, `public` or `never`. At
most one policy per network per guild, at most 512 rooms.

`former` lists up to 16 bridges the owner replaced, each with the `until`
time it was replaced; their origins dated at or before it are still honoured,
so a room's history keeps its Discord authors when the bridge account
changes. The owner's client fills it in when he names another bridge. A
bridge dates its own rows, so a former bridge can still write into the past
of a room it mirrored. Replacing a bridge therefore offers two choices: keep
believing its past rows, or stop believing it altogether (the client's
`forget`), which leaves it out of `former` and draws none of its rows as
mirrored. A bridge replaced because it is no longer trusted must be
forgotten and also removed from the guild: a bridge account removed or banned
from the guild is believed for nothing, at drawing time, whatever lane its
rows came by, since history sync does not refuse a removed member's rows.

Which edition is in force: one signed by the owner now replaces one signed by
anyone else (a former owner's), whatever the two `seq`s; between two of the
owner's, the higher `seq` wins, and equal `seq`s are settled by the greater
SHA-256 of the record, so every member settles them alike. Every device
remembers the highest `seq` it has seen from each signer and refuses an
edition below it, whatever is held: otherwise, after ownership goes A to B
and back to A, any old edition of A's would replace B's record, and whoever
kept one would choose which is in force. The owner's client numbers an
edition past the highest `seq` it has seen from its own key, never from
someone else's. `seq` is capped at 2^53. At the cap the client signs at the
cap again, varying a `nonce` until the record's hash beats the one held; each
edition must out-hash the last, so a bounded search buys about eleven more
editions, not an endless supply. No honest client gets there: only the
owner's own key can sign at the cap.

Every client reads it, and four things follow from it and from nothing else:
which sender's `origin` fields are honoured, which channels carry the
mirrored or bridged label, which channels accept the outgoing mark, and the
notices members see when any of that changes.

**The bridge status** is a small record the bridge itself sends on the meta
topic, at most once a minute when something changed and every five minutes
otherwise:

```json
{ "v": 1, "guild": "…", "instance": "<8 random bytes, per start>", "at": 1797120460,
  "state": "live", "queue": 0, "last": 1797120455,
  "rooms": { "<concord channel id>": { "state": "live", "last": 1797120455, "behind": 0 } },
  "need": [ "intent-content" ] }
```

It is accepted only from the policy's `bridge` key. `need` holds problem
codes from the table in 9.5, never free text. Clients treat a status older
than twelve minutes as *offline*. A status tells members whether the mirror
is working; it grants nothing and nothing is decided from it except what is
drawn.

`instance` is the guard against two copies. A bridge that starts and sees a
status from another instance less than twelve minutes old refuses to run and
says where the other one is. "Another" means one this data directory did not
start: the directory keeps the ids of its own last few starts, so a bridge
restarted within the twelve minutes does not take its own last status for a
rival's. A running bridge checks again every quarter minute and stops when a
younger rival appears. A status dated more than five minutes ahead of the
bridge's clock is a fast clock's, not a rival's, and is ignored; and a
bridge may replace a held status of its own that is dated ahead.

On one machine the guard is a lock file in the data directory naming the
host and process: a second start, or a copy of the directory made while the
bridge runs, refuses at once. Across machines it is the status alone, and
that has a limit: a copy carried to another machine and started there runs
beside the original until the first status of either reaches the other,
under a quarter minute when both are online and up to twelve minutes if one
was offline. Two copies duplicate nothing (4.2); they spend Discord's rate
limits for that while. Moving a bridge (1.4) erases the old copy. Two copies would not duplicate messages (4.2);
they would spend Discord's rate limits against each other.

### 1.4 The token

The bot token is the one secret Discord gives. Whoever holds it reads
everything the bot can read and, once two-way is on, can post into the
server.

- It is stored in the bridge's sealed store, encrypted at rest like any
  keystore content.
- It is never written to guild state, a policy, a status, a log, an export of
  settings, a crash report or the command line. The log redactor replaces
  anything of a token's shape.
- It is never sent to another peer, including the owner's other devices. A
  bridge on another machine gets its token typed at that machine.
- The wizard shows it once, masked to its last four characters afterwards.
  There is no "reveal". To replace it, paste a new one.
- **Disconnect** erases it and, before that, deletes the webhooks it created
  on Discord, so nothing that can post is left behind.

Webhook URLs are secrets of the same kind, since anyone holding one can post
under any name, and they are kept the same way. So are the two keys of 4.2
and 3.2.

Moving a bridge to another machine is an export of its data directory sealed
under a passphrase the owner types, imported there. The old copy erases
itself when the export completes, and the instance guard covers the case
where it did not.

## 2. What the mirror carries

The rule for content is the import's rule: what the import carries, the
mirror carries, in the same shape, so a channel reads the same above and
below the line where the archive ends.

| From Discord | In Concord |
|---|---|
| A message | A live message from the bridge with an `origin` (3.1), drawn under the Discord author's name and portrait |
| An edit | An edit of that message; the row shows "(edited)" |
| A delete, a bulk delete | The message is deleted. Deletes are always honoured |
| A reply | A reply to the mirrored message; when the target is in the archive, a quote of it, as the import draws |
| A forwarded message | A line saying it is one, the forwarded text and its files, and its embeds, layout and stickers as a message's own |
| Reactions | A count per emoji on the row, kept current (3.4). Who reacted is not carried, as in the import |
| A pin, an unpin | The message is pinned or unpinned in Concord |
| A thread, a forum post | A thread under the mapped channel, opened when the first message arrives; forum tags carried |
| A picture, video, file, voice message | Downloaded by the bridge, cleaned, sealed and attached (section 6) |
| A raster sticker | A picture. A Lottie sticker is its name in text |
| A custom emoji | The guild pack's emoji of that name; a new one is added to the pack |
| A link preview or bot embed | Its text (title, description, fields) as a quoted card of at most 6,000 characters, the title linked to its page. A code block in it is written as code spans, a line each, as a block would end the quote. Its picture is attached when it is on Discord's own file hosts; one on a third-party host is not fetched, and is a link. A preview Discord adds after the message is sent on as an edit, so the message reads "(edited)"; one added while the bridge was away, and one the author removes, is not followed. An edit carries the card's text; a picture it adds is not attached |
| A bot's post laid out in components | Its text blocks, link buttons and pictures as a quoted card, under the same rules as an embed. Parts it gains later are sent on as an edit |
| A mention of a user, role or channel | The name as text; it notifies nobody here (6.1, 8.5) |
| `@everyone`, `@here` | Text that pings nobody |
| A poll | Its question and options as text; results when it closes |
| A new channel, a rename, a topic, slow mode, a move | Applied to the mapped channel, subject to `auto` and 7.3 |
| A deleted channel | The Concord channel is kept, with its history, and marked as ended (9.6). The mirror never deletes a channel |
| A role's name, colour, order | Applied to the display role the import made. Mirrored roles never carry permissions |
| A member's nickname, portrait, roles | The persona record is updated (3.2) |
| Join, boost and pin notices; typing; presence; voice | Not carried |

What it deliberately does not do: it does not map Discord permissions onto
Concord, it does not mirror direct messages, and it does not carry anything
from a channel the owner did not select.

**Changes to messages that are already in the archive are not applied.** An
archive is a signed snapshot. If someone edits or deletes on Discord a
message older than the import, the archived row stays as it was until the
next import. The bridge records such deletes in a local list so the owner
can see how many there are and apply them by importing again; question 8 in
section 14 decided to make that automatic with S11.

## 3. A mirrored message on the wire **[security review]**

### 3.1 The origin field

A mirrored message is a `domain.Message` sent by the bridge with one more
field, inside the same MLS-encrypted body as the rest. The field carries its
own signature by the sender, over the message's id, channel, sender and time
and the field itself, and is outside the message's signature, so a build
that predates it still verifies the message:

```json
"origin": { "net": "discord", "mid": "<discord message id>", "pid": "<persona id>",
            "name": "Malikovnikov's Rule", "t": 1797120455123, "bot": false, "part": 0 }
```

- `mid` lets replies, edits and re-checks find the message. Discord message
  ids are already in the archive (`i` in each archived message), so
  publishing them is nothing new.
- `pid` names the author's persona (3.2). `name` is the author's name at the
  time, used when the client does not hold the persona record yet.
- `t` is when the message was written on Discord, in milliseconds. The
  message's own `Sent` carries the same instant, so the row sorts where it
  belongs. A client that receives a mirrored message whose `t` is more than
  two minutes in the past treats it as backfill: no sound, no badge, no
  notification. That is what makes catching up silent.
- `part` is the index when one Discord message had to be split to fit
  Concord's message size.

The rules every client applies:

1. `origin` is honoured only when the sender's account key is the `bridge` of
   the guild's current policy (or one of its `former` bridges, for what it
   dates at or before its `until`), the policy names this `net`, and the
   channel is one of its rooms or a thread under one. In an `ended` room it is
   honoured only when `t` is at or before the room's `until`, and under a
   policy that is `off` only when `t` is at or before `offAt`: past rows stay
   mirrored, and a bridge that goes on after it was stopped is drawn as
   itself. From anyone else the field is ignored and the message is drawn as
   that sender's own.
2. `name` passes the validation and length cap of an archive author's name.
   `mid` and `pid` are held to fixed shapes. A message whose origin fails any
   check, or that rule 1 does not honour for its time, is drawn as the
   bridge's own message with a mark that it could not be attributed. So is a
   message from the bridge in force in one of its rooms, since the room was
   named, that carries no origin at all: a relay on the sync lane can strip
   the field unseen, because it is outside the message's signature, and the
   row would otherwise read as the bridge's own words. A later version of the
   message signature can cover a flag saying the message has an origin.
3. A mirrored row always carries the mark. No setting and no link removes
   it. Since MIGRATION-DISCORD 2.18 (decision D1) the mark is the row's time,
   underlined in dots, with the sentence that says where it came from; the
   Discord glyph is gone. The row is not editable or deletable by anyone but the bridge
   and those who may manage messages, as for any member's message.
4. A mirrored row can be replied to and reacted to, because it is a live
   message. That is the visible difference from an archived row.

A build that predates the field shows every mirrored message under the
bridge's own name. The conversation is then unreadable, so the wizard tells
the owner how many members are on such a build where the client knows, and
the "what's new" of the release that adds the bridge says to update.

### 3.2 Personas

A persona is one Discord author as the guild sees them, the word
PERSONAL-INVITES already uses for an archive author. The bridge sends one
record per author on the meta topic, and again when it changes:

```json
{ "v": 1, "guild": "…", "net": "discord", "pid": "<16 bytes, hex>", "seq": 3,
  "name": "Malikovnikov's Rule", "avatar": "data:image/webp;base64,…",
  "bot": false, "roles": ["<concord role id>"], "gone": false }
```

It is accepted only from the policy's bridge, or from a former bridge it
lists, which never replaces a record another key signed. The portrait is a small raster
data URI under the 8 KiB cap of an archive portrait, redrawn by the bridge
from the Discord avatar and validated by every client as a profile picture
is. Roles are display only, as in the archive. A guild holds at most 8,192
personas; a former bridge's records stay, for its past rows, but the bridge
in force makes room by dropping the oldest of them when the cap is reached. The bridge sends at most one update per persona per ten minutes, so
a Discord user cycling nicknames costs the guild nothing.

As built: the adapter names the picture Discord shows in the server, the
server profile's over the account's and Discord's default for none, as the
static 64-pixel PNG on `cdn.discordapp.com` (an animated avatar's first
frame); ids and hashes are checked for shape before they enter the URL. The
runner fetches it with the token-free file client (6.2), at most 1 MiB and 20
seconds, redraws it as a JPEG within the cap (`app.PersonaPortrait`) and
publishes it with the name. A picture that cannot be had leaves what the
guild holds, a record of an earlier run included (the runner publishes "keep
the picture held", not "none"), and is tried again after ten minutes; after a
fetch that ran out its whole time, none is fetched for a minute. A persona
that says what the held record says is not published again, so the re-check
costs the guild nothing for authors who did not change. A changed picture is a new
URL, so a new record. The re-check after each start (4.5) publishes the
persona of every author it reads, so a record published without its picture
heals on all of that author's rows, past ones too, since a row is drawn with
the persona record held now.

`pid` is not the Discord user id. It is

```
first 16 bytes of HMAC-SHA256(k_persona,
  "concord-bridge-persona/v1" | net | discord server id | discord user id)
```

with each field length-prefixed. `k_persona` is a random key made at setup
and held by the bridge and by the owner's device. The migration design keeps
Discord user ids out of everything members receive until a member consents
to a link, and the mirror keeps to that. A member who was never in the
Discord server sees a name, a portrait and messages, which is what a visitor
to the server would see, and gets no handle that finds the account anywhere
else.

A persona and an archive author that are the same Discord account should be
one person on screen. The owner's device knows both sides: it holds the
author map (MIGRATION-DISCORD 2.11) and `k_persona`. It publishes the
correspondence in the link table, as an optional top-level list
`personas: [ { "author": 12, "pid": "…" } ]`, signed with the table. The
bridge cannot publish it. With it, the archive card and the persona card are
the same card, and "from: this person" in search spans the archive and the
mirror.

### 3.3 Edits, deletes and pins

These are the existing actions, performed by the bridge on its own messages:
an edit replaces the body, a delete removes the row, a pin needs the Manage
messages permission the bridge's role carries. An edit is applied only if
Discord's `edited_timestamp` is newer than the one the bridge last applied
for that message, so replayed events change nothing.

### 3.4 Reaction counts

Discord reactions are counts, not people. The bridge sends them as a tally on
its own message, a state update in the family of an edit:

```json
{ "kind": "tally", "target": "<concord message id>", "counts": { "👍": 4, ":benzene:": 2 } }
```

A tally is accepted only from the bridge, only for a message it sent, with at
most 20 emoji and counts capped at 9,999. The bridge sends at most one tally
per message every five seconds, so a reaction storm on Discord is one small
update. The row shows the Discord count and the reactions of Concord members
side by side under one chip per emoji, and the chip's tooltip separates them:
*"4 on Discord · Malik and Sara here"*.

## 4. The runner: cursors, order and idempotence

The runner is the part of the bridge that is the same for every network. An
adapter (section 10) turns a network into a stream of neutral events; the
runner decides what to do with each one and remembers how far it got.

### 4.1 State

All of it is in the bridge's sealed store:

| Table | Holds |
|---|---|
| `cursor` | Per remote channel and thread: the id of the last Discord message fully applied |
| `sent` | Per Discord message: the edit time last applied, deleted or not, last tally. Rows older than the re-check window (4.5) are dropped; nothing depends on them, because ids are derived |
| `out` | Per relayed Concord message: the webhook and Discord message ids it became, and its state (8.6) |
| `rooms` | The channel map and each webhook |
| `skipped` | Files not mirrored, and why |
| `late` | Deletes and edits that arrived for archived messages (section 2) |

### 4.2 Derived ids

The Concord id of the message that stands for Discord message `mid` is

```
SendMessageOnce's id for sendID =
  hex(HMAC-SHA256(k_id, "concord-bridge-msg/v1" | guild id | net | remote channel id | mid | part))
```

`SendMessageOnce` already exists and already makes a send safe to repeat: the
same account, channel and `sendID` give the same message, and the store drops
the second. So applying a Discord message is idempotent by construction. The
bridge needs no table to answer "did I already send this", and a reply's
target is computed from the id Discord names without a lookup.

`k_id` is secret so that the id cannot be predicted. If it could, a member
who saw a message on Discord could post their own message under that id
first and have the bridge's copy dropped as the duplicate.

### 4.3 One event

For a new Discord message in a mirrored room:

1. Drop it if it is the bridge's own (8.3) or of a kind that is not carried.
2. Convert the body (section 6.1), fetch and seal its files (6.2).
3. Send it with the derived id.
4. In one local transaction, record it in `sent` and move the room's cursor
   to its id.

A crash before step 4 replays the event after restart, and step 3 then
changes nothing. Events of one room are applied by one worker in the order
of their Discord ids; rooms run side by side. A file that is slow to
download holds its own room and no other.

### 4.4 Starting, and continuing from an archive

When a room is first mirrored the cursor has to be set. There are three
cases, and the wizard states which applies.

- **The guild has an archive that covers the channel.** The manifest names
  the Discord channel each archived channel came from, and every archived
  message carries its Discord id. The owner's device reads the newest page of
  each channel, takes the highest id and hands the bridge the starting
  cursors. The mirror starts with the message after it. The owner's device
  does this reading, not the bridge, because it is the one that can also
  check the archive against the export. No one types a date. An archive
  made by an import that recorded no message ids has no cursor in it; the
  wizard then asks for the export directory (**Locate the export**,
  MIGRATION-DISCORD 2.11) and reads the last id of each channel from there.
- **No archive, and the owner wants the history.** The wizard runs an export
  and an import first (5.3), then this case becomes the first.
- **No archive, and the owner wants only what is new.** The cursor is the
  newest message at the moment of starting.

After the cursor is set, every start, restart and reconnect is the same
procedure:

1. Open the gateway and begin buffering events.
2. For every room, ask Discord for messages after the cursor, a hundred at a
   time, and apply them in order until none are left.
3. Apply the buffered events, skipping any at or before the cursor.
4. From then on apply events as they arrive.

The gateway is never trusted to have delivered everything. After any
reconnect that was not a clean resume, steps 2 to 4 run again. Every six
hours the bridge asks each room once for anything after its cursor, which
costs one request a room and catches an event lost without a disconnect.

### 4.5 What was missed while it was off

New messages are recovered completely by 4.4, however long the bridge was
off, as long as they still exist on Discord. Edits, deletes, pins and
reaction changes made in that time were events nobody received. For those
the bridge **re-checks**: after any downtime it fetches the last 200 messages
of each room, or back to the start of the downtime plus a day if that is
further, up to 2,000, and compares them with `sent`. A message that is gone
is deleted, a newer edit time is applied, tallies and pins are set from what
Discord now shows.

A change made during downtime to a message older than that window is not
seen. The owner can run **Re-check this channel** from the status page, which
does the same over a range he chooses.

### 4.6 Rate limits and outages

The Discord client keeps each route's rate-limit bucket from the response
headers, waits out `retry_after` on a 429, and holds the whole client under
Discord's global limit with room to spare. It retries 5xx and network errors
with exponential backoff from one second to five minutes, with jitter. The
gateway reconnects with the same backoff, resumes when Discord allows and
identifies again when it does not. A 401 is not retried: the token is wrong
or was reset, and the bridge stops and says so.

While Discord cannot be reached the status is `waiting`, with the time it
began. Nothing is lost, since the cursors have not moved. When Concord's
side has no peers online, the bridge still stores what it sends and members
receive it by sync when they connect, as with any member's messages.

## 5. Catching up


**As built after 16 December 2026.** Benzene's bridge ran for an hour with
its status saying live while no Discord event arrived: the process was up
and REST answered, but no gateway connection existed, and its log went
nowhere. Three changes:

- *Live means Discord is talking.* The gateway records when it last read a
  frame; a connection hears an ACK every heartbeat interval. With nothing
  heard for three minutes the runner says `waiting` ("Discord isn't
  answering the mirror"), starts the stream again, and reads every room over
  REST each minute until the gateway hears again, so nothing waits on it.
- *The read loop never waits on the runner.* Events go to the runner
  through a queue on a goroutine of their own, and a full queue becomes a
  catch-up. A stalled handler can no longer hold the read loop while the
  heartbeat closes the socket underneath it.
- *Re-check reads what is new*, not only what changed: the owner presses it
  because something did not arrive.

Order survives the queue. A gap (a new session, or a queue that filled) has
returned before any event read after it reaches the runner, and a stream the
runner started again marks every room for a catch-up and a re-check before
its first event is applied. Without that a live message, applied because it
is newer than the cursor, would carry the cursor past the messages missed.
When the gateway is heard again the rooms are re-checked too, for the edits
and deletes of the silence. Events still queued when a stream is told to
stop are not delivered.

The bridge keeps its log in its own directory, `bridge.log` and the one
before as `bridge.log.1`, 2 MiB each, the owner's alone, every line through
the token redactor; the app that runs it as a child drops its stderr. Only a
regular file of that name is opened, never a link, and the log does not
depend on stderr taking the line.

**One room cannot hold the bridge (16 December 2026).** #heisenbug sat in
`catching-up`, and with it the whole bridge, for half an hour after a
restart, logging nothing. Its done Re-check stayed in the policy, and the
runner took it again at every tick (it compared the request time with the
one in progress, cleared once done), marking the room for a catch-up every
fifteen seconds; the tick's status, taken just after, showed it catching up
nearly every time. A request is now taken by its time once a run
(`recheckSeen`), and a done one not at all. Beyond that fault: a room seen
catching up for ten minutes with nothing applied by its catch-up is
*stuck*: its line carries `stuck` (since when), the bridge's state is no
longer held by it, the log says what asked for the catch-up, what the room
is doing, how many catch-ups finished meanwhile and its last failure, and a
catch-up still running is stopped and tried again; then again after twenty
minutes, forty, up to an hour. A failed room waits five seconds before it
is tried again, doubling to five minutes. A catch-up or re-check that runs
past a minute logs its pages and messages each minute, and what it took.

### 5.1 Three sizes of gap

| Gap | Route |
|---|---|
| Up to 20,000 messages in the guild | The live path, as backfill (5.2) |
| More than that, or a server never imported | An archive, built and signed on the owner's device (5.3) |
| More than 20,000 after a long outage, in a guild that already has an archive | An archive extension (5.4) |

Benzene writes about 330 messages a day, averaged over its life. Twenty
thousand messages is two months of it, so every ordinary outage of its
bridge is the first row.

### 5.2 Backfill on the live path

The messages are sent as in 4.3, each with its original time, at a paced
rate that defaults to ten a second. Clients show nothing for them but the
rows (3.1). The channel header shows the count remaining. The newest
messages are not sent first: order within a room is kept, because a reply
needs its target and because a reader scrolling up should not meet holes.

### 5.3 A server that was never imported

The wizard does what was done for Benzene by hand, as one flow:

1. **Export.** The bridge process writes a DiscordChatExporter-format
   directory with `guild.json` and `assets/`, the layout `internal/chronimport`
   already reads and the layout the Binary bot's `archive server --dce`
   produces. The work is the same: channels in sidebar order, threads found
   under their parents, messages in parts of 10,000 with a checkpoint after
   each, files downloaded four at a time, everything resumable. It runs in
   the bridge process because that is the process allowed to talk to Discord.
2. **Import.** The owner's device imports the directory with the existing
   importer: dry run, sizes against free disk, the archive signed by the
   owner, every file pinned.
3. **Mirror.** The cursors come from the new archive (4.4), and the messages
   written during the hours the export took are the first backfill.

An owner who already has an export, from Binary or from DiscordChatExporter,
points the wizard at it and skips step 1.

### 5.4 Archive extensions

The store keeps several archives per guild and the format allows them; the
reading surface shows one. Showing several in order, a first archive and
later extensions each beginning where the previous one ended, is a slice of
its own (S12) and is needed only for the third row of 5.1. Until it exists a
gap over the threshold is still mirrored on the live path, at the paced rate
and with a warning of how long it will take; nothing is skipped.

### 5.5 As built in S5

**Where the mirror starts.** The owner's device reads the newest page of each
archived channel and signs the highest Discord id on it into the room as
`from` (`ArchiveCursors`, `BridgeRoom.From`). The bridge reads it once, for a
room it holds no cursor for, and continues with the next message; after that
its own cursor rules. A room named without an archive starts at the last
Discord id before the moment it was named (`since`), whenever the bridge
first runs, so nothing written between naming it and starting the bridge is
lost. A cursor of the bridge's own that is further on rules; one behind the
start belongs to an earlier naming of a room taken out of the policy and
named again, and the mirror moves to the new start, where an import also
stops. An archive whose newest page holds no ids gives no cursor; the form
says so and leaves that channel out. Reading the cursor from the export
instead (MIGRATION-DISCORD 2.11) is not built yet.

**Imports beside the mirror.** In every channel the policy carries, an import
keeps only messages at or before where the mirror took over: `from`, or the
id of the moment in `since`. The mirror has every message after it. The two
share Discord's message ids as their key, so an import made again while the
mirror runs refreshes the history before that point and adds no second copy
of anything mirrored (`SkippedMirrored` counts what it left out). A message
the export holds without an id is placed by its time.

**Channels made on Discord.** The bridge reads the server's channel list at
start and every fifteen minutes, and reports in its status each text or
announcement channel the policy neither names nor declined (`new`, at most
50). Private means the server's everyone role cannot view it, worked out from
the role's base permissions and the channel's overwrite for it; when the
roles cannot be read, every channel counts as private. On the owner's
devices, with `auto` set to `public`, channels that are not private on
Discord are added by themselves, at most five a day per device (the count
kept in the device's store, so a restart does not reset it) and those of
one status in one edition of the policy. The channel is made here as a text
channel (an announcement channel too: see the room rule below) under an id
derived from the Discord channel's and keyed by the owner's account key, so
his devices make the same channel and nobody else can take the id first; an
existing channel under it is used only when the owner made it, at the top
level, as a text channel. The room starts at the Discord channel's own id,
before any message in it. Private channels, and every channel under `ask`, wait on the
Discord page with **Mirror** and **Skip**; a skipped channel goes in the
policy's `skip` list and is not offered again. Threads and forum posts are
not carried before S6; a forum is not offered until then (5.6). A channel is
added only while one of the owner's devices is online to sign it.

**Edits and deletes made while the bridge was off.** After a start, a
resume and a reconnect that was not a clean resume, each room's last seven
days up to its cursor are read again, at most 3,000 messages, and compared
with what was sent. One edited later than the edit last applied is edited
here. An absence from the listing only nominates a message: Discord answers
a bot that lost Read Message History with an empty success, so a listing
with nothing in it proves nothing, and a nominated message is deleted here
only when Discord, asked for it alone, answers "unknown message". One
re-check deletes at most 40; the rest wait for the next. Not seen: a change to
a message older than the seven days; past the 3,000th message of the window;
to a message whose record was pruned (after 30 days); to an imported
message, which only a new import refreshes. Reactions, pins and **Re-check
this channel** came with S6 (5.6).

**What members see.** The channel list carries the guild's line: *Live from
Discord · synced 2 min ago*, *Catching up: 3,214 messages in 41 channels*
(counted as the catch-up applies them; Discord does not say how many are
left), *Mirror paused*, *Mirror offline · 2 h*. A mirrored channel's header
carries the same state as a chip. In a room of mode `mirror` not opened to
posting here (`local`), the core takes posted rows only from the bridge in
force (and a former bridge for what it dates before it was replaced) and
from the owner, on the send side and at every receiver, as for an
announcement channel, whatever a row's date: the date is the sender's to
choose, so a member's row dated before the room was named would slip into
the channel's past. Rows a device held before the policy arrived keep their
place in its store. Its composer is replaced by one line:
*This channel is mirrored from Discord. The conversation is there for now.*
Both open the Discord page: its state, the channels, and for the owner
**Pause** or **Resume**, the new channels and what happens to the next ones.
Pausing is a new edition of the policy with its time (`pausedAt`); every
member's chip says so at once, before the bridge's own status does. The
first notice, the persona link table and the full wizard are not built in
S5.

### 5.6 As built in S6

**Reactions and pins.** A mirrored message's state on Discord travels as one
action of kind `tally` on the bridge's own message: the count of each emoji,
the bridge's own reaction left out, and whether the message is pinned.
Every receiver keeps it only from the bridge in force, only on a message
that bridge sent, in one of its rooms, and only when it is dated after the
one held, and not dated more than five minutes past the receiver's clock
(newest wins, so a tally from the future would be the last word); at most
20 emoji, each counted at most 9,999, a custom emoji as `:name:` in the
pack's spelling, a standard one holding no letter, space or format
character (a zero-width joiner inside a sequence aside) and not digits
alone. The pin rides the tally rather than the
`pin` action, which toggles and asks for Manage messages: a mirrored
message's pin is Discord's to set, and the bridge already answers for that
message, where Manage messages would have given it every member's. Three
consequences. A moderator who unpins a mirrored message here is overruled
by the next tally for it. A bridge pins only its own messages, at most 250
in a room (Discord's own bound on a channel), past which its tallies keep
their counts and lose the pin. And once a bridge is replaced its messages'
counts freeze, and a pinned one stays pinned until someone here unpins it:
the new bridge may tally only its own. A former bridge is still believed
for the rows it dated before it was replaced, so a bridge replaced because
it went wrong must also be removed from the guild (`bridgeExpelled`). The row draws Discord's count and the members' reactions under one
pill per emoji; the pill's card reads *4 on Discord · Malik and Sara here*.
A tally is drawn only while the row is drawn as mirrored. History sync does
not carry tallies: a device that joins later learns a message's counts from
the next change or re-check. A build without S6 drops the action unread.

The bridge reads a message's reactions when Discord reports a change, at
most once a message every five seconds, so a storm of reactions is one or
two requests and one or two tallies; a tally equal to the last sent is not
sent. A change of a channel's pins reads the pinned list, and each message
pinned or unpinned since has its state sent. The bridge keeps the state it
last sent per message (`mirror_state`), pins for as long as they last.

**Threads and forum posts.** A Discord thread under a mirrored channel, and
a post in a mirrored forum, becomes a thread under the channel here, opened
by the bridge when its first message arrives, with the thread's name, under
an id derived from the Discord thread's with the bridge's key, so a replay
opens the same thread. Each thread has its own cursor and starts where its
channel does, so only what was written since the channel was named is
carried. After a start or an unclean reconnect, the open threads of each
room and those closed in the last week are found and caught up; a thread
the gateway names before anything said what it is, is looked up. At most
200 threads of a room are found at once and 2,000 followed. A thread's
state counts in its channel's line. A forum is offered among the new
channels with its tags; the owner's device makes it a forum here with a
palette of the same names, and a post carries the tags whose names match.
The rule of a mirror-only room holds in its threads: rows and new threads
from the bridge and the owner only. A thread record names its parent in its
id and in its `parent` field and is placed by the field, so one under a
mirror-only room is judged by the room either names; a thread whose id was
not made under its parent (made by a build before ids carried it) is taken
elsewhere as before. Tags changed on Discord later, renamed
threads and closed posts are not followed; they come with S7.

**The re-check, and Re-check this channel.** The re-check after a start now
also sets each listed message's reactions and pin, and compares the room's
pinned list. **Re-check…** on the Discord page (the owner's, per channel)
signs an edition of the policy whose room carries `recheck`, the time to
read from (a week to a year back), and `recheckAt`, when he asked. The
bridge reads the room from that time, at most 20,000 messages, applies the
deletes, edits, reactions and pins made since, and keeps the request time
so the same request is done once.

## 6. Untrusted content and media **[security review]**

Everything that arrives from Discord was written by people who are not
members, on a system with other rules. It gets the gates the import gives an
export, applied by the bridge before anything is sent, and the client-side
rules of section 3 hold whether or not the bridge applied them.

### 6.1 Text

- The body goes through the importer's sanitiser (`internal/chronimport/
  sanitize.go`) unchanged in purpose: no `concord://` token written by a
  Discord user survives as a token, `@everyone` and `@here` ping nobody, and
  the other in-band forms it defangs stay defanged. The only tokens in a
  mirrored body are the ones the bridge itself made for files it sealed.
- Discord markdown is translated to Concord's where they differ. Mentions,
  channel references, timestamps and custom emoji are resolved to text or to
  the Concord form by the bridge.
- A gateway frame is read under a size cap, a message under a cap on body
  length, embeds (10), attachments (10), stickers (3) and fields per embed
  (25). What is over a cap is dropped and counted, and the message still
  arrives.
- Names pass the archive author rules. Nothing from Discord is ever used as a
  file name or a path on disk.
- A mirrored row mentions nobody in Concord. An `@name` or `@role` written on
  Discord addresses Discord's members; a name that matches someone here is a
  coincidence a Discord user could aim, so a row that carries an origin
  never counts as a mention, in the inbox or for a notification. Turning a
  Discord mention of a linked member into a real one comes later, with the
  link table.

### 6.2 Files

- Downloads go only to Discord's own file hosts over HTTPS, by an allowlist
  of host names, with redirects off the list refused. A URL in message text
  is never fetched; only attachments, stickers, emoji and avatars are.
- The size cap is enforced on the bytes as they arrive, not on the length
  Discord announces. A download that stalls for thirty seconds is abandoned
  and retried later.
- A file is written under a random name in the bridge's own temporary
  directory, opened with the no-links, no-escape walk the importer uses
  (`OpenLocalAsset`), and deleted when sealed.
- The type comes from the first bytes, not from the name or the header. A
  picture's dimensions are read from its header and checked against the
  existing limits before anything decodes it. It then goes through the same
  cleaning, scaling and preview steps as a picture a member sends (DESIGN
  §11.3), and a video through the same container rules. A file those steps
  refuse is mirrored as a file, not shown inline.
- The sealed blob is an ordinary attachment. Members fetch it from the bridge
  or from any member who has viewed it. No client contacts Discord to show a
  mirrored message, so Discord never learns who reads what in Concord.

### 6.3 Size and storage

| Limit | Default | Set by |
|---|---|---|
| One mirrored file | 25 MiB | Owner, up to 500 MiB (the large-file path carries those) |
| Files mirrored per day | 2 GiB | Owner |
| Mirrored files kept pinned on the bridge machine | 20 GiB | Owner, against that disk's free space |

A file over the per-file cap is not fetched. The message arrives with a line
in its place, *"`lecture-04.mp4` (212 MB) was not mirrored. It is over this
guild's 25 MB limit for mirrored files."*, and the file is listed in
`skipped` so the owner can raise the limit and choose **Fetch skipped
files**, for as long as Discord still has them. Hitting the daily budget does
the same and says so.

Mirrored files are pinned on the bridge machine as imported files are pinned
on the owner's, in a pool of their own that does not count against the 1 GiB
attachment cache. When the pool is full the oldest files are unpinned. They
then live under ordinary cache rules on every device that holds them. The
status page shows the pool, and warns at 80 per cent. The bridge refuses to
start a catch-up whose files would not fit in the free space of its disk,
and says how much it needs.

### 6.4 As built in S4

Files are downloaded by `mirror.Downloader`, a client of its own with no
credential and no proxy, to `cdn.discordapp.com` and `media.discordapp.net`
on port 443 only, following at most three redirects and only within that
list. The cap counts the bytes as they arrive, a download is abandoned
after thirty seconds without progress and tried once more, and one that
still fails is listed as skipped (`failed`) with *"`name` was not mirrored
yet."* in its place. A whole download also has a deadline, two minutes
plus a second for each 64 KiB of the cap, so a host that trickles bytes
inside the stall time is cut off as well. One Discord author's files may
take at most a share of the day's budget (a quarter by default), counted
under their persona id; a day's count that cannot be read downloads
nothing. A stop during a download sends nothing and moves no cursor: the
next start fetches the file. A message's file lines are kept, sealed, with
its sent row and are kept past the row's prune, so an edit on Discord
changes the text and keeps the files. The skipped list keeps a guild's
newest 10,000 rows, none older than thirty days, and everything the bridge
keeps for a guild goes when the guild is removed. The file lands in `bridge-tmp` in the bridge's data
directory under a random name, emptied at every start, and the core opens
it with `OpenLocalAsset`. The core decides the type from the bytes; a
picture goes inline only when its header's dimensions are within what is
shown (50 megapixels) and it is under the inline size (5 MiB), and
otherwise as a file. Pictures and ISO media are cleaned as a member's are;
a file the cleaners refuse goes as a file, as it is: a video the cleaner
cannot read (Matroska, WebM, AVI and the like, or a damaged MP4) reaches
members uncleaned, with whatever location and device details it carries.
Discord already showed it so to everyone in the channel; the bridge does
not hide that it was posted, only fails to remove what Discord left in. Blobs are stored
pinned for the guild and recorded in `mirror_pool`; past the pool limit the
oldest are unpinned and `pool-full` is reported. A message whose Concord
copy is already held fetches nothing, so a replay after a crash downloads
nothing twice.

Not yet: the per-file limit is held at 25 MiB until mirroring uses the
large-file path; **Fetch skipped files**, the 80 per cent warning and the
free-space check before a catch-up come with the status page (S5, S8).

## 7. Privacy and consent

### 7.1 Who learns what

| Party | Learns |
|---|---|
| Discord | That a bot application is connected to the server from the bridge machine's IP address. With two-way on: every relayed message, with the sender's Concord display name and picture |
| Discord, about members' reading | Nothing. No member's client contacts Discord |
| Concord members | What was said in the mirrored Discord channels, by whom as Discord shows it (name, portrait, display roles), from the moment of the import or the start |
| Concord members, about Discord accounts | No user ids. Usernames only where a member has linked |
| Discord members | With two-way on: the name, picture and messages of Concord members who post in a bridged channel. Never their key, fingerprint, other channels or presence |
| The bridge machine | The token, everything in the channels the bridge is in, and the files it sealed |

### 7.2 Discord members

The people writing on Discord are the ones being copied. They should know,
and Discord's developer terms require an application to say what it does
with what it reads.

- The wizard offers a notice to post and pin in the Discord server, and will
  not start the mirror until the owner has either posted it or ticked that
  members have been told another way. The text is in 9.3.
- **Leaving the mirror.** A Discord member may ask not to be mirrored. The
  owner opens the persona's card and chooses **Don't mirror this person**.
  From then on their messages are not carried. He chooses what happens to
  what was already mirrored: it is kept, or it is deleted from the mirror and
  their name on replies to them becomes "a Discord member". This is the same
  choice `anonymise.txt` gives for the archive, and one switch should set
  both. A later slice lets the member do this themselves from Discord with a
  command answered only to them (S11).
- Deletes are always honoured, including while catching up: a message deleted
  on Discord before the bridge reached it is never fetched at all.

### 7.3 Channels that are private on Discord

A bot sees every channel its roles let it see, which on many servers
includes the moderators' room. Mirroring that into a channel every Concord
member can read would be the worst mistake this feature could make, so:

- The wizard reads each channel's permission overwrites and sorts channels
  into *everyone on Discord can read this* and *only some roles can*.
- Channels of the second kind are off by default and are never turned on by
  `auto`. Each shows who can read it on Discord.
- When the owner turns one on, its Concord channel is made restricted first,
  visible to the owner and the bridge only, and the wizard says so. He opens
  it to roles or people afterwards in channel settings. The same holds for a
  channel that becomes private on Discord later: the mirror of it pauses and
  asks.
- Age-restricted channels are off by default and carry Concord's own mark
  when turned on.

### 7.4 Concord members

Mirroring alone sends nothing of theirs anywhere. A mirror-only channel is
read-only for members by default: the conversation is on Discord, and a
reply typed in Concord would be a reply nobody there can see. The owner may
instead allow posting (`local: true`); the composer then says the message
stays in Concord.

Two-way is where their words leave. Section 8.2 gives the rules, and 9.4 the
words they are shown.

## 8. The two-way bridge **[security review]**

### 8.1 What it is

Per channel, off by default, turned on by the owner. In a two-way channel a
message a Concord member posts is also posted to the Discord channel through
a webhook, under that member's name and picture. Discord shows it with the
APP tag it puts on every webhook message. Edits and deletes follow. People on
Discord answer as usual and the mirror carries the answers back.

### 8.2 Leaving end-to-end encryption, and consent

A two-way channel is not end-to-end encrypted in the sense the rest of
Concord is. Between members it still is; but every message posted in it is
handed to Discord in plain text and kept there. The design does not soften
this.

1. **The label comes from the policy.** A room with `mode: "twoway"` is drawn
   by every client with the bridged mark in the channel list, a banner under
   the header and a line above the composer (9.4). The bridge has no say.
2. **Turning it on is announced.** When a client sees a policy edition that
   makes a room two-way, it shows a notice in that channel, written by the
   client from the signed record. Each member sees it the next time they
   open the channel, however long after.
3. **Each member agrees once per guild** before their first message in a
   bridged channel is sent, on a sheet that says what leaves (9.4).
4. **The outgoing mark.** A message a client sends into a two-way room after
   that agreement carries `"out": "discord"` in its signed body. The bridge
   relays a message only if it carries the mark, the channel is two-way in
   the current policy, the sender is seated and is neither muted nor on the
   relay block list (8.8). A client that predates the bridge cannot set the
   mark, so its user's messages never leave. Such a user sees no label, and
   that is why nothing of theirs is sent.
5. **A member can refuse for good.** Privacy & safety has **Never send my
   messages to Discord**. With it on, the member can still read and post in
   bridged channels; their messages carry no mark, and their composer says
   people on Discord will not see them.
6. **Only what was written in the open after the switch.** Turning two-way on
   relays nothing from before. Messages in threads of the channel are relayed
   only if the thread exists on Discord.
7. **Never from a restricted channel without the owner saying so twice.**
   Making a restricted channel two-way shows who can read it in Concord and
   who can read it on Discord, side by side, and asks for the channel's name
   typed.

What leaves with a relayed message: its text, its files up to the Discord
server's upload limit, the sender's display name in that guild, and their
picture. What never leaves: keys, fingerprints, the member list, reactions'
authors, read state, typing, presence, and anything from another channel.

### 8.3 Loops

A message must not come back as its own echo, and two bridges must not feed
each other. Four rules, each sufficient alone for the common case:

1. Inbound, the bridge drops every Discord message whose `webhook_id` is one
   of its own webhooks, and every message by its own bot user.
2. Outbound, it never relays a message that carries an `origin`, and never
   one it sent itself.
3. Outbound needs the outgoing mark, which only a member's client sets on a
   message that member typed.
4. Both directions are keyed by ids (4.2, 8.6), so even a message that
   slipped through is applied once.

A guild has one bridge per network. Messages that came from one network are
not relayed to another: Concord is not a hub between Discord and something
else in this version.

### 8.4 Names, pictures and impersonation

The webhook lets the bridge post under any name and picture, which is the
feature and the danger.

- The name sent is the member's display name in the guild, cut to Discord's
  80 characters, with the words Discord refuses in a webhook name replaced.
- **A Concord member must not be able to pass as a Discord member.** Before
  sending, the bridge compares the name, folded for case, width and
  look-alike characters, with the names, nicknames and global names of the
  Discord server's members. If it matches someone and the sender is not
  linked to that Discord account (8.5), the name is sent as *"Name
  (Concord)"*. The same folding refuses a name that imitates the bridge
  itself or the server's bots.
- The picture: Discord's webhook takes a URL it can fetch, and Concord
  pictures are not on the web. The bridge uploads the member's picture once
  to a private channel it creates on the Discord server (`concord-bridge`,
  visible to the bot and administrators), and gives Discord that file's
  address, refreshed before each use because Discord's file addresses
  expire. No third host is involved. Whether Discord keeps showing the
  picture on old messages after the address expires has to be confirmed by
  the live test in slice S9; if it does not, the fallback is one webhook per
  active member with the picture stored on the webhook itself, within
  Discord's limit of webhooks per channel, and beyond that the name alone.
- Mentions are sent with `allowed_mentions` naming exactly the Discord users
  the bridge resolved. `@everyone`, `@here` and role mentions typed in
  Concord arrive on Discord as text and ping nobody, whatever permissions the
  webhook has.

### 8.5 Linking

Linking is MIGRATION-DISCORD section 2 and its one table. The bridge adds
two things to it and changes none of its rules.

**A linked member's Discord messages are shown as linked.** A mirrored row
whose persona corresponds to a linked archive author (3.2) is drawn as the
archive draws a linked author (MIGRATION-DISCORD 2.10): the member's live
name and picture, resolved when the row is drawn, with the Discord mark and
"imported as *persona name*" still on the row, the link mark, and the
member's profile one click away. A mention of that Discord account in a
mirrored message stays the name as text and notifies nobody (6.1): this
build does not turn it into a real mention of the member. When it does, it
will do so only under the same rule that draws the row (`linkDrawn`).

That covers what that Discord account writes from today on: whoever controls
the Discord account speaks under the link. Until 16 December 2026 that took a
consent record of its own, signed by the member:

```
"concord-bridge-link-live/v1"
guild id | net | evidence id of the link | account pubkey | on (1 or 0) | n
```

The owner removed it. The claim is that consent: the claim sheet says, while
a bridge is on, that what the account posts on Discord from now on will show
as the member's, and the owner's confirmation completes the link. The ways
out are the member's **Leave this persona** and the owner's **Unlink**, which
end the link on archived and mirrored rows together. Records of this kind
from older builds are verified, stored and relayed as the look records are,
for those builds, and never read for drawing.

**A persona that exists only in the mirror** (someone who joined Discord
after the import) can be claimed the same way an archive author is, with the
persona id in place of the author index and the same two checks by the
owner. The signed string and the table field are specified with slice S10
and reviewed there.

**A Concord member who never used Discord** needs none of this. In a two-way
channel they appear on Discord through the webhook under their Concord name.

**A member who is on both** and posts in Concord appears on Discord through
the webhook, not as their Discord account; a bot cannot post as a user. When
they are linked the name is sent without the "(Concord)" suffix even though
it matches their own Discord name, and a mention of them typed in Concord
becomes a real Discord mention of their account. The Discord id this needs
is the one in their link entry, which they consented to publish.

### 8.6 Delivery, edits and deletes

The `out` table gives each relayed message a state: *waiting*, *sent*,
*failed*.

- **Send.** The bridge writes the row as waiting, then executes the webhook
  and records the Discord message id it returns. A Concord message longer
  than Discord's 2,000 characters is split at paragraph or sentence ends and
  the row holds every part.
- **A crash between the two** leaves a waiting row. On restart the bridge
  reads the webhook's recent messages in that channel and matches each
  waiting row by sender name and a hash of the text. A match is recorded as
  sent. No match means it was never accepted, and it is sent. This is the one
  place a duplicate is possible in principle, when two identical messages
  from one sender straddle a crash, and the match rule makes that case
  resolve to one message.
- **Edit.** An edit of a relayed message edits the webhook message. If the
  new text needs more or fewer parts, parts are added or deleted.
- **Delete.** A delete in Concord, by the author or a moderator, deletes on
  Discord.
- **Reply.** A webhook cannot make a Discord reply. The message begins with a
  small line naming who is answered, the start of their message, and a jump
  link to it. The other way, a Discord reply to a relayed message becomes a
  real Concord reply to the member's own message, since `out` maps it back.
- **Reactions.** A bot can react only as itself. When any Concord member
  reacts to a message that exists on Discord with an emoji Discord knows, the
  bridge adds that reaction once, and removes it when the last such reaction
  goes. The tally (3.4) leaves the bridge's own reaction out, so nothing is
  counted twice.
- **Files.** The bridge fetches the blob and uploads it with the message when
  it fits the Discord server's upload limit. A larger file is sent as a line,
  *"📎 `talk.mkv` (480 MB), shared on Concord"*. There is nothing to link to,
  and the sender's composer says so before sending.
- **Failure.** When a message cannot be delivered the bridge sends a receipt
  naming the message and a code from 9.5. The author and those who manage
  messages see *Not sent to Discord* under the message, with the reason and
  **Try again**. Success is silent.

A message deleted on Discord by a Discord moderator after it was relayed
stays in Concord: Discord's moderators are not this guild's. The author sees
*Removed on Discord* under it, and the status page counts such removals.

### 8.7 The rate cap towards Discord

| Limit | Value |
|---|---|
| One member | 5 messages in 5 seconds, 20 a minute |
| One channel | 25 a minute, under Discord's own limit for webhooks |
| Waiting queue per channel | 200 messages, 10 minutes old at most |

Over the member limit, the member's later messages wait; over the queue,
they fail with the receipt of 8.6. A 429 from Discord is obeyed exactly. The
caps are the bridge's own and hold even if a member's client is modified,
because the bridge is the only thing that can post.

### 8.8 Moderation across the two

- Concord's owner and moderators can put a member on the **relay block
  list**: their messages stay in Concord. It is a list in the policy, so the
  member's client knows and says so in the composer.
- A member muted in Concord is not relayed.
- A Discord moderator who wants a Concord member stopped has two means
  today: delete the messages on Discord, and ask the Concord owner. Question
  6 in section 14 decided against a command in S9.

## 9. The interface

The bar is that an owner who has never made a Discord bot gets from the
button to a live mirror without leaving the wizard confused once, and that
afterwards nobody, owner or member, has to wonder whether it is working.
Every screen and state is written out here. Names in the examples are
Benzene's.

### 9.1 Where it starts

- On the **Create a guild** screen, beside *Start fresh*: **Bring your
  Discord server**.
- In an existing guild: guild menu, **Connect Discord**, shown to the owner.
- Afterwards everything lives in **Guild settings → Connections → Discord**.
  The owner sees controls there; every other member sees the same page
  read-only (9.4).

### 9.2 The wizard

A stepper down the left with seven steps. Each step has one job and one
primary button. **Back** never loses what was entered. Closing the wizard
keeps its place, and the guild menu then shows **Continue connecting
Discord**.

**Step 1. What this does**

> **Bring your Discord server**
>
> Concord can keep a copy of your Discord server up to date, live. New
> messages, edits, threads, pictures and files appear here moments after they
> appear there, under the names people use on Discord.
>
> - Your Discord server is not changed. Nothing is posted there unless you
>   turn that on later, channel by channel.
> - Nobody in your guild connects to Discord. One computer of yours does the
>   copying.
> - You can pause or stop at any time. What was copied stays.
>
> You need to be able to add a bot to the Discord server, and about ten
> minutes.
>
> **[Get started]**

When the guild already has an archive, a line is added above the button:
*"Benzene's imported history ends on 12 December 2026 at 18:04. The mirror
continues from exactly there."*

**Step 2. Where it runs**

> **Which computer keeps the mirror running?**
>
> The mirror is live while this computer is on and Concord is open. When it
> is off, nothing is lost: it catches up the next time it starts.
>
> ◉ **This computer**. Recommended to start. *Start the mirror when I log
>   in* ☐
> ○ **Another machine that stays on**. A home server or a rented one. Shows a
>   command to run there.
>
> **[Continue]**

On a phone, this step is replaced by: *"The mirror needs a computer that
stays on. Open Concord on that computer and choose Connect Discord. You can
watch and control it from here afterwards."*

Choosing another machine shows the three commands to run there (`concord
--bridge init`, which prints a pairing code; `concord --bridge setup`, which
asks for the token; `concord --bridge`), a field for the pairing code, and
then step 4. Step 3's instructions are shown for the owner to follow on that
machine, with the paste field replaced by *"Paste the token into the
terminal on that machine, not here."*

**Step 3. Make the bot**

Four numbered cards. Each has a button that opens the right Discord page in
the browser and a small picture of where to click. A card turns green when
the wizard can see it was done.

> **1. Create an application**
> Open the Discord Developer Portal and choose **New Application**. Call it
> anything; *Concord Bridge* is a good name. **[Open Developer Portal]**
>
> **2. Turn on two switches**
> In your application, open **Bot**. Under *Privileged Gateway Intents* turn
> on **Message Content Intent** and **Server Members Intent**, then **Save
> Changes**.
> *Without the first, Discord sends the bridge empty messages. The second
> lets it show nicknames and roles.*
>
> **3. Copy the token**
> On the same page choose **Reset Token**, then **Copy**.
>
> **4. Paste it here**
> `[ ••••••••••••••••••••••••••••••• ]` **[Paste]**
> *The token stays on this computer, encrypted. It is never sent to your
> members or to anyone else. Treat it like a password: whoever has it can
> read your server.*

What the paste field says, checked as soon as something is pasted:

| State | Text |
|---|---|
| Checking | *Checking with Discord…* |
| Good | *✓ Connected as **Concord Bridge**.* |
| Not a token's shape | *That doesn't look like a bot token. It is the long text shown after Reset Token, in three parts joined by dots.* |
| A client secret or application id | *That is the application's ID or secret. The token is on the **Bot** page, under Reset Token.* |
| Discord refuses it | *Discord doesn't accept this token. It may have been reset since you copied it. Choose Reset Token again and paste the new one.* |
| A personal account's token | *This is a personal account's token. Concord only works with a bot, which is what Discord allows. Follow steps 1 to 3 to make one.* The token is discarded. |
| No network | *Can't reach Discord from this computer. Check the connection and try again.* **[Try again]** |
| An intent is off | *✓ Connected as **Concord Bridge**, but **Message Content Intent** is off.* Card 2 turns amber and reopens. **[I've turned it on, check again]** |

**Step 4. Add it to your server**

> **Add the bot to your server**
>
> This opens Discord and asks which server. Choose yours and approve. The bot
> asks only to see channels and read their history.
>
> **[Add to Discord]**
>
> *Waiting for the bot to join…*

The link is built by the wizard with exactly two permissions, View Channels
and Read Message History (`permissions=66560`, `scope=bot`). The wizard
watches for the bot's server list to change and moves on by itself.

| State | Text |
|---|---|
| Joined one server | *✓ Joined **Benzene**.* |
| The bot is in several | *This bot is in more than one server. Which one do you want to mirror?* and a list with icons and member counts |
| Nothing after two minutes | *Still waiting. If Discord said you need permission, ask someone who can manage the server to open this link:* **[Copy link]** |
| This guild already mirrors another server | *This guild is already connected to **Other**. A guild mirrors one Discord server. Disconnect it first.* |

**Step 5. Check**

A list that fills in from top to bottom in a second or two. Each failed line
opens to its fix and has **Check again**.

> ✓ The bot is in **Benzene**
> ✓ It can read message text
> ✓ It can see members and roles
> ✓ It can see 47 of 49 channels
> ⚠ It cannot read 2 channels: **#mod-log**, **#staff**
> ✓ This computer has room: about 1.2 GB needed, 212 GB free
> ✓ Everyone in your guild is on a Concord that shows mirrored messages

| Problem | Text and fix |
|---|---|
| Message content intent off | *Discord is hiding message text from the bot. In the Developer Portal, open **Bot** and turn on **Message Content Intent**.* **[Open that page]** |
| Members intent off | *The bot can't see nicknames or roles, so names will be Discord usernames and role colours won't update. In the Developer Portal, open **Bot** and turn on **Server Members Intent**.* **[Open that page]** **[Continue without]** |
| Cannot read a channel | *The bot can't see **#staff**. If you want it mirrored: in Discord, open the channel's settings, **Permissions**, add **Concord Bridge**, and allow **View Channel** and **Read Message History**. If you don't, leave it.* |
| Can see a channel but not its history | *The bot can see **#rules** but not its older messages. Allow **Read Message History** for it there.* |
| Not enough disk | *This needs about 21 GB and this computer has 9 GB free. Free some space, lower the file limit in the next step, or run the mirror on another machine.* |
| Older members | *3 members are on an older Concord. Until they update they will see every mirrored message under the bridge's name.* **[Who?]** |
| The bot was removed while checking | *The bot is no longer in **Benzene**. Add it again.* **[Back to step 4]** |

Only the first row blocks **Continue**.

**Step 6. Choose what to mirror**

Left: the server's channels as Discord's sidebar shows them, categories and
all, each with a switch. Right: the summary, which updates as switches move.

> **What should appear in Concord?**
>
> **TEXT CHANNELS** ☑ all
> ☑ # general · *continues from 12 Dec, 18:04 · 212 new*
> ☑ # organic · *continues from 12 Dec, 11:30 · 14 new*
> ☑ # help-forum · *forum · 3 new posts*
> ☐ # staff 🔒 · *only Moderators can read this on Discord*
> ☐ # after-dark 🔞 · *age-restricted*
> ☐ 🔈 Lounge · *voice channels can't be mirrored*
>
> **Channels created on Discord later** `[ Ask me ▾ ]` (*Ask me · Mirror
> public ones automatically · Never*)
>
> **In mirrored channels, people in Concord** `[ can read ▾ ]` (*can read ·
> can also talk among themselves*)

For a guild with no archive, a history choice is shown first:

> **How much history?**
> ◉ **Everything**. About 700,000 messages and 20 GB of files. Around 3
>   hours on this connection; you can keep using Concord meanwhile.
> ○ **From a date** `[ 1 Jan 2026 ]`
> ○ **Only new messages from now on**
> ○ **I already have an export** **[Choose folder]**

Under **Files**:

> **Files** Mirror files up to `[ 25 MB ▾ ]` each. Keep up to `[ 20 GB ▾ ]`
> of mirrored files on this computer.

Turning on a private channel opens a sheet:

> **Mirror #staff?**
> On Discord only **Moderators** and **Admins** can read #staff. In Concord
> it will start out visible to **you alone**. You choose who else sees it
> afterwards, in the channel's settings.
> **[Mirror it, visible to me only]** **[Cancel]**

The summary on the right:

> **31 channels**, 4 forums, 212 threads
> **1,240 messages** to catch up, about 2 minutes
> **310 MB** of files
> New channels: ask me

**Step 7. Tell your members, then start**

> **Tell people on Discord**
>
> People in **Benzene** should know their messages are being copied to
> Concord. Post this in your server and pin it. You can change the wording.
>
> > This server is mirrored to Concord, an end-to-end encrypted chat app,
> > where the same channels continue. Messages posted in mirrored channels
> > are copied there for the members of our Concord guild. Deleting a
> > message here deletes the copy. If you don't want your messages mirrored,
> > tell @Avicenna.
>
> **[Copy]**  ☐ I've posted this, or told my members another way
>
> **Tell people in Concord**
> Everyone in the guild will see: *"Avicenna connected Benzene to its Discord
> server. Messages from Discord now appear in 31 channels. Nothing you write
> here is sent to Discord."*
>
> **[Start the mirror]**

The button is disabled until the box is ticked. The wizard does not post to
Discord itself: the bot was given no permission to write, and that is worth
more than saving a paste.

**Progress**

The wizard becomes the status page (9.3), opened on its progress view:

> **Catching up**
> ▓▓▓▓▓▓▓▓░░░░░░░ 640 of 1,240 messages · about 1 minute left
> # general ✓ · # organic ✓ · # help-forum 12 of 40 · 28 channels waiting
> Files: 41 of 96 · 120 MB of 310 MB
> *You can close this. It carries on in the background.*

For a full history, the three stages of 5.3 are shown as three bars,
*Reading from Discord*, *Building the archive*, *Catching up*, each with
counts, a rate and a time left. Each stage survives a restart and says
*Resumed from where it stopped* when it does.

**Done**

> **Benzene is live.**
> New messages from Discord now appear here as they are written.
> **[Open #general]** **[Mirror settings]**

### 9.3 The status page (owner)

Guild settings → Connections → Discord.

> **Discord · Benzene** ● **Live**
> Mirroring 31 channels since 13 December 2026. Last message 12 seconds ago.
> Running on **this computer** as **Concord Bridge ····x4Qz**.
>
> **[Pause]** **[Channels…]** **[Re-check…]** **[⋯]**

The state line, which is also what every member sees in short form:

| State | Line |
|---|---|
| Live | ● **Live** · *Last message 12 seconds ago.* |
| Live, quiet | ● **Live** · *Nothing new on Discord for 3 hours.* |
| Catching up | ◐ **Catching up** · *640 of 1,240 messages, about 1 minute.* |
| Paused by the owner | ❙❙ **Paused** by you on 14 Dec, 09:12 · *Resume to catch up; nothing is lost.* |
| Waiting for Discord | ◌ **Waiting for Discord** · *Discord hasn't answered since 14:02. Trying again by itself.* |
| Slowed by Discord | ◐ **Slowed down by Discord** · *Discord asked the bridge to wait. About 40 seconds behind.* |
| Offline | ○ **Offline** since 14:02 · *The computer running the mirror is off or Concord is closed there. It catches up when it's back.* |
| Needs attention | ▲ **Needs you** · one line from 9.5 with its button |
| Stopped | ■ **Stopped** on 2 Jan 2027 · *History is kept.* **[Connect again]** |

Below it:

- **Channels**: each mirrored channel with its own dot, the time of its last
  message, how far behind it is, and its mode (*Mirror* or *Two-way*). The
  row opens the channel sheet (9.6).
- **Waiting for you**: new Discord channels to accept or decline (*"**#exam-
  prep** was created on Discord. Mirror it?"* **[Mirror]** **[Not this
  one]**), channels that became private, link requests.
- **Files**: *"3.1 GB of 20 GB kept on this computer · 2 files skipped as too
  large"* **[See skipped]** **[Fetch skipped files]**.
- **Activity**: the last fifty things the bridge did or could not do, in
  words, newest first. *"14:02 Discord stopped answering." "14:09 Back.
  Caught up 31 messages." "15:40 `lecture-04.mp4` not mirrored: over 25
  MB."*
- **⋯**: *Move the mirror to another computer…*, *Replace the token…*,
  *Disconnect Discord…*.

### 9.4 What members see

*Since MIGRATION-DISCORD 2.18 (decisions D1 and D8): no mark in the channel
list, no chip in the header (one plain sentence only when the copy is not
healthy), the dotted time in place of the glyph on a mirrored row, and the
three-line card in place of the persona card. The composer of a two-way
channel says the words go to Discord, outside encryption. What follows is
the 0.69.22 behaviour.*

**In the channel list**, a mirrored channel has a small Discord mark after
its name. A two-way channel has a two-arrows mark. Both have a tooltip:
*Mirrored from Discord* and *Bridged with Discord: messages here are also
sent there*.

**In the channel header**, the live chip. It is the answer to "is it live",
and it is always there in a mirrored channel:

| Chip | Tooltip |
|---|---|
| ● Live from Discord | *New messages from Discord appear here as they are written. Last one 12 seconds ago.* |
| ◐ Catching up · 600 to go | *Fetching what was said on Discord while the mirror was off.* |
| ❙❙ Mirror paused | *Avicenna paused the mirror on 14 Dec. Messages from Discord will appear when it resumes.* |
| ○ Mirror offline · 2 h | *The computer that runs the mirror has been off since 14:02. Nothing is lost; messages will appear when it is back.* |
| ⇄ Bridged with Discord | *Messages here are also sent to Discord, where they are not end-to-end encrypted.* |
| ■ Mirror ended 2 Jan | *This channel was mirrored from Discord until 2 January 2027.* |

The dot pulses once when a mirrored message arrives. The chip opens the
read-only Connections page.

**A mirrored row** shows the Discord author's name and portrait, a small
Discord mark after the name where an archived row shows "imported", and the
bot tag for Discord bots. The name opens the persona card:

> **Malikovnikov's Rule** · on Discord
> *Not a member here. This is how they appear in the Discord server
> Benzene.*
> Chem TA · Organic
> **[This is me]**

with the link line of MIGRATION-DISCORD 2.6 in place of the second line when
the persona is linked. The owner also sees **Don't mirror this person…**.

**Where the archive ends and the mirror begins** there is no gap and one
quiet divider: *Imported history above · mirrored live from here*.

**The composer in a mirror-only channel**, read-only (the default):

> This channel is mirrored from Discord. The conversation is there for now.

and when the owner allowed posting:

> `Message #general` · *Stays in Concord. People on Discord won't see it.*

**The first notice**, shown to every member once in the guild when the
mirror starts, drawn from the policy:

> **Avicenna connected Benzene to its Discord server.**
> Messages from Discord now appear in 31 channels, marked with ⟨Discord
> mark⟩. Nothing you write here is sent to Discord. **[What is mirrored]**

**The bridge in the member list** sits under a heading of its own,
*Bridge*, with a card:

> **Concord Bridge** · bridge
> Copies messages from the Discord server **Benzene** into this guild. Run by
> **Avicenna**. It can read the 31 channels it mirrors and no others. It
> cannot read direct messages.

**The Connections page for a member** lists what is mirrored and what is
bridged, since when, who runs it, the live state, and their own switch
**Never send my messages to Discord**.

**When a channel becomes two-way**, a notice in that channel, drawn from the
policy:

> **Avicenna bridged #general with Discord on 20 December 2026.**
> From now on, messages posted here are also sent to the Discord server
> **Benzene**. Discord can read them, and they stay there under Discord's
> rules. Other channels are not affected. **[What this means]**

**The banner** under the header of a two-way channel, always present, one
line, not dismissible:

> ⇄ **Bridged with Discord.** Messages here are not end-to-end encrypted:
> they are also sent to Discord.

**The composer** in a two-way channel:

> `Message #general` · *Also sent to Discord*

**The first time a member posts** in any two-way channel of the guild, the
send is held and a sheet opens:

> **This channel is bridged with Discord**
>
> What you post in **#general** is also sent to the Discord server
> **Benzene**, where it appears under your name **Malik** and your picture.
> Discord stores it and can read it. It is not end-to-end encrypted there,
> and deleting it here asks Discord to delete it too.
>
> Everything else in Concord stays as it is: your other channels, your
> direct messages and your identity are not shared.
>
> **[Send to both]** **[Keep my messages in Concord]**
>
> *You can change this in Privacy & safety.*

*Keep my messages in Concord* turns on the member's switch. Their composer
then reads:

> `Message #general` · *Stays in Concord. People on Discord won't see it.*

**Under a member's own message** when relaying failed: *Not sent to Discord:
it was sent too fast. **Try again*** (reasons in 9.5). When Discord's
moderators removed it: *Removed on Discord*.

**A member on the relay block list** sees in the composer: *Your messages
here stay in Concord. A moderator turned off sending yours to Discord.*

### 9.5 Problems, in plain words

Each has a code the bridge reports, a line for the owner with one action,
and a line for members where they are affected. Members are never shown a
code or a fix they cannot perform.

| Code | The owner sees | Members see |
|---|---|---|
| `token-invalid` | *Discord no longer accepts the bot's token. It was probably reset. Paste the new one.* **[Replace token]** | *Mirror offline* |
| `intent-content` | *Discord is hiding message text from the bot: Message Content Intent was turned off. Turn it on in the Developer Portal.* **[Open that page]** | *Mirror offline* |
| `intent-members` | *The bot can't see nicknames and roles any more. Names may be out of date.* **[Open that page]** | nothing |
| `removed` | *The bot was removed from **Benzene** on Discord. Add it again to continue; nothing mirrored is lost.* **[Add to Discord]** | *Mirror offline* |
| `no-access` | *The bot can no longer read **#organic** on Discord. Give it View Channel and Read Message History there, or stop mirroring the channel.* **[How]** **[Stop mirroring #organic]** | *Mirror paused* on that channel |
| `became-private` | ***#organic** was made private on Discord. Its mirror is paused so nothing private is shown to everyone.* **[Keep it paused]** **[Mirror it, visible to me only]** | *Mirror paused* on that channel |
| `discord-down` | *Discord hasn't answered since 14:02. Trying again by itself; nothing is lost.* | *Mirror offline* with the same reason in the tooltip |
| `rate-limited` | *Discord asked the bridge to slow down. It is about 40 seconds behind and will catch up.* | nothing unless behind by more than two minutes; then *Catching up* |
| `flood` | ***#general** is getting messages faster than the mirror carries (over 300 a minute). It is paused there for 10 minutes and will catch up, skipping anything Discord's moderators delete meanwhile.* **[Resume now]** | *Mirror paused · unusually busy on Discord* |
| `disk-full` | *This computer is out of room for mirrored files. Messages still arrive; files are skipped until there is space.* **[Free space]** **[Lower the limit]** | Files show *Not mirrored yet* |
| `pool-full` | *Mirrored files have reached 20 GB. The oldest are no longer guaranteed to be kept on this computer.* **[Raise the limit]** | nothing |
| `file-too-large` | In Activity: *`lecture-04.mp4` not mirrored: over 25 MB.* | The line of 6.3 in place of the file |
| `second-instance` | *The mirror is already running on **homeserver** (last seen 2 minutes ago). Stop it there first, or move it here.* **[Move it here…]** | nothing |
| `old-members` | *3 members see mirrored messages under the bridge's name until they update Concord.* **[Who?]** | nothing |
| `bridge-kicked` | *The bridge was removed from the guild by **Sara**. The mirror has stopped.* **[Invite it again]** | *Mirror ended* |
| `webhook-missing` | *Discord no longer has the bridge's webhook for **#general**; someone deleted it. Sending to Discord is paused there.* **[Recreate it]** | *Not sent to Discord: the bridge to this channel is being repaired.* |
| `no-webhook-perm` | *To send messages to Discord the bot needs **Manage Webhooks** in **#general**.* **[Add the permission]** | Two-way cannot be turned on; nothing to see |
| `out-rate` | nothing | *Not sent to Discord: sent too fast. **Try again*** |
| `out-too-large` | nothing | Before sending: *`talk.mkv` is too large for Discord (10 MB there). It will be shared in Concord only.* |
| `out-refused` | In Activity: *Discord refused a message from **Malik** (blocked by the server's AutoMod).* | *Not sent to Discord: the Discord server's filter refused it.* |
| `out-blocked` | nothing | The composer line for a blocked member (9.4) |
| `passed-over` | *A change from Discord to **#general** could not be applied after several tries and was passed over.* **[Re-check this channel]** | nothing |

The bridge never fails silently and never shows a raw error from Discord.
An error it has no row for is reported as *Something unexpected went wrong
talking to Discord. The mirror is trying again.* with **Copy details**,
which copies the technical text with the token redacted.

### 9.6 Per channel: the sheet, pausing and stopping

The channel sheet opens from the status page and from channel settings,
**Discord**:

> **# general** ↔ **#general** on Discord ● Live
>
> **Mirror from Discord** ◉ on
> **Also send messages from here to Discord** ○ off
> **People in Concord can post here** ○ off *(on when the line above is on)*
>
> **[Pause this channel]** **[Re-check…]** **[Stop mirroring…]**

**Turning two-way on** opens a sheet, after the bot has been given what it
needs (the wizard produces a new link adding Manage Webhooks, Send Messages
and Add Reactions, `permissions=536939584`, and checks it took):

> **Bridge #general with Discord?**
>
> Messages your members post in **#general** will also be sent to
> **#general** on Discord, under their Concord names and pictures.
>
> - **Those messages are not end-to-end encrypted.** Discord receives them
>   and keeps them.
> - Every member sees a clear label on this channel, and is asked before
>   their first message goes.
> - Members can choose to keep their messages in Concord.
> - Nothing posted before now is sent.
>
> **[Bridge #general]** **[Cancel]**

**Turning two-way off** needs no confirmation: *"#general is no longer
bridged. New messages here stay in Concord. What was already sent to
Discord stays there."* Members see the same sentence as a notice.

**Pause** (a channel, or everything) asks nothing and can be undone at once.
The chip changes for everyone. **Resume** catches up from the cursor, so a
pause loses nothing however long it lasts. If the pause was long:

> **Resume #general?**
> 3,400 messages were posted on Discord while it was paused.
> ◉ **Catch up on all of them** (about 6 minutes)
> ○ **Skip them and continue from now.** The gap is marked in the channel.

Skipping leaves a divider in the channel, *"Not mirrored: 2 January to 14
February 2027"*, so nobody takes the gap for silence.

**Stop mirroring a channel**:

> **Stop mirroring #general?**
>
> No new messages from Discord will appear here. **Everything already
> mirrored stays**, marked as coming from Discord, and the channel becomes
> an ordinary Concord channel that members can post in.
>
> You can start mirroring it again later and catch up on what was missed.
>
> **[Stop mirroring]** **[Cancel]**

The room's mode becomes `ended` with the time. Its chip reads *Mirror ended
2 Jan*. Mirrored rows keep their names, marks and files. If the channel was
two-way, its webhook is deleted on Discord.

**Disconnect Discord** (from ⋯):

> **Disconnect Benzene from Discord?**
>
> - The mirror stops in all 31 channels. **Mirrored history stays.**
> - The bridge leaves the guild.
> - The bot's token is erased from this computer, and the webhooks it made
>   on Discord are deleted.
>
> The bot itself stays in your Discord server until you remove it there.
>
> ☐ Also delete the messages that were mirrored since 13 December 2026
>   *(the imported archive is not touched)*
>
> **[Disconnect]** **[Cancel]**

Ticking the box turns the button red and asks for the guild's name typed.
Without it nothing is deleted. Members see: *"Avicenna disconnected Benzene
from Discord on 2 January 2027. Mirrored history is kept."*

**Connecting again later**, to the same server, offers the same choice as a
long pause. The wizard starts each channel after the newest mirrored row it
finds there, read from the rows' `origin`, or after the archive where there
is none. If the bridge's data was kept, or exported before disconnecting,
its keys are the same and ids derive as before, so catching up over messages
that were mirrored earlier creates nothing twice.

**When the owner changes.** The policy is signed by the effective owner. A
transfer of ownership leaves the bridge running under the old policy until
the new owner signs an edition. He is asked on the day: *"This guild is
mirrored from Discord by a bridge that **Avicenna** runs. Keep it, or stop
it?"*

### 9.7 As built in S8

S8 as built is the wizard's short path and the status page, cut to what an
owner who has never made a bot needs. Decisions marked **[SR]** are
security-relevant and were made here, not in the sections above; the S8
security review reads them first.

**Where it starts.** Guild settings, **Data → Discord**, shown to the owner,
and to every member once a mirror exists (the status page, read-only). The
channel header's chip and the channel list's line still open the same page.
The guild menu entry and *Bring your Discord server* on Create a guild are
not built.

**Four steps.** *Make a bot* (create an application, turn on Message
Content Intent, paste the token), *Add it to your server* (Concord's invite
link, then the server picked from the bot's own list), *Choose channels*,
and *Tell people on Discord* with **Start**, disabled until the owner ticks
that his members were told (decision 7). Step 1 of 9.2 is the wizard's
opening screen, with the choice of where it runs. Only Message Content
Intent is asked for: the runner does not yet read members, so Server
Members Intent would be a switch with no effect. The disk check, the old
members check and the full-history stages of 5.3 are not built; a channel
the archive does not hold starts either at its first message (*Copy
earlier messages too*, the default) or at the moment it was named, on the
live path at the paced rate.

**[SR] The bridge child.** The desktop app (and the web build) starts *its
own binary* with the single argument `--bridge-child`, checked first in
`main` before any install step, window or profile, with `CONCORD_HOME` set
to `<profile>/bridges/<guild id>/` and `CONCORD_PASSPHRASE` and
`CONCORD_PASSPHRASE_FILE` removed from its environment. Started any other
way, without `CONCORD_HOME`, the child mode stops before it reads a line: it
never opens the default profile, which is the owner's. The bridge code (`internal/mirror/bridgecmd`) is therefore
linked into the app's binary; it runs only in that mode, and the import
rule now reads: `internal/discord` only from `discordnet`,
`discordnet` only from `bridgecmd` and `cmd/concord`, `bridgecmd` only from
the two binaries' main packages (`isolation_test.go`). The process holding
the owner's account opens no connection to Discord: the token is checked in
the child, and the wizard draws no server icons, which would be fetched from
Discord's CDN.

**[SR] The pipe.** Parent and child speak JSON lines on the child's stdin
and stdout (`internal/mirror/hostproto`). The first line is the child's
passphrase: 32 random bytes, kept in the owner's sealed store as
`bridge.pass.<guild id>`, never in an argument or the environment. Then the
wizard's requests: `check` carries the pasted token; the child parses it,
asks Discord `GET /users/@me` (a personal account's token is refused and
dropped), `GET /oauth2/applications/@me` (the application id for the
invite link, and the intent flags) and `GET /users/@me/guilds`, and holds
the token in memory. `rooms` lists a server's channels, refused before any
request for a server the bot is not in. `keep` seals the token in the
child's store and joins the guild. Answers carry problem codes and the
token's last four, never the token; every line the child writes, on stdout
and stderr, passes the token redactor, and the parent logs the child's
stderr through a second token-shape filter, for what a crash prints past
the logger. The page clears the field once the token is checked and has no
copy afterwards. The parent takes what the child answers by its shape and
nothing more (`cleanEvent`): a problem code, ids that are Discord ids, a
channel kind from the list, names cut to length and drawn as text, no icon
hash. The invite link is made in the parent from the application id, with
`permissions=66560` and `scope=bot`; a link the child sends is dropped. A
line longer than the bound, on either pipe, is passed over and the reading
goes on. All the methods are human-only (`botrpc.go`).

**[SR] Naming the bridge.** No pairing code on the same computer. The
owner's device mints an invite code and hands it to the child in `keep`;
the child joins with it as a bot (its profile says so). Once it is a member
and declared a bot, the owner's device signs, in one call
(`StartBridge`), a channel for each chosen Discord channel the archive does
not hold (the id of `bridgeChannelID`, as for adopted channels) and the
policy naming the bridge. `StartBridge` refuses a member that has not
declared itself a bot, the owner himself, and a second server while a
mirror runs. A bot's declaration is its own word: the rule keeps the owner
from naming a person by mistake, not a member that lies about being a bot,
which the owner chose to name.

**[SR] Supervision.** The app starts each hosted bridge at unlock (every
`bridges/<guild id>` directory whose token was kept, with a passphrase in the store; a wizard left before that starts nothing) and stops it
at lock and quit by closing its stdin; a child whose stdin closes ends, so
none outlives its app, and one that has not ended ten seconds after a stop
is killed. Once the session has ended nothing starts until the next unlock.
Erasing the account from the device kills the children at once and removes
`bridges/` with the rest of the account's data. A child that dies is started again after 1 second,
doubling to 5 minutes, back to 1 second once it ran ten minutes. A token
Discord refuses stops the mirror but not the child, which waits for a new
one: **Replace token** on the status page sends `check` and `keep` again
and the mirror starts over with it.

**Another machine.** The wizard shows `CONCORD_HOME=~/concord-bridge concord
--bridge setup <invite code>`. That command reads the token without echo,
checks it, seals it, joins the guild, has the owner pick the server by
number if the bot is in several, and prints one line, `concord-bridge:` and
base64 JSON of the bridge's fingerprint, the bot's name, the server and its
channels. Pasted into the wizard, it fills the channel step; the owner's
device checks the fingerprint is a member that declared itself a bot, and
signs as above. The line grants nothing. `concord --bridge` then runs it.

**After review 38.** The remote path's Start step names the member the
pasted line makes the bridge, by name and the first two groups of its
fingerprint, before the owner signs. The token fields are text fields
masked by CSS with autocomplete off, so the browser never offers to save
the token as a password (`tokenfield.test.mjs`). **Replace token** keeps a
new token only when its bot is in the server the guild mirrors. The child
runs this process's own image (`/proc/self/exe` on Linux), so it still
starts after the updater has parked and deleted `<exe>.bak`; elsewhere the
installed copy is used once the parked one is gone.

**Status page.** The server's name with the state pill (9.3's table, from
the status and the policy), where it runs (*this computer*, restarting, or
another machine), **Pause** and **Resume**, the token's last four with
**Replace…**, and everything S6 shows: channels with their state and
**Re-check…**, new Discord channels, and what happens to the next ones.
Move, Disconnect, Files and Activity are not built.

Tests: `TestApplicationAndServers`, `TestInviteLinkPermissionsExact`,
`TestProbeTellsIntentAndServers`, `TestSetupBadToken`,
`TestSetupWrongServer`, `TestChildBadToken`, `TestChildWrongServer`,
`TestChildRunnerStopsReported`, `TestHostRestartsDeadChild`,
`TestHostTokenRefusedStops`, `TestHostAskAndStop`, `TestHostTokenNeverLogged`,
`TestChildEnvIsolated`, `TestChildNeedsItsOwnHome`, `TestHostTakesChildByShape`,
`TestHostSurvivesLongLine`, `TestHostKillsDeafChild`,
`TestHostStartsNothingAfterSessionEnd`, `TestHostKillAllForErase`,
`TestEraseRemovesHostedBridges`, `TestDiscordHostOwnerOnly`,
`TestStartBridgeOwnerOnly`, `TestConnectDiscordEndToEnd`, the guild
settings gate in `guildnav.test.mjs`, and the frames of
`shots-connect-discord.spec.mjs`.

## 10. A bridge to anything: the adapter

The runner knows nothing about Discord. It talks to one interface, and a
network is an implementation of it. The interface is what the Discord
adapter needs and no more; the last table shows it is enough for the
networks likely to follow.

```go
package mirror

// An Adapter is one remote network. Implementations own the wire protocol,
// the credentials and the remote's rate limits. They hold no Concord key and
// never see a Concord message that was not handed to Send.
type Adapter interface {
    Network() string                         // "discord"
    Caps() Caps
    // Check reports what is wrong with the credentials and permissions,
    // each problem as a code from a fixed list the interface maps to words.
    Check(ctx context.Context) ([]Problem, error)
    // Describe lists the space: rooms, threads, roles, emoji, and for each
    // room who can read it on the remote.
    Describe(ctx context.Context) (Space, error)
    // History returns events after a cursor, oldest first. done is true
    // when there is nothing more. A network without history returns done.
    History(ctx context.Context, room RoomID, after Cursor, max int) (evs []Event, next Cursor, done bool, err error)
    // Stream delivers live events until ctx ends. It reconnects by itself
    // and calls gap when it may have missed something, so the runner
    // catches up through History.
    Stream(ctx context.Context, sink func(Event), gap func()) error
    // Fetch writes one file to w, stopping at max bytes.
    Fetch(ctx context.Context, ref MediaRef, w io.Writer, max int64) (MediaInfo, error)
}

// Sender is implemented by adapters that can post. Two-way needs it.
type Sender interface {
    Send(ctx context.Context, m Outgoing) ([]RemoteID, error)
    Edit(ctx context.Context, ids []RemoteID, m Outgoing) ([]RemoteID, error)
    Delete(ctx context.Context, ids []RemoteID) error
    React(ctx context.Context, id RemoteID, emoji string, on bool) error
    Recent(ctx context.Context, room RoomID, n int) ([]Sent, error) // for 8.6
}

type Caps struct {
    History, Edits, Deletes, Reactions, Threads, Pins bool
    PerSenderName, PerSenderPicture                  bool
    MaxText                                           int
    MaxFile                                           int64
}
```

An `Event` is one of: message, edit, delete, tally, pin, room added, room
changed, room removed, author changed, role changed, emoji changed. Its
fields are neutral: text already in Concord's markdown with mentions
resolved to structured references, files as `MediaRef`s, the author as a
remote user id the runner turns into a persona id. A `Cursor` is an opaque
string the adapter orders.

What stays in the runner for every network: the policy and status, derived
ids, cursors, catch-up, re-checks, shaping and caps, the sanitiser, file
sealing and the pool, personas, the outgoing mark, receipts, and every word
the interface shows. An adapter cannot weaken any of it.

| Network | Credentials | History | Per-sender name | Notes |
|---|---|---|---|---|
| Discord | Bot token | Yes | Webhook | This document |
| Matrix | Access token of a bot user or an application service | Yes | Application service only | Cursor is a sync token |
| Slack | App token and bot token | Yes | `chat.postMessage` with a name and icon | Edits and deletes need the app to own the message |
| Telegram | Bot token | No | No; the name goes in the text | Live only: `History` returns done |
| IRC | Nick and optional password | No | No; the name goes in the text | No edits, deletes or files; files become lines |

`Caps` is how the interface stays honest for the smaller networks: where
there are no deletes, the sheet in 9.4 does not say deleting here deletes
there.

The Discord adapter is compiled into the binary. It is a package that only
the bridge runner imports, and the runner exists only in the bridge process,
so a Concord that never connects a bridge never executes a line of it and
never resolves a Discord host name. We write the gateway and the fifteen or
so REST routes it needs ourselves, on the websocket library Concord already
ships, in place of adopting a Discord library: it is about 1,500 lines, and
it is the part of the program that parses a third party's bytes with a
secret in hand. It lives in `internal/discord`, imports nothing of Concord's, and
a test fails if any package but the bridge's imports it; its tests run
against `internal/discord/discordfake`.

As built in S3 (`internal/mirror`, the Discord side in
`internal/mirror/discordnet`), the interface differs from the sketch above
in three places. `Latest` gives a room's newest cursor, where a mirror that
wants only what is new starts; `Compare` orders cursors, since the runner
compares them and they are opaque to it; `Fetch` waits for S4, with files.
The runner's state lives in the bridge's own store, in tables only a
bridge's directory fills (`mirror_secrets`, sealed under the store key and
bound to their names; `mirror_cursor`; `mirror_sent`).

What the runner (S3 and after) owes the client, from its review:

- Attachments are fetched with a separate HTTP client that carries no
  token and has its own host list (Discord's file hosts, 6.2). The Discord
  client's own transport could not fetch them anyway: it is pinned to the
  API host.
- A POST or PATCH is not retried after an ambiguous network error (sent,
  no answer) unless the request carries a nonce or idempotency key Discord
  honours, since a retry can post twice. Every route in S2 is a GET.
- The bridge's application is private (only its owner can invite it), and
  the bridge leaves any Discord server the policy does not name: a public
  bot invited to a server built for the purpose could be fed a GUILD_CREATE
  past the frame cap or worse.
- The gateway's sink and gap callbacks run on the connection's read
  goroutine and must not block; the runner queues events and works them
  elsewhere. A dispatch past the frame cap arrives as `Skipped` with its
  guild id, and the runner fetches that guild over REST.

A second form of the same interface, events as lines of JSON on a pipe as
`concord --bot` speaks, would let someone write an adapter in another
language without touching the core. It is not needed for Discord and is the
last slice.

## 11. Security and abuse, gathered

Most of this is argued where it arises. This is the list a reviewer checks.

**The token and other secrets.** Section 1.4. Sealed at rest; never in guild
state, logs, argv or environment of the app-started child; never sent to a
peer; erased on disconnect; webhooks deleted first.

**Who may speak as whom.** `origin`, persona and tally records are honoured
only from the bridge named in the owner's policy (3.1 to 3.4). A mirrored
row always carries the Discord mark. The correspondence between a persona
and a linked member lives only in the owner's table, and covers live
messages only with the member's own signature (8.5). The bridge alone can
attach nobody to anybody.

**A stolen bridge machine or token.** The thief can read the mirrored
channels, post mirrored-looking messages under any Discord name in them,
and with two-way post to Discord under any Concord name. He cannot read
other channels, direct messages or anything restricted from bots, cannot
change roles above the bridge's own, and cannot sign a policy. The owner
removes the bridge member and resets the token on Discord; both are one
action each and are the first two lines of the incident note the status page
links to.

**The bridge's role.** It has Manage messages (to pin, and so that slow
mode, mute and announcement gates do not drop its messages), Manage channels
and Manage guild (to follow channel and emoji changes), and Manage roles
ranked directly above the display roles the import made and below every
role that carries a permission, so the roles it can edit are exactly the
ones that grant nothing. An owner who wants a narrower bridge can drop the
last three and accept channel, emoji and role changes by hand from the
status page.

**Untrusted content.** Section 6: the import's sanitiser on every body, caps
on every count and size, downloads only from Discord's file hosts, type from
content, dimensions before decoding, no remote string used as a path, the
no-links walk on every file opened.

**Flooding from Discord.** Mirrored messages are shaped per room (5 a second
sustained, bursts of 50) and per guild (20 a second). A room whose backlog
passes 5,000, or that receives over 300 messages a minute for three minutes,
is paused for ten minutes with the `flood` state; when it resumes it reads
from Discord again, so whatever Discord's moderators removed meanwhile never
arrives. One Discord author who exceeds 30 messages a minute has their
messages held for 60 seconds for the same reason. Persona, tally and status
records each have their own rate cap (3.2, 3.4, 1.3). Files have a daily
budget (6.3).

**Flooding and abuse towards Discord.** The caps of 8.7, the mention rule
and name rule of 8.4, the relay block list of 8.8, and the fact that only
marked messages from seated, unmuted members are relayed.

**Loops.** Section 8.3.

**What Discord allows.** The bridge is a bot application the server's own
administrator creates and invites, which is the supported way to read a
server. It uses the Message Content and Server Members intents, which an
application in fewer than a hundred servers turns on itself; each owner uses
their own application, so there is no shared bot to verify and no party in
the middle. It never accepts a personal account's token: automating a user
account is against Discord's terms, and the wizard discards one on sight.
Discord's developer terms also ask an application to tell users what it does
with their data and to delete it on request, which 7.2 provides. This is our
reading of the terms in December 2026, and the owner should read the
Developer Terms of Service and Developer Policy himself before a public
release, since they are his to accept.

**Members' privacy.** Section 7. No member's device contacts Discord; no
Discord user id reaches members without a link; private channels are never
mirrored into the open; nothing leaves Concord without the sender's mark;
deletes are honoured both ways.

**What is not defended.** A dishonest owner can mirror or relay whatever his
bridge can read, as he could with any bot, and can post a false notice on
Discord. Discord can read everything it is sent and everything it already
has. A Discord account that is taken over speaks under its link until the
member or the owner withdraws it.

## 12. Performance

The figures here are targets and estimates. Each slice's tests measure the
ones marked *measured in*, and the wizard prints real figures for the
owner's own server, as the import does.

**Steady state.** Benzene averages one message every four minutes. The
bridge at rest is one websocket with a heartbeat every forty seconds or so,
a status record every five minutes, and a Concord node. The targets: under
1 per cent of one core averaged over an hour, under 150 MB of memory for
the bridge process (it is a second Concord node, and most of that is the
node), no disk writes when nothing arrives (*measured in* S5).

**A message.** One Discord event becomes one local send: convert, seal
files if any, encrypt, publish, one database transaction. The target is
under 150 ms from Discord's event to the message being published for text,
on the owner's desktop (*measured in* S5). Members see it as fast as they
see each other's messages after that.

**Batching.** Cursor and `sent` writes for a burst are grouped into one
transaction per 50 events or 200 ms, whichever comes first, with the send
before the commit so 4.3 still holds. Tallies and personas are debounced
(3.4, 3.2). Status is at most one record a minute. Backfill is paced at 10
messages a second so that members' devices, which decrypt and index each
one, stay responsive; phones are the constraint, not the bridge.

**Starting after an ordinary stop.** One history request per mirrored
channel and active thread, a few hundred requests for Benzene, well inside
Discord's limits: under 15 seconds to *Live* when little was missed
(*measured in* S5). A day's gap of 330 messages adds half a minute at the
paced rate. A two-week gap of 5,000 messages takes about 8 minutes and is
silent for members.

**Benzene's first start.** It is imported. The gap is whatever was written
since the export: days or weeks, a few thousand messages and a few hundred
megabytes of files at most. Expect minutes.

**A server of Benzene's size from nothing** (700,000 messages, 20 GB):

| Stage | Bound by | Estimate |
|---|---|---|
| Reading messages from Discord | 100 messages a request; Discord's per-channel limit, channels in parallel | 7,000 requests; 30 to 60 minutes |
| Downloading files | The connection; four at a time | 20 GB: about 30 minutes at 100 Mbit/s, 3 hours at 16 Mbit/s |
| Building the archive | Disk and one core: cleaning, sealing and hashing 20 GB | 20 to 40 minutes on an SSD |
| Catching up on what was written meanwhile | The paced rate | Minutes |

So an evening, unattended, resumable at every stage, with the owner's
Concord usable throughout: file work runs at low priority, one picture
decode at a time as everywhere else. The export and the archive are each
about the size of the files, so the disk needs about twice the media size
free until the export directory is deleted, and the wizard says so before
starting and offers to delete it at the end.

**Members' devices.** A mirrored message costs a member what any message
costs. Mirrored files are fetched lazily as attachments are. Nothing about
the mirror runs on a member's device when they are not reading.

## 13. Build order

Small slices, each shippable, each with its tests named. **[SR]** marks a
slice that gets a security review before it merges. All Discord-facing
tests run against `discordfake`, an in-process stand-in for Discord's
gateway and REST built in S2; no test contacts Discord.

**S1. The policy and the origin [SR].** The bridge policy record, its
verification and storage; `origin` on messages and the four client rules;
persona records; the Discord mark, persona card and divider in the client.
No Discord code.
Tests: `TestBridgePolicyOwnerOnly`, `TestBridgePolicyNewestSeqWins`,
`TestOriginIgnoredFromNonBridge`, `TestOriginIgnoredOutsideRooms`,
`TestOriginBadShapeDrawnUnattributed`, `TestOriginOldTimeIsBackfill`,
`TestPersonaOnlyFromBridge`, `TestPersonaCapsAndRate`,
`TestMirroredRowAlwaysMarked` (frontend), `TestOldBuildIgnoresOrigin`.

**S2. The Discord client [SR].** Gateway (identify, heartbeat, resume,
reconnect), the REST routes, rate-limit buckets, token handling and log
redaction, `discordfake`.
Tests: `TestGatewayResume`, `TestGatewayReidentifyReportsGap`,
`TestRESTBucketWaits`, `TestREST429RetryAfter`, `TestBackoffOn5xx`,
`TestUserTokenRefused`, `TestTokenNeverLogged`, `TestFrameSizeCap`,
`FuzzGatewayPayload`, `FuzzMessageJSON`.

**S3. The runner, text only [SR].** `concord --bridge`, the sealed state,
derived ids on `SendMessageOnce`, the event loop of 4.3, start and reconnect
of 4.4, the sanitiser on bodies, edits and deletes, the status record and
instance guard, the adapter interface with Discord behind it.
Tests: `TestDerivedIDStableAcrossRestart`, `TestCrashBeforeCursorNoDuplicate`
(kills the process between send and commit at every step),
`TestCatchUpThenLiveNoGapNoDup`, `TestBufferedEventsSkipAtOrBeforeCursor`,
`TestOrderWithinRoom`, `TestEditOnlyIfNewer`, `TestDeleteDuringCatchUpNeverFetched`,
`TestSanitiserOnMirroredBody` (the import's defang corpus),
`TestSecondInstanceRefuses`, `TestStatusOnlyFromBridge`.

**S4. Files [SR].** Download with the host allowlist, streaming caps and
stall timeout; type and dimension checks; cleaning and sealing through the
existing path; the pinned pool; skipped files and their placeholder line.
Tests: `TestDownloadHostAllowlist`, `TestRedirectOffListRefused`,
`TestSizeCapIgnoresAnnouncedLength`, `TestStallAbandoned`,
`TestTypeFromBytes`, `TestHugeDimensionsNeverDecoded`,
`TestTempFileNoLinksWalk`, `TestPoolUnpinsOldest`,
`TestOverCapPlaceholderAndSkippedList`, `TestDailyBudget`,
`TestDiskFullMessagesStillArrive`.

**S5. Benzene goes live.** *This is the slice that lets the owner turn the
mirror on for Benzene.* Cursors read from the existing archive on the
owner's device; the channel map from the manifest; persona-to-author
correspondence in the link table where the table is already built (it is
stage S3 of PERSONAL-INVITES), and otherwise with S10; backfill on the live path at the paced
rate; read-only composer in mirrored channels; the live chip and the first
notice; a plain status page with Pause and Resume. Setup is a short form
(paste token, pick the server, confirm the channel list read from the
archive) and the full wizard comes in S8. Reactions, pins, threads and
structure changes are not yet carried; threads' messages wait in the cursor
and arrive with S6 (as built: 5.6).
Tests: `TestCursorFromArchiveLastPage`, `TestArchiveWithoutIDsAsksForExport`,
`TestContinueFromArchiveNoGapNoOverlap`
(a fixture archive and a `discordfake` holding the same server plus 500
later messages; the result is compared id by id),
`TestReplyToArchivedMessageQuotes`, `TestBackfillIsSilent`,
`TestPauseResumeLosesNothing`, `TestChipStatesFromStatusAge` (frontend),
`TestMirrorOnlyComposerReadOnly` (frontend), `BenchmarkSteadyStateIdle`,
`BenchmarkEventToPublish`, `BenchmarkStartAfterStop`. Then the live check on
Benzene itself: start it, post on Discord from a second account, edit,
delete, send a picture, stop the app for ten minutes and start it again,
and compare the channel with Discord message by message.

**S6. Reactions, pins, threads, forums.** Tallies; pins; threads and forum
posts with tags; the re-check of 4.5 and **Re-check this channel**.
Tests: `TestTallyOnlyFromBridgeOnOwnMessage`, `TestTallyDebounce`,
`TestTallyExcludesBridgeReaction`, `TestPinFollowsDiscord`,
`TestThreadOpenedOnFirstMessage`, `TestForumPostCarriesTags`,
`TestRecheckFindsOfflineDeleteEditPin`, `TestRecheckWindowBounds`.

**S7. Structure and private channels [SR].** New, renamed, moved and deleted
channels under `auto`; roles' names and colours; emoji and stickers into the
packs; the public or private sorting of 7.3 and the restricted-first rule;
the bridge's role and rank.
Tests: `TestPrivateChannelNeverAuto`, `TestPrivateChannelStartsRestricted`,
`TestBecamePrivatePausesRoom`, `TestDeletedChannelKeptAndEnded`,
`TestBridgeRoleCannotEditPermissionedRoles`, `TestEmojiCapsOnMirror`,
`TestNewChannelAsksByDefault`.

**S8. The wizard and the full status page.** Section 9.2, 9.3 and 9.5
complete, including the export-and-import path of 5.3 and running on
another machine.
Tests: a screenshot test for every state in the tables of 9.2 to 9.5, light
and dark, desktop and phone widths; `TestWizardResumesAfterClose`;
`TestEveryProblemCodeHasOwnerAndMemberText` (fails the build when a code is
added without its words); `TestInviteLinkPermissionsExact`;
`TestFullExportResumesEachStage`; `TestStartBlockedUntilMembersTold`.

**S9. Two-way [SR].** The outgoing mark and the client sheets; webhooks;
names, the collision rule and pictures; mentions; delivery states, edits,
deletes, replies, reactions; caps; the relay block list; loop rules.
Tests: `TestNoMarkNoRelay`, `TestOldClientNeverRelayed`,
`TestMarkOutsideTwoWayRoomIgnored`, `TestMemberRefusalHonoured`,
`TestEchoDroppedByWebhookID`, `TestOriginNeverRelayed`,
`TestAllowedMentionsExact`, `TestEveryoneNeverPings`,
`TestNameCollisionGetsSuffix` (with a confusables corpus),
`TestLinkedMemberKeepsName`, `TestWaitingRowReconciledAfterCrash`,
`TestSplitAndEditAcrossParts`, `TestOutRateCaps`, `TestBlockedMemberNotRelayed`,
`TestRestrictedChannelNeedsTypedName`, `TestBridgedBannerFromPolicyAlone`
(frontend, with a bridge that reports nothing). And one live test against a
scratch Discord server for what cannot be faked: that a webhook picture
persists after its address expires (8.4).

**S10. Linking over the mirror [SR].** The live-link consent record; linked
drawing of mirrored rows; claims on mirror-only personas. Real mentions of
linked members are not built (6.1, 8.5).
Tests: `TestLiveRowsUnlinkedWithoutConsent`, `TestLiveConsentHighestNWins`,
`TestUnlinkWithdrawsLiveConsent`, `TestMentionResolvesOnlyWhenLinkedLive`,
`TestPersonaClaimSignedNameAndPortrait`, `TestBridgeCannotPublishCorrespondence`.

**S11. Leaving the mirror.** **Don't mirror this person**, with keep or
delete; the same switch writing `anonymise.txt`'s entry; the Discord command
for members to do it themselves.
Tests: `TestOptedOutAuthorNeverSent`, `TestOptOutDeleteRemovesAndRenamesQuotes`,
`TestOptOutCommandOnlyForCaller`.

**S12. Archive extensions.** Several archives read in order; gaps over the
threshold built as an extension on the owner's device.
Tests: `TestTwoArchivesOneChannelInOrder`, `TestExtensionBeginsAfterPrevious`,
`TestLinkTableSpansArchives`.

**S13. Adapters over a pipe.** The interface of section 10 as JSON lines,
documented beside `docs/BOTS.md`.

The order is the order of risk and of use. S1 to S4 are reviewed foundations
with nothing to see; S5 is the first day Benzene is live; S6 and S7 make it
complete one way; S8 makes it something another owner can set up alone; S9
is the second half of the feature and the one with the most to review.

## 14. Decisions

Each question had a recommendation. The owner accepted all eleven on
13 December 2026; each is recorded below as decided.

1. **Is the mirror's Discord code compiled into Concord?** PERSONAL-INVITES 6
   kept Discord's API out of this repository and in Binary. The wizard the
   owner asked for cannot exist that way without a second program to install,
   which DESIGN rules out. *Decided (owner, 2026-12-13): compile it in,
   isolated as section 10 describes, in a process that holds no account key.*
2. **A new bot application for the bridge, or Binary's?** Binary is already
   in Benzene and its token would work. *Decided (owner, 2026-12-13): a new
   application named Concord Bridge. Its token then reads and does only what
   the bridge needs, resetting it never breaks Binary, and the wizard is the
   same for every owner.*
3. **Where does Benzene's bridge run?** The desktop is simplest and is live
   only while it is on. *Decided (owner, 2026-12-13): start on the desktop
   with S5, and move it to the always-on machine once S8 has the move flow,
   since a community reads the mirror at all hours.*
4. **Can members post in a mirror-only channel?** Read-only keeps one
   conversation; posting lets Concord members talk under the mirror where
   Discord cannot hear. *Decided (owner, 2026-12-13): read-only by default,
   the owner's switch per channel, and make the channels people should move
   to two-way as soon as S9 lands.*
5. **Should every relayed name carry "(Concord)"?** Always marking is simpler
   to explain; marking only on a collision looks better and Discord already
   tags every webhook message APP. *Decided (owner, 2026-12-13): only on a
   collision with a Discord member the sender is not linked to.*
6. **Do Discord moderators get a command to stop a Concord member?** Without
   it they can only delete and ask. It means the bot answers commands on
   Discord, which is more surface. *Decided (owner, 2026-12-13): not in S9.
   Add `/concord mute` for Discord members with Moderate Members if a second
   community asks.*
7. **Must the owner post the notice on Discord before starting?** The design
   blocks the start until he ticks that members were told.
   *Decided (owner, 2026-12-13): keep the block. It is one tick, and it is
   the difference between a mirror and surveillance.*
8. **Deletes of messages already in the archive.** Today they wait for a
   re-import. An owner-signed list of removed archive rows that every client
   honours would apply them at once, and is a new record to review.
   *Decided (owner, 2026-12-13): build it with S11, because a member who
   deletes a message on Discord means all copies.*
9. **Discord user ids.** The design hides them from members behind persona
   ids, at the cost of a key the owner's device and the bridge share.
   Publishing ids would be simpler and would let anyone look an author up.
   *Decided (owner, 2026-12-13): keep them hidden; it is what the migration
   design already promised.*
10. **The default file limits:** 25 MB a file, 2 GB a day, 20 GB kept.
    *Decided (owner, 2026-12-13): these for a new owner; for Benzene raise
    the kept pool to what its disk allows, since it already holds the 20 GB
    archive.*
11. **When the move is over.** A guild whose members have all arrived will
    want to end the mirror. The design keeps the history and marks channels
    as ended. *Decided (owner, 2026-12-13): no automatic end and no nagging;
    add a "Finish the move" flow, with a last notice for Discord, only when
    Benzene gets there.*
    *Superseded (owner, 2026-12-17): no flow and no notice. Ending is one
    confirm, and an ended guild looks like any other; see 14.1.*

### 14.1 Ending the mirror: what disappears

The owner, 17 December 2026: once the mirror is detached the guild shows no
mirror or import interface at all, a plain Concord guild with its history,
and this must hold before everyone has been invited. Most of this is
deletion. A blind critique found two blockers in the first draft, a
reconnect that dropped the old rooms and a token erasure that held on one
computer only; the code review then found races in the erasure. All are
fixed below.

**The one action.** On the Discord page, owner only, while the mirror is on
or paused: a last row, **End the mirror…**, which opens one confirm in its
place:

> **End the mirror from Benzene?**
> Its channels become ordinary Concord channels that everyone here can post
> in. Everything already copied stays, and the old names stay open to
> claim. Anything not copied yet stays on Discord.
> The bridge stops and erases its bot token. Nothing changes on Discord;
> remove the bot there when you like. Mirroring again later means
> connecting from the start.
> **[Cancel]** **[End the mirror]**

It calls `EndBridgeMirror`, which signs the policy's existing `off` edition
(`Service.EndBridge`). It is human only (`internal/bridge/botrpc.go`), and
`SetBridgeState` still refuses `off`, so no bot on the owner's account ends a
mirror. The answer says whether this computer's bridge has already erased
its token, and the page says so. Pause keeps its place and gains a plain
tooltip: it stops copying for now, and the channels stay a read-only copy.

**What disappears at `off`** (and, for the chip, in a single room whose
mode is `ended`): the channel header's line (*Ended on…*); the owner's mirror
line in the channel list; the Discord page's state, channels and settings
(the owner sees the wizard, and the move record of 14.2 under it) and a member's Discord entry in the guild menu;
in the
feed, the seam (*Moved here on…*) and the link lines (*Malik wrote here
as…*); and "From the archive ·" in the jump-to-now control. The composer's
*live copy* note already went at `off`.

**What stays, and why.**

- The dotted time on a brought-over row. It is the one mark that a row was
  not signed by the member it is drawn under (MIGRATION-DISCORD 2.18), and
  a claimed author's rows are drawn with that member's name and picture.
  Without it an archive row would pass as a signed message.
- The sentence behind it, and "· from the archive" / "· via the mirror"
  beside such a row in search and pins, where the time is not dotted. Both
  are read on demand and are true of the row's history.
- The old name's card, where a member who arrives later claims the name.
- "3 on Discord" in a reaction's hover: it says whose counts those are.
- *Could not be attributed*: after `off` it marks a bridge row dated after
  the end, which should stand out.
- Join lines, the bridge's among them: the bridge account stays a member.
- The People register and the persona-map page (`ModalMigration`): owner
  tools in settings, not chrome in a channel. A map the bridge proposed
  before the end is still held (`heldPersonaMap`) and can be applied.

**Nothing is lost.** The core honours every origin dated at or before
`offAt` (`internal/app/mirror.go`), so mirrored rows keep their authors. A
tally (Discord's reaction counts and pins) sent before the end is now
applied by a member who first syncs after it (`tallyHonoured`); before, a
late member dropped them all. Claims by members not yet invited go on by the
owner's word, a post, or an invite; only the `bot` basis, the bridge reading
a code on Discord, ends with the bridge. **Connecting again** keeps every
room of the ended mirror that is not chosen again as `ended` at `offAt`
(`StartBridge`), so its rows keep their authors and nothing dated after the
end is honoured there.

**The token.** The bridge erases it itself, wherever it runs: the app's
child on this computer or another, or `concord --bridge`. It looks for an
`off` policy every five seconds for as long as it runs, idle or mirroring,
and at start before Discord is asked anything; on one it deletes
`mirror.token` from its sealed store, stops its runner and forgets the
token it held in memory (`bridgecmd/ended.go`). The store zeroes the page
(`secure_delete`) and now checkpoints the write-ahead log at once. A token
kept *after* the end is a reconnect's, since the wizard keeps the new token
before it signs the new policy; so the policy edition the bridge held when
it kept the token (signer, seq and nonce) is sealed beside it, and an `off`
edition erases the token unless it is that very edition. A store only moves
forward, so another edition is a later one, whoever signed it (a new owner
counts from his own seq) and whatever two computers' clocks say. Keeping,
erasing and stopping take one lock, so an end decided against one token
never erases another kept meanwhile, and a keep of a token the end has
erased starts nothing. The child then says `ended`; the app stops it and removes its `hosted` marker, so no
unlock starts it again, and the page says whether this computer's token is
gone. A child that is down erases the token the next time it starts. The
child's other keys (the id and persona keys of 4.2 and 3.2) and its
passphrase are kept: they are not Discord credentials, and with them a
reconnect derives the same ids. No webhooks exist yet (two-way is S9).
Ending never depends on the bridge: a room whose channel was deleted ends
with the rest, and the end names the bridge in force even if it has left
the guild. Accepted: an app that dies between the child's erasure and its
own unmarking starts an idle, tokenless child at each unlock until the next
reconnect or end (a tokenless child must not say `ended`: the wizard's
fresh child is one); and an off edition re-signed between a reconnect's
keep and its new policy erases the new token, which fails safe.

**Threat model.** Only the effective owner signs `off`, and a policy is
taken only from him (1.3); an older edition is refused as stale. A member
cannot end a mirror or make one look ended. After the end the disk holds no
Discord credential. It does still hold the bridge account's key, which the
mirror always trusted to date its own rows: whoever has that directory can
add rows dated before `offAt` under any old name, marked only by the dotted
time. The directory sits in the owner's own profile under a passphrase in
his store, so that attacker already has the owner's account, which signs
the archive anyway. An owner who distrusts the bridge names it away with
`Forget` or removes it from the guild, as before.

**Not building it** leaves the owner with pause: a read-only copy, a chip
in every channel, and a running bot holding a token for a mirror nobody
wants.

### 14.2 The move record

The owner, 17 December 2026: after the mirror is ended the guild's admins
should still have its history and who is who, and when names change. Today
the end takes the Discord page away from everyone but the owner, who sees the
wizard; People (MIGRATION-DISCORD 2.18) is his alone and is a page of acts;
and a rename on Discord replaces the persona record, so the old name is
gone from every row the moment the new one arrives.

**Prior art.** An audit log of a chat service keeps renames and joins for
its admins; a bridge's admin room reports what it relayed. Both live on a
server that keeps them. Here each device keeps what it saw.

**What it is.** A section at the foot of the Discord page, **Move record**,
read-only, while the mirror is on or paused and after it ends. Four parts,
in plain lines:

- *Started 13 December 2026 · paused 14 December · ended 2 January 2027*:
  the least `since` of every room, ended ones included (a reconnect keeps
  an old room's), `pausedAt` while paused, `offAt`. Earlier pauses are not
  kept by the policy and are not shown.
- **Channels**: each room the viewer can see, ended ones included, with the
  messages this device holds that the mirror brought over and are still
  honoured (`checkOrigin`, `originInForce`, and the bridge not removed: the
  rule rows are drawn by), and the first and last date. The line says *on
  this device*.
- **Who is who**: every link the rows draw (`linkDrawn`), in the order
  they were confirmed: *Malikovnikov's Rule is **Malik** · 13 Dec*. Then
  *312 names not linked to a member*: the history's names (the archive's
  and the mirror authors of the table) and the personas with honoured rows
  that the table has not taken in yet, that the rows do not draw as a
  member, bots and webhooks left out; the twenty with the most mirrored
  messages are named. A name in the table opens its existing card.
- **Name changes**: for a persona the table maps to an archive author whose
  export name differs from the persona's current name, *Malikovnikov's
  Rule, now Malik R.*, which the cards already draw (`Name`, `Remote`).
  And from this build on, every device notes, when a persona record
  replaces one with another name, the old name, the new one and when it
  saw the change, in its own store (`bridge_persona_names`, at most 4,096
  per guild, oldest dropped). Both names were drawn on every row in turn;
  the note only keeps the order. *Malik R., then Malik 18 December*, with
  *after **Malik** was linked* when it came after the link. Bots and
  webhooks are left out. Names the origins carry are not used: the bridge
  stamps the name it reads at fetch time, so a catch-up row carries
  today's name on an old date.

**How it looks** (the owner, 17 December 2026: clean, with the people's
pictures and roles). The dates are a timeline strip: one hairline, the span
that ran in the chart hue, a dot and a date at the start, the pause and the
end. Each channel is a row with a panel's thin bar (`widgets.js`,
`--chart-1`) and its count. A link is a row: the old name's picture and name,
then the member's picture, name in role colour and roles as a coloured dot
and the name, as the member list draws them. The old name carries no roles:
an archived name draws none (MIGRATION-DISCORD 2.18), and the mirror sends
none. Names not linked are greyed pictures with their names; a name change
is one row with its picture. The pictures are the archive's, else the
mirror's persona picture, both already on the device; `MoveRecord` carries
them, at most 2 MB in one answer, and rows past that draw initials.

**Who sees it.** The owner and members with Manage guild, checked in the
core (`hasPerm`). After the end such a member keeps the Discord entry in the
guild menu (*The move from Benzene*) and the page shows only the record:
no wizard, no state, no token, no new channels. The owner sees the wizard
and the record under it; his menu entry reads *The move from Benzene* too.
`MoveRecord` is open to bots on an admin's account, as `BridgeStatus` is: it
reads nothing a member's client does not. Every fact in it is one every member's client
already draws on rows and cards: the policy, the origins, the personas and
the signed link table, including how a link was made. Nothing is new to
them, only gathered. It does not show what People keeps to the owner:
requests and who asked, held names, the register, the author map's counts.
The owner has **People** for those and for every act.

**Computed locally.** One core read, `MoveRecord(guildID)`, over what the
device holds; nothing is published and nothing replicates. The rows are read
again at each call, so a deleted or expired row drops out; only a passed
origin check is remembered in memory, by message id and the origin's bytes,
and a failed one is checked again. The policy and the link table are
applied at each read, so an end or a new link shows at once.

**Review** (one pass, on the diff): no blocker. Taken: the memo keeps only
net, pid and time, is rebuilt from each call's rows, and binds the row's time
too; a thread is counted only when the viewer sees it; a rename is noted only
when the same bridge key replaces its own record. Accepted: a former
bridge's untabled names are counted per channel but not listed; bot-kind
names the register holds are left out of the unclaimed list, which shows
only an omission, as the cards already do.

**Names only.** No Discord user id, no persona id, no message id leaves the
core; a name is keyed by its archive author index, which the cards already
use, or by nothing.

**Cost.** One origin check is about 50 µs: a mirror of 50,000 rows is
about 2.5 s on a desktop the first time the section opens in a run, and
several times that on a phone, then only new rows. It runs off the page's
first draw; the section says *Counting…* meanwhile. The rename note is one
row per rename.

**Alternatives.** A record the owner signs and publishes would let a new
device show it at once, and is a new replicated record to review, kept
in step with data members already hold: lost. Putting the parts on People
would keep them from Manage guild admins and mix reading with acts: lost.
Dating renames by the origins: wrong dates, as above. **Not building it**
leaves an admin to scroll channels for counts, and renames unrecorded.

**Critique** (blind, one pass): survives with changes. Taken: renames from
the persona records a device saw instead of origin names (old names were
never drawn from origins, and their dates are fetch dates); no cached
failures and rows re-read each call; the page for an admin after the end;
bots out of name changes; unclaimed defined; per-run cost; least `since`
over all rooms; only channels the viewer sees; prior art.

## 15. Mirrored authors are archive authors (S12) **[security review]**

Written 16 December 2026, after the owner turned the mirror on for Benzene:
*"the new mirrored msgs look and behave weirdly compared to the old
import."* A Discord account that wrote in the archive and writes on Discord
today was two people on screen: an archive author with a card, a claim
button and links, and a persona with a Discord badge, no picture and no way
to be claimed. This section makes them one, builds the correspondence of 3.2
and the live link of 8.5, adds the personas that exist only in the mirror to
the same claim machinery, and lets the bridge make check 2 of
MIGRATION-DISCORD 2.4 (`basis: "bot"`, 2.12 there). It changes who is shown
as whom and adds an evidence basis, so it is reviewed before it merges.

### 15.1 Prior art

- **Matrix bridges** (mautrix-discord, matrix-appservice-discord) give every
  remote user a "ghost" account keyed by the remote id, our persona. A
  Matrix user who also has the Discord account links the two by logging in
  to Discord through the bridge ("double puppeting"), so their remote posts
  appear as their own account. We do not ask for a Discord login; the
  member's consent is a signature, the account proof is a post.
- **Keybase proofs** and **Mastodon `rel=me`**: control of an outside account
  is shown by posting a statement from it that a checker then reads. Our
  code posted on Discord is that statement; the bridge is the checker, as
  Keybase's servers were, and its word is labelled as such.
- **Slack Connect** draws people from another organisation as ordinary rows
  with a small organisation label, not as a different kind of message. The
  quiet provenance cue of 15.3 follows that.
- **Discord's own webhooks** can post under any name and picture, which is
  why no proof may rest on a name or a picture, and why a webhook or bot
  post never counts (15.5).

### 15.2 The correspondence

**What the bridge finds.** Every archived message id is a Discord message id
(the export's). For each author of the archive the bridge takes up to three
archived messages, newest first, and asks Discord for each in turn (`GET
/channels/{channel}/messages/{id}`) until one still exists. Its author's id
gives the persona id of 3.2. Archived rows marked bot are skipped, so a
webhook that wrote under a member's name never stands for that member. An
author none of whose samples still exist on Discord stays unmatched. The
Discord ids never leave the bridge; what it publishes is persona ids, which
already reach every member.

It sends the result as one record on the guild's meta topic, whose sender
the group authenticates; only the owner's device keeps it, and only from
the bridge in force, so it needs no signature of its own and is never
relayed:

```json
{ "v": 1, "guild": "…", "net": "discord", "chronicle": "<archive id>",
  "seq": 4, "complete": true,
  "map": [ { "author": 1, "pid": "41add270…" }, { "author": 7, "pid": "…" } ] }
```

`complete` says every author was tried. Kept only from the bridge in force,
for the guild's current archive, highest `seq`. At most 8,192 entries, each
author and each pid at most once (a record that names either twice is
refused whole). It is a proposal: nothing is drawn from it.

**What the owner signs.** The owner's device folds the proposal into the link
table of MIGRATION-DISCORD 2.4 and signs it, as 3.2 always said it would. Two
optional top-level fields:

```json
"personas":      [ { "pid": "41add270…", "author": 1 } ],
"mirrorAuthors": [ { "pid": "94011a0a…", "name": "أبو الفلسفة" } ]
```

`personas` maps a persona to an archive author. `mirrorAuthors` makes a
persona that has no archive author into one: the i-th entry is author
`len(manifest.authors) + i`, with the name the persona had when the owner's
device added it and no portrait of its own (15.3). Once the bridge's map is
`complete`, every persona the guild holds that the map does not name is
added there. The owner's client only ever appends to `mirrorAuthors`, so an
author index, and every claim and link that names it, keeps meaning the same
person. At most 1,024 mirror authors.

Every client checks: each pid in at most one place across both lists, each
archive author in `personas` at most once and within the manifest, names as
an archive author's are validated. Entries that break a rule are ignored
alone, both of a pair that collide.

**Who decides.** The bridge's map of archive authors waits for the owner
under **Migration → Mirrored authors**, with **Apply**, whether the bridge
runs as a child of this app (9.7) or elsewhere. Until 16 December 2026 a
hosted bridge's map was adopted without asking; since every client keeps the
first author it accepted for a pid and refuses an edition that moves it
(MIGRATION-DISCORD 2.17), adoption fixes the match for good, and only the
owner takes that step. New mirror authors from a hosted bridge are still
added by themselves: they map no archive author. The table records the
owner's word. A bridge that lies can make the owner attach a Discord account
to the wrong archive author once; an Apply that would move a match already
taken does not publish.

### 15.3 How a mirrored row is drawn

A mirrored row whose persona the table maps to author A is drawn as an
archived row of A: A's name, A's portrait, A's role colour, and A's archive
card from the picture and the name, with **This was me**, the link line, the
link mark and everything else of MIGRATION-DISCORD 2.6. A mirror author's
portrait is the persona's current picture (3.2), since the archive has none.
Rows of one author group across the seam between archive and mirror.

The provenance cue is quiet and always there (since MIGRATION-DISCORD 2.18,
the dotted time and its sentence; before it, a small Discord glyph after
the time, muted, with the tooltip *"Mirrored from Discord · written 16 Dec
2026, 14:02"*). It replaces the badge on every mirrored row, matched or not.
Unmatched personas keep their persona card.

**A link on a live row is the same link** (8.5). Once the member's claim is
confirmed, the link mark, "who confirmed it and how", and the member's live
name and picture (MIGRATION-DISCORD 2.10) reach mirrored rows of A as they
reach archived ones, on the same three rules. The claim sheet, while a
bridge is on, says that what the account posts on Discord from now on will
show as the member's. Without a confirmed link the live row is drawn as A,
by A's archive name and portrait, with no link mark. (Until 16 December 2026
this took a `link_live` record of the member's, with a box on the claim sheet
and a switch on the card; both are gone.)

### 15.4 Mirror authors in the claim machinery

A mirror author is an author: it is listed by **Link my Discord history**,
its card has **This was me**, and a claim on it signs its name and the
portrait hash of nothing, exactly as a claim on an archive author signs the
manifest's (MIGRATION-DISCORD 2.2). Everything after that, the owner's queue,
confirm, decline, unlink, look, carries over unchanged, because it names an
author index. A re-import starts a new archive and a new table; mirror
authors are not carried across it in this build.

### 15.5 Claims checked by the mirror

A member who has claimed an author posts the line `CONCORD-LINK K7Q2M-…` in
any channel the bridge mirrors, from their Discord account. The bridge reads
every mirrored message for a code. One counts only when all hold:

1. it is a new message (`MESSAGE_CREATE` or a catch-up read), type default
   or reply, never an edit;
2. it has no `webhook_id`, no application or interaction, and its author is
   neither a bot nor a system user. Discord sets the author of a webhook post
   to the webhook, whatever name and picture it shows, and these checks are
   on Discord's fields, not on a name;
3. the code is exactly the code of a claim the bridge holds as pending
   (MIGRATION-DISCORD 2.2), and that claim names an author the table maps to
   a persona;
4. that persona is the persona of the message's author: the persona id the
   bridge computes from the gateway's author id equals the one the table maps
   the claimed author to.

The bridge then sends a check, on the meta topic as the map is:

```json
{ "v": 1, "guild": "…", "net": "discord", "claim": "<claim id>",
  "key": "<claimant's account key>", "author": 12, "pid": "…",
  "post": "<server>/<channel>/<message>", "at": 1797392269 }
```

as `link_check`, again each hour while the claim is pending. Only the
owner's device acts on it, only from the bridge in force, and only when
its own table maps the claimed author to the persona the check names. In **Link requests** the row says *"Checked by the
mirror: the code was posted from this author's Discord account, 16 Dec
2026."* with **Confirm** as one tap, and only that tap confirms it. (An
owner setting, **Confirm links the mirror checked**, once confirmed on
arrival; it was removed on 16 December 2026 because it made the owner's
device sign on the bridge's say-so, and a stored value is ignored.) The evidence is
ordinary hand evidence with `basis: "bot"` and the post; members see
*"Linked to **Malik**. Checked by the mirror from a Discord post and
confirmed by **Avicenna** on 16 December 2026."* Never "verified". Pasting
the post (`basis: "post"`) stays as it is.

**What it proves.** That whoever controlled that Discord account when the
post was made asked for this link with this Concord key: the claim carries
the key's signature, and Discord's gateway, not the post's text, says which
account posted. It is check 2 of 2.4 done by software. It does not prove
more than the owner's own look would: a stolen Discord account can be
linked by the thief, and a compromised bridge can sign a check for anything,
which is why it is labelled with who checked, and why the owner confirms
each one himself.

**What cannot fake it.** A webhook or bot post (rule 2). Someone posting
another member's code from their own account (rule 4: the poster's persona is
not the claimed author's). A message quoting or forwarding a code (rule 1:
a forward carries no content of its own, a quote is checked as its poster's).
A display name or picture copied from the member (never read). A post in a
channel the bridge does not mirror (never read). An edit that adds a code to
an old message (rule 1).

### 15.7 Continuing what the import made

Found on 16 December 2026 in Benzene: three forums and one text channel
appeared twice, once where the import put them, under their categories, and
once at the top level, made by the mirror, which then mirrored every post's
whole history again, all of it drawn as posts by the bridge's account. The
owner's device made a new channel for each Discord channel the policy did
not name, because the archive holds no channel for a forum (its posts are
threads) or for a channel that was empty at export.

Now the owner's device, adding a Discord channel to the mirror, first looks
for the channel the import made: the archive's channel for that Discord id,
in any category and of any kind, continued from after its last archived
message; and for a forum, the forum under which the import put the threads
of its posts, found by the Discord ids of a few of its posts, which the
bridge reports with a new forum (`threads` in the status's new rooms, at
most five). Only when there is none is a channel made. The bridge continues
a thread the archive holds in the imported thread, from after its last
archived message (read from the signed index alone, so the gateway's sink
never waits), and never opens a second.

A post's card and header show its Discord author, from its opening
message's origin, matched to the archive author like every row; never the
bridge's account. In a mirrored room the bridge is not listed among the
bots that read it, and the live chip says, quietly, *Mirrored from
Discord*.

**For channels already made twice**, **Migration → Mirrored rooms made
twice** (`MirrorRehome`) lists each with the channel the import made,
found as above or, for a channel the archive holds nothing of, by its name
and kind when exactly one other channel has them (marked as found by name).
Applying signs one policy edition that points each room at the import's
channel. The bridge, seeing a room or thread now mirrored into another
channel than before, starts it again there from the archive's end, so what
was said since the export arrives in the right place. Nothing is deleted:
the duplicate keeps its rows, drawn as the bridge's own (their room is no
longer in the policy), until the owner retires it.

### 15.8 The bridge's own profile

The bridge account took its bot's name and nothing else. At setup and at
every describe (when the bot changed on Discord), the bridge makes its own
Concord profile the bot's: the name, the picture (fetched by the token-free
file client from Discord's CDN, redrawn from its pixels at 256 pixels
within the profile's caps), and the About me (the application's
description), as plain text with control and direction-override characters
dropped, cut to the bio's cap. It goes through the ordinary profile path,
so every receiver applies the profile caps. Its presence is the default,
online while it runs.

### 15.6 Build, S12

Three slices on one branch, each with its tests:

1. *The correspondence and the row.* `persona_map` record and its lane; the
   bridge's sampler; the table's `personas` and `mirrorAuthors`, checked by
   every client; adoption on the owner's device; `MirrorView` carries the
   author, the portrait and the link; the row and the quiet cue.
2. *Mirror authors and live consent.* Mirror authors in `ChronicleAuthors`,
   claims and cards; the live-link rule on rows (as first built, with the
   `link_live` record, the claim sheet's box and the card's switch; since
   16 December 2026, the link alone).
3. *Claims checked by the mirror.* The bridge's code watch, `link_check`,
   the queue line, one-tap confirm with `basis: "bot"` (the owner's
   auto-confirm setting of the first build is gone, MIGRATION-DISCORD 2.14).

Tests: a webhook, bot, edited, forwarded or other-account post never makes a
check; a check from a former or foreign bridge is ignored; a map record that
names a pid twice is refused; a table entry naming an author past the
manifest and mirror authors is ignored; appending a mirror author keeps every
earlier claim valid; a live row of a linked author shows the link with
a confirmed link and with no record of the member's; end to end, an archived and a mirrored row of one author look
alike, and a member's code posted through the fake Discord links them with
one tap.
