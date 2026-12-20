// voice.js: a browser-side WebRTC audio mesh for one voice channel.
//
// Each participant opens an RTCPeerConnection to every other participant;
// audio flows P2P over DTLS-SRTP. Go relays the SDP/ICE signaling
// (api.relaySignal) and tells us who is present (voice-presence events, fed in
// via handlePresence). When two webviews cannot reach each other directly, a
// desktop core in the call may forward their media as a TURN relay
// (relayFor, internal/mediarelay): SRTP ciphertext only. Go never holds a
// media key.
//
// Glare (both sides offering at once) is resolved with the standard "perfect
// negotiation" pattern, with the politeness role decided deterministically by
// comparing peer IDs so the two sides always disagree.

import { micStream, cameraStream, applySink } from "./devices.js";
import { tuneOpus } from "./sdp.js";
import { signalIsFor } from "./callflow.js";
import { loadDenoiser, makeDenoiseNode, nrValue } from "./denoise.js";
import { noteAudioRouteChange } from "./sounds.js";
import { follower, follow, intensity, setLevels } from "./speaklevel.js";
import { candidateFields, errToken, selectedPair } from "./calllog.js";


// How long the mic stays open after a push-to-talk key comes up.
const TALK_TAIL_MS = 150;

// ---- the negotiation watchdog -------------------------------------------
//
// Signaling is fire-and-forget: send() hands a blob to the Go node, which
// gossips it at a peer, and nothing anywhere waits for it to arrive. A blob
// that goes missing — a libp2p stream that wasn't up yet, a collision the
// impolite side dropped by design — used to end the call before it started,
// silently: both RTCPeerConnections sit at have-local-offer / "new" for as long
// as the tab is open, while the roster, the tiles and the mute badges (which
// ride the app's own presence, not WebRTC) render a perfect call nobody can
// hear. The watchdog is the piece that was missing: an offer is a request with
// a deadline, and a request with a deadline gets retried.

// A local offer unanswered for this long is presumed lost. Long enough that a
// slow-but-alive answer isn't stepped on; short enough that a person doesn't
// finish saying hello into a dead call.
const OFFER_TIMEOUT_MS = 3000;
// How long an offer known to have reached the far node waits for its answer
// before it is made again (_sendOffer, _tick).
const DELIVERED_OFFER_TIMEOUT_MS = 10000;
// How long a connection may sit "disconnected" before we restart ICE. A blip
// heals inside it; a path that is gone (wifi to cellular) does not, and every
// second past this is silence. Our side restarts whichever role it holds: a
// peer that never offers (Pocket) cannot do it for us.
const DISCONNECT_GRACE_MS = 2000;
// How long the polite side holds its first offer to a peer, waiting for the
// impolite side's. Rolling back a first offer breaks the transceiver for good
// in WebKit and Chromium alike (WebKit bug 329796: the remote track never
// unmutes, and in Safari that is silence), so the two sides must not both
// open with an offer. If theirs has not come by then, ours goes.
const INITIAL_HOLD_MS = 950;
// How long the checks of a completed first exchange run before a member relay
// that arrived meanwhile restarts ICE to gather with it (_relayArrived).
const RELAY_RESTART_GRACE_MS = 2000;
// How much "Copy call diagnostics" keeps per connection, in memory only.
const DIAG_SDPS = 10;
const DIAG_EVENTS = 60;
// Re-offers before the tile stops promising and admits it isn't working. Each
// attempt waits longer than the last (see _tick), so this is ~30s of trying.
const MAX_NEGOTIATION_ATTEMPTS = 4;
// After that it keeps trying, but at a walking pace. Saying "couldn't connect"
// is the honest label; giving up entirely is not the honest behaviour, because
// the commonest cause is a network that comes back — and when it does, a call
// that heals itself beats one waiting for a click from someone who has already
// walked away.
const RETRY_FLOOR_MS = 20000;
// A connected peer whose inbound packet counter hasn't moved for this long is
// not audible, whatever the connection says. Opus DTX is off (see sdp.js), so
// packets keep arriving through silence — a flat counter really does mean
// nothing is coming through.
const MEDIA_SILENCE_MS = 5000;
// How often the watchdog looks at every peer.
const WATCHDOG_MS = 1000;
// The rendezvous relay's credentials must begin an allocation within five
// minutes of being minted (cmd/rendezvous/turn.go, turnBeginWithin). A call
// outlives that: someone joins a channel where another has sat for an hour,
// or a connection is restarted late in a call, and either gathers with the
// servers the call started with. So while a call is up its servers are asked
// for again every ICE_REFRESH_MS, and a restart that finds them older than
// ICE_STALE_MS asks first, waiting at most ICE_REFRESH_WAIT_MS.
//
// Each connection also gathers with a credential of its own. The relay lets
// one credential with no room hold two allocations (turnUnscopedAllocs), and
// a web engine takes one per local network, so a second connection gathering
// with the first one's credential found it spent: no relayed candidate, and
// in a meeting, where the host's every connection is relay-only, a guest or
// member stuck on "connecting" until a refresh happened to hand out a new one.
// So the mesh keeps one unused set in hand (this.iceServers while _iceUsed is
// false): a new connection takes it and another is asked for at once, and an
// ICE restart takes a fresh one too.
const ICE_REFRESH_MS = 3 * 60 * 1000;
const ICE_STALE_MS = 4 * 60 * 1000;
const ICE_REFRESH_WAIT_MS = 2000;

// ---- the member relay -----------------------------------------------------
//
// A new connection does not wait for its member relay (relayFor): it offers
// and answers at once on whatever path there is, and when the relay arrives
// it is added and, if no path has come up by then, ICE is restarted to
// gather with it (_relayArrived). Waiting for it first cost every call up to
// four seconds, including the ones that connect directly in a fraction of one.
// The video ceiling while media goes through a member relay whose own path is
// a circuit through the rendezvous: voice comes first there, and the
// rendezvous is somebody's small shared machine.
const CIRCUIT_VIDEO_BPS = 300000;
// A screen share's encoder: up to 1080p at 30 fps and 2.5 Mbit/s, trading
// size for smoothness under pressure ("balanced"), since a 1080p screen held
// at full size by a starved encoder plays at a few frames a second. On a
// capped circuit it goes out at most 540 lines high at 15 fps, frame rate
// before resolution, so 300 kbit/s still moves. See DESIGN, "Screen shares".
const SHARE_VIDEO_BPS = 2_500_000;
const SHARE_FPS = 30;
const SHARE_CAPPED_FPS = 15;
const SHARE_CAPPED_HEIGHT = 540;

// How loud each speaker is, and who counts as speaking, come from one
// envelope follower per meter (lib/speaklevel.js), sampled here at a steady
// cadence and drawn there on animation frames.
const SAMPLE_MS = 50;

// hasTurn says whether a list of ICE servers carries a relay credential.
const hasTurn = (servers) =>
  (servers || []).some((s) => [].concat(s?.urls || []).some((u) => String(u).startsWith("turn:")));

// The ICE username fragment of a description: what an ICE restart changes.
function iceUfrag(sdp) {
  return /a=ice-ufrag:(\S+)/.exec(sdp || "")?.[1] || "";
}

// An offer number as it may come off the wire: a small positive integer or
// nothing.
function offerTag(v) {
  return Number.isSafeInteger(v) && v > 0 ? v : 0;
}

export class VoiceMesh {
  // selfPeerId: our libp2p peer id; channelId: the voice room; relay(to, json)
  // sends a signaling blob; onRoster(peerIds[]) reports participant changes.
  constructor({
    selfPeerId,
    channelId,
    relay,
    onRoster,
    onSpeaking,
    onVideo,
    onVideoState,
    onWatcher,
    onPeerStatus,
    onLimited,
    iceServers,
    refreshIce = null,
    forceRelay = false,
    relayFor = null,
    callLog = null,
    devices = {},
    audio = {},
  }) {
    this.selfPeerId = selfPeerId;
    this.channelId = channelId;
    this.relay = relay;
    // Exactly the servers the caller chose (lib/callice.js decides whether a
    // public STUN server is among them). Nothing is added here.
    this.iceServers = iceServers || [];
    // refreshIce() → a fresh list of the same servers, or null: what keeps
    // the relay's credentials young for a long call (ICE_REFRESH_MS). The
    // caller applies the same choice of servers it made at the start.
    this.refreshIce = refreshIce;
    this._iceAt = Date.now();
    this._iceAsking = null;
    // Whether this.iceServers' relay credential has been given to a
    // connection already (see ICE_REFRESH_MS).
    this._iceUsed = false;
    // forceRelay = never emit our real address: only relayed candidates, so a
    // call peer (e.g. a stranger on a meeting link) can't learn our IP. Requires
    // a TURN relay to be reachable, or the call can't connect.
    this.iceTransportPolicy = forceRelay ? "relay" : "all";
    // relayFor(peerId) → { iceServer, circuit } | null: one more ICE server for
    // that one connection, a member's own relay (api.callRelayFor). Both ends
    // pick the same relay; its candidate has the lowest priority, so it is
    // used only when nothing direct connects.
    this.relayFor = relayFor;
    // callLog(kind, fields): the local call log (lib/calllog.js), never an
    // address or an SDP.
    this.callLog = callLog || (() => {});
    this.onRoster = onRoster || (() => {});
    this.onSpeaking = onSpeaking || (() => {});
    // onVideo(key, stream|null, meta): a remote video source appeared/vanished.
    //   key = `${peerId}:${streamId}`; meta = { peerId, kind }.
    // onVideoState(kind, on): our own camera/screen toggled.
    this.onVideo = onVideo || (() => {});
    this.onVideoState = onVideoState || (() => {});
    // onWatcher(peerId): someone began watching the screen we're sharing.
    this.onWatcher = onWatcher || (() => {});
    // onPeerStatus(peerId, { state, media }): how this connection is actually
    // doing — "connecting" | "connected" | "reconnecting" | "failed", and
    // whether audio is arriving. Fires only when the answer changes. Nothing in
    // the call UI knew any of this before; see the watchdog constants above.
    this.onPeerStatus = onPeerStatus || (() => {});
    // onLimited(bool): whether any connection's sending is held back by our
    // bandwidth or CPU, from the stats poll. Peeks shed load on it
    // (lib/peekdoor.js): people in the call come first.
    this.onLimited = onLimited || (() => {});
    this.peers = new Map(); // peerId -> { pc, makingOffer, ignoreOffer, audioEl, videoKeys }
    // Peers kept silent because another device of the same person is the one
    // the room hears (setHidden; lib/callflow.js oneDevicePerPerson).
    this.hidden = new Set();
    this.localStream = null;
    // Why there is no microphone, when there isn't one: a getUserMedia error
    // NAME ("NotAllowedError", "NotFoundError", "NotReadableError") or "" when
    // the mic is fine. The UI turns it into a sentence; the mesh only has to
    // remember which failure it was.
    this.micError = "";
    this.onMicState = null;
    this.muted = false;
    // Deafen: silence ALL incoming audio (and imply self-mute). volumes holds a
    // per-peer 0..1 gain so you can turn any one participant down/off locally,
    // independent of deafen. Both are client-side only — nothing leaves this node.
    this.deafened = false;
    this.volumes = new Map(); // peerId -> 0..1 (absent = 1)
    this.audioCtx = null;
    this.analysers = new Map(); // key ("self"|peerId) -> { src, analyser, data }
    this._monitor = null;
    this._lastSpeaking = "";
    // Local video sources: independent "screen" and "camera", each a stream +
    // per-peer senders so either can be added/removed without touching the
    // other. A screen share can carry system audio, so it's senders per peer
    // (plural): the video track and, when the OS/browser allows it, its sound.
    this.videoSources = { screen: null, camera: null }; // kind -> { stream, senders: Map<peerId, sender[]> }
    // Remote stream-id -> kind ("screen"|"camera"), learned from a signaling note.
    this.remoteKinds = new Map();
    this._pendingVideo = new Map(); // streamId -> re-emit fn (kind arrived late)
    // Chosen hardware ({ mic, speaker, camera } deviceIds; "" = OS default).
    // Held here rather than read from app state so this file stays a plain
    // WebRTC module; the app hands them in and calls the setters below when
    // the user picks something else mid-call.
    this.devices = {
      mic: devices.mic || "",
      speaker: devices.speaker || "",
      camera: devices.camera || "",
      // Optional audio input used as a screen share's sound when the platform
      // won't give us one (see startVideo).
      shareAudio: devices.shareAudio || "",
    };
    // Which way the camera points, on hardware that has a choice ("" = whatever
    // the OS hands us, which is the front one). Held here rather than in devices
    // because flipping is a mid-call action, not a stored preference.
    this.facing = "";
    // Audio knobs. The three processing flags are capture-time getUserMedia
    // constraints (changing one reopens the mic); gain/gate are ours, done in a
    // small WebAudio chain; output is master playback level.
    this.audio = {
      echoCancel: audio.echoCancel !== false,
      noiseSuppress: audio.noiseSuppress !== false,
      autoGain: audio.autoGain !== false,
      gain: audio.gain ?? 1, // mic boost/trim; 1 = the capture as it comes
      gate: audio.gate ?? 0, // 0 = off, else the RMS level that opens the mic
      nr: audio.nr || "", // spectral noise reduction level id ("" = off)
      output: audio.output ?? 1,
      bitrate: audio.bitrate ?? 64000, // what we ask peers for AND send, bits/s
    };
    // A nonce for THIS mesh instance. It rides every signaling message so the
    // far side can tell "the same peer, still talking" from "the same peer,
    // restarted" — a page refresh or relaunch keeps the libp2p peer id, so
    // without it a reconnection is indistinguishable from a heartbeat.
    this.sessionId = `${Date.now().toString(36)}${Math.random().toString(36).slice(2, 8)}`;
    this.sendStream = null; // processed mic, when a chain is in play
    this._chain = null; // { src, gain, gate }
    this._gateOpenUntil = 0;
    // Push-to-talk: the mic is shut unless `talking` is held. It supersedes the
    // noise gate rather than stacking with it — see setPushToTalk.
    this.pushToTalk = !!audio.pushToTalk;
    this.talking = false;
    this._talkTail = null;
    this._onVisibility = null; // see _watchBackground
    this._watchdog = null; // the negotiation watchdog's ticker
    this._statTurn = 0; // getStats runs on every other tick
  }

