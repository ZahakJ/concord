# The call API

A design, not yet built. It replaces the provisional call signalling of
docs/STABLE-API.md with a small set of commands: start, answer, decline,
mute, end. A client that sends them gets a working call, with Concord's
retries and relay fallback, and writes no WebRTC negotiation of its own.

The clients this is for: Concord's own desktop, browser and Android
interfaces, the CLI, bots, and separate apps built on the core, on any
platform including iPhone.

## Ground rules

- The commands drive a core on the same device, and that core is a native
  build: the desktop binary, the Android library, or the same core built as
  an iOS framework with gomobile. There is no wasm core and no core served to
  a browser, and this API will never be offered by one.
- The core's surface is generic. No command, field or event exists for one
  client. Concord's own page uses exactly what a separate app uses.
- No central service is added. Signalling stays on the libp2p stream between
  the two cores; presence stays on the channel's voice topic.
- STUN and TURN come from the rendezvous the device already uses, plus the
  member relay. The core never lists a third party's STUN or TURN.
- The local HTTP surface is not widened: no new listener, no new allowed
  Origin, no change to the Host check, no token in a URL.
- The wire format between cores does not change in this work. A device on the
  new call layer and a device on today's page negotiate with each other.

## Why

Today the call lives in the page. `frontend/src/lib/voice.js` (1,779 lines)
holds the negotiation: who offers, the 0.95 s hold before a first offer, the
fresh media line after a rollback, the session nonce, the offer deadline and
its retries, ICE restarts, the late member relay. `lib/callflow.js` holds the
ring state machine. The core carries opaque blobs (`RelaySignal`) and
presence.

A client that is not that page must write all of it again. Two attempts
outside this tree have failed. One put a rate limiter in front of
negotiation, and it dropped offers and relay candidates: the call rang and
never carried sound. Nothing in the provisional API could have stopped it,
because the API hands a client the raw material and none of the rules.

The rules are the product. They were found one failed call at a time and each
has a test. They belong where every client gets them.

## Where the media stack lives

Three options were weighed.

**(a) The core runs the whole media stack (pion); clients only capture and
play.** One implementation, and it works for a bot. But pion is a transport:
it has ICE, DTLS, SRTP and RTP, and it has no codec, no echo canceller, no
adaptive playout buffer and no camera or screen pipeline. For voice the gap
can be closed: Opus in the core, and capture with the platform's own
voice-processing input. For video it cannot be closed at a sane cost. A
1080p30 screen share is 93 MB/s of raw frames to move between the client and
the core, and encoding it in Go means no hardware encoder; the alternative is
each client encoding with its platform codec and handing over encoded frames,
which is a second media engine written per platform. Camera and screen
sharing would regress on every interface that has them today.

**(b) The core owns signalling, ICE configuration, the state machine and the
retry policy; the platform's media engine carries the media behind a narrow
adapter.** No regression: video, hardware codecs, echo cancellation and
device handling stay where they work. But it does nothing for a client with
no media engine. A bot has none, the CLI has none, and the Linux desktop
window often has none (WebKitGTK is built without WebRTC on some
distributions; `lib/nocall.js`). On iPhone the engine a web view offers stops
capturing the microphone when the app goes to the background, and cannot
start an audio session there, which is where a ringing phone is.

**(c) Both, under one brain.** Chosen.

The core holds one call layer: signalling, ICE and relay configuration, the
call state machine, negotiation, retries, fallback. It is written once, in
Go. Under it sits an engine, and there are two:

- **The core engine**: pion, in the core. Audio only. The client hands the
  core microphone PCM and receives PCM to play. A client with no WebRTC at
  all gets calls this way. It is also the engine a bot uses.
- **The client engine**: the platform's own WebRTC (a browser or web view's
  `RTCPeerConnection`, or a native libwebrtc), driven by the core through an
  adapter of ten mechanical operations. It carries audio, camera and screen.
  The engine makes no decisions: it creates the description it is asked for,
  applies the one it is given, and reports what happened.

Both engines sit behind one Go interface, so the negotiation code cannot tell
them apart and a test that passes on one runs on the other.

What this costs, measured or estimated:

