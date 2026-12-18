// Peeks: the connection that shows a voice room's shared screen or camera to
// a member who has not joined it.
//
// A peek carries one video track, one way, and a data channel. Never sound of
// any kind, not even the shared screen's: on Linux that sound is usually
// "Monitor of <your output>", which is everything the sharer's speakers play,
// the room's voices included. So nothing in this module can touch audio:
//
//   - PeekSend is built from a single video track (VoiceMesh.peekTrack hands it
//     a clone of the source's picture and nothing else) and adds it with one
//     addTransceiver, sendonly, with no stream, so no sibling track rides along.
//   - PeekRecv adds nothing at all; it only answers.
//   - Every description, ours and theirs, is checked by assertPeekSdp before it
//     is used: no audio section, exactly one video section going the right way,
//     at most one data section.
//   - A tripwire reads the live connection once a second and closes it on
//     anything but video, and counts it (window.__peekTrips; the end-to-end
//     proof expects zero).
//
// This module imports nothing from the mesh (lib/voice.js) and asks for no
// device. A unit test reads it as text to keep it that way.

// The two sizes a peek is served at (design 5.2). thumb is the hover card,
// a window rather than a movie; view is the floating viewer.
export const PEEK_TIERS = {
  thumb: { height: 180, fps: 5, bitrate: 120_000 },
  view: { height: 720, fps: 15, bitrate: 800_000 },
};

// What one shared source may cost its sharer.
export const PEEK_MAX_PER_STREAM = 4;
export const PEEK_MAX_VIEW = 2;

// The watcher pings on the data channel this often; the sharer closes a
// session that has been silent for PEEK_SILENT_MS.
export const PEEK_PING_MS = 400;
export const PEEK_SILENT_MS = 1200;

// Every "t" a peek blob may carry (the core reads the same set).
export const PEEK_TYPES = ["want", "offer", "answer", "ice", "tier", "deny", "bye"];

// Why a sharer turns a watcher away.
export const PEEK_DENIALS = ["locked", "full", "off", "nothing", "busy"];

// encodingFor is the one encoding a peek sends for a tier, scaled down from
// the source's own height.
export function encodingFor(tier, settings = {}) {
  const t = PEEK_TIERS[tier] || PEEK_TIERS.thumb;
  const h = Number(settings.height) || t.height;
  return {
    active: true,
    maxBitrate: t.bitrate,
    maxFramerate: t.fps,
    scaleResolutionDownBy: Math.max(1, h / t.height),
  };
}

// ---- assertions (the only place this module may name a non-video kind) ----

let trips = 0;
let tripLogged = false;
function trip(why) {
  trips++;
  if (typeof window !== "undefined") window.__peekTrips = trips;
  if (!tripLogged) {
    tripLogged = true;
    console.warn("peek closed: " + why);
  }
}
export function peekTrips() {
  return trips;
}

// sections splits an SDP into its media sections: [{ media, dir, lines }].
function sections(sdp) {
  const out = [];
  let cur = null;
  for (const line of String(sdp || "").split(/\r?\n/)) {
    if (line.startsWith("m=")) {
      cur = { media: line.slice(2).split(" ")[0], dir: "", lines: [] };
      out.push(cur);
    } else if (cur) {
      if (/^a=(sendonly|recvonly|sendrecv|inactive)$/.test(line)) cur.dir = line.slice(2);
      cur.lines.push(line);
    }
  }
  return out;
}

// assertPeekSdp: is this a description a peek may use? role is "offer" (the
// sharer's, video sendonly) or "answer" (the watcher's, video recvonly or
// inactive). No audio section; exactly one video; at most one data section;
// nothing else.
export function assertPeekSdp(sdp, role) {
  if (typeof sdp !== "string" || !sdp.startsWith("v=")) return false;
  const ms = sections(sdp);
  let video = 0;
  let data = 0;
  for (const m of ms) {
    if (m.media === "audio") return false;
    if (m.media === "video") {
      video++;
      // No direction attribute means sendrecv.
      const dir = m.dir || "sendrecv";
      if (role === "offer" && dir !== "sendonly") return false;
      if (role === "answer" && dir !== "recvonly" && dir !== "inactive") return false;
      if (role !== "offer" && role !== "answer") return false;
    } else if (m.media === "application") {
      data++;
    } else {
      return false;
    }
  }
  return video === 1 && data <= 1;
}

// senderOk / receiverOk: the tripwire's reading of a live connection. The
// sharer's side sends one video track and receives nothing; the watcher's
// sends nothing and receives one video track.
function sharerOk(pc) {
  for (const s of pc.getSenders()) if (s.track && s.track.kind !== "video") return "a non-video sender";
  for (const t of pc.getTransceivers()) {
    if (t.receiver?.track?.kind === "audio") return "an audio receiver";
    if (t.direction !== "sendonly" && t.direction !== "inactive" && t.direction !== "stopped") return `direction ${t.direction}`;
  }
  return "";
}
function watcherOk(pc) {
  for (const s of pc.getSenders()) if (s.track) return "a sender with a track";
  for (const t of pc.getTransceivers()) {
    if (t.receiver?.track?.kind === "audio") return "an audio receiver";
    if (t.direction !== "recvonly" && t.direction !== "inactive" && t.direction !== "stopped") return `direction ${t.direction}`;
  }
  return "";
}
function isVideoTrack(track) {
  return !!track && track.kind === "video";
}