  // start() brings the call up. A microphone is WANTED, not required: people
  // join calls to listen all the time, and a denied permission, a device in use
  // by something else, or a Linux box with no capture pipeline are all reasons
  // to be in the room without a voice — not reasons to be kept out of it.
  // Everything downstream of here is already null-tolerant (_micTrack returns
  // null, addTrack is skipped, _applyMicLive optional-chains), so the whole of
  // "listen-only" is: don't throw, and remember why.
  async start() {
    await this.openMic();
    this._startMonitor();
    this._startWatchdog();
    this._watchBackground();
  }

  // openMic captures, or records why it couldn't. Used by start() and by the
  // "try again" the UI offers when the first attempt failed; calling it a
  // second time while a call is up hands the new track to every peer, so the
  // retry is a real recovery rather than a re-ask that needs a rejoin.
  async openMic() {
    let stream = null;
    try {
      stream = await micStream(this.devices.mic, this.audio);
    } catch (err) {
      // The NAME is the whole story and it was being thrown away: denied, no
      // device and device-busy are three different problems with three
      // different answers, and all three used to print "Microphone access
      // denied". Keep it for the surface that has to explain itself.
      this.micError = err?.name || "NotAllowedError";
      this.onMicState?.(this.micError);
      return false;
    }
    this.micError = "";
    const had = !!this.localStream;
    if (had) this._teardownChain();
    const old = this.localStream;
    this.localStream = stream;
    // Opening the mic for a call is the moment Android moves the system audio
    // route to the communication path. The chime context predates that flip —
    // tell sounds.js so the join chime (and anything after) plays on a context
    // built for the route we're actually on.
    noteAudioRouteChange();
    if (this.audio.nr) await loadDenoiser(this._ac());
    this._buildChain();
    // Join shut, not open, when the mic is on a key — and let the same call
    // park the gate, so there's one place that knows how those two interact.
    if (this.pushToTalk) this.setPushToTalk(true);
    this._hintTracks();
    // Metered on the RAW capture, not the processed send: the gate below reads
    // this level to decide when to open, and a meter behind a closed gate could
    // never reopen it.
    this._addAnalyser("self", this.localStream);
    old?.getTracks().forEach((t) => t.stop());
    // A retry arriving into a live call has peers to tell. replaceTrack only
    // works where a sender already exists, which it does not when we joined
    // with no track at all — so offer a renegotiation for those.
    if (had) await this._sendMicTrack();
    else await this._addMicToPeers();
    this.onMicState?.("");
    return true;
  }

  // _addMicToPeers gives a track to connections that were built without one.
  // A listen-only join negotiates with no audio m-line of its own, so there is
  // no sender to replace into; adding one changes the SDP, which is what the
  // renegotiation is for.
  async _addMicToPeers() {
    const track = this._micTrack();
    if (!track) return;
    track.enabled = this._micLive();
    for (const [, peer] of this.peers) {
      try {
        const sender = peer.pc.getSenders().find((s) => s.track?.kind === "audio");
        // addTrack fires onnegotiationneeded, which is where every other offer
        // in this file comes from — no second offer path to keep in step.
        if (sender) await sender.replaceTrack(track);
        else peer.pc.addTrack(track, this.sendStream || this.localStream);
      } catch (err) {
        console.warn("mic add", err);
      }
    }
    this._hintTracks();
  }

  // _watchBackground keeps the mic alive across a trip to the home screen.
  //
  // Two separate ways a backgrounded call goes silently one-way: the gate
  // monitor is a timer, and background timers are throttled to roughly once a
  // minute — so _applyGate, the only thing that ever REOPENS the gate, stops
  // running; and the AudioContext carrying the processed send gets suspended on
  // audio-focus loss. Both fail closed, both look identical to the user (peers
  // hear nothing, the mic button says unmuted), and neither recovers on its own.
  _watchBackground() {
    if (typeof document === "undefined" || this._onVisibility) return;
    this._onVisibility = () => {
      if (document.hidden) {
        // Park the gate open for the duration. Room noise while you check a map
        // is a far smaller failure than being cut off mid-call — and you are
        // almost always NOT talking at the moment you background the app, which
        // is exactly when the gate would latch shut.
        this._gateOpenUntil = 0;
        if (this._chain && this.audio.gate) {
          this._chain.gate.gain.setTargetAtTime(1, this._ac().currentTime, 0.05);
        }
        return;
      }
      this._ac(); // resumes a context the OS suspended while we were away
    };
    document.addEventListener("visibilitychange", this._onVisibility);
  }

  // ---- microphone: device, processing, boost, gate ----

  // _buildChain routes the raw capture through boost + gate before it goes out.
  // It's only built when a knob is off-default: at 100% with the gate off,
  // peers get the capture track itself, exactly as they did before any of this
  // existed. Best effort — a webview without MediaStreamAudioDestinationNode
  // simply keeps sending the raw track.
  _needsChain() {
    return this.audio.gain !== 1 || !!this.audio.gate || !!this.audio.nr;
  }

  _buildChain() {
    this._teardownChain();
    if (!this.localStream || !this._needsChain()) return;
    try {
      const ctx = this._ac();
      const src = ctx.createMediaStreamSource(this.localStream);
      // Order matters. The high-pass goes first so rumble never reaches the
      // noise estimator (it would otherwise dominate the low bins), denoise
      // next so the gate is deciding about a signal that's already clean, and
      // boost last so it lifts your voice rather than the noise under it.
      const hp = ctx.createBiquadFilter();
      hp.type = "highpass";
      hp.frequency.value = 85; // below the lowest speech fundamental
      hp.Q.value = 0.7;
      const nr = this.audio.nr ? makeDenoiseNode(ctx, nrValue(this.audio.nr)) : null;
      const gain = ctx.createGain();
      gain.gain.value = this.audio.gain;
      const gate = ctx.createGain();
      gate.gain.value = this.audio.gate ? 0 : 1; // a gate starts closed
      const dest = ctx.createMediaStreamDestination();
      let node = src.connect(hp);
      if (nr) node = node.connect(nr);
      node.connect(gain).connect(gate).connect(dest);
      this._chain = { src, hp, nr, gain, gate };
      this.sendStream = dest.stream;
    } catch (err) {
      console.warn("audio chain unavailable", err);
      this._chain = null;
      this.sendStream = null;
    }
  }

  // setNoiseReduction changes the spectral denoiser's strength. Going from off
  // to on (or back) changes the graph, so it rebuilds; anything else is a live
  // parameter tweak with no track churn.
  async setNoiseReduction(id) {
    const had = !!this.audio.nr;
    this.audio.nr = id || "";
    if (had && this.audio.nr && this._chain?.nr) {
      this._chain.nr.parameters.get("strength").value = nrValue(this.audio.nr);
      return;
    }
    if (this.audio.nr) await loadDenoiser(this._ac());
    await this._rechain();
  }

  _teardownChain() {
    if (this._chain) {
      try {
        this._chain.src.disconnect();
        this._chain.hp?.disconnect();
        this._chain.nr?.disconnect();
      } catch {}
      this._chain = null;
    }
    this.sendStream?.getTracks().forEach((t) => t.stop());
    this.sendStream = null;
  }

  // _micTrack: what peers actually receive — the processed track when a chain
  // is up, otherwise the raw capture.
  _micTrack() {
    return this.sendStream?.getAudioTracks()[0] || this.localStream?.getAudioTracks()[0] || null;
  }