| | Core engine | Client engine |
|---|---|---|
| Binary size | Near zero. pion's WebRTC, ICE, DTLS, SRTP and SCTP packages are already linked into the desktop and mobile cores through libp2p (`go list -deps ./cmd/concord ./mobile`). Opus is the addition: about 0.4 MB for libopus. | None. |
| Audio between client and core | 48 kHz mono, 16-bit, 20 ms frames: 1,920 bytes fifty times a second, 96 kB/s each way. In-process on phones. | None; media never enters the core. |
| Delay added | One frame of buffering each way, 20 ms at most. Estimate; to be measured. | Each negotiation step crosses the local bridge: a few ms per step, about ten steps per connection. Not on the media path. |
| CPU | One Opus encode shared by every peer in the mesh (a browser encodes once per peer), one decode per peer. Estimate: 1 to 3 % of one phone core for a 1:1 call with libopus. To be measured. | As today. |
| Echo cancellation | The client's capture must be the platform's voice-processing input: the voice-processing audio unit on iPhone, the voice-communication source on Android, `getUserMedia` in a browser. Good on iPhone; uneven across Android devices. | The engine's own, as today. |
| Loss and jitter | Opus in-band FEC and concealment, and a playout buffer the core must provide. Expect it to do worse than a browser's under heavy loss until tuned. Gate in "What to measure". | The engine's own, as today. |
| Video | Not supported. | As today. |
| Page reload or client restart | The call continues: the core holds it. | The engine is gone; the core renegotiates, about as fast as today's rejoin, without leaving the room. |
| Background on iPhone | Works with a native audio session and the system call interface: the client is native capture and playout, and the core is a library in the same process. | A web view cannot. A native libwebrtc can. |

Which engine a call uses is the client's choice, per call, in the command.
Concord's page keeps the client engine, so nothing it does today changes.
Headless clients use the core engine. A phone app picks by what it needs:
the core engine is the short road to voice with correct background
behaviour; the client engine is the road to video.

One claim in docs/DESIGN.md changes with this. "Go never holds a media key"
stays true for client-engine calls. In a core-engine call the core is the
media endpoint and holds the DTLS keys of its own call, as it already holds
the account's message keys. No other party gains anything: relays still see
ciphertext only.

### Prior art, in short

The notes are kept outside the repository. What was adopted and what was not:

- Adopted: one core library owning the call state machine and signalling,
  with thin platform clients. Each end-to-end encrypted calling stack
  examined that works across many clients is built this way.
- Adopted: per-speaker PCM frames in and out as the programmable interface.
  This is the common shape of real-time agent kits and of bot voice
  libraries; 20 ms, 48 kHz frames are the usual unit.
- Adopted: events as full state snapshots with a small set of named
  connection states, including an explicit reconnecting state.
- Diverged: those stacks embed libwebrtc in the core. It brings the best
  audio processing and adds 5 to 10 MB per platform, a C++ toolchain and a
  per-platform build. Concord's core is Go, pion is already in it, and the
  platform engines are already on every device with a screen. So the core
  engine is pion for voice and the platform engine is kept for video.
- Diverged: frame-level media encryption (SFrame) is not adopted now. See
  Security.