// ---- end assertions ----

const nonceChars = "abcdefghijklmnopqrstuvwxyz0123456789";
export function peekNonce() {
  const b = new Uint8Array(12);
  crypto.getRandomValues(b);
  return Array.from(b, (x) => nonceChars[x % nonceChars.length]).join("");
}

// PeekSend: the room member's side, one per watcher per shared source.
//
// send(msg) relays a peek blob to the watcher (the caller adds peek, t's
// channel and nonce); onClose(reason) fires once. It makes exactly one offer;
// a tier change is setParameters, never a renegotiation.
export class PeekSend {
  constructor({ track, kind = "screen", tier = "thumb", iceServers = [], iceTransportPolicy = "all", send, onClose }) {
    if (!isVideoTrack(track)) throw new Error("peek: a peek carries video only");
    this.track = track;
    this.kind = kind;
    this.tier = PEEK_TIERS[tier] ? tier : "thumb";
    this.send = send || (() => {});
    this.onClose = onClose || (() => {});
    this.closed = false;
    this.offered = false;
    this.answered = false;
    this.lastPing = 0;
    this.speakingSig = "";
    if (kind === "screen") {
      try {
        track.contentHint = "detail";
      } catch {}
    }
    this.pc = new RTCPeerConnection({ iceServers, iceTransportPolicy });
    const pc = this.pc;
    let settings = {};
    try {
      settings = track.getSettings?.() || {};
    } catch {}
    this.settings = settings;
    // The one call in this module that puts media on a connection.
    this.tx = pc.addTransceiver(track, { direction: "sendonly", sendEncodings: [encodingFor(this.tier, settings)] });
    this.dc = pc.createDataChannel("peek", { ordered: false, maxRetransmits: 0 });
    this.dc.onmessage = () => (this.lastPing = Date.now());
    this.dc.onopen = () => (this.lastPing = Date.now());
    pc.onicecandidate = (e) => {
      if (e.candidate) this.send({ t: "ice", c: e.candidate.toJSON() });
    };
    pc.onconnectionstatechange = () => {
      if (pc.connectionState === "failed" || pc.connectionState === "closed") this.close("gone");
    };
    // One offer per session. Anything that wants another is not a peek.
    pc.onnegotiationneeded = () => {
      if (this.answered && pc.signalingState === "stable") this.close("renegotiate");
    };
    this._timer = setInterval(() => this._tick(), PEEK_PING_MS);
  }

  _tick() {
    if (this.closed) return;
    const why = sharerOk(this.pc);
    if (why) {
      trip(why);
      this.close("tripwire");
      return;
    }
    // The watcher's pings stopped: it has gone, whatever ICE still thinks.
    if (this.lastPing && Date.now() - this.lastPing > PEEK_SILENT_MS) this.close("silent");
  }

  async start() {
    if (this.offered || this.closed) return false;
    this.offered = true;
    try {
      const offer = await this.pc.createOffer();
      if (!assertPeekSdp(offer.sdp, "offer")) {
        trip("offer shape");
        this.close("tripwire");
        return false;
      }
      await this.pc.setLocalDescription(offer);
      this.send({ t: "offer", sdp: offer.sdp });
      // A screen keeps its resolution and gives up frames first: text has to
      // stay legible in a preview.
      if (this.kind === "screen") this._params({ degradationPreference: "maintain-resolution" });
      return true;
    } catch (err) {
      console.warn("peek offer", err);
      this.close("error");
      return false;
    }
  }

  async accept(sdp) {
    if (this.closed || !this.offered || this.answered) return false;
    if (!assertPeekSdp(sdp, "answer")) {
      trip("answer shape");
      this.close("tripwire");
      return false;
    }
    this.answered = true;
    try {
      await this.pc.setRemoteDescription({ type: "answer", sdp });
    } catch (err) {
      console.warn("peek answer", err);
      this.close("error");
      return false;
    }
    const why = sharerOk(this.pc);
    if (why) {
      trip(why);
      this.close("tripwire");
      return false;
    }
    return true;
  }

  async addIce(c) {
    if (this.closed || !c) return;
    try {
      await this.pc.addIceCandidate(c);
    } catch {}
  }

