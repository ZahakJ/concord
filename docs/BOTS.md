# Bots

How to write a bot for Concord: run the headless `concord --bot` and drive it with newline-delimited JSON from any language.

A bot in Concord is a peer. It has its own identity, it is invited into a guild
the way a person is, and it reads what that membership lets it read: the
guilds it was invited to, nothing more. Its messages are end-to-end encrypted
like anyone's, and the guild can kick it like anyone. Nothing about encryption
changes to make room for it, because nothing has to.

`concord --bot` is the front end for a script. It boots an identity and the
network, then speaks newline-delimited JSON: one event per line on stdout, one
command per line on stdin. Logs go to stderr. Any language that can read and
write lines can drive it.

## Create one

Build the headless binary (`make cli` puts it in `bin/concord`), then give the
bot a data directory and passphrase of its own:

```sh
export CONCORD_HOME=~/bots/dice        # the bot's identity and history live here
export CONCORD_PASSPHRASE='…'          # unlocks it; required, since a bot has no terminal to type it in
concord --status                       # creates the identity, prints its fingerprint
```

The passphrase is read from `CONCORD_PASSPHRASE` only, never from the
command line: anything typed there is readable by every user on the machine
in the process list. `concord --bot` takes no arguments besides its flags,
and refuses a stray one without repeating it. Start the bot from a script
that reads the passphrase from a file only you can read and exports it for
the one process.

A bot that sends files also needs `CONCORD_BOT_FILES`, the one directory it
may send from (see `attach`); without it, `attach` is refused.

`CONCORD_BOOTSTRAP` and `CONCORD_DISABLE_MDNS` work as they do for
`concord --serve`. One data directory is one bot; never run two processes on
the same one.

## Invite it

Copy an invite code from the guild in the app, exactly as you would for a
person, and hand it to the running bot:

```json
{"cmd":"join","invite":"CI1ARDg…"}
```

A member who can admit it must be online at that moment, as for anyone. The
membership is stored in `CONCORD_HOME`, so later runs need no invite. Both
examples below take the code as an optional first argument and send this for
you. Keep the bot running for a little while after it first joins: like a
person's client, it needs a moment to settle into the guild.

## Bots and restricted channels

A bot says it is a bot: every profile `concord --bot` sends carries that
declaration. The declaration decides nothing by itself. What counts is the
guild's own bot mark, which only the guild's owner sets ("Mark as bot" on a
member). The owner's app sets it automatically when it admits a declared bot,
before the bot is in the group; until the owner has decided, a declared bot
gets no key in a channel that keeps bots out. The owner can unmark it, and
the bot's declaration never overrides that.