- Diverged: where the comparable peer-to-peer stacks hand the client PCM and
  leave echo cancellation unsaid, clients shipped with echo. Here the
  requirement on capture is part of the contract (above, and in "Audio
  frames").

## The commands

All are bridge calls like any other (`/rpc`, or `DispatchJSON` in process).
`channelID` names a DM, a group DM or a guild's voice channel. A call in a DM
rings; a call in a guild's voice channel is a room, and starting one there is
joining it.

Every command returns when the core has accepted it, not when the call has
connected. What happens next arrives as `call` events.

| Command | Does |
|---|---|
| `CallStart(channelID, opts)` | Place a call, or join the one in progress. Answers `{callId}`. Idempotent: in that call already, it answers the same id. |
| `CallAnswer(channelID, opts)` | Answer an incoming call. Same options and answer as `CallStart`. |
| `CallDecline(channelID)` | Decline an incoming call. The caller is told; this account's other devices stop ringing. |
| `CallEnd(channelID)` | Leave. Cancels a ring, ends a 1:1, leaves a room. Valid in every state, and never an error. |
| `CallMute(channelID, muted)` | Stop or resume sending this device's microphone, and say so in presence. |
| `CallDeafen(channelID, deafened)` | Stop or resume receiving audio. Implies mute, as today. |
| `CallSetVideo(channelID, kind, on)` | `kind` is `camera` or `screen`. Client engine only. |
| `CallSetQuality(channelID, quality)` | `{audioBps, videoBps}`; either may be absent. Clamped to today's limits (audio 8 to 320 kbit/s). The core lowers video by itself on a capped path. |
| `CallTake(channelID)` | Move the call here from another device of this account. Today's `TakeCall`. |
| `Calls()` | The state of every call this core knows, as a list of `call` event payloads. A client calls it once on connecting. |

`opts`:

```
{
  "clientID": "...",          // the page or process that will hold the call
  "engine":   "core"|"client",
  "muted":    false,
  "hideIP":   false           // relay-only for this call; see Relay fallback
}
```

`clientID` is the one `/events?client=` already takes. One client of a core
holds a call at a time (the seat rule of `internal/bridge/voicelife.go`,
unchanged). A second client's `CallStart` on the same call is refused with
`held-elsewhere` unless it uses `CallTake`.

**Devices.** There is no device command. Capture and playout are on the
client's side of the line with both engines, so choosing a microphone, a
speaker or an audio route is the client's own business and involves the core
in nothing. This is deliberate: a device list is the part of a media API that
differs most per platform, and keeping it out is what keeps the surface
generic.

**Room controls** (lock, knock, admit, move, disconnect) stay `SignalCall`.
They are not negotiation and are not changed here.

## The events

### `call`

One event, sent on every change, carrying the whole state of one call. A
client renders the latest one and keeps nothing. `seq` rises with each; a
client drops an event older than the last it took.

```
{
  "channelId": "...",
  "callId":    "...",
  "seq":       41,
  "phase":     "active",
  "reason":    "",              // set when phase is "ended"
  "direction": "out"|"in",
  "since":     1765843200000,   // when this phase began, ms
  "connectedAt": 1765843190000, // when media first flowed; absent before
  "engine":    "core"|"client"|"",   // "" while this device is not in it
  "heldBy":    "clientID"|"",
  "muted":     false,
  "deafened":  false,
  "elsewhere": "peerID"|"",     // a device of this account that is in it
  "peers": [
    {
      "peer":        "12D3Koo...",
      "fingerprint": "...",       // the account, by this device's roster
      "state":       "connected",
      "path":        "direct"|"member-relay"|"rendezvous-relay"|"",
      "capped":      false,       // video held down on a shared circuit
      "muted":       false,
      "video":       ["camera","screen"],
      "bot":         false
    }
  ]
}
```

`phase`:

| Phase | Meaning |
|---|---|
| `incoming` | Ringing here. Becomes `connecting` on answer, or `ended`. |
| `ringing` | Our call is ringing there. |
| `unreachable` | Our call is placed and no device of theirs is online. It still times out as a ring, and they see a missed call. |
| `connecting` | In the room; no media to anyone yet. |
| `active` | Media flows with at least one peer, or we are in a room alone. |
| `reconnecting` | A 1:1 whose other side dropped or is reloading; held for the grace times below. |
| `interrupted` | This core restarted during the call. Nothing is captured or sent. See "Restart". |
| `ended` | Over. `reason` says why. Sent once; the call is then gone from `Calls()`. |

Peer `state`: `connecting`, `connected`, `reconnecting` (was connected, being
repaired), `failed` (not connected after the fast retries; the core keeps
trying slowly and the state returns to `connected` if it heals).

`reason` on `ended`: `ended` (somebody hung up), `declined`, `missed`,
`cancelled` (caller gave up), `elsewhere` (answered on another device of this
account), `moved` (taken by another device), `lost` (the other side vanished
past the grace time), `no-path` (never connected within the time allowed),
`removed` (kicked, banned, disconnected by a moderator, or no longer a
member), `replaced` (another client of this core took the seat),
`engine-lost` (the client engine went away and did not come back).

The timers are today's, moved from `lib/callflow.js` into the core unchanged:
ring 30 s, reload grace 10 s, lost 60 s, connect 60 s, alone in a DM call
5 min.

`voice-presence` and `voice-seat` stay as they are. They tell a client who is
in rooms it has not joined.

### `call-engine`

Only for a client that chose the client engine. See "The engine adapter".

## Errors

A refused command answers an error whose text begins with a code and a
colon, then a sentence for a person. The codes are part of the API; the
sentences are not.

| Code | When |
|---|---|
| `no-channel` | The core does not know the channel. |
| `not-member` | This account may not take part in that channel's calls. |
| `blocked` | A DM with an account this one has blocked, or the reverse. |
| `locked` | The room is locked. Knock with `SignalCall`. |
| `busy` | This device is in another call. End it first. |
| `held-elsewhere` | Another client of this core holds the call. |
| `no-call` | `CallAnswer` or `CallDecline` with nothing ringing. |
| `no-engine` | `engine: "client"` and no engine attached within 10 s; or `engine: "core"` in a build without it. |
| `unsupported` | Video with the core engine; a bot asking for the client engine. |
| `no-relay` | `hideIP` asked and no relay can be reached. The call is not placed. |
| `bad-args` | Anything malformed. |

Rules:

- A command that is already true succeeds. `CallMute(true)` while muted,
  `CallEnd` with no call, `CallStart` in the call already: no error.
- A failure after acceptance is never an RPC error. It is a `call` event:
  a peer in `failed`, or `ended` with a reason.
- A command never blocks on the network. The longest wait is `no-engine`.
- An unknown option is ignored. An unknown code, to a client, is a refusal.
- No error text carries an address, an SDP or a peer's device name.

## Relay fallback

The policy is the core's, the same for every client and both engines. A
client cannot turn any step off; `hideIP` is the only choice it has.

The paths, all gathered at once, used in this order of preference:

1. **Direct.** Host candidates, and reflexive ones from the rendezvous's own
   STUN responder when it runs one.
2. **The member relay** (`internal/mediarelay`): a desktop in the call
   carries it over the libp2p connection the cores already hold, direct or
   through the rendezvous circuit. It needs no UDP and no port beyond the one
   libp2p already has, so it is the path on a network that passes only TCP,
   or only 443.
3. **The rendezvous's TURN relay**, over TCP, when the rendezvous runs one.
   Its design, and one proposed change to this order, are in
   docs/CALL-RELAY.md.

Nothing else is ever listed. The public STUN switch in today's page
(`lib/callice.js`) has no equivalent here: the core does not know a third
party's address.

How a connection is driven:

- Offer and answer go out at once on whatever paths exist. The member relay
  is asked for in parallel and never waited for. If it arrives when no path
  has connected, ICE restarts to gather with it.
- An offer unanswered for 3 s is sent again; each wait is longer than the
  last. After four attempts (about 30 s) the peer's state is `failed` and
  the core retries every 20 s for as long as the call lasts.
- A connection `disconnected` for 2 s gets an ICE restart, from whichever
  side notices.
- A connected peer whose inbound packet count has not moved for 5 s gets an
  ICE restart, whatever the connection claims.
- A signal carrying a new session nonce from a peer already held means that
  peer restarted: its connection is replaced, never renegotiated.
- On a path that rides the rendezvous circuit, video is held to 300 kbit/s
  and a screen share to 540 lines at 15 fps, as today.
- With `hideIP`, or when a browser guest is in the call, the policy is
  relay-only: paths 2 and 3. If neither exists the call is refused with
  `no-relay`. It never falls back to a direct path.

**Inbound signals are bounded by keeping the newest, never by a rate.** Per
peer and session the core keeps the latest description and up to 64
candidates that belong to it. A newer description replaces an older one that
has not been applied; candidates of a replaced description are dropped with
it. Nothing of the current exchange is ever dropped to save work. A token
bucket in this position is the bug that broke a client's calls, and a test
holds the line (slice 2). What is bounded by rate is the cost a stranger can
impose: reaching a peer (`ReachPeer`), and signals from an account that fails
the membership check, which are dropped before parsing as today.

## Security

**Who is in the call.** Unchanged in substance, and now enforced in one
place. A signal arrives on a Noise-authenticated libp2p stream, so its sender
is a known peer ID. The core maps that device to an account by its own MLS
roster and checks, for every signal, that the account may take part in that
channel's calls now (`callMember`: a member, not banned, not removed, allowed
in the channel, not blocked). The channel a signal is about is read once, by
the strict reader in `signalShape`, and nothing downstream reads it again.
Today the page receives the verified channel beside the blob and must use it;
with negotiation in the core that hand-over disappears, and so does the class
of bug behind the 0.69.3 listen-in fix.