  async _params(extra = {}, tier = this.tier) {
    const sender = this.tx?.sender;
    if (!sender) return;
    try {
      const p = sender.getParameters();
      if (!p.encodings?.length) p.encodings = [{}];
      Object.assign(p.encodings[0], encodingFor(tier, this.settings));
      Object.assign(p, extra);
      await sender.setParameters(p);
    } catch {
      // WebKit and older WebView2: shrink the clone instead (design risk 7).
      try {
        const t = PEEK_TIERS[tier];
        await this.track.applyConstraints({ height: { max: t.height }, frameRate: { max: t.fps } });
      } catch {}
    }
  }

  async setTier(tier) {
    if (this.closed || !PEEK_TIERS[tier] || tier === this.tier) return;
    this.tier = tier;
    await this._params({}, tier);
  }

  // sendSpeaking: who in the room is talking, by fingerprint. Booleans only:
  // voice activity, never voice.
  sendSpeaking(fprs) {
    if (this.closed || this.dc?.readyState !== "open") return;
    const sig = fprs.join(",");
    if (sig === this.speakingSig) return;
    this.speakingSig = sig;
    try {
      this.dc.send(JSON.stringify({ sp: fprs }));
    } catch {}
  }

  async bytesSent() {
    let n = 0;
    try {
      (await this.pc.getStats()).forEach((r) => {
        if (r.type === "outbound-rtp") n += r.bytesSent || 0;
      });
    } catch {}
    return n;
  }

  close(reason = "bye") {
    if (this.closed) return;
    this.closed = true;
    clearInterval(this._timer);
    try {
      this.tx?.sender?.replaceTrack(null);
    } catch {}
    try {
      this.track.stop();
    } catch {}
    try {
      this.dc?.close();
    } catch {}
    try {
      this.pc.close();
    } catch {}
    this.onClose(reason);
  }
}

// PeekRecv: the watcher's side. It adds nothing to its connection and only
// ever answers an offer; onTrack(stream) hands the page a stream holding the
// one video track; onSpeaking(fprs) the room's voice activity.
export class PeekRecv {
  constructor({ iceServers = [], iceTransportPolicy = "all", send, onTrack, onSpeaking, onState, onClose }) {
    this.send = send || (() => {});
    this.onTrack = onTrack || (() => {});
    this.onSpeaking = onSpeaking || (() => {});
    this.onState = onState || (() => {});
    this.onClose = onClose || (() => {});
    this.closed = false;
    this.accepted = false;
    this.pc = new RTCPeerConnection({ iceServers, iceTransportPolicy });
    const pc = this.pc;
    pc.ontrack = (e) => {
      if (!isVideoTrack(e.track)) {
        trip("a non-video track arrived");
        this.close("tripwire");
        return;
      }
      this.onTrack(new MediaStream([e.track]));
    };
    pc.ondatachannel = (e) => {
      const dc = e.channel;
      this.dc = dc;
      dc.onmessage = (m) => {
        let msg;
        try {
          msg = JSON.parse(m.data);
        } catch {
          return;
        }
        if (Array.isArray(msg?.sp)) this.onSpeaking(msg.sp.filter((x) => typeof x === "string").slice(0, 64));
      };
      const ping = () => {
        if (dc.readyState === "open") {
          try {
            dc.send("p");
          } catch {}
        }
      };
      dc.onopen = ping;
      this._ping = setInterval(ping, PEEK_PING_MS);
    };
    pc.onicecandidate = (e) => {
      if (e.candidate) this.send({ t: "ice", c: e.candidate.toJSON() });
    };
    pc.onconnectionstatechange = () => {
      this.onState(pc.connectionState);
      if (pc.connectionState === "failed") this.close("failed");
    };
    this._timer = setInterval(() => {
      if (this.closed) return;
      const why = watcherOk(pc);
      if (why) {
        trip(why);
        this.close("tripwire");
      }
    }, 1000);
  }

  async accept(sdp) {
    if (this.closed || this.accepted) return false;
    if (!assertPeekSdp(sdp, "offer")) {
      trip("offer shape");
      this.close("tripwire");
      return false;
    }
    this.accepted = true;
    try {
      await this.pc.setRemoteDescription({ type: "offer", sdp });
      const answer = await this.pc.createAnswer();
      if (!assertPeekSdp(answer.sdp, "answer")) {
        trip("answer shape");
        this.close("tripwire");
        return false;
      }
      await this.pc.setLocalDescription(answer);
      this.send({ t: "answer", sdp: answer.sdp });
    } catch (err) {
      console.warn("peek accept", err);
      this.close("error");
      return false;
    }
    const why = watcherOk(this.pc);
    if (why) {
      trip(why);
      this.close("tripwire");
      return false;
    }
    return true;
  }

  async addIce(c) {
    if (this.closed || !c) return;
    try {
      await this.pc.addIceCandidate(c);
    } catch {}
  }

  close(reason = "bye") {
    if (this.closed) return;
    this.closed = true;
    clearInterval(this._timer);
    clearInterval(this._ping);
    try {
      this.dc?.close();
    } catch {}
    try {
      this.pc.close();
    } catch {}
    this.onClose(reason);
  }
}