  // _sendMicTrack hands the current outgoing track to every peer. replaceTrack
  // keeps the existing m-line, so nothing renegotiates and nobody hears a gap.
  async _sendMicTrack() {
    const track = this._micTrack();
    if (!track) return;
    track.enabled = this._micLive(); // a fresh track is live; honor mute / push-to-talk
    this._hintTracks();
    for (const [, peer] of this.peers) {
      const sender = peer.pc.getSenders().find((s) => s.track?.kind === "audio");
      try {
        await sender?.replaceTrack(track);
      } catch (err) {
        console.warn("mic swap", err);
      }
      // replaceTrack keeps the m-line but resets encoder parameters.
      await this._applySenderParams(peer.pc);
    }
  }

  // setInputDevice swaps the microphone without dropping the call.
  async setInputDevice(deviceId) {
    this.devices.mic = deviceId || "";
    await this._reopenMic();
  }

  // setProcessing toggles one of the browser's capture-time filters (echo
  // cancellation, noise suppression, automatic gain). They can only be chosen
  // when the mic is opened, so this recaptures.
  async setProcessing(name, on) {
    this.audio[name] = !!on;
    await this._reopenMic();
  }

  // _reopenMic recaptures with the current device + processing. The new stream
  // is opened FIRST so a failure leaves the current mic running rather than
  // knocking us silent mid-sentence.
  async _reopenMic() {
    if (!this.localStream) return; // not in a call: applies at the next join
    const next = await micStream(this.devices.mic, this.audio);
    if (!next.getAudioTracks().length) {
      next.getTracks().forEach((t) => t.stop());
      return;
    }
    const old = this.localStream;
    this._teardownChain();
    this.localStream = next;
    this._buildChain();
    await this._sendMicTrack();
    old.getTracks().forEach((t) => t.stop());
    this._addAnalyser("self", next); // re-meter from the new source
  }

  // setMicGain boosts (or trims) the mic before it's sent: 1 = untouched. When
  // this is the knob that creates or retires the chain, the outgoing track
  // changes with it, so peers get the new one.
  async setMicGain(gain) {
    this.audio.gain = Math.max(0.25, Math.min(4, gain || 1));
    if (this._chain && this._needsChain()) {
      // Ramp rather than jump — a step in gain is an audible click.
      this._chain.gain.gain.setTargetAtTime(this.audio.gain, this._ac().currentTime, 0.02);
      return;
    }
    await this._rechain();
  }

  // setGate sets the level your voice has to clear for the mic to open, so a
  // noisy room isn't in everyone's ears between sentences. 0 turns it off.
  async setGate(threshold) {
    this.audio.gate = Math.max(0, Math.min(0.25, threshold || 0));
    if (this._chain && this._needsChain()) {
      // The chain stays up and the monitor picks up the new threshold on its
      // next tick — no track churn while a slider is being dragged. Turning the
      // gate off, though, has to leave it open for good.
      if (!this.audio.gate) this._chain.gate.gain.setTargetAtTime(1, this._ac().currentTime, 0.02);
      return;
    }
    await this._rechain();
  }

  async _rechain() {
    const had = !!this._chain;
    this._buildChain();
    if (had || this._chain) await this._sendMicTrack();
  }

  // _applyGate opens the outgoing gate while you're actually talking and closes
  // it in between. It reads the PRE-gate level (scaled by the boost, so the
  // threshold means what peers would hear) — fast to open, slow to close, with
  // a hold so word tails and short pauses don't get chopped.
  _applyGate(level) {
    if (!this._chain || !this.audio.gate || this.pushToTalk) return;
    // Backgrounded: the gate is parked open by _watchBackground, and the one
    // throttled tick a minute we still get would measure the silence between
    // words and slam it shut for the next sixty seconds.
    if (typeof document !== "undefined" && document.hidden) return;
    if (level * this.audio.gain >= this.audio.gate) this._gateOpenUntil = Date.now() + 500;
    const open = Date.now() < this._gateOpenUntil;
    this._chain.gate.gain.setTargetAtTime(open ? 1 : 0, this._ac().currentTime, open ? 0.01 : 0.15);
  }

  // ---- push-to-talk ----
  //
  // The alternative to voice activity, not a layer on top of it: while it's on,
  // the noise gate is parked open and stops deciding anything. It has to be —
  // the gate opens on measured level, but the level it measures comes from a
  // mic we've just switched off, so it would read silence and clip the first
  // syllable of every push.

  setPushToTalk(on) {
    this.pushToTalk = !!on;
    this.talking = false;
    clearTimeout(this._talkTail);
    if (this.pushToTalk && this._chain) {
      this._chain.gate.gain.setTargetAtTime(1, this._ac().currentTime, 0.02);
    }
    this._applyMicLive();
  }

  // setTalking is the key going down and coming back up. Down opens instantly;
  // up waits out a short tail, because people release on the last word and
  // cutting at the keystroke eats its final consonant.
  setTalking(on) {
    clearTimeout(this._talkTail);
    if (on) {
      this.talking = true;
      this._applyMicLive();
      return;
    }
    this._talkTail = setTimeout(() => {
      this.talking = false;
      this._applyMicLive();
    }, TALK_TAIL_MS);
  }

  // _micLive is the single answer to "should peers be hearing us right now".
  // Mute outranks push-to-talk: a muted mic stays muted however hard you hold
  // the key, and deafen reaches this through mute.
  _micLive() {
    return !this.muted && (!this.pushToTalk || this.talking);
  }

  // Both ends of the chain: killing the capture silences what's downstream, and
  // disabling the sent track is what peers actually see stop.
  _applyMicLive() {
    const live = this._micLive();
    this.localStream?.getAudioTracks().forEach((t) => (t.enabled = live));
    this.sendStream?.getAudioTracks().forEach((t) => (t.enabled = live));
  }

  // ---- audio quality ----
  //
  // Two halves that have to agree: the SDP says what we'll ACCEPT from a peer,
  // and the sender parameters say what our own encoder will SPEND. Setting only
  // one leaves the call at the browser's timid default in that direction.

  // _shareAudio: the audio track riding our screen share, if the platform gave
  // us one. It's music/game audio, not a voice, and is treated accordingly.
  _shareAudio() {
    return this.videoSources.screen?.stream.getAudioTracks()[0] || null;
  }

  // _tune rewrites an offer/answer's Opus settings. Shared audio gets marked in
  // BOTH directions, and that matters: an fmtp line says what the sender of the
  // SDP is willing to receive, so the side listening to a screen share is the
  // one that has to ask for stereo.
  _tune(peer, sdp) {
    try {
      const share = this._shareAudio();
      const hifiIndexes = [];
      peer.pc.getTransceivers().forEach((t, i) => {
        const sending = share && t.sender?.track === share;
        const receiving = t.receiver?.track && peer.hifiTracks.has(t.receiver.track);
        if (sending || receiving) hifiIndexes.push(i);
      });
      return tuneOpus(sdp, { bitrate: this.audio.bitrate, hifiIndexes });
    } catch (err) {
      console.warn("sdp tune skipped", err);
      return sdp; // a call at default quality beats a call that won't connect
    }
  }

  // _applySenderParams raises our own encoder ceiling and marks voice as
  // high-priority traffic, so it's the last thing starved when a screen share
  // and a call compete for the same uplink.
  async _applySenderParams(pc) {
    const share = this._shareAudio();
    for (const s of pc.getSenders()) {
      if (s.track?.kind !== "audio") continue;
      try {
        const p = s.getParameters();
        if (!p.encodings?.length) p.encodings = [{}];
        p.encodings[0].maxBitrate = s.track === share ? Math.max(this.audio.bitrate, 160000) : this.audio.bitrate;
        p.encodings[0].networkPriority = "high";
        p.encodings[0].priority = "high";
        await s.setParameters(p);
      } catch {
        /* older webviews reject encodings edits; the SDP half still applies */
      }
    }
  }

  // setBitrate changes the quality target for a call in progress. The encoder
  // side takes effect immediately; the "send us this much" half needs a fresh
  // offer, so nudge one.
  async setBitrate(bps) {
    this.audio.bitrate = Math.max(8000, Math.min(320000, bps || 64000));
    for (const [peerId, peer] of this.peers) {
      await this._applySenderParams(peer.pc);
      try {
        const offer = await peer.pc.createOffer();
        offer.sdp = this._tune(peer, offer.sdp);
        await peer.pc.setLocalDescription(offer);
        this._sendOffer(peerId, peer);
      } catch (err) {
        console.warn("bitrate renegotiation", err);
      }
    }
  }

  // _hintTracks tells the encoder what it's carrying. "speech" lets it lean on
  // speech coding; "music" keeps it faithful — which is what you want when the
  // filters are off, or when the audio is a screen share's soundtrack.
  _hintTracks() {
    const voice = this.audio.noiseSuppress || this.audio.autoGain ? "speech" : "music";
    for (const t of this.localStream?.getAudioTracks() || []) t.contentHint = voice;
    for (const t of this.sendStream?.getAudioTracks() || []) t.contentHint = voice;
    const share = this._shareAudio();
    if (share) share.contentHint = "music";
  }

  // setOutputVolume is the master playback level for the whole call; the
  // per-peer volumes multiply into it.
  setOutputVolume(v) {
    this.audio.output = Math.max(0, Math.min(1, v ?? 1));
    for (const [peerId, peer] of this.peers) this._applyAudio(peerId, peer);
  }

  // setOutputDevice re-points every participant's playback at another speaker.
  // No-op on webviews without setSinkId (see devices.canPickOutput).
  async setOutputDevice(deviceId) {
    this.devices.speaker = deviceId || "";
    for (const [, peer] of this.peers) {
      for (const el of [peer.audioEl, ...peer.auxEls.values()]) {
        await applySink(el, this.devices.speaker);
      }
    }
  }

  // setCameraDevice switches which camera is sent. Unlike the mic this restarts
  // the source (the local preview tile is keyed on the stream, so the app needs
  // the new one back) — returns the new preview stream, or null if the camera
  // is currently off, in which case the choice just applies next time.
  // setShareAudioDevice picks where a screen share's sound comes from when the
  // platform won't supply it. Applies to the next share.
  setShareAudioDevice(deviceId) {
    this.devices.shareAudio = deviceId || "";
  }

  async setCameraDevice(deviceId) {
    this.devices.camera = deviceId || "";
    if (!this.videoSources.camera) return null;
    this.stopVideo("camera");
    return this.startVideo("camera");
  }

  // flipCamera swaps front/back on a phone. The whole reason to switch a phone
  // camera on mid-call is usually to show what you're looking at, and the only
  // other way there is a settings sheet listing "Camera 1 / Camera 2".
  // Deliberately clears the pinned device id: an exact deviceId and "the other
  // camera" are contradictory requests, and the id wins in getUserMedia.
  // Returns the new preview stream (null if the camera is off — the choice then
  // just applies when it next comes on).
  async flipCamera() {
    this.facing = this.facing === "environment" ? "user" : "environment";
    if (!this.videoSources.camera) return null;
    this.devices.camera = "";
    this.stopVideo("camera");
    return this.startVideo("camera");
  }