**The media keys are bound to those identities.** Each pair of devices runs
DTLS-SRTP. The DTLS certificate fingerprints travel in the descriptions, on
that authenticated stream, never through a relay. The core now reads every
description, so it adds two checks the page could not be trusted to make:

- A description must carry exactly one SHA-256 fingerprint, the same on every
  media line. Anything else is refused.
- The fingerprint is pinned for the life of a session nonce. A later
  description from the same peer and session with a different fingerprint is
  refused and logged. A new certificate needs a new session, which replaces
  the connection.

**SFrame: not now.** Frame-level encryption exists for calls that pass
through a forwarding unit which terminates the transport encryption. Concord
calls are a mesh: each DTLS-SRTP leg ends at a participant's device, and the
only middle parties, the TURN relay and the member relay, forward ciphertext
they hold no key for. That is already end to end. SFrame would add a second
cipher, key distribution, and an encoded-transform path that not every web
engine has, to defend against a party that is not there. When a forwarding
unit is built for large rooms, frames get keys from the room's MLS group
(an exporter per epoch); the `call` event and the commands need no change for
it, because keys never appear in them.

**The local surface.** Commands and events use `/rpc` and `/events` as they
are. The one addition is the audio stream of the core engine, below; it lives
on the existing local listener under the existing Host check, Origin list and
bearer token, with the token sent in the first frame and never in the URL.
In-process clients (the phone libraries) do not use HTTP for it at all.

