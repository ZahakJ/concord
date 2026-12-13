// When the other side makes the offer and we only answer, our voice must reach
// them on that answer alone, with no renegotiation of ours to bring it to life.
// Brahma's Pocket heard nothing from the desktop until the desktop itself
// offered; this pins the answer path. The SDP both sides set is printed.
import { test } from "../harness.mjs";

const bar = (app) => app.page.locator(".voice-bar, .voice-line");
const room = (app, name) => app.page.locator(".channel", { hasText: name }).first();

// Every description a page sets, logged with its SDP.
function logSdp() {
  for (const m of ["setLocalDescription", "setRemoteDescription"]) {
    const orig = RTCPeerConnection.prototype[m];
    RTCPeerConnection.prototype[m] = function (desc) {
      const p = orig.call(this, desc);
      Promise.resolve(p).then(
        () => {
          const d = m === "setLocalDescription" ? this.localDescription : this.remoteDescription;
          console.log(`SDP ${m === "setLocalDescription" ? "local" : "remote"} ${d?.type}\n${d?.sdp || ""}`);
        },
        () => {},
      );
      return p;
    };
  }
}

test("answering the other side's offer sends our voice without a renegotiation", async ({ world, assert, step, waitFor, shot }) => {
  const [alice, bashir] = await world.peers(2);
  await world.guild({ name: "Answer", members: [alice, bashir], channels: [{ name: "Lounge", type: "voice" }] });
  // The answerer has to be the polite side, or by perfect negotiation it is
  // entitled to ignore the offer and make its own.
  const answerer = alice.peerId > bashir.peerId ? alice : bashir;
  const offerer = answerer === alice ? bashir : alice;
  step(`${offerer.name} offers; ${answerer.name} only answers`);
  const a = await answerer.open({
    viewport: "laptop",
    watchMedia: true,
    init: () => {
      // Both, in one script: addInitScript takes one function per call here.
      (function logSdp() {
        for (const m of ["setLocalDescription", "setRemoteDescription"]) {
          const orig = RTCPeerConnection.prototype[m];
          RTCPeerConnection.prototype[m] = function (desc) {
            const p = orig.call(this, desc);
            Promise.resolve(p).then(
              () => {
                const d = m === "setLocalDescription" ? this.localDescription : this.remoteDescription;
                console.log(`SDP ${m === "setLocalDescription" ? "local" : "remote"} ${d?.type}\n${d?.sdp || ""}`);
              },
              () => {},
            );
            return p;
          };
        }
      })();
      RTCPeerConnection.prototype.createOffer = function () {
        return Promise.reject(new DOMException("this side only answers", "InvalidStateError"));
      };
    },
  });
  const o = await offerer.open({ viewport: "laptop", watchMedia: true, init: logSdp });
  for (const app of [a, o]) await app.openGuild("Answer");

  await room(a, "Lounge").click();
  await bar(a).waitFor({ timeout: 45000 });
  await room(o, "Lounge").click();
  await bar(o).waitFor({ timeout: 45000 });

  step("the offerer hears the answerer");
  let failed = null;
  try {
    await o.waitForMedia("audio", { timeout: 45000 });
    await a.waitForMedia("audio", { timeout: 45000 });
  } catch (e) {
    failed = e;
  }
  const dump = (app, who) => {
    for (const line of app.console.filter((l) => l.includes("SDP "))) console.log(`--- ${who} ${line}`);
  };
  dump(a, `${answerer.name} (answers)`);
  dump(o, `${offerer.name} (offers)`);
  if (failed) throw failed;
  const answers = a.console.filter((l) => /SDP local answer/.test(l));
  const offers = a.console.filter((l) => /SDP local offer/.test(l));
  assert.equal(offers.length, 0, "the answerer never offered");
  assert.ok(answers.length > 0, "the answerer answered");
  assert.match(answers[0], /a=sendrecv/, "the answer sends");
  assert.match(answers[0], /a=msid:/, "the answer names the track it sends");
  await shot(o, "heard on the answer alone");
});
