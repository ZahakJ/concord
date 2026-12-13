// A call you place from one device is not a call to your other devices. The
// owner's Pixel called Brahma, and his own desktop showed "Avicenna is calling
// you… Answer": once the phone had sat in the room for longer than placing a
// call takes without a connection to show for it, the desktop stopped
// believing it held the call, saw Brahma in the room, and rang, naming as the
// caller the first one in the room, which was the owner himself.
//
// And with a second device of the caller's linked, the call still connects
// phone to callee: the desktop, which never joined, is not part of it. The
// callee here only answers and never offers, as Pocket does.
import { test } from "../harness.mjs";

const bar = (app) => app.page.locator(".voice-bar, .voice-line");
const ringCard = (app) => app.page.locator(".ring-card:not(.invite)");

function answersOnly() {
  RTCPeerConnection.prototype.createOffer = function () {
    return Promise.reject(new DOMException("this side only answers", "InvalidStateError"));
  };
}

// Answers only, and never finds a path: it takes none of the far side's
// candidates and hands out none of its own, so no check ever gets through.
function answersOnlyAndUnreachable() {
  RTCPeerConnection.prototype.createOffer = function () {
    return Promise.reject(new DOMException("this side only answers", "InvalidStateError"));
  };
  RTCPeerConnection.prototype.addIceCandidate = function () {
    return Promise.resolve();
  };
  // A re-offer carries the candidates gathered by then in its SDP.
  const srd = RTCPeerConnection.prototype.setRemoteDescription;
  RTCPeerConnection.prototype.setRemoteDescription = function (desc) {
    if (desc?.sdp) desc = { type: desc.type, sdp: desc.sdp.replace(/^a=(candidate|end-of-candidates).*\r?\n/gm, "") };
    return srd.call(this, desc);
  };
  const d = Object.getOwnPropertyDescriptor(RTCPeerConnection.prototype, "onicecandidate");
  Object.defineProperty(RTCPeerConnection.prototype, "onicecandidate", {
    configurable: true,
    get() {
      return d.get.call(this);
    },
    set(fn) {
      d.set.call(this, fn ? () => {} : fn);
    },
  });
}

async function setup(world, bInit) {
  const [alice, bashir] = await world.peers(2);
  const g = await world.guild({ name: "Calls", members: [alice, bashir] });
  const phone = await world.linkDevice(alice, { name: "AlicePhone" });
  await world.settleGuild({ id: g.id, name: g.name }, [alice, phone]);
  const dm = await world.dm(bashir, alice);
  return { alice, bashir, phone, dm, bInit };
}

// Every second, whether the desktop is showing an incoming ring.
function watchRing(app) {
  let rang = false;
  let on = true;
  const loop = (async () => {
    while (on) {
      if (await ringCard(app).count()) rang = true;
      await new Promise((r) => setTimeout(r, 500));
    }
  })();
  return {
    async stop() {
      on = false;
      await loop;
      return rang;
    },
  };
}

test("the phone calls an answer-only peer: they talk, and the caller's desktop never rings", async ({ world, assert, step, waitFor, shot }) => {
  const { alice, bashir, phone, dm } = await setup(world);
  await waitFor(async () => (await phone.guilds()).some((x) => x.id === dm.id), { timeout: 60000, message: "the phone to have the DM" });
  const a = await alice.open({ viewport: "laptop", watchMedia: true });
  const p = await phone.open({ viewport: "phone", watchMedia: true });
  const b = await bashir.open({ viewport: "laptop", watchMedia: true, init: answersOnly });
  const desk = watchRing(a);

  step("Alice's phone calls Bashir; Bashir answers");
  await p.openDM("Bashir");
  await p.page.getByRole("button", { name: "Call Bashir" }).click();
  await ringCard(b).waitFor({ timeout: 45000 });
  await ringCard(b).getByRole("button", { name: "Answer" }).click();

  step("audio phone to Bashir and back; the desktop stays out of it");
  await p.waitForMedia("audio", { timeout: 30000 });
  await b.waitForMedia("audio", { timeout: 30000 });
  await waitFor(async () => (await b.inbound()).connected === 1, { timeout: 20000, message: "Bashir to hold one connection" });
  assert.equal(await bar(a).count(), 0, "the desktop did not join");
  assert.equal(await desk.stop(), false, "the desktop never rang");
  await shot(p, "phone in the call");
});

test("a call from the phone that will not connect still never rings the caller's own desktop", async ({ world, assert, step, waitFor, sleep, shot }) => {
  const { alice, bashir, phone, dm } = await setup(world);
  await waitFor(async () => (await phone.guilds()).some((x) => x.id === dm.id), { timeout: 60000, message: "the phone to have the DM" });
  const a = await alice.open({ viewport: "laptop", watchMedia: true });
  const p = await phone.open({ viewport: "phone", watchMedia: true });
  const b = await bashir.open({ viewport: "laptop", watchMedia: true, init: answersOnlyAndUnreachable });
  const desk = watchRing(a);

  step("the phone calls; Bashir answers; no path between them ever comes up");
  await p.openDM("Bashir");
  await p.page.getByRole("button", { name: "Call Bashir" }).click();
  await ringCard(b).waitFor({ timeout: 45000 });
  await ringCard(b).getByRole("button", { name: "Answer" }).click();
  await bar(b).waitFor({ timeout: 30000 });

  step("past the time placing a call is believed without a connection (40 s), the desktop is still quiet");
  await sleep(50000);
  assert.equal((await b.inbound()).connected, 0, "the call really never connected (the case under test)");
  await shot(p, "phone after 50 s");
  await shot(b, "bashir after 50 s");
  await shot(a, "desktop after 50 s");
  assert.equal(await desk.stop(), false, "the desktop rang for its own phone's call");
});