**Bots.** A bot in a call receives each speaker's audio. So: a bot joins
through the same presence as anyone and cannot be in a room unseen; its entry
in `peers` carries `bot: true` from the guild's own bot mark, and Concord's
interfaces show it for the whole call. Whether a bot may join calls at all is
a permission (open question 3), and the operator must also allow it
(`--allow`).

**The call log** keeps its allowlist. Events from the Go call layer pass the
same filter as the page's did.

## Audio frames (core engine)

What the queued "bots in calls" interface needs is exactly this, so it is
specified once and a bot is just one more client of it.

Format: PCM, signed 16-bit little-endian, 48 kHz, mono, 20 ms per frame
(960 samples, 1,920 bytes). A frame has a 12-byte header:

```
byte 0      version (1)
byte 1      kind: 1 audio out (core to client), 2 audio in (client to core)
bytes 2-3   speaker index, for audio out; 0 for audio in
bytes 4-11  capture or playout time, microseconds, monotonic
```

- **Out** is per speaker, unmixed. The speaker index is a small number the
  core assigns per call; a `speakers` line maps it to peer and fingerprint
  whenever the set changes. A client that only plays sound sums the frames
  of one 20 ms slot, or asks for `mix: true` and gets one stream. A bot
  wants them apart.
- **In** is one stream: this device's microphone, or whatever a bot says.
  The core sends silence when frames stop, and nothing when muted.
- Frames are dropped, never queued, when either side falls behind by more
  than 200 ms.

The requirement on a client that captures from a real microphone: capture
through the platform's echo-cancelling input, with the call's playout as its
reference. The core cancels nothing. A client that cannot do this must say so
to its user and use a headset.

Three carriers, one framing:

- **In process** (`mobile`): `CallAudioOpen(callId, sink)`, and
  `CallAudioWrite(callId, frame)`. `[]byte` both ways, which gomobile
  supports.