  // _ac: the one AudioContext this call uses, for both metering and the input
  // chain. Created on first need; closed in stop().
  _ac() {
    if (!this.audioCtx) {
      this.audioCtx = new (window.AudioContext || window.webkitAudioContext)();
      // Nothing polls this context. Android suspends it when the app loses audio
      // focus (a phone call, the app switcher), and with a chain up it IS our
      // outgoing audio — so we'd come back from the background transmitting
      // digital silence with the mic button still showing unmuted.
      this.audioCtx.addEventListener?.("statechange", () => {
        if (this.audioCtx?.state === "suspended") this.audioCtx.resume().catch(() => {});
      });
    }
    // A suspended context doesn't just stop metering — when the input chain is
    // in play it IS the outgoing audio, so leaving it suspended would send
    // silence. Autoplay policy suspends contexts created without a gesture.
    if (this.audioCtx.state === "suspended") this.audioCtx.resume().catch(() => {});
    return this.audioCtx;
  }

  stop() {
    this._stopped = true;
    this.stopVideo("screen");
    this.stopVideo("camera");
    this._teardownChain();
    for (const id of [...this.peers.keys()]) this.removePeer(id);
    if (this._monitor) clearInterval(this._monitor);
    this._monitor = null;
    setLevels(new Map());
    this._env = new Map();
    if (this._watchdog) clearInterval(this._watchdog);
    this._watchdog = null;
    if (this._onVisibility) {
      document.removeEventListener("visibilitychange", this._onVisibility);
      this._onVisibility = null;
    }
    clearTimeout(this._talkTail);
    for (const key of [...this.analysers.keys()]) this._dropAnalyser(key);
    if (this.audioCtx) {
      this.audioCtx.close().catch(() => {});
      this.audioCtx = null;
    }
    if (this.localStream) {
      this.localStream.getTracks().forEach((t) => t.stop());
      this.localStream = null;
    }
    // Mirror of start(): releasing the mic sends the audio route back to the
    // media path. The leave chime fires right after this returns — make sure
    // it gets a context created on this side of the flip, not the call's.
    noteAudioRouteChange();
  }

  // _addAnalyser wires an audio-level meter for a stream, keyed by "self" or a
  // peer ID, so we can detect who is currently speaking.
  //
  // A key that already has a meter (the mic swapped, a peer's track arriving
  // again on renegotiation) has the old one disconnected first. Dropping only
  // the map entry left the MediaStreamSource wired into the call's context, so
  // the context kept pulling every replaced stream it had ever metered, and a
  // long call with a flaky peer accumulated one live source per reconnect.
  _addAnalyser(key, stream) {
    this._dropAnalyser(key);
    try {
      const src = this._ac().createMediaStreamSource(stream);
      const analyser = this.audioCtx.createAnalyser();
      // ~43ms of audio at 48kHz: a whole sampling period, so a sample is a
      // level over the time since the last one rather than a 10ms slice of it.
      analyser.fftSize = 2048;
      src.connect(analyser);
      this.analysers.set(key, { src, analyser, data: new Uint8Array(analyser.frequencyBinCount) });
    } catch {
      /* audio metering is best-effort */
    }
  }

  _dropAnalyser(key) {
    const a = this.analysers.get(key);
    if (!a) return;
    this.analysers.delete(key);
    try {
      a.src.disconnect();
      a.analyser.disconnect();
    } catch {
      /* already disconnected, or the context is closed */
    }
  }

  _startMonitor() {
    if (this._monitor) return;
    this._env = new Map();
    let last = performance.now();
    this._monitor = setInterval(() => {
      const now = performance.now();
      const dt = now - last;
      last = now;
      const speaking = new Set();
      const levels = new Map();
      let selfLevel = 0;
      for (const [key, { analyser, data }] of this.analysers) {
        analyser.getByteTimeDomainData(data);
        let sum = 0;
        for (let i = 0; i < data.length; i++) {
          const v = (data[i] - 128) / 128;
          sum += v * v;
        }
        const rms = Math.sqrt(sum / data.length);
        if (key === "self") selfLevel = rms;
        if (!this._env.has(key)) this._env.set(key, follower());
        const st = follow(this._env.get(key), rms, dt);
        // With a gate on, what lights our own ring is what peers can hear:
        // room noise the gate holds back is not speaking.
        const held = key === "self" && this.audio.gate && st.env * this.audio.gain < this.audio.gate;
        if (st.open && !held) speaking.add(key);
        // Drawn only while the gate is open: noise just under the threshold
        // never paints a faint ring. Where the gate shuts, the intensity has
        // already reached zero (speaklevel.js), so the fade is unbroken.
        const lvl = st.open && !held ? intensity(st.env) : 0;
        if (lvl > 0) levels.set(key, lvl);
      }
      for (const key of this._env.keys()) if (!this.analysers.has(key)) this._env.delete(key);
      this._applyGate(selfLevel);
      setLevels(levels);
      const sig = [...speaking].sort().join(",");
      if (sig !== this._lastSpeaking) {
        this._lastSpeaking = sig;
        this.onSpeaking([...speaking]);
      }
    }, SAMPLE_MS);
  }

  // ---- the negotiation watchdog ----
  //
  // One ticker for the whole mesh rather than a timer per peer: the work per
  // peer is a handful of property reads, and a single interval is one thing to
  // start, stop and reason about.

  _startWatchdog() {
    if (this._watchdog) return;
    this._watchdog = setInterval(() => this._tick(), WATCHDOG_MS);
  }

  _tick() {
    const now = Date.now();
    this._statTurn++;
    if (this.refreshIce && now - this._iceAt > ICE_REFRESH_MS) this._freshIce();
    for (const [peerId, peer] of this.peers) {
      const { pc } = peer;
      const cs = pc.connectionState;
      // An offer still on the table. A connection can be `connected` and owed
      // an answer at the same time: adding a camera or a screen share puts a
      // new m-line on an existing call, and the offer that carries it travels
      // the same fire-and-forget path as the first one. When that blob went
      // missing the watchdog looked at `connected`, called it a working
      // connection, and wiped the timestamp on the very next tick — so a share
      // that never appeared on the far side stayed invisible for the rest of
      // the call, with nothing anywhere retrying. The signalling state is what
      // knows the difference, not the connection state.
      const pending = pc.signalingState === "have-local-offer";
      if (cs === "connected" && !pending) {
        // Whatever it took to get here, it worked: forget the debt.
        peer.attempts = 0;
        peer.offerSentAt = 0;
      }
      // An offer waiting for an answer. Each retry waits longer than the last,
      // so a genuinely slow network gets more rope rather than a storm of
      // offers that each invalidate the one before it.
      const quick = OFFER_TIMEOUT_MS * (1 + Math.min(peer.attempts, 2));
      // An offer their node is known to have received is not lost, only not
      // answered yet: between two homes the answer can take longer than the
      // deadline above (a node reached through a relay circuit, a far core
      // busy). Re-offering on top of it raced the answer it was waiting for,
      // and each answer then landed on an offer already replaced. So a
      // delivered offer gets the longer wait; one whose delivery is unknown
      // keeps the short one, which is what a dropped blob needs.
      const patience = peer.offerDelivered ? Math.max(quick, DELIVERED_OFFER_TIMEOUT_MS) : quick;
      const unanswered =
        (cs !== "connected" || pending) && peer.offerSentAt && now - peer.offerSentAt > patience;
      // The glare case below: we hold back an offer of theirs while ours is
      // owed an answer. If ours reached them they have it, and the polite
      // side rolls its own back and answers when it gets to it; yielding on
      // the short deadline then crossed with that answer on a slow path, both
      // ends answered each other, and neither connected. So it waits the same
      // patience as any delivered offer, and the short one when delivery is
      // unknown (a peer that keeps its own offer is yielded to either way).
      // A connection that HAD worked and stopped. "disconnected" is often a
      // blip that heals itself, so give it a few seconds before spending an
      // attempt; "failed" never heals without an ICE restart.
      const broken =
        cs === "failed" || (cs === "disconnected" && now - (peer.stateSince || now) > DISCONNECT_GRACE_MS);
      // Our offer went unanswered while we sat on one of theirs: the far side
      // kept its own offer rather than yielding. Yield instead; one of the
      // two has to, and waiting for it to change its mind wedges the call.
      if (peer.relayRestart) this._relayArrived(peerId, peer);
      // A restart already on its way is given the same patience as any offer.
      // Restarting a failed connection again on every tick meant that on a
      // path slower than a second each answer came back to an offer already
      // replaced, and nothing ever connected.
      const awaiting = pending && peer.offerSentAt && now - peer.offerSentAt <= patience;
      if (unanswered && !broken && peer.ignoredOffer && !peer.makingOffer) {
        this._yield(peerId, peer);
      } else if ((unanswered || (broken && !awaiting)) && !peer.makingOffer) {
        // Giving up is only ever said about a connection that has never come
        // up. A live call whose renegotiation keeps going astray still carries
        // the voices, so it keeps trying quietly rather than telling the room
        // that the person it can hear couldn't be reached.
        if (peer.attempts >= MAX_NEGOTIATION_ATTEMPTS && cs !== "connected") {
          peer.status = "failed";
          if (now - peer.lastTry > RETRY_FLOOR_MS) this._renegotiate(peerId, peer, true);
        } else if (peer.attempts < MAX_NEGOTIATION_ATTEMPTS || now - peer.lastTry > RETRY_FLOOR_MS) {
          this._renegotiate(peerId, peer, broken);
        }
      }
      if (this._statTurn % 2 === 0) this._pollMedia(peerId, peer);
      this._emitStatus(peerId, peer);
    }
  }

  // _yield drops our unanswered offer and answers the one we held back in
  // glare, with the candidates that came with it.
  async _yield(peerId, peer) {
    const offer = peer.ignoredOffer;
    const cands = peer.ignoredCands || [];
    peer.ignoredOffer = null;
    peer.ignoredCands = [];
    peer.ignoreOffer = false;
    const offerId = peer.ignoredOfferId;
    peer.theyRolledBack = false; // they kept theirs; we are the one rolling back
    const { pc } = peer;
    try {
      if (pc.signalingState === "have-local-offer") await pc.setLocalDescription({ type: "rollback" });
      await pc.setRemoteDescription(offer);
      const answer = await pc.createAnswer();
      answer.sdp = this._tune(peer, answer.sdp);
      await pc.setLocalDescription(answer);
      this.send(peerId, { description: pc.localDescription, ...(offerId ? { ao: offerId } : {}) });
      peer.offerSentAt = 0;
      this._applySenderParams(pc);
      for (const c of cands) await pc.addIceCandidate(c).catch(() => {});
      // That was a rollback of ours, and our receiver for their voice may
      // never unmute now: ask them to send it on a fresh m-line.
      this.send(peerId, { freshLine: true });
    } catch (err) {
      console.warn("voice glare yield", err);
    }
  }