A channel can deny bots, roles or people (channel settings, "Who can see
this"). Messages, files, typing, receipts and calls in such a channel are
encrypted under a key only the allowed members hold. A bot left out of it sees
nothing there: no `message` events, the channel is absent from `list`, and
`send` to it fails. A channel can also let a bot read but not post; then
`send` fails with "you can read but not post here". A bot on a build older than
the release that added this can read no restricted channel at all, allowed or
not.

## Events (stdout)

Every line is one JSON object with a `type`.

| `type` | When | Fields |
|---|---|---|
| `ready` | Once, at start | `fingerprint`, `peerId`, `name`, `guilds` (see `list`) |
| `message` | Someone else posted | `guildId`, `guild`, `channelId`, `channel`, `messageId`, `sender` (fingerprint; `guest:…` for a meeting guest), `senderName`, `content`, `sent` (RFC 3339, UTC), `replyTo`?, `kind`?, `relayedBy`?, `dm`?, `group`?, `mentionsMe`, `mentionReasons`?, `unverified`?, `mirrored`? |
| `edit` | A message the bot saw was edited | `guildId`, `guild`, `channelId`, `channel`, `messageId`, `sender`, `content`, `dm`, `group` |
| `reaction` | Someone added (`action: "add"`) or removed (`"remove"`) a reaction on a message the bot saw, its own included. Reactions already on a message when the bot first saw it, and the bot's own, are not reported | `action`, `emoji`, `guildId`, `channelId`, `channel`, `messageId`, `sender` (who reacted), `senderName`, `messageSender`, `onOwnMessage`, `guild`, `dm`, `group` |
| `delete` | A message the bot saw was deleted | `guildId`, `guild`, `channelId`, `channel`, `messageId`, `dm`, `group` |
| `member` | Someone joined or left a guild the bot is in | `action` (`join`/`leave`), `guildId`, `guild`, `fingerprint`, `name` |
| `guild` | The bot joined or left a guild | `action`, `guildId`, `guild` |
| replies | Answer to a command | see below; carries the command's `id` |
| `error` | A command failed or a line was malformed | `error`, `id` (if the line had one) |

Notes:

- The bot never receives its own messages, from this process or any other
  device of its account.
- Every event about a message says where it is the same way: `guild` (the
  guild's name, or the group DM's name, empty for an unnamed one-to-one
  DM), `dm` (a direct conversation, one-to-one or group) and `group` (a
  direct conversation with more than two people). A group DM's one channel
  is called `dm`; read `group` to tell it from a private conversation.
  `group` counts the people in it when the event is reported, so a group DM
  that has not yet gathered a third person reads as private until one
  joins; a conversation whose membership cannot be read is reported as a
  group. The guild list (`ready`, `list`, `joined`) carries the same flags.
- `kind` is absent for ordinary chat. `system` is a notice such as "has joined
  the guild"; filter on `kind` if you only want what people typed.
- History is not reported: neither what arrives by sync nor anything sent more
  than a few minutes before the bot started. A bot does not answer week-old
  commands on restart.
- A message is reported once. The bot remembers the last 131,072 message ids
  it has seen, and when it lets one go, nothing sent before that message is
  reported again, so a reaction on an old command never brings the command
  back as new. A message dated more than a few minutes ahead of now is not
  reported either.
- A message that arrives by catch-up with no signature is history whatever
  date it carries, so it is never a `message` event. The core also refuses
  such a row outright when it names an account that signs and is dated since
  that account began to.
- `sender` is the authenticated identity, with two exceptions that the event
  marks. `unverified` is set on a message that reached the bot through
  another member's catch-up with no signature on it: `sender` is then that
  member's claim, and any member can make one in anybody's name. `mirrored`
  is set on a bridge's message that stands for somebody outside Concord.
  Never authorize anything by the `sender` of either. `senderName` is
  self-chosen and decorative; never authorize anything by it.
- `kind: "guest"` is a meeting's browser guest. A guest has no key: a member
  of the meeting relays their words under that member's signature. The event
  never carries an account's fingerprint as `sender` for them: `sender` is a
  guest identity of its own, `guest:` and sixteen hex digits, the same for one
  guest name relayed by one member in one meeting, which can never equal an
  account fingerprint. `senderName` is the name the guest typed, and
  `relayedBy` is the account that relayed the line. A line relayed by anyone
  but the meeting's current owner (a member who copied the guest link, a host
  who has since handed the meeting on, or a member setting the kind by hand)
  is still a guest line, under an identity apart from the genuine guest's.
  Never authorize anything by a guest identity or by `relayedBy`. Stored rows
  from `history`, `replies` and `search` follow the same rule, and so does
  whatever `call` returns (`Messages`, `SearchMessages` and the like): every
  object in a result with `kind: "guest"` carries the guest identity as
  `sender` and the relaying account as `relayedBy`.