- **Local stream**: `GET /call/audio` upgraded to a WebSocket of binary
  frames, on the existing listener and under its existing guards. First
  message: `{"token", "callId", "clientID", "mix"}`.
- **Bots**: `{"cmd":"call-join","channel"}` answers a Unix socket path in the
  bot's own directory, mode 0600, carrying the same frames; `call-leave` ends
  it. The `call` event arrives on the bot's ordinary output. The CLI uses the
  same path with a pair of pipes, so `concord call <channel>` composes with
  whatever records and plays sound on the machine.

## The engine adapter (client engine)

A client that chose `engine: "client"` attaches an engine:
`CallEngineAttach(clientID, caps)`, where `caps` says what it can do (`video`,
`screen`). From then on the core sends it operations as `call-engine` events
and it answers each with `CallEngineDone(clientID, opId, result)`. It reports
what its connections do with `CallEngineReport(clientID, report)`.

Operations, each naming a `peer` and carrying an `opId`:

| Operation | The engine does |
|---|---|
| `open {ice, policy}` | Create a peer connection with exactly these ICE entries and this transport policy; add the local tracks. |
| `add-ice {entry}` | Add one ICE entry (the member relay, when it arrives). |
| `offer {iceRestart}` | Create an offer; return its SDP. Do not apply it. |
| `answer` | Create an answer; return its SDP. Do not apply it. |
| `set-local {type, sdp}` | Apply this local description (the core has tuned it). `type` may be `rollback`. |
| `set-remote {type, sdp}` | Apply this remote description. |
| `candidate {candidate}` | Add a remote candidate. |
| `tracks {camera, screen}` | Add or remove senders to match. |
| `limits {audioBps, videoBps, maxHeight, maxFps}` | Set sender parameters. |
| `close` | Close the connection. |

Reports: `candidate` (a local one), `state` (signalling, ICE and connection
state), `counters` once a second per peer (packets in and out, the selected
pair's type), `need-negotiation`, `track` (a remote track's kind arriving or
leaving).

The rules that make this safe to hand to anyone:

- The engine never signals. It has no path to a peer; only the core does.
- The engine never decides. Order, timing, glare, rollback, retries, restarts
  and SDP tuning (`lib/sdp.js` today) are the core's.
- Every operation has a deadline (5 s). A late or failed one is the core's to
  handle; an engine that misses three in a row is detached and the call ends
  `engine-lost` unless one re-attaches within 10 s.
- Attaching again (a page reload) starts a new session nonce. The core opens
  every connection afresh; the device never leaves the room, so nobody rings.

Concord's page will contain the reference engine: about 200 lines over
`RTCPeerConnection`, with no Concord rules in it. A separate client may copy
it or write the same ten operations over a native libwebrtc.

## Restart

- **The client restarts, core engine.** The call continues. The client
  reconnects the audio stream; the gap is its own.
- **The client restarts, client engine.** The core holds the room and the
  call state, and renegotiates when an engine attaches. If none does within
  10 s the call ends `engine-lost` and this device leaves the room.
- **The core restarts.** The call state is gone and peers see this device's
  heartbeat stop; a 1:1 holds for 60 s on their side. The core writes one
  small record when a call becomes active and clears it when it ends
  (channel, call id, time; no peer and no address). On start, a record
  younger than 60 s is reported as phase `interrupted`. The core does not
  rejoin by itself: nothing opens a microphone without a command. The client
  sends `CallStart` to resume, which joins without ringing since the room
  still exists, or `CallEnd` to discard it. After 60 s the record becomes
  `ended: lost`.

## Moving the current interfaces

The rule: one flag, one platform at a time, the old path kept until the new
one has soaked, and the wire unchanged so mixed versions always interoperate.

What moves into the core (Go): the negotiation half of `lib/voice.js`
(`handleSignal`, `addPeer`'s negotiation, `_tick`, `_yield`, `_renegotiate`,
`_freshMicLine`, the relay attach), `lib/sdp.js`, `lib/callice.js` minus the
public STUN entry, and `lib/callflow.js`'s state machine with its timers.
`callflow.test.mjs` and the other pure tests become shared vectors: the same
event sequences must give the same states in Go.