  // _freshMicLine moves our voice to a new m-line on this connection. Used
  // after a first offer was rolled back on either side: the far end's receiver
  // on the old m-line never unmutes (WebKit bug 329796, and Chromium has the
  // same latch), and renegotiating that m-line does not mend it; a new one
  // gets a new transceiver there. The old m-line stays to carry their voice
  // to us. Once per connection.
  async _freshMicLine(peerId, peer) {
    const mic = this._micTrack();
    const { pc } = peer;
    if (!mic || peer.freshLine || !pc.getTransceivers) return;
    const old = pc.getTransceivers().find((t) => t.sender?.track === mic);
    if (!old) return;
    peer.freshLine = true;
    try {
      await old.sender.replaceTrack(null);
      old.direction = "recvonly";
      // Fires negotiationneeded, which makes the offer.
      pc.addTransceiver(mic, { direction: "sendonly", streams: [this.sendStream || this.localStream] });
      await this._applySenderParams(pc);
    } catch (err) {
      console.warn("voice fresh m-line", err);
    }
  }

  // _renegotiate makes a fresh offer for a connection that isn't working. On a
  // broken connection it also asks for new ICE candidates — the old ones are
  // pointing at a path that has stopped carrying anything.
  async _renegotiate(peerId, peer, iceRestart) {
    const { pc } = peer;
    // A local offer can replace a pending one, but not a remote one: mid
    // have-remote-offer the answer is already on its way and this would throw.
    if (pc.signalingState !== "stable" && pc.signalingState !== "have-local-offer") return;
    peer.attempts++;
    peer.lastTry = Date.now();
    try {
      peer.makingOffer = true;
      // A restart is the moment to ask again for a relay that was not known
      // (identify not yet in, or the far core slow) when we started. Not
      // waited for: if it comes and nothing has connected, it restarts again
      // with it (_attachRelay).
      if (iceRestart && !peer.relay && this.relayFor) peer.relayReady = this._attachRelay(peerId, peer);
      // A restart gathers again, so it gets a credential of its own: the
      // one it gathered with may be spent (or refused at the relay's door),
      // which is often why it is restarting at all.
      if (iceRestart && this.refreshIce) {
        if (this._iceUsed || Date.now() - this._iceAt > ICE_STALE_MS) {
          await Promise.race([this._freshIce(), new Promise((r) => setTimeout(r, ICE_REFRESH_WAIT_MS))]);
        }
        this._giveIce(peer);
      }
      if (iceRestart) {
        this.callLog("ice.restart", { peer: peerId, n: peer.attempts, state: pc.iceConnectionState, relayKnown: !!peer.relay });
        try {
          pc.restartIce();
        } catch {
          /* older webviews: the iceRestart offer option below still applies */
        }
      }
      const offer = await pc.createOffer(iceRestart ? { iceRestart: true } : undefined);
      offer.sdp = this._tune(peer, offer.sdp);
      await pc.setLocalDescription(offer);
      this._applySenderParams(pc);
      peer.offerSentAt = Date.now();
      this._sendOffer(peerId, peer);
    } catch (err) {
      console.warn("voice renegotiation", err);
    } finally {
      peer.makingOffer = false;
    }
  }

  // _sendOffer sends the local offer, numbered. The far side echoes the
  // number on its answer (ao), so an answer that comes back after a newer
  // offer replaced the one it answers can be told apart (_staleAnswer).
  _sendOffer(peerId, peer) {
    const desc = peer.pc.localDescription;
    const id = ++peer.offerSeq;
    peer.offerUfrags.set(id, iceUfrag(desc?.sdp));
    if (peer.offerUfrags.size > 16) peer.offerUfrags.delete(peer.offerUfrags.keys().next().value);
    peer.offerDelivered = false;
    const sent = this.send(peerId, { description: desc, o: id });
    // Delivered to their node: from here an answer is the far side's work
    // and the way back, not a blob that may have gone missing (_tick).
    Promise.resolve(sent).then(
      (ok) => {
        if (ok !== true || peer.offerSeq !== id || peer.pc.signalingState !== "have-local-offer") return;
        peer.offerDelivered = true;
        peer.offerSentAt = Date.now();
      },
      () => {},
    );
  }

  // _staleAnswer: the answer names an offer of ours that a newer one replaced
  // with different ICE credentials (an ICE restart). Applied to the newer
  // offer it would set the far side's credentials for the old one: both ends
  // then check pairs the other rejects, and the connection never comes up.
  // On a slow path (answers taking longer than the watchdog's deadline) every
  // answer was stale this way, so the call stayed silent for as long as it
  // lasted. Dropped instead; the answer to the current offer is on its way.
  // An answer to an offer with the same credentials (a re-offer with no ICE
  // restart) still applies: it carries everything the current one would. An
  // answer without a number (an older client) applies as it always did.
  _staleAnswer(peer, ao) {
    const id = offerTag(ao);
    if (!id) return false;
    // Nothing of ours is waiting: whatever it answers was answered already.
    if (peer.pc.signalingState !== "have-local-offer") return true;
    if (id === peer.offerSeq) return false;
    const theirs = peer.offerUfrags.get(id);
    const ours = iceUfrag(peer.pc.localDescription?.sdp);
    return theirs !== undefined && theirs !== ours;
  }

  // _attachRelay asks for this connection's member relay and, when there is
  // one, adds it to the connection's ICE servers. Never throws.
  async _attachRelay(peerId, peer) {
    if (!this.relayFor || peerId.startsWith("guest:")) return;
    const r = await Promise.resolve(this.relayFor(peerId)).catch(() => null);
    if (!this._setRelay(peerId, peer, r)) return;
    // Gathering began without it. If nothing has connected, gather again
    // with it: now if the first exchange is done, else once it is (_tick).
    peer.relayRestart = true;
    this._relayArrived(peerId, peer);
  }

  // _relayArrived restarts ICE so a relay added mid-negotiation is gathered,
  // unless a path is already up (then it is only a fallback for a later
  // restart) or the first offer/answer has not completed (the watchdog asks
  // again each tick; restarting before it would be an offer in glare).
  _relayArrived(peerId, peer) {
    if (!peer.relayRestart) return;
    const { pc } = peer;
    const ice = pc.iceConnectionState;
    if (ice === "connected" || ice === "completed") {
      peer.relayRestart = false;
      return;
    }
    if (!peer.everStable || pc.signalingState !== "stable" || peer.makingOffer) return;
    // The first exchange has only just completed: its checks get a moment to
    // find a path before a restart throws them away. Restarting the instant
    // the answer landed cost a call whose direct path was a second from
    // coming up most of half a minute.
    if (Date.now() - peer.stableAt < RELAY_RESTART_GRACE_MS) return;
    peer.relayRestart = false;
    this._renegotiate(peerId, peer, true);
  }

  // _freshIce asks for the call's servers again and keeps them in hand,
  // unused, for the next connection or restart to take (_takeIce). A
  // connection keeps the allocations it holds. A connection that had to
  // gather with a credential another was already using is given this one,
  // and restarted if that is what it takes. One request at a time; a failed
  // one is tried again after a minute, keeping the servers there are. An
  // answer that lost the relay the call had (the gateway's budget for this
  // address spent) counts as a failure: a relay-only call cannot use it.
  _freshIce() {
    if (this._iceAsking) return this._iceAsking;
    let got = false;
    this._iceAsking = (async () => {
      let fresh = null;
      try {
        fresh = await this.refreshIce();
      } catch {
        fresh = null;
      }
      if (!Array.isArray(fresh) || !fresh.length || (hasTurn(this.iceServers) && !hasTurn(fresh))) {
        this._iceAt = Date.now() - ICE_REFRESH_MS + 60000;
        return;
      }
      got = true;
      this.iceServers = fresh;
      this._iceAt = Date.now();
      this._iceUsed = false;
      for (const [peerId, peer] of this.peers) {
        if (!peer.sharedIce || peer.pc.signalingState === "closed") continue;
        peer.sharedIce = false;
        const ice = peer.pc.iceConnectionState;
        if (ice === "connected" || ice === "completed") continue;
        this._giveIce(peer);
        // Gathering already ran with the shared credential: gather again.
        if (peer.pc.iceGatheringState && peer.pc.iceGatheringState !== "new") {
          peer.relayRestart = true;
          this._relayArrived(peerId, peer);
        }
        break; // one set, one connection; the next is asked for below
      }
    })().finally(() => {
      this._iceAsking = null;
      // Handed out already (to a connection that was waiting): ask for the
      // next. Never after a failure, which waits for the watchdog's minute.
      if (got && this._iceUsed && !this._stopped) this._freshIce();
    });
    return this._iceAsking;
  }

  // _takeIce hands out the servers in hand for one connection's gathering
  // and asks for the next set. shared says the credential in them was
  // already another connection's (no fresh one had come yet).
  _takeIce() {
    const shared = this._iceUsed && !!this.refreshIce && hasTurn(this.iceServers);
    this._iceUsed = true;
    if (this.refreshIce) this._freshIce();
    return { servers: this.iceServers, shared };
  }

  // _giveIce sets the servers in hand on one connection, with its member
  // relay, for its next gathering.
  _giveIce(peer) {
    const { servers, shared } = this._takeIce();
    peer.sharedIce = shared;
    try {
      peer.pc.setConfiguration({
        iceServers: peer.relay ? [...servers, peer.relay.iceServer] : servers,
        iceTransportPolicy: this.iceTransportPolicy,
      });
    } catch (err) {
      console.warn("voice ice refresh", err);
    }
  }

  // _setRelay adds relay r to peer's ICE servers, and says whether it did.
  _setRelay(peerId, peer, r) {
    if (!r?.iceServer || peer.relay || this.peers.get(peerId) !== peer || peer.pc.signalingState === "closed") {
      return false;
    }
    try {
      peer.pc.setConfiguration({
        iceServers: [...this.iceServers, r.iceServer],
        iceTransportPolicy: this.iceTransportPolicy,
      });
      peer.relay = r;
      return true;
    } catch (err) {
      console.warn("member relay", err);
      return false;
    }
  }

  // _capVideo holds every video sender on pc to bps, or lifts the hold
  // (bps 0), and gives a screen share its own encoding (SHARE_*). Only
  // touches a sender whose parameters differ, so the watchdog may call it
  // every second.
  async _capVideo(pc, bps) {
    const screen = this.videoSources.screen?.stream.getVideoTracks()[0];
    for (const s of pc.getSenders()) {
      if (s.track?.kind !== "video") continue;
      try {
        const p = s.getParameters();
        if (!p.encodings?.length) continue;
        const e = p.encodings[0];
        let want = { maxBitrate: bps || undefined };
        let pref = p.degradationPreference;
        if (s.track === screen) {
          const h = s.track.getSettings?.().height || 1080;
          want = bps
            ? { maxBitrate: bps, maxFramerate: SHARE_CAPPED_FPS, scaleResolutionDownBy: Math.max(1, h / SHARE_CAPPED_HEIGHT) }
            : { maxBitrate: SHARE_VIDEO_BPS, maxFramerate: SHARE_FPS, scaleResolutionDownBy: 1 };
          pref = bps ? "maintain-framerate" : "balanced";
        }
        if (Object.entries(want).every(([k, v]) => e[k] === v) && p.degradationPreference === pref) continue;
        for (const [k, v] of Object.entries(want)) {
          if (v === undefined) delete e[k];
          else e[k] = v;
        }
        if (pref) p.degradationPreference = pref;
        await s.setParameters(p);
      } catch {
        /* a webview that rejects encodings edits keeps its own ceiling */
      }
    }
  }

