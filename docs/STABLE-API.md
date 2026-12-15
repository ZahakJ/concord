# The stable bridge API

Concord's front ends talk to its core through the bridge: one RPC endpoint,
one event stream and a few HTTP paths. Most of that surface changes whenever
the app needs it to. This page names the part that does not: the calls,
events and paths that a separate client built on Concord's core may rely on.

It exists for lite clients. A lite client embeds Concord's own core and draws
a thinner interface on top of it. It does not reimplement the protocol or the
encryption; a second implementation would be a second security core to keep
correct, and Concord does not support one.

## The promise

- Nothing in the stable set is removed or changed incompatibly without notice
  one release ahead, in that release's notes.
- A change may add optional fields to a request or a reply, add events, and
  add calls. Clients ignore fields and events they do not know.
- Renaming or removing a field of a request or a reply, or changing its type
  or meaning, is an incompatible change and gets the notice above.
- Everything not named here, including wire formats, storage, and every call
  and event outside this list, is internal and may change in any release.

## Stable

**Chats**: `Guilds`, `Messages`, `MessagesBefore`, `MessageVersions`,
`ReadState`, `UnreadCounts`, `MarkRead`, `SendMessage`, `EditMessage`,
`DeleteMessage`, `ToggleReaction`, `SendAttachment`, `FetchAttachment`,
`SendFile`, `FetchFile`, `FileReadTicket`, `PrepareAttachment`, `SendAlbum`,
`DiscardPreparedAttachment`.

Several attachments and one caption go as one message in two steps, since a
single request is capped at 48 MiB. `PrepareAttachment(item)` cleans and
seals one attachment without sending it and answers its id; `item` is
`{"kind":"image","dataUrl","w","h","spoiler","name","desc","original"}` or
`{"kind":"file","dataUrl","filename","mode","poster","w","h","durMs"}`, with
the fields and refusals of `SendAttachment` and `SendFile`.
`SendAlbum(channelID, parts, text, replyTo, dir, sendID)` then sends up to
thirty parts (what one message keeps: 64 blobs, two per part at most, four
left for the caption), in order, as one message with `text` under them, and answers its
id. A part is `{"prepared": id}` or a staged large file, `{"staged": id,
"mode"}`. A part that cannot go fails the whole album before anything is
sent; the error ends `(album part N)`. A prepared attachment not sent is let
go with `DiscardPreparedAttachment(id)`, or after six hours.

**People**: `Identity`, `Contacts`, `SetProfile`, `StartDM`,
`CreateGroupDM`, `RenameDM`, `NewDMInvite`, `JoinViaInvite`,
`MessageRequests`, `AcceptMessageRequest`, `DeclineMessageRequest`.

**Calls, presence only**: `JoinVoice`, `LeaveVoice`, `VoiceSeats`.

**Other**: `SetClientVisible`, `AppVersion`.

**Events**: `message`, `voice-presence`, `voice-seat`.

The live `message` event carries `mentionsMe` and `mentionReasons` when the
message addresses this account: `"user"`, `"role:<id>"` for each role it
holds that was pinged, `"everyone"`, `"here"`, judged against its roles as the
message arrived. Rows from `Messages` and the other lists do not carry them.

**HTTP**: `/rpc`, `/events`, `/launch`, `/files/read`. `/events` takes an
optional `?client=<id>` naming the page that holds the stream; the stream's
life is that client's life, and `SetClientVisible` reports for the same id.

A message row (`Messages`, `MessagesBefore`, the `message` event) may carry
`unprotected: true`: it arrived in the clear in a channel the guild's bot
rule seals, so every bot in the guild could read it (docs/BOT-ACCESS.md
§3.6). A client that does not know the field may ignore it.

The bot-access calls, `BotAccess`, `SetBotAccess` and `BotInviteCode`, and
the fields `ChannelAccess` gained with them (`sealed`, `botReaders`), are
not stable: they are internal like every call not named above, and may
change in any release.

## Provisional: call signalling

`RelaySignal`, `VoiceBeat`, `CallRelayFor`, `CallIceServers` and the
`voice-signal` event carry the call itself. They are security-sensitive and
still moving: the listen-in fix in 0.69.3 changed them. A lite client may use
them, but they are not frozen. A change to them is announced in the release
notes of the release that makes it, not one release ahead.

The intended replacement is a small high-level call API (start, answer, leave,
mute, with the core doing the signalling), which would join the stable set.
Its design is docs/CALL-API.md.

## Not stable: agents

`Agents`, `AgentJoin`, `SetAgentChannel` and the rest of the agent calls are
internal. `Agents` answers, per agent, `channels` (channel id to `off`,
`owner` or `anyone`) and `default`, what it does in a channel not named:
`anyone` (it answers like any member; every new pairing) or `off`
(an older pairing whose owner had chosen channels). A client showing an
agent's channels reads both. An agent adopted from an existing bot
(`concord agent pair --adopt`) is listed like any other: adoption changes
nothing on the owner's side. An agent's runtime may answer later through
a socket of the agent's own (docs/BOTS.md, "Answering later"); that is the
agent's, not the bridge's, and adds nothing here.

## Asking for more

A client that needs a call not listed here asks for it. It is added to this
page when its shape is settled, and from then on the promise above covers it.