- `mentionsMe` says the message is addressed to the bot, and
  `mentionReasons` says how, in this order: `"user"` (an @mention of the
  bot's name), `"role:<id>"` for each role the bot holds that was pinged,
  `"everyone"`, `"here"`. Roles are named by id, so a renamed or new role
  needs no change in the bot. It is the app's own rule, judged against the
  roles the bot holds when the message arrives (for `history`, when asked):
  an address like `x@name.com` is no mention, only a member (not a relayed
  guest) can reach a role, @everyone or @here, a row mirrored from Discord
  addresses nobody, and a ping in a channel the bot may not read does not
  count.

## Commands (stdin)

One JSON object per line, with `cmd`. Every command may carry an `id` (any
JSON value); its reply and any error echo it back. Unknown fields are an error,
so typos are not silently ignored. A malformed line produces an `error` and the
bot carries on. Lines over 1 MiB are discarded.

| `cmd` | Fields | Reply |
|---|---|---|
| `send` | `channel`, `text`, `replyTo`? (a `messageId`) | `{"type":"sent","channelId","messageId"}` |
| `attach` | `channel`, `files` (1 to 10 absolute paths the bot process can read), `text`? (a caption), `replyTo`?, `mode`? (`clean`, the default; `asis`; `droptext`), `spoiler`? | `{"type":"sent","channelId","messageId","messageIds"}`. Sends files the way the app's composer does, through the same calls. One file is one message with the caption in it; several are ONE message, the files in the order given and the caption under them, sent once every file is ready (`messageIds` then holds that one id). The reply goes on that message. A png, jpeg, gif or webp picture up to 5 MB goes inline; anything else up to 25 MB goes in one piece; a larger file, up to 8 GB, goes the large-file way. Location and other details stored inside pictures and videos are removed first. A file whose details cannot be removed, or a video with subtitle tracks, is refused as in the app unless `mode` says to send it as it is (`asis`) or without its text tracks (`droptext`). Sending files is off until `CONCORD_BOT_FILES` names the one directory the bot may send from; set it to a folder that holds only what the bot should share. Each path must be absolute and name a regular file, not a symlink, whose real location is under that directory and not in `/proc`, `/sys` or `/dev`. The bot's identity (the files at the top of `CONCORD_HOME` and everything under its `mls` folder) is never sent, whatever path or hard link names it. Every path is checked before anything is sent. The bot answers nothing else while a large file is being sent. |
| `react` | `channel`, `message` (a `messageId`), `emoji` | `{"type":"ok","cmd":"react"}`. Toggles: reacting twice removes it. |
| `join` | `invite` | `{"type":"joined","guild":{…}}` |
| `list` | — | `{"type":"guilds","guilds":[{"id","name","dm"?,"group"?,"channels":[{"id","name","type"?,"ref"}]}]}` |
| `members` | `guild` (id or name) | `{"type":"members","guildId","members":[{"fingerprint","name"}]}` |
| `name` | `text` | `{"type":"ok","cmd":"name"}`. Sets the bot's display name. |
| `bio` | `text` (empty clears it) | `{"type":"ok","cmd":"bio"}`. Sets the bot's "about me" (at most 600 bytes). |
| `presence` | `text`: `online`, `idle`, `dnd` or `invisible` | `{"type":"ok","cmd":"presence"}`. Sets the dot on the bot's picture, as the status menu does in the app: idle is the moon, dnd do not disturb, invisible appears offline. |
| `status` | `text` (empty clears it) | `{"type":"ok","cmd":"status"}`. Sets the bot's short status line. |
| `avatar` | `text`: a base64 png, jpeg, gif or webp data URI, at most 64 KB (empty clears it) | `{"type":"ok","cmd":"avatar"}`. Sets the bot's profile picture, the same field a person sets in Settings. |
| `dm` | `fingerprint` (a member's, any spacing) | `{"type":"dm","guildId","channelId"}`. Opens (or reuses) the direct conversation with that member; send into `channelId`. |
| `verify` | `fingerprint` | `{"type":"ok","cmd":"verify"}`. Marks a member verified on the bot's word. A bot compares no safety numbers: pass only fingerprints the operator has checked. Group DMs need verified members. |
| `group` | `fingerprints` (array), optional `text` (the group's name) | `{"type":"group","guildId","channelId"}`. Opens a group DM with verified members (at most 10 people). |
| `icon` | `channel` (any channel of a group DM), `text` (a base64 png, jpeg, gif or webp data URI, at most 64 KB; empty removes the photo) | `{"type":"ok","cmd":"icon","guildId"}`. Sets the group DM's photo for every member, as "Change group photo" does in the app. Any member may set it. Use a square picture: the app shows it cropped to a circle. |
| `timer` | `channel`, `secs` (0, 300, 3600, 28800, 86400 or 604800) | `{"type":"ok","cmd":"timer","channelId","secs"}`. Sets the chat's disappearing timer: everything this bot sends there afterwards deletes itself on both sides after `secs`. 0 turns it off. |
| `fetch` | `channel`, `text` (an attachment token from a message body, bare `concord://…` or in its `![image](…)` / `[file](…)` form) | `{"type":"fetched","channelId","path","mime","bytes"}`. Decrypts the first attachment in `text` and writes it to `files/fetched/<blobId>.<ext>` in `CONCORD_HOME` (mode 0600). Delete it once read; the bot also drops files older than 10 minutes, keeps at most 16 (64 MiB), and empties the folder when it starts and stops. Images get the same size limits the app applies before showing one; large files are not supported. |
| `edit` | `channel`, `message`, `text` | `{"type":"ok","cmd":"edit","channelId","messageId"}`. Replaces the text of one of the bot's own messages, as Edit does in the app. |
| `delete` | `channel`, `message` | `{"type":"ok","cmd":"delete","channelId","messageId"}`. Deletes one of the bot's own messages, or anyone's where its role may manage messages. |
| `pin`, `unpin` | `channel`, `message` | `{"type":"ok","cmd":"pin"}`. Pins or unpins a message for the guild; needs the Manage messages permission. Pinning what is pinned changes nothing. |
| `poll` | `channel`, `text` (the question), `options` (2 to 10), `multi`? (several answers allowed), `replyTo`? | `{"type":"sent","channelId","messageId"}`. Posts a poll the app shows as one. |
| `vote` | `channel`, `message` (the poll), `option` (1 to 10) | `{"type":"ok","cmd":"vote"}`. Votes as the app does, with the option's number reaction; voting again takes it back. Votes arrive as `reaction` events with emoji 1️⃣ to 🔟. |
| `history` | `channel`, `limit`? (default 50, at most 200), `before`?, `since`? (RFC 3339 or Unix seconds) | `{"type":"history","channelId","messages":[…],"before"?}`. Stored messages before `before` (default now), oldest first, each shaped like a `message` event with `edited`? and `pinned`?. When older ones remain, pass the reply's `before` back for the page before. `since` stops at that time. Deleted messages and blocked senders are left out. |
| `replies` | `channel`, `message` | `{"type":"replies","channelId","messageId","messages":[…]}`. The replies to a message among the channel's last 5000, oldest first. |
| `threads` | `channel` (a forum) | `{"type":"threads","channelId","threads":[{"channelId","title","pinned","solved","author","excerpt"}]}`. The forum's posts; each is a channel to `history` or `send` into. |
| `thread` | `channel` (a forum), `text` (the title), `body`? (the first message) | `{"type":"thread","guildId","channelId","title"}`. Opens a forum post. |
| `typing` | `channel`, `stop`? | `{"type":"ok","cmd":"typing"}`. Shows the bot as typing in the channel, as the app does while a person types; `stop` ends it. |
| `read` | `channel` | `{"type":"ok","cmd":"read"}`. Marks the channel read up to its latest message, as opening it does in the app. |
| `search` | `text`, `limit`? | `{"type":"search","messages":[…]}`. Searches the bot's stored history in every channel it can see, as the app's search does. |
| `nick` | `guild`, `text` (empty clears it) | `{"type":"ok","cmd":"nick"}`. Sets the bot's nickname in one guild. |
| `invite` | `guild` | `{"type":"invite","guildId","invite"}`. An invite code, where the bot may invite. |
| `block`, `unblock` | `fingerprint` | `{"type":"ok","cmd":"block"}`. A blocked member's messages no longer reach the bot. |
| `kick`, `ban` | `guild`, `fingerprint`, `text`? (a reason) | `{"type":"ok","cmd":"kick"}`. Removes (and for `ban`, keeps out) a member, where the bot's role allows it. |
| `unban`, `unmute` | `guild`, `fingerprint` | `{"type":"ok","cmd":"unban"}`. |
| `mute` | `guild`, `fingerprint`, `minutes`, `text`? (a reason) | `{"type":"ok","cmd":"mute"}`. Mutes a member for `minutes`, where the bot's role allows it. |
| `leave` | `guild` | `{"type":"ok","cmd":"leave","guildId"}`. Leaves a guild, as Leave does in the app. A `guild` event with `action: "leave"` follows. |
| `call` | `method`, `args`? (a JSON array in order, or an object naming them as `rpcs` does) | `{"type":"result","method","result"}`. Calls any method the app calls, by name; see [Calling any method](#calling-any-method). |
| `rpcs` | — | `{"type":"rpcs","rpcs":[{"name","args":[{"name","type"}]}],"allow"}`. The methods this bot may `call`, with their arguments. |
| `quit` | — | `{"type":"ok","cmd":"quit"}`, then the bot exits. |

A `channel` is any of:

- a channel id, such as the `channelId` of a message you are answering;
- `"Guild/#channel"` (guild by name or id; the `#` is optional), as in the
  `ref` that `list` returns;
- `"#channel"`, when exactly one of the bot's guilds has a channel of that name.

Names match exactly, then ignoring case. A name that matches more than one
channel is an error, not a guess.

`docs/BOTS-PARITY.md` maps every call the app makes to one of these
commands, or says why a bot has none.

### Calling any method

The commands above are shorthands. Everything else a person does in the app, a
bot does with `call`, naming the method the app's page calls and its
arguments:

```json
{"cmd":"call","id":1,"method":"CreateChannel","args":{"guildID":"…","name":"announcements","ctype":"announcement","category":""}}
{"cmd":"call","id":2,"method":"RenameChannel","args":["…guild id…","…channel id…","news"]}
{"cmd":"call","id":3,"method":"UpsertRole","args":{"guildID":"…","roleID":"","name":"Helpers","color":"#3366cc","perms":4,"position":2}}
```

`rpcs` lists the methods and the name and JSON type of each argument. Every
argument must be given, with that type (`""` for an empty string); a call
with one missing, extra or of the wrong type is refused before it runs. The
answer is what the app gets: an id, a record, or nothing.

`LinkCard`, the link preview, fetches the page from the bot's own host, so
every site a bot previews learns that host's public IP address, as a
person's would learn theirs.

A call goes through the same code as the app's own button, with the same
checks. A bot can create, rename and delete channels and categories when one
of its roles has Manage channels; set who may see a channel when it owns the
guild; assign roles below its own; and so on, exactly as a person with the
same roles. It has no power of its own: the guild's owner gives a bot a role
as they would a person, and taking the role away, or the guild, stops it at
once. A modified bot that sends what its roles do not allow is refused by
every other member's device when it arrives.

Some methods belong to the person at the device rather than to the account
in its guilds, and are refused to bots with the reason: the passphrase and
App Lock, the identity, its recovery phrase and backups, linking and
unlinking devices, network settings and this device's own settings,
emptying its trash, updates, tokens for the app's shell, and files outside
the bot's files directory (`attach` and `fetch` handle
files). Calls and voice need a media stack the headless binary lacks.
`docs/BOTS-PARITY.md` lists every method and which it is.

### What the operator allows

Whoever starts a bot decides what it may do, with `--allow`:

```sh
concord --bot                                        # the commands above; no call
concord --bot --allow send,react,history             # only these
concord --bot --allow default,CreateChannel,RenameChannel
concord --bot --allow all                            # every command and every method open to bots
concord --bot --allow-file ~/bots/dice/allow         # the same list, from a file
```

The list holds command names and method names, separated by commas, spaces
or new lines (in a file, `#` starts a comment). `default` is the commands in
the table above, and is what a bot gets with no `--allow`, so a bot started
as before can do what it did before and nothing more. A name that is neither
a command nor a method open to bots is an error at start.

The list is fixed when the bot starts; nothing it reads or is sent can
change it. It is checked before the guild's permissions: a command off the
list is refused even where the bot's roles would allow it. `quit` and `rpcs`
are always answered.

The list bounds the line protocol. Anything that runs `concord` with the
bot's `CONCORD_HOME` and passphrase is the operator, and can start it with
another list.

From a terminal, `concord rpcs` prints the methods open to bots, and
`concord call --allow LIST METHOD 'ARGS'` makes one call on the profile in
`CONCORD_HOME` and prints the answer; without `--allow` it refuses.

The bot exits cleanly on `quit`, at the end of stdin, and on SIGINT or SIGTERM.

## Example: ping, in shell

POSIX `sh` and `jq`. Answers `!ping` with `pong`, as a reply.

```sh
#!/bin/sh
# pingbot.sh [invite-code]: answer "!ping" with "pong", as a reply.
set -eu
fifo=$(mktemp -u) && mkfifo "$fifo" && trap 'rm -f "$fifo"' EXIT
concord --bot <"$fifo" | {
  if [ $# -gt 0 ]; then jq -nc --arg c "$1" '{cmd: "join", invite: $c}'; fi
  jq --unbuffered -c '
    if .type == "message" and .content == "!ping" then
      {cmd: "send", channel: .channelId, text: "pong", replyTo: .messageId}
    elif .type == "error" then ("error: " + .error + "\n" | stderr | empty)
    else empty end'
} >"$fifo"
```

## Example: dice, in Python

Answers `!roll 2d6` with the roll, as a reply.

```python
#!/usr/bin/env python3
"""dicebot.py [invite-code]: answer "!roll 2d6" with a roll, as a reply."""
import json, random, re, subprocess, sys

bot = subprocess.Popen(["concord", "--bot"], stdin=subprocess.PIPE,
                       stdout=subprocess.PIPE, text=True, bufsize=1)

def send(**cmd):
    print(json.dumps(cmd), file=bot.stdin, flush=True)

for line in bot.stdout:
    ev = json.loads(line)
    if ev["type"] == "ready":
        send(cmd="name", text="dicebot")
        if len(sys.argv) > 1:
            send(cmd="join", invite=sys.argv[1])
    elif ev["type"] == "error":
        print("error:", ev["error"], file=sys.stderr)
    elif ev["type"] == "message" and not ev.get("kind"):
        m = re.fullmatch(r"!roll ([1-9]\d?)d([2-9]|\d{2,3})", ev["content"].strip())
        if m:
            rolls = [random.randint(1, int(m[2])) for _ in range(int(m[1]))]
            send(cmd="send", channel=ev["channelId"], replyTo=ev["messageId"],
                 text=f"{ev['senderName']} rolled {sum(rolls)} {rolls}")
```

## Posting alerts

A bot that only posts needs no script at all. This turns every line appended
to a log into a message, for as long as it runs:

```sh
tail -F alerts.log |
  jq -Rc --unbuffered '{cmd: "send", channel: "Ops/#alerts", text: .}' |
  concord --bot
```

Keep it running rather than starting one per alert. A bot that starts, posts
and exits has had no time to find the guild's members, and the message waits in
mailboxes instead of arriving.

## Agents

An agent is a bot with an owner. It answers @mentions through an AI model in
every channel it is a member of, as any member would, except where its owner
turned a channel off. In a guild its owner owns, everyone sees
whose it is: its bot badge reads `Bot · <owner's name>`. `concord agent` is
that bot, ready-made. It drives the
line protocol above from inside the same process, so it can do nothing a bot
script cannot.

### Set one up

1. In the app: Settings, Agents, **Add an agent**. Pick a runtime. The app
   shows one command and a pairing code.
2. Run that command on the computer the agent will live on, and paste the code
   when it asks. It creates the agent's own account in its own directory,
   joins a private chat with you and prints its fingerprint.
3. Back in the app, compare the fingerprint with the terminal and **Approve**.
4. Add the agent to a guild. In each of its channels it is **Answers anyone**
   until you choose **Answers me** or **Off** there.

The command is one of:

```sh
concord agent pair                                   # Claude Code
concord agent pair --runtime local --model <name>    # a model on this machine
concord agent pair -- ./my-runtime --flag            # a command of your own
```

The code is read from standard input, never taken as an argument, so it does
not stay in your shell's history or in the process list.

`--name` sets its display name (default "Agent") and `--model` picks the
model. After the first time, `concord agent` starts it again; keep it running.
`concord agent --help` lists the rest.

A code is good for one agent, for fifteen minutes, on the device that made
it: the first account to use it is the only one that device lets in, no other
device of yours lets anyone in, and after fifteen minutes nobody gets in, even
if the app was quit with the dialog still open. Once you approve, the pairing
chat admits nobody else, for good: revoking the agent does not reopen it, and every device
of your account holds that seal (it is told live, and again whenever your
devices greet each other, so one that was off or takes the chat later has it
too). Closing the dialog without approving seals the
chat to everyone and drops it, so the code is dead and an account you turned
down is not left in a chat with you. A pairing you did not approve can be run
again in the same directory with a new code; an approved one cannot: revoke it
and use a fresh directory.

The agent's directory is `CONCORD_HOME`, or `concord-agent` in the user config
directory. It is never a person's profile: pairing refuses a directory that
already holds one, and every command refuses a directory that anyone but you
may read or write, or that is a symlink. When `CONCORD_PASSPHRASE` is unset the agent makes a
passphrase and keeps it in that directory, readable by you alone.

#### Adopting a bot you already run

A bot that already runs as `concord --bot` can become an agent and keep its
account: its key, its guilds, its history and the fingerprint people verified.
Point `CONCORD_HOME` at its directory, give its passphrase in
`CONCORD_PASSPHRASE`, and pair with `--adopt`:

```sh
CONCORD_HOME=~/bots/ledger CONCORD_PASSPHRASE=… concord agent pair --adopt
```

In the app, Add an agent has the choice "A bot I already run", which writes
`--adopt` into the command it shows; Settings, Agents shows the command too.

Approval is the same as for a new agent: the code, then the fingerprint
compared and approved in the app. What is refused, and why:

- A directory whose account has never run as `concord --bot`. Every start of
  `concord --bot` leaves a `bot.declared` file in its directory (the bot flag
  itself is said live and never stored), and that file is the test. A
  person's profile has none, so it is never adopted. A bot last started by a
  build older than this one needs one start with the new build first.
- The app's own profile directory on this machine, whatever has run in it:
  that is a person's account. A bot to adopt runs in a directory of its own.
- A directory whose agent its owner already approved, whoever's code is
  given. An approved agent is never paired again, so a second code is not a
  way to move it to another owner. A pairing never approved can be started
  over, as for a new agent.
- A bot's directory without `--adopt`. Nothing is rebound silently.

Until its owner approves it, an adopted bot keeps every guild it is in. Once
approved, it leaves, for good, every guild and chat its owner is not a member
of (see "What it answers").

### What it answers

- It reads every channel it is a member of, as any member does. It answers a
  message that @mentions it by name or a role it holds, or replies to one of
  its own, as a threaded reply. @everyone and @here do not ask it to speak. In the pairing chat it answers its owner without a mention,
  while that chat holds only the two of them.
- That is every channel's default (**Answers anyone**). Its owner can turn a
  channel **Off**, or to **Answers me** (their own @mentions and replies only).
  **Answers everything** (every message there, unprompted) is never a default:
  only its owner can turn it on, channel by channel.
- A bot is answered only when it @mentions the agent: never for replying to
  it, nor in an **Answers everything** channel, so two agents cannot keep
  answering each other.
- A member other than its owner is answered at most 20 times in 10 minutes,
  and all such members together at most 60 times in 10 minutes, since a cap
  per member grows with the members and with however many accounts one
  person makes. Past either, the agent passes over their messages until the
  window moves on. Its owner is not counted in either.
- Only where its owner is. It leaves (for real, 1:1 chats included) any guild
  or chat its owner is not a member of, and if its owner leaves the pairing chat it answers nobody.
- Only what a member typed: never a system notice, a relayed guest, an edit or
  another bot's control line. And only what is proven theirs: a message that
  arrived through another member with no signature (`unverified`) is never
  answered, since its sender is only that member's claim and could name the
  owner; nor is a bridge's message standing for somebody outside (`mirrored`).
- Each message once, and only one dated within a day of now. A reaction on
  an old request does not run it again, whoever reacts.
- One message at a time, its owner's first, with a two-minute limit. A member
  holds at most two places in the queue, so one member cannot crowd the others
  out. A message it could not answer gets a ⚠️ reaction.
- A reply mentions nobody. Every `@` in it is defused, so an agent cannot ping
  `@everyone` or set off another agent.
- A reply carries no link card. The agent never fetches one, and any
  `[...](...)` markup in what the model wrote is broken up, so it cannot draw
  a card, a picture or an embed either. A link stays a plain link that no
  member's app opens until it is tapped.
- Each message stands alone, and what the model sees comes only from the
  channel the reply goes to: that one message, with the name of its channel
  and sender. The agent keeps no memory of earlier ones and reads no other
  channel for it.

### Runtimes

A runtime turns one message into one reply. The message is always data: it
arrives on standard input or in a request body, never as an argument and never
through a shell. The runtime runs in a fresh, empty temporary directory
outside the agent's directory, with a short allowlist of environment
variables: what a program needs to run (`PATH`, `HOME`, `LANG`, `TMPDIR`, …),
proxy and CA settings, `ANTHROPIC_*`, `OPENAI_*`, `OLLAMA_*`,
`CLAUDE_CONFIG_DIR` and `CLAUDE_CODE_OAUTH_TOKEN`. Nothing else of your shell
reaches it, and `CONCORD_*` never does. A command that needs another secret
reads it itself, from a file you keep.

| Runtime | What runs | Tools |
|---|---|---|
| `claude` | `claude --print`, with a fixed system prompt | All off: no tools, no MCP servers, no slash commands, no CLAUDE.md, no `@file` attachments, no saved session (`--restricted --safe-mode`, checked against the real binary by a test) |
| `local` | `POST <url>/chat/completions` on an OpenAI-compatible server (default `http://127.0.0.1:11434/v1`) | None are offered. The URL must be this machine: a loopback address, and a redirect is not followed |
| `-- command` | Your command, once per message | Whatever your command does: this one is on you |

A preset is only for a runtime whose tools are known to be off. OpenCode, or
any other agent program, runs as a command of your own: turn its tools off
yourself before you let a stranger's message reach it.

A command of your own gets the fixed instructions, a blank line, then a few
labelled lines and the message:

```
Your name in this chat: Agent
Where: #general in Tavern
From: Ada

Message:
@Agent what is 2+2
```

Who sent it comes out of band, in the command's environment, never in that
text, where a member could type a line that looks the same:

| Variable | Value |
|---|---|
| `CONCORD_AGENT_SENDER_IS_OWNER` | `yes` when the sender is the agent's owner, else `no` |
| `CONCORD_AGENT_SENDER` | the sender's fingerprint |
| `CONCORD_AGENT_CHANNEL` | the id of the channel the reply goes to |

Whatever it prints is the reply. A non-zero exit, or no output, posts nothing.

#### Answering later

A command of your own need not answer within the two minutes. Each request
also gets, in its environment, `CONCORD_AGENT_TICKET` and
`CONCORD_AGENT_POST_SOCKET`: a ticket for that one request, and a Unix socket
in a directory only you can read. Whatever holds the ticket can post the
answer later by writing a bot protocol line to the socket:

```
{"cmd":"send","ticket":"…","text":"Done: the build passed."}
```

The agent answers `{"type":"sent"}` or `{"type":"error","error":"…"}`. The
ticket decides where the post goes: the request's channel, as a reply to its
message. A line cannot name another channel, another message or another
sender, and `send` is the only command taken there.

A later answer is held to every rule a reply on standard output is, checked
when it is posted, not when it was asked:

- not after a revoke (the socket closes when the agent stops), and not where
  its owner has since turned the channel **Off**, or to **Answers me** when
  the request was a member's;
- not in a chat its owner is no longer in;
- the member's own caps (20 each, 60 for all members together, per 10
  minutes) count each post;
- one ticket posts at most 5 times and lasts an hour, and one channel takes
  at most 20 later answers per 10 minutes, so a runtime that runs away cannot
  flood it;
- its text is defused like any reply.

The ticket is in the environment of your command, and so of every program
your command starts. Whatever holds it can post those 5 answers in that one
channel and nothing more; if your command hands a stranger's message to
something that can run programs, do not pass the ticket on to it.

The presets never answer later: they have no tools to do it with.

A command that can act (run a tool, touch a file, call out) must decide that
from `CONCORD_AGENT_SENDER_IS_OWNER`, in its own code, and never from what the
model says: everything after `Message:` is text from a stranger, and no tool
or program should run on a non-owner's say-so. Telling the model which text is
a stranger's is not a defence. Instructions and labels are broken by adaptive
prompt injection most of the time, and Concord cannot make a model obey them.
The controls that hold are the presets (no tools, one message at a time, no
session) and channel access: which channels the agent is in, and whom it
answers there.

### How the owner controls it

The app steers an agent with plain lines in the pairing chat, so that chat is
also the record of everything the agent was told:

| Line | Meaning |
|---|---|
| `!agent approve` | The owner approved it. Sent on Approve; until then it answers nobody |
| `!agent allow <guild id> <channel id> owner` | Answer only the owner's @mentions and replies there |
| `!agent allow <guild id> <channel id> anyone` | Answer any member who @mentions it or replies to it there (the default) |
| `!agent allow <guild id> <channel id> all` | Answer every message there, unprompted |
| `!agent deny <guild id> <channel id>` | Never answer there (Off) |
| `!agent join <invite>` | Join a guild |
| `!agent revoke` | Stop for good |

The agent obeys such a line only when its owner's account sent it, in the
pairing chat, and never an edited one. Each line is applied once and marked
with ✅ or ❌. Lines sent while the agent was off are read, in order, when it
next starts. No line is ever shown to the model, and the list is closed: there
is no line that runs a command.

The two kinds of line are held to different rules:

- A line that gives the agent something (`approve`, `allow`, `join`) is obeyed
  only while the pairing chat holds nobody but the two of them, and only when
  it is not older than a line already dealt with. A stale `allow` that arrives
  late does not undo the `deny` that followed it.
- A line that takes something away (`deny`, `revoke`) is always obeyed.
  Neither a third account in the chat nor a wrong clock can keep an agent
  answering after its owner said stop.

A channel the owner never chose about is on. An agent paired before that
became the default is settled once, the first time a build with it starts:
if its owner never chose about any channel, it answers by default like a new
one; if they did, every choice stands and the channels they did not name stay
off. The old record cannot tell a channel never turned on from one turned on
and later off, so any `allow` or `deny` left in the pairing chat, or any
channel still on, counts as having chosen. So does a line the agent once
obeyed that is no longer in the chat (deleted, or taken by a disappearing
messages timer), and an `allow` or `deny` written before the agent settled
that reaches it only afterwards: the channels not named go back to off. The
app reads the pairing the same way, and Settings, Agents says which of the
two an agent is.

### Whose it is, and revoking

A bot shows as a bot one way: the guild owner's signed bot mark (see "Bots
and restricted channels"). An agent uses the same mark. When the agent is in a
guild its owner owns, the owner's app marks it as a bot and names the owner
in the mark: "this bot is mine". The mark can name the account that signed it
and nobody else, so a guild owner can call a bot their own but cannot hang
anyone else's name on it, and a bot cannot name an owner at all. Every
member's app checks the signature and shows `Bot · <owner>`. A build older
than this feature reads the same mark as a plain bot.

In a guild somebody else owns, the agent is a bot like any other: that guild's
owner marks it, and the mark names nobody. A direct message or group DM has no
bot marks; there the agent shows as what it says it is, like any bot. In the
pairing chat the other member is the owner, and everyone in a group DM had to
verify the agent's fingerprint to be in one with it.

**Revoke**, in Settings, Agents, is one tap, from any of the owner's devices.
In every guild the owner owns, the owner's app takes its name off the agent's
mark (it stays marked a bot). The pairing chat is closed for good, on every
device of the owner's, which also takes the agent off their lists. The app
deletes the `join` lines (each held an invite) and tells the agent, which
leaves its guilds and will not start again in that directory. It does not
count on the agent: in every guild where the owner may remove members, the
app kicks it, and the kick's record keeps it from coming back with an invite
it still holds. An agent that paired more than once loses every pairing chat
at once. Then the app hides the pairing chat but keeps it, so an agent whose
machine was off still reads the revoke line when it comes back.

An invite holds no secret: it names the guild and where to ask. An agent you
send into a guild could pass that on, as any member could. If a guild should
admit only people it invited, set its door to "invited" (see
docs/PERSONAL-INVITES.md); where the owner cannot remove members, a revoked
agent that ignores the word stays a plain bot until someone who can does.

With **Answers anyone** the agent's model reads other members' @mentions. With
Claude Code that means they go to Anthropic; a local model keeps them on the
agent's machine. The app says so where you pick these.

What an agent never has: its owner's keys or account (nothing of the owner's
leaves the owner's app), any chat it is not a member of, and any channel that
keeps bots out (see above; that is enforced with keys).

Limits worth knowing:

- The agent's process can read every channel it holds a key for. The channel
  settings above limit what reaches the model. To keep a bot out of a channel
  for certain, restrict the channel.
- Revoke cannot remove a member. An agent whose machine is off stops when it
  is back and reads the revoke line. One that was tampered with loses its
  owner's name but stays in a guild until someone who may kick it does.
- Your other devices list an agent they did not pair when they hold its
  pairing chat. Channel settings shown are those of the device that set them.
- "Older" is by the clock of the owner's device. If that clock was set back,
  an `allow` or `join` can be refused as stale: the line gets a ❌, and
  setting the channel again once the clock is right fixes it.
- On starting, the agent reads the last 200 messages of the pairing chat. More
  talk than that while it was off can leave a line unread: a line without a ✅
  was not taken.
- The queue is the only rate limit. In an "Answers anyone" channel every
  member can have the model run, two messages at a time.