  // _pollMedia asks the connection whether audio is actually arriving. The
  // connection state says a path exists; only the packet counter says anything
  // is travelling down it.
  async _pollMedia(peerId, peer) {
    if (peer.pc.connectionState !== "connected") return;
    let packets = 0;
    let limited = false;
    let viaRelay = false;
    const video = [];
    try {
      const stats = await peer.pc.getStats();
      stats.forEach((r) => {
        // Each video stream's state, for "Copy call diagnostics" only.
        if ((r.type === "inbound-rtp" || r.type === "outbound-rtp") && r.kind === "video") {
          const way = r.type === "inbound-rtp" ? "in" : "out";
          const codec = stats.get(r.codecId)?.mimeType || "?";
          const impl = r.encoderImplementation || r.decoderImplementation || "?";
          video.push(
            `video ${way} ${codec} ${r.frameWidth || 0}x${r.frameHeight || 0} ${r.framesPerSecond ?? 0} fps ${impl}` +
              (way === "out" ? ` limited=${r.qualityLimitationReason || "none"}` : ""),
          );
        }
        if (r.type === "transport" && r.selectedCandidatePairId) {
          const pair = stats.get(r.selectedCandidatePairId);
          viaRelay = stats.get(pair?.localCandidateId)?.candidateType === "relay";
        }
        if (r.type === "inbound-rtp" && r.kind === "audio") packets += r.packetsReceived || 0;
        if (r.type === "outbound-rtp" && (r.qualityLimitationReason === "bandwidth" || r.qualityLimitationReason === "cpu")) {
          limited = true;
        }
      });
    } catch {
      return; // a webview without getStats simply keeps the benefit of the doubt
    }
    const now = Date.now();
    // Media through a member relay that itself rides a circuit: voice and
    // low-bitrate video only (the relay drops what is over its own cap).
    const cap = viaRelay && peer.relay?.circuit ? CIRCUIT_VIDEO_BPS : 0;
    peer.capped = !!cap;
    peer.videoDiag = video;
    peer.pathDiag = `path ${viaRelay ? "relay" : "direct"}${peer.relay ? ` member-relay circuit=${!!peer.relay.circuit}` : ""} video-cap=${cap ? `${cap / 1000} kbit/s` : "none"}`;
    this._capVideo(peer.pc, cap);
    peer.limited = limited;
    this.onLimited([...this.peers.values()].some((p) => p.limited));
    if (packets > peer.lastPackets) {
      peer.lastPackets = packets;
      peer.lastPacketAt = now;
    }
    if (!peer.lastPacketAt) peer.lastPacketAt = now;
    // A browser guest who joined listen-only answers our audio recvonly: no
    // packets will ever come, and that is not a fault to show.
    const expectsAudio = !peer.pc.getTransceivers || peer.pc.getTransceivers().some(
      (t) => t.receiver?.track?.kind === "audio" && /recv/.test(t.currentDirection || ""),
    );
    peer.media = !expectsAudio || now - peer.lastPacketAt < MEDIA_SILENCE_MS;
    this._emitStatus(peerId, peer);
  }

  // _emitStatus reports the peer's derived state, once per change.
  _emitStatus(peerId, peer) {
    const cs = peer.pc.connectionState;
    let state = peer.status;
    if (cs === "connected") state = "connected";
    else if (peer.status !== "failed") state = cs === "new" || cs === "connecting" ? "connecting" : "reconnecting";
    peer.status = state;
    const sig = `${state}${peer.media ? 1 : 0}`;
    if (sig === peer.lastStatusSig) return;
    peer.lastStatusSig = sig;
    this.onPeerStatus(peerId, { state, media: peer.media });
  }

  // reconnectPeer throws the connection away and builds a new one. This is what
  // the tile's "Retry" does: after the watchdog has spent its attempts the
  // problem is rarely one more offer on the same RTCPeerConnection, and a fresh
  // one costs a second and starts from a known-good state.
  reconnectPeer(peerId) {
    if (!this.peers.has(peerId)) return;
    this.removePeer(peerId);
    this.addPeer(peerId);
  }

  setMuted(muted) {
    this.muted = muted;
    this._applyMicLive();
  }

  // setDeafened silences every remote participant and also mutes your own mic
  // (you can't sensibly talk to a room you can't hear). Undeafening
  // does NOT auto-unmute — that stays the user's explicit choice.
  setDeafened(deafened) {
    this.deafened = deafened;
    if (deafened) this.setMuted(true);
    for (const [peerId, peer] of this.peers) this._applyAudio(peerId, peer);
  }

  // setPeerVolume sets a single participant's local playback gain (0 = silence
  // just them, 1 = full). Persisted on the peer and re-applied if they reconnect.
  setPeerVolume(peerId, vol) {
    const v = Math.max(0, Math.min(1, vol));
    this.volumes.set(peerId, v);
    const peer = this.peers.get(peerId);
    if (peer) this._applyAudio(peerId, peer);
  }

  // setHidden silences (or restores) everything we play from peerId without
  // touching its volume setting: a second device of someone already heard.
  setHidden(peerId, on) {
    if (on === this.hidden.has(peerId)) return;
    if (on) this.hidden.add(peerId);
    else this.hidden.delete(peerId);
    const peer = this.peers.get(peerId);
    if (peer) this._applyAudio(peerId, peer);
  }

  // _applyAudio reconciles everything we play from a peer — their voice and any
  // audio riding along with their screen share — against the deafen flag and
  // their per-peer volume. Deafen wins; otherwise volume 0 mutes just them.
  _applyAudio(peerId, peer) {
    if (!peer) return;
    const own = this.volumes.has(peerId) ? this.volumes.get(peerId) : 1;
    const vol = own * this.audio.output; // per-peer trim under the master level
    for (const el of [peer.audioEl, ...peer.auxEls.values()]) {
      if (!el) continue;
      el.muted = this.deafened || vol === 0 || this.hidden.has(peerId);
      el.volume = vol;
    }
  }

  // toggleVideo(kind) starts/stops a local video source ("screen" or "camera").
  // Returns the local preview stream when starting (null on stop/cancel).
  async toggleVideo(kind) {
    if (this.videoSources[kind]) {
      this.stopVideo(kind);
      return null;
    }
    return this.startVideo(kind);
  }

  async startVideo(kind) {
    if (this.videoSources[kind]) return this.videoSources[kind].stream;
    let stream;
    try {
      stream =
        kind === "screen"
          ? // audio:true asks to share the sound of what's on screen too. Whether
            // it's actually offered is the platform's call — Chromium hands over
            // tab/window (and on Windows, system) audio if the user ticks the box
            // in the picker; WebKit gives video only. Either way we just send
            // whatever tracks come back.
            await navigator.mediaDevices.getDisplayMedia({
              video: { frameRate: { ideal: SHARE_FPS, max: SHARE_FPS }, width: { max: 1920 }, height: { max: 1080 } },
              audio: true,
            })
          : await cameraStream(this.devices.camera, this.facing);
    } catch (err) {
      // Dismissing the picker or refusing the permission is a decision, not a
      // fault — say nothing. Anything else (no such device, hardware busy, or
      // getDisplayMedia missing entirely on a webview that has no display
      // capture) used to vanish into a bare `catch {}`, so the button appeared
      // to do nothing at all with no trace anywhere to explain it.
      if (!["NotAllowedError", "AbortError"].includes(err?.name)) {
        console.warn(`${kind} capture failed`, err);
      }
      return null;
    }
    // Did the platform actually hand over the sound? Chromium gives tab/window
    // (and on Windows, system) audio when the user ticks the box in its picker;
    // WebKit and most Linux setups give video only, silently. When it didn't,
    // fall back to capturing an audio INPUT the user nominated — on Linux the
    // "Monitor of <your output>" device is exactly "what my speakers are
    // playing", which is the thing people mean by sharing sound.
    if (kind === "screen" && !stream.getAudioTracks().length && this.devices.shareAudio) {
      try {
        const extra = await micStream(this.devices.shareAudio, {
          // It's a program's output, not a voice in a room: every one of these
          // would fight it.
          echoCancel: false,
          noiseSuppress: false,
          autoGain: false,
        });
        const t = extra.getAudioTracks()[0];
        if (t) stream.addTrack(t);
      } catch (err) {
        console.warn("share audio source", err);
      }
    }
    const senders = new Map();
    this.videoSources[kind] = { stream, senders };
    this._hintTracks(); // a share's sound is music, not speech
    const track = stream.getVideoTracks()[0];
    // Fires on the browser's "Stop sharing" chrome or a camera unplug.
    track.addEventListener("ended", () => this.stopVideo(kind));
    for (const [peerId, peer] of this.peers) {
      senders.set(peerId, this._addSourceTracks(peer.pc, stream));
      // Tell the peer which kind this new stream is, so it labels the tile —
      // and, for audio, so it knows this isn't the mic.
      this.send(peerId, { videoMeta: { streamId: stream.id, kind } });
    }
    this.onVideoState(kind, true, { audio: stream.getAudioTracks().length > 0 });
    return stream;
  }

  // _addSourceTracks sends every track of a local video source (the picture,
  // plus its sound when the platform shared any) and returns the senders.
  _addSourceTracks(pc, stream) {
    const senders = [];
    for (const t of stream.getTracks()) {
      try {
        senders.push(pc.addTrack(t, stream));
      } catch (err) {
        console.warn("video addTrack", err);
      }
    }
    return senders;
  }

  // peekTrack hands a peek (lib/peek.js) a copy of the picture of a source
  // this page is sharing, and nothing else: no stream, no sound, no mesh. The
  // copy is the peek's to stop.
  peekTrack(kind) {
    const t = this.videoSources[kind]?.stream.getVideoTracks()[0];
    if (!t || t.readyState !== "live") return null;
    return t.clone();
  }

  stopVideo(kind) {
    const src = this.videoSources[kind];
    if (!src) return;
    for (const [peerId, peer] of this.peers) {
      for (const sender of src.senders.get(peerId) || []) {
        try {
          peer.pc.removeTrack(sender);
        } catch {}
      }
    }
    src.stream.getTracks().forEach((t) => t.stop());
    this.videoSources[kind] = null;
    this.onVideoState(kind, false);
  }

  // handlePresence reacts to a peer joining/leaving the room.
  handlePresence(from, action) {
    if (from === this.selfPeerId) return;
    if (action === "leave") {
      this.removePeer(from);
    } else if (action === "join" && !this.peers.has(from)) {
      // A newly-seen peer: create the connection. onnegotiationneeded drives
      // the offer, so both sides converge regardless of who saw whom first.
      this.addPeer(from);
    }
  }