What stays in the page: capture, the mic chain (gain, gate, noise reduction,
push to talk), playout and per-peer volume, speaking levels, device and route
handling, camera and screen capture, tiles, sounds, and `VoicePanel.svelte`.
`voice.js` shrinks to the reference engine plus that.

Per interface:

- **Desktop window and browser build.** Same page, client engine. Behind
  `callLayer: core` in settings, default off, then on for the beta channel,
  then on for everyone, then the old code is deleted. The whole e2e voice
  suite (`scripts/e2e/specs/voice-*`) must pass under both values of the flag
  for as long as both exist, and mixed (one side each).
- **Linux desktop where the window has no WebRTC.** Today: no calls, and a
  sentence telling the user to use the browser build. With the core engine it
  could have voice, if the window can capture and play audio. That is not
  known yet; slice 7 finds out before anything is promised.
- **Android.** Same page in the web view, client engine, same flag. The
  native parts (`CallAudioPlugin`, `ConcordCallService`, `IncomingCallActivity`,
  `NativeRing`) keep their jobs. `RingTracker` and `CoreCalls`, which work out
  ringing from presence in Java, read the `call` event instead, natively
  through the event sink: one definition of "ringing" on the device instead
  of two.
- **iPhone.** A native core, built as a gomobile framework from the same
  `mobile` package as Android's. A client there uses the core engine with a
  native voice-processing audio unit and the system call interface, or a
  native libwebrtc as a client engine. A web view's engine is not
  recommended there, for the background reason above.
- **Bots and the CLI.** New: core engine. `JoinVoice` and the other calls
  refused to bots today stay refused; a bot gets `call-join` and the commands
  of this page, and docs/BOTS-PARITY.md gains the rows.
- **Browser guests** have no core: the guest page is served by the
  rendezvous and negotiates for itself. It stays as it is. It is a peer on
  the old wire rules, which the core call layer must keep speaking.

When the flag is gone, `RelaySignal`, `VoiceBeat`, `CallRelayFor`,
`CallIceServers` and the `voice-signal` event leave the bridge, with the
notice docs/STABLE-API.md promises, and the commands and the `call` event of
this page join the stable set. The adapter and the audio frames stay
provisional for one more release cycle.

## Slices

Each is a mergeable unit with its own tests. Security review once per slice
on 2, 3 and 5.

**1. The state machine in Go.** Port `callflow.js` to `internal/call`: pure,
no network. `Calls()`, the `call` event, `CallDecline`. The page still drives
everything; the core computes the same state beside it and a debug assertion
compares them in e2e.
Tests: the JS test vectors replayed in Go; `voice-dm-call-lifecycle` and the
`voice-matrix-*` specs with the comparison on.

**2. Negotiation in Go, core engine, audio.** The engine interface;
negotiation, watchdog, relay policy, signal bounding, fingerprint checks;
pion engine with Opus; audio frames over the in-process and local-stream
carriers; `CallStart`, `CallAnswer`, `CallEnd`, `CallMute`, `CallDeafen`.
Tests, all Go, two or three cores in one process or in network namespaces:
- connects direct; connects against today's page (interop, through the
  existing harness), both as offerer and as answerer, and under glare;
- UDP blocked (the namespace of `scripts/e2e/udp-blocked.sh`): connects
  through the member relay;
- 443 only: every outbound port dropped but TCP 443; signalling reaches the
  peer through the rendezvous's 443 door and media rides the member relay
  over it;
- offer storm: a peer sends 1,000 offers and 10,000 candidates in ten
  seconds; the call still connects, memory stays bounded, and the newest
  offer is the one answered;
- the limiter regression: a first offer followed at once by 40 candidates,
  relay ones last; none is dropped;
- signals lost: 30 % of signals dropped at random; connects within 30 s;
- peer restart mid-call: a new session nonce replaces the connection, audio
  returns within 5 s;
- path change mid-call (the direct path is cut): ICE restart moves to the
  relay, audio returns within 5 s;
- a removed member's signals are refused; a changed fingerprint within a
  session is refused; a description with two fingerprints is refused;
- the membership and channel-reader tests of `voice_test.go` unchanged.

