// Shared driving for the peek specs (scripts/e2e/specs/peek-*.spec.mjs).
import { sleep } from "./harness.mjs";

export const room = (app, name) => app.page.locator(".channel", { hasText: name }).first();
export const bar = (app) => app.page.locator(".voice-bar, .voice-line");

// Count getUserMedia calls on a page, from before its first script.
function countMic() {
  window.__gum = 0;
  const md = navigator.mediaDevices;
  if (!md?.getUserMedia) return;
  const orig = md.getUserMedia.bind(md);
  md.getUserMedia = (...a) => {
    window.__gum++;
    return orig(...a);
  };
}

// withPeek turns peeks on for a page (and the test seam), then reloads it.
// shareAudio: a screen share also captures an audio input as its sound, the
// "Monitor of <output>" fallback, so a share really does carry audio here.
export async function withPeek(app, { shareAudio = false } = {}) {
  await app.ctx.addInitScript(countMic);
  await app.page.evaluate(async (shareAudio) => {
    localStorage.setItem("concord.peek", "1");
    localStorage.setItem("concord.peek.debug", "1");
    if (shareAudio) {
      const devs = await navigator.mediaDevices.enumerateDevices();
      const mic = devs.find((d) => d.kind === "audioinput");
      const prefs = JSON.parse(localStorage.getItem("concord.prefs") || "{}");
      prefs.shareAudioId = mic?.deviceId || "default";
      localStorage.setItem("concord.prefs", JSON.stringify(prefs));
    }
  }, shareAudio);
  await app.unlock();
  await app.page.waitForFunction(() => !!window.__concordPeek, null, { timeout: 30000 });
}

export async function joinRoom(app, guild, name) {
  await app.openGuild(guild);
  await room(app, name).click();
  await bar(app).waitFor({ timeout: 45000 });
}

export async function channelId(peer, name) {
  const guilds = await peer.rpc("Guilds");
  return guilds.flatMap((g) => g.channels || []).find((c) => c.name === name)?.id;
}

// What a page's peer connections hold, for the proofs.
export async function pcReport(app) {
  return app.page.evaluate(async () => {
    const out = [];
    for (const pc of window.__pcs || []) {
      const r = {
        state: pc.connectionState,
        audioSenders: pc.getSenders().filter((s) => s.track?.kind === "audio").length,
        liveAudioSenders: pc.getSenders().filter((s) => s.track?.kind === "audio" && s.track.readyState === "live").length,
        videoSenders: pc.getSenders().filter((s) => s.track?.kind === "video").length,
        trackSenders: pc.getSenders().filter((s) => s.track).length,
        audioReceivers: pc.getReceivers().filter((x) => x.track?.kind === "audio").length,
        sdpAudio: /\nm=audio/.test(pc.localDescription?.sdp || "") || /\nm=audio/.test(pc.remoteDescription?.sdp || ""),
        peek: pc.getTransceivers().length > 0 && pc.getTransceivers().every((t) => t.direction === "sendonly" || t.direction === "recvonly" || t.direction === "stopped" || t.direction === "inactive") && !pc.getSenders().some((s) => s.track?.kind === "audio") && /webrtc-datachannel/.test(pc.localDescription?.sdp || ""),
        inAudio: 0,
        inVideo: 0,
        outAudio: 0,
        outVideo: 0,
        frameHeight: 0,
      };
      if (pc.connectionState !== "closed") {
        (await pc.getStats()).forEach((s) => {
          if (s.type === "inbound-rtp") s.kind === "audio" ? (r.inAudio += s.bytesReceived || 0) : (r.inVideo += s.bytesReceived || 0);
          if (s.type === "outbound-rtp") {
            if (s.kind === "audio") r.outAudio += s.bytesSent || 0;
            else {
              r.outVideo += s.bytesSent || 0;
              r.frameHeight = Math.max(r.frameHeight, s.frameHeight || 0);
            }
          }
        });
      }
      out.push(r);
    }
    return out;
  });
}

export async function trips(app) {
  return app.page.evaluate(() => window.__peekTrips || 0);
}

export const peekState = (app) => app.page.evaluate(() => window.__concordPeek?.state());

// sse: the voice-signal events reaching a peer's core from one sender, as
// parsed blobs with their kind.
export function signalsFrom(peer, fromPeerId) {
  const tap = peer.events();
  return {
    list: () =>
      tap.list
        .filter((e) => e.name === "voice-signal" && e.data?.from === fromPeerId)
        .map((e) => {
          try {
            return { kind: e.data.kind, ...JSON.parse(e.data.data) };
          } catch {
            return { kind: e.data.kind };
          }
        }),
    close: () => tap.close(),
  };
}

// A real offer/answer SDP made in a page, with an audio section in it.
export async function sdpWithAudio(app, { type = "offer" } = {}) {
  return app.page.evaluate(async (type) => {
    const pc = new RTCPeerConnection();
    pc.addTransceiver("audio", { direction: "sendrecv" });
    pc.addTransceiver("video", { direction: type === "offer" ? "sendonly" : "recvonly" });
    const o = await pc.createOffer();
    pc.close();
    return o.sdp;
  }, type);
}

export { sleep };