  // handleSignal applies an inbound description or ICE candidate.
  // `verified` is the channel the node checked the sender against and passed
  // beside the blob. That is what places the blob in this call; see
  // signalIsFor in lib/callflow.js for why the blob's own word is not enough.
  async handleSignal(from, raw, verified) {
    let msg;
    try {
      msg = JSON.parse(raw);
    } catch {
      return;
    }
    // A peek blob is never the mesh's: the page routes those before its door
    // (lib/peekroom.svelte.js), and one that came this way anyway is dropped
    // here rather than resting on signalIsFor finding no channelId in it.
    if (msg?.peek !== undefined) return;
    if (!msg || !signalIsFor(verified, msg.channelId, this.channelId)) return;

    // Somebody started watching a screen we're sharing.
    if (msg.watching) {
      if (this.videoSources.screen?.stream.id === msg.watching) this.onWatcher(from);
      return;
    }
    // A note about which kind a remote video stream is (camera vs screen).
    if (msg.videoMeta) {
      this.remoteKinds.set(msg.videoMeta.streamId, msg.videoMeta.kind);
      this._pendingVideo.get(msg.videoMeta.streamId)?.(); // re-label if track already arrived
      return;
    }

    // A peer we already hold, but from a different session, means their client
    // restarted — refreshed the page, relaunched, crashed and came back. The
    // connection we're holding is to something that no longer exists and will
    // never speak again, so replace it instead of trying to negotiate on it.
    //
    // Connection state can't be used for this. A direct connection dies fast
    // enough that "failed" cleans it up, but a relayed one (which is what
    // "Hide my IP on calls" makes every connection) stays alive against a TURN
    // allocation that outlives the browser tab — so the corpse reports itself
    // connected for minutes, the roster still lists them, and the rejoining
    // peer's offers land on a socket nobody is home at. That is the bug this
    // exists to close: with IP hiding on, refreshing killed the call both ways.
    let peer = this.peers.get(from);
    if (peer && msg.s && peer.session && peer.session !== msg.s) {
      this.removePeer(from);
      peer = null;
    }
    if (!peer) peer = this.addPeer(from);
    if (msg.s) peer.session = msg.s;
    // No wait for the member relay here: an answer goes out at once, and a
    // relay that arrives later is gathered by an ICE restart (_relayArrived).
    // The connection's own operations chain keeps description and candidates
    // in the order they came.
    const { pc } = peer;

    try {
      if (msg.freshLine) {
        this._freshMicLine(from, peer);
      } else if (msg.description) {
        const offerCollision =
          msg.description.type === "offer" &&
          (peer.makingOffer || pc.signalingState !== "stable");
        // Perfect negotiation says the impolite side drops a colliding offer,
        // because its own is on its way and one of the two has to give. That is
        // true only while its own offer is genuinely in flight. Once ours has
        // sat unanswered past the deadline it is not a rival — it is a message
        // that never landed, and dropping the far side's offer on top of it is
        // how both ends came to be holding an offer nobody would ever answer.
        // With nothing really in flight we take theirs instead: setRemoteDescription
        // rolls our stale one back, and the call connects on their terms.
        const inFlight =
          peer.makingOffer || (peer.offerSentAt && Date.now() - peer.offerSentAt < OFFER_TIMEOUT_MS);
        peer.ignoreOffer = !peer.polite && offerCollision && inFlight;
        if (peer.ignoreOffer) {
          // The polite side will roll its offer back and answer ours. If
          // that was its first offer, its receiver for our voice is now one
          // that never unmutes: once the answer is in, we move our voice to a
          // fresh m-line (_freshMicLine).
          if (!peer.everStable) peer.theyRolledBack = true;
          // Kept, not forgotten: the polite side should roll back and answer
          // ours, but a peer that keeps its own offer instead would leave
          // both ends waiting for good. If ours goes unanswered, the watchdog
          // answers this one (_yield).
          peer.ignoredOffer = msg.description;
          peer.ignoredOfferId = offerTag(msg.o);
          peer.ignoredCands = [];
          return;
        }

        // A polite side taking an offer on top of its own rolls its own back;
        // on a first offer that breaks our receiver for their voice, so they
        // are asked to move it to a fresh m-line (below).
        const rollingBack = peer.polite && offerCollision && !peer.everStable;
        if (msg.description.type === "answer" && this._staleAnswer(peer, msg.ao)) return;
        await pc.setRemoteDescription(msg.description);
        peer.ignoredOffer = null;
        peer.ignoredCands = [];
        if (msg.description.type === "offer") {
          const answer = await pc.createAnswer();
          answer.sdp = this._tune(peer, answer.sdp);
          await pc.setLocalDescription(answer);
          const ao = offerTag(msg.o);
          this.send(from, { description: pc.localDescription, ...(ao ? { ao } : {}) });
        }
        // Back at "stable" means the exchange completed — whether we answered
        // theirs or they answered ours. Nothing is owed, so the watchdog has
        // nothing to chase.
        if (pc.signalingState === "stable") peer.offerSentAt = 0;
        this._applySenderParams(pc);
        if (rollingBack) this.send(from, { freshLine: true });
        if (msg.description.type === "answer" && peer.theyRolledBack) {
          peer.theyRolledBack = false;
          this._freshMicLine(from, peer);
        }
      } else if (msg.candidate) {
        try {
          await pc.addIceCandidate(msg.candidate);
        } catch (err) {
          if (!peer.ignoreOffer) throw err;
          // A candidate of the offer we are holding back: kept with it.
          if (peer.ignoredOffer && peer.ignoredCands.length < 64) peer.ignoredCands.push(msg.candidate);
        }
      }
    } catch (err) {
      console.warn("voice signal error", err);
    }
  }

  addPeer(peerId) {
    const ice = this._takeIce();
    const pc = new RTCPeerConnection({
      iceServers: ice.servers,
      iceTransportPolicy: this.iceTransportPolicy,
    });
    const peer = {
      pc,
      // Gathering with a relay credential another connection holds too: given
      // its own when one comes (_freshIce).
      sharedIce: ice.shared,
      makingOffer: false,
      ignoreOffer: false,
      ignoredOffer: null, // their offer we set aside in glare (see _yield)
      everStable: false, // an offer/answer exchange has completed on this pc
      initialHold: null, // the polite side's held first offer (INITIAL_HOLD_MS)
      theyRolledBack: false, // their first offer lost to ours in glare
      freshLine: false, // our voice already moved to a new m-line (_freshMicLine)
      ignoredCands: [],
      // Deterministic, opposite roles on the two ends.
      polite: this.selfPeerId > peerId,
      session: "", // their mesh instance's nonce; a change means they restarted
      watching: new Set(), // their stream ids we've already acknowledged watching
      audioEl: null, // their voice
      micStreamId: "", // which remote stream that voice came in on
      auxEls: new Map(), // streamId -> <audio> for sound riding a screen share
      hifiTracks: new Set(), // remote audio tracks that are shared media, not a voice
      videoKeys: new Set(), // remote video tile keys from this peer
      // Watchdog bookkeeping (see the constants at the top of this file).
      offerSentAt: 0, // when our current unanswered offer went out
      offerSeq: 0, // number of our last offer sent (_sendOffer)
      offerDelivered: false, // the relay said that offer reached their node
      offerUfrags: new Map(), // offer number -> its ICE ufrag, the last few
      stableAt: 0, // when an offer/answer exchange last completed
      attempts: 0, // re-offers spent on this connection since it last worked
      lastTry: 0, // when the last re-offer went out, for the slow-lane floor
      status: "connecting", // what the tile says about them
      media: true, // audio is arriving (assumed until a poll says otherwise)
      lastPackets: -1,
      lastPacketAt: 0,
      stateSince: Date.now(), // when connectionState last changed
      lastStatusSig: "", // so onPeerStatus only fires on a real change
    };
    this.peers.set(peerId, peer);
    try {
      this._recordDiag(peerId, peer);
    } catch {
      /* diagnostics are a convenience; a call never waits on them */
    }
    // Asked for now, used when it comes (see _attachRelay).
    peer.relayReady = this._attachRelay(peerId, peer);

    const mic = this._micTrack();
    if (mic) pc.addTrack(mic, this.sendStream || this.localStream);
    // A browser guest answers our offer and never gets to add an m-line of its
    // own for a track we didn't ask for. So if we're not sending video (camera
    // off — the common case), the guest's camera would have nowhere to land and
    // we'd never see them. Offer a receive-only video slot up front.
    if (peerId.startsWith("guest:")) {
      try {
        pc.addTransceiver("video", { direction: "recvonly" });
      } catch {}
    }
    // A peer that joins while we're already sending video (camera and/or screen)
    // gets those sources too, with a note about each one's kind.
    for (const kind of ["screen", "camera"]) {
      const src = this.videoSources[kind];
      if (!src?.stream.getVideoTracks().length) continue;
      src.senders.set(peerId, this._addSourceTracks(pc, src.stream));
      this.send(peerId, { videoMeta: { streamId: src.stream.id, kind } });
    }

    // One first offer per pair: the polite side holds its own back and
    // answers the impolite side's, so nobody rolls a first offer back.
    pc.onnegotiationneeded = () => {
      if (peer.polite && !peer.everStable) {
        if (!peer.initialHold) {
          peer.initialHold = setTimeout(() => {
            peer.initialHold = null;
            if (this.peers.get(peerId) !== peer) return;
            if (!peer.everStable && pc.signalingState === "stable") negotiate();
          }, INITIAL_HOLD_MS);
        }
        return;
      }
      negotiate();
    };
    pc.onsignalingstatechange = () => {
      if (pc.signalingState === "stable" && pc.remoteDescription) {
        peer.everStable = true;
        peer.stableAt = Date.now();
      }
    };
    const negotiate = async () => {
      // An offer being made, or one on the table, is already the offer.
      // restartIce() fires negotiationneeded while _renegotiate is making its
      // own ICE-restart offer. Two offers set back to back get two answers:
      // the first answer lands on the second offer, the two ends then hold
      // different ICE credentials, and one side connects while the other
      // checks for good. That was a call heard one way only after a reload
      // and Rejoin, whose member relay arrived and restarted ICE. A need
      // raised meanwhile is raised again once the state is stable.
      if (peer.makingOffer || pc.signalingState !== "stable") return;
      try {
        peer.makingOffer = true;
        // Created explicitly (rather than the implicit setLocalDescription())
        // so the Opus parameters can be raised before the peer ever sees them.
        const offer = await pc.createOffer();
        offer.sdp = this._tune(peer, offer.sdp);
        await pc.setLocalDescription(offer);
        this._applySenderParams(pc);
        // Stamped for the watchdog: from here we are owed an answer, and if one
        // doesn't come we ask again rather than waiting forever.
        peer.offerSentAt = Date.now();
        this._sendOffer(peerId, peer);
      } catch (err) {
        console.warn("negotiation error", err);
      } finally {
        peer.makingOffer = false;
      }
    };
    pc.onicecandidate = ({ candidate }) => {
      if (candidate) this.send(peerId, { candidate });
    };
    pc.ontrack = ({ track, streams }) => {
      if (track.kind === "video") {
        // A remote camera/screen. One tile per stream, so a peer sending both
        // shows two tiles. The kind may arrive slightly before or after; re-emit
        // when it does so the label corrects itself.
        const stream = streams[0] || new MediaStream([track]);
        const key = `${peerId}:${stream.id}`;
        peer.videoKeys.add(key);
        // An unlabeled video track defaults to "camera": the kind note may be
        // lost or late (a browser guest sends it before we're even in the call),
        // and the UI only renders "camera"/"screen" tiles. Guessing camera shows
        // the person; dropping the track shows nothing.
        const emit = () => {
          peer.videoKeys.add(key);
          this._pendingVideo.set(stream.id, emit);
          const kind = this.remoteKinds.get(stream.id) || "camera";
          this.onVideo(key, stream, { peerId, kind });
          // Sharing into silence is unnerving — you can't tell whether anyone
          // is looking. Tell the sharer once per stream that we're watching.
          if (kind === "screen" && !peer.watching.has(stream.id)) {
            peer.watching.add(stream.id);
            this.send(peerId, { watching: stream.id });
          }
        };
        emit();
        const clear = () => {
          peer.videoKeys.delete(key);
          this._pendingVideo.delete(stream.id);
          this.onVideo(key, null);
        };
        // Gone is said by the SDP, not by mute: the far side removing the
        // track takes it out of its stream here. Mute is no signal at all
        // after a rolled-back first offer, where the track never unmutes
        // (see _freshMicLine), and a tile keyed on it would never show.
        track.addEventListener("ended", clear);
        stream.addEventListener?.("removetrack", (e) => {
          if (e.track === track) clear();
        });
        return;
      }
      // Audio. A peer sends their voice, and may also send the sound of what
      // they're sharing — a second audio track, riding the screen stream. Both
      // need their own element (one element plays one stream), but only the
      // voice should drive the "speaking" ring, and a shared video's soundtrack
      // must not be mistaken for someone talking.
      const stream = streams[0] || new MediaStream([track]);
      const shared = this.remoteKinds.has(stream.id) || (peer.micStreamId && peer.micStreamId !== stream.id);
      if (shared) {
        // Remember it's shared media: the next offer/answer we build asks for
        // this m-line in stereo, and only the receiving side can ask.
        peer.hifiTracks.add(track);
        let aux = peer.auxEls.get(stream.id);
        if (!aux) {
          aux = new Audio();
          aux.autoplay = true;
          peer.auxEls.set(stream.id, aux);
          applySink(aux, this.devices.speaker);
        }
        aux.srcObject = stream;
        // When the share ends, stop holding onto its element.
        track.addEventListener("ended", () => {
          aux.srcObject = null;
          peer.auxEls.delete(stream.id);
        });
        this._applyAudio(peerId, peer);
        return;
      }
      let el = peer.audioEl;
      if (!el) {
        el = new Audio();
        el.autoplay = true;
        peer.audioEl = el;
        applySink(el, this.devices.speaker); // route to the chosen speaker
      }
      peer.micStreamId = stream.id;
      el.srcObject = stream;
      this._applyAudio(peerId, peer); // honor deafen / per-peer volume on (re)connect
      this._addAnalyser(peerId, stream);
    };
    pc.onconnectionstatechange = () => {
      peer.stateSince = Date.now();
      if (pc.connectionState === "connected") {
        peer.attempts = 0;
        peer.offerSentAt = 0;
        peer.lastPacketAt = Date.now();
      }
      // "failed" used to delete the peer here. It no longer does: a failed
      // connection between two people who are both still in the room is a
      // connection to restart, not a person to erase — and erasing them made
      // the tile blink out and back in on the next presence heartbeat three
      // seconds later. The watchdog restarts it; departure is presence's job
      // (the roster expiry in lib/state.svelte.js), which is the one signal
      // that actually knows whether they are still there.
      if (pc.connectionState === "closed") {
        this.removePeer(peerId);
        return;
      }
      this._emitStatus(peerId, peer);
    };

    this.emitRoster();
    return peer;
  }