**3. Bots and the CLI.** `call-join`, `call-leave`, the socket carrier,
per-speaker output, `bot: true` in peers, the `--allow` gate, the parity
table. `concord call`.
Tests: a bot joins a room with two cores, receives two separate speaker
streams with the right identities, and what it sends is heard; a bot without
the allowance is refused; a bot is listed in every other member's `call`
event from the moment it joins.

**4. The adapter and the reference engine.** `CallEngineAttach`, the ten
operations, `CallSetVideo`, `CallSetQuality`; the page behind the flag.
Tests: the full e2e voice suite with the flag on, off, and mixed;
`voice-udp-blocked`, `voice-member-relay`, `voice-glare`, `voice-firstoffer`,
`voice-rejoin-*` and `voice-ttfa` are the ones that must not move; a reload
mid-call does not ring anybody and audio returns; an engine that stops
answering ends the call `engine-lost` and leaves no seat held.

**5. Restart and seats.** The `interrupted` record; `held-elsewhere` and
`CallTake` across clients of one core and across devices.
Tests: kill the core mid-call and start it: `interrupted`, then resume
without a ring; `voice-two-windows`, `voice-pages-one-core`,
`voice-own-devices`, `voice-hung-core` with the flag on.

**6. Android.** The flag on the phone; native ring from the `call` event.
Tests: the phone call specs with the flag on; on the emulator, an incoming
call with the web view destroyed rings, is answered, and carries audio; a
network change from wifi to mobile data mid-call recovers.

**7. Flip, soak, delete.** Default on per channel. Then remove the old path
and the provisional calls, and move this page's commands into the stable
set. In the same slice, the Linux no-WebRTC window: try voice through the
core engine and write down what was found.

## What to measure

All from the local call log, on our own devices and in the test harness.
Nothing is reported from anyone's device.

- **Time to first audio** from answer: p50 and p95, per path. Must not be
  worse than today (`voice-ttfa`).
- **Connect rate**: calls reaching `active` over calls answered, per network
  class (open, UDP blocked, 443 only, phone on mobile data).
- **Path share**: direct, member relay, rendezvous relay.
- **Repair**: offers resent, ICE restarts and connection replacements per
  call hour; seconds of silence per repair.
- **Signals**: received, coalesced, dropped by the membership check. Dropped
  from a current exchange must be zero, always.
- **Core engine audio**, against the page on the same netem table as
  docs/DESIGN.md §9.3 (none; 80 ms and 1 %; 80 ms and 5 %): mouth-to-ear
  delay, playout buffer, concealed samples. The gate for offering the core
  engine to people rather than bots: within 40 ms of delay and within one
  point of concealment of the page at 1 % loss.
- **Cost on a phone**: CPU per call and battery per call hour, each engine,
  1:1 and four people.
- **Size**: binary growth per platform from slice 2.
- **Recovery**: client restart to audio; core restart to `interrupted`
  reported; network change to audio.

## Open questions

1. **Opus in the core.** libopus through cgo is the known quantity; the
   desktop and phone builds already use cgo. A pure-Go encoder would keep the
   headless build free of it but none has a track record. Proposed: libopus,
   vendored and static, and revisit only if the headless build must be
   cgo-free.
2. **The public STUN switch.** This design has no third-party STUN at all.
   Someone who turned "No third-party call servers" off, on a rendezvous
   without its own STUN responder, loses the direct path that switch bought
   and falls to the relays. Proposed: accept that and remove the switch with
   the old code.
3. **Bots in calls: who allows it.** A new guild permission, or the existing
   bot access record of docs/BOT-ACCESS.md, or simply any bot that can see
   the channel. Proposed: a line in the bot access record, off by default.
4. **Which engine Concord's own iPhone client uses**, when there is one:
   voice first on the core engine, or a native libwebrtc from the start.
5. **Order.** Slices 2 and 3 give the CLI, bots and separate apps working
   calls before Concord's own page moves (slice 4). For that time the
   negotiation rules exist twice, in JS and in Go, held together by the
   interop tests. The other order moves the page first and makes everyone
   else wait. Proposed: as written.