  removePeer(peerId) {
    const peer = this.peers.get(peerId);
    if (!peer) return;
    clearTimeout(peer.initialHold);
    try {
      peer.pc.close();
    } catch {}
    if (peer.audioEl) peer.audioEl.srcObject = null;
    for (const el of peer.auxEls.values()) el.srcObject = null;
    peer.auxEls.clear();
    this._dropAnalyser(peerId);
    // Drop any video tiles this peer was showing.
    for (const key of peer.videoKeys) this.onVideo(key, null);
    // Forget our senders to this peer across all local video sources.
    for (const kind of ["screen", "camera"]) this.videoSources[kind]?.senders.delete(peerId);
    this.peers.delete(peerId);
    this.hidden.delete(peerId);
    this.emitRoster();
  }

  // ---- call diagnostics ----
  //
  // The last few descriptions and state changes on each connection, kept in
  // memory for "Copy call diagnostics" and nowhere else: nothing here is sent,
  // stored or logged. A one-way call with another client is decided by what
  // the two SDPs said, and that is gone by the time anyone asks.

  _recordDiag(peerId, peer) {
    const pc = peer.pc;
    peer.diag = { sdp: [], events: [] };
    if (typeof pc.addEventListener !== "function") return;
    const event = (what) => {
      peer.diag.events.push(`${new Date().toISOString()} ${what}`);
      if (peer.diag.events.length > DIAG_EVENTS) peer.diag.events.shift();
    };
    const keep = (side, desc) => {
      if (!desc) return;
      peer.diag.sdp.push({ at: new Date().toISOString(), side, type: desc.type, sdp: desc.sdp || "" });
      if (peer.diag.sdp.length > DIAG_SDPS) peer.diag.sdp.shift();
    };
    for (const [method, side] of [
      ["setLocalDescription", "local"],
      ["setRemoteDescription", "remote"],
    ]) {
      const orig = pc[method].bind(pc);
      pc[method] = async (desc) => {
        try {
          const r = await orig(desc);
          keep(side, side === "local" ? pc.localDescription : pc.remoteDescription);
          if (desc?.type === "rollback") event(`${side} rollback`);
          return r;
        } catch (err) {
          event(`${method}(${desc?.type || "implicit"}) failed: ${err?.name || ""} ${err?.message || err}`);
          this.callLog("signal.fail", { peer: peerId, what: desc?.type === "offer" || desc?.type === "answer" ? desc.type : undefined, reason: errToken(err), state: pc.signalingState, err: String(err?.message || "") });
          throw err;
        }
      };
    }
    pc.addEventListener("signalingstatechange", () => event(`signaling ${pc.signalingState}`));
    pc.addEventListener("connectionstatechange", () => event(`connection ${pc.connectionState}`));
    pc.addEventListener("iceconnectionstatechange", () => event(`ice ${pc.iceConnectionState}`));
    // The local call log: how this connection went, by kind and by time.
    const born = Date.now();
    const since = () => Date.now() - born;
    this.callLog("pc.new", { peer: peerId, policy: this.iceTransportPolicy, relayKnown: !!peer.relay, polite: !!peer.polite });
    pc.addEventListener("connectionstatechange", () => {
      this.callLog("pc.state", { peer: peerId, state: pc.connectionState, ms: since() });
      if (pc.connectionState === "connected") {
        selectedPair(pc).then((p) => p && this.callLog("pair", { peer: peerId, ms: since(), circuit: !!peer.relay?.circuit, ...p }));
      }
    });
    pc.addEventListener("iceconnectionstatechange", () => this.callLog("ice.state", { peer: peerId, state: pc.iceConnectionState, ms: since() }));
    pc.addEventListener("icegatheringstatechange", () => this.callLog("ice.gather", { peer: peerId, state: pc.iceGatheringState, ms: since() }));
    pc.addEventListener("icecandidate", (e) => e.candidate && this.callLog("ice.candidate", { peer: peerId, side: "ours", ms: since(), ...candidateFields(e.candidate) }));
    pc.addEventListener("track", (e) =>
      event(`track ${e.track.kind} ${e.track.id} muted=${e.track.muted} streams=${e.streams.map((s) => s.id).join(",")}`),
    );
    event(`created, ${peer.polite ? "polite" : "impolite"}`);
  }

  // diagnostics is the text "Copy call diagnostics" puts on the clipboard.
  diagnostics() {
    const out = [`Concord call diagnostics ${new Date().toISOString()}`, `self ${this.selfPeerId} channel ${this.channelId}`];
    const mic = this._micTrack();
    out.push(`mic ${mic ? `${mic.id} enabled=${mic.enabled} muted=${mic.muted} ${mic.readyState}` : "none"}`);
    for (const [peerId, peer] of this.peers) {
      const pc = peer.pc;
      out.push("", `== peer ${peerId} (${peer.polite ? "polite" : "impolite"}) ${pc.signalingState} ${pc.connectionState}`);
      for (const t of pc.getTransceivers()) {
        const s = t.sender?.track;
        const r = t.receiver?.track;
        out.push(
          `transceiver mid=${t.mid} ${t.direction}/${t.currentDirection} send=${s ? `${s.kind} enabled=${s.enabled} muted=${s.muted}` : "none"} recv=${r ? `${r.kind} muted=${r.muted}` : "none"}`,
        );
      }
      if (peer.pathDiag) out.push(peer.pathDiag);
      out.push(...(peer.videoDiag || []));
      out.push(...(peer.diag?.events || []));
      for (const d of peer.diag?.sdp || []) out.push("", `-- ${d.at} ${d.side} ${d.type}`, d.sdp.trim());
    }
    return out.join("\n");
  }

  send(toPeerId, payload) {
    // Fire-and-forget by design — signaling has no acknowledgement and the
    // watchdog above is what covers a blob that never lands. But a rejected
    // relay used to be an unhandled promise rejection and nothing else, so the
    // one case where we KNOW the message is gone left no trace at all.
    // Resolves true once the relay says the blob reached the far node, false
    // when it says it did not; undefined when the relay says nothing either
    // way (it returned no promise).
    const failed = (err) => {
      console.warn("voice signal not sent", err);
      this.callLog("signal.fail", { peer: toPeerId, reason: "not-sent", err: String(err?.message || "") });
      return false;
    };
    try {
      const sent = this.relay(
        toPeerId,
        JSON.stringify({ channelId: this.channelId, s: this.sessionId, ...payload }),
      );
      if (typeof sent?.then !== "function") return Promise.resolve(undefined);
      return sent.then(() => true, failed);
    } catch (err) {
      return Promise.resolve(failed(err));
    }
  }


  emitRoster() {
    this.onRoster([...this.peers.keys()]);
  }
}
