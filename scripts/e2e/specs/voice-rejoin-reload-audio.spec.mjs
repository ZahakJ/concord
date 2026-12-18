// Reloading mid-call and taking Rejoin must leave both people hearing each
// other. Reported live: in a 1:1 the owner refreshed the web client, took
// Rejoin, heard the other side, and was not heard. voice-rejoin-after-reload
// only checked the direction that worked. Bytes arriving prove nothing (a
// silent track still sends packets), so these read the received energy.
//
// Which of the two is the polite side is decided by peer ids, so each case is
// run with either one reloading: that covers both roles.
import { test } from "../harness.mjs";

const room = (app, name) => app.page.locator(".channel", { hasText: name }).first();
const bar = (app) => app.page.locator(".voice-bar, .voice-line");
const ringCard = (app) => app.page.locator(".ring-card:not(.invite)");
const rejoinCard = (app) => app.page.locator(".ring-card", { hasText: "when the page reloaded" });

const heard = (app) =>
  app.page.evaluate(async () => {
    const t = { energy: 0, packets: 0, live: 0 };
    for (const pc of window.__pcs || []) {
      if (pc.connectionState !== "connected") continue;
      t.live++;
      (await pc.getStats()).forEach((r) => {
        if (r.type !== "inbound-rtp" || r.kind !== "audio") return;
        t.energy += r.totalAudioEnergy || 0;
        t.packets += r.packetsReceived || 0;
      });
    }
    return t;
  });

async function hears(app, waitFor, sleep, who) {
  await waitFor(
    async () => {
      const a = await heard(app);
      await sleep(1500);
      const b = await heard(app);
      return b.live > 0 && b.packets > a.packets && b.energy - a.energy > 1e-4;
    },
    { timeout: 60000, interval: 250, message: `${app.peer.name} to hear ${who} (non-silent audio)` },
  );
}

// A far side like an answer-only client that keeps its connection across our
// reload: it never offers, and it does not read the session nonce, so our new
// page's offer lands on the connection it held to the old one.
function staleAnswerer() {
  RTCPeerConnection.prototype.createOffer = function () {
    return Promise.reject(new DOMException("this side only answers", "InvalidStateError"));
  };
  const parse = JSON.parse;
  JSON.parse = function (text, reviver) {
    const v = parse.call(this, text, reviver);
    if (v && typeof v === "object" && "channelId" in v && "s" in v && (v.description || v.candidate)) delete v.s;
    return v;
  };
}

async function dmCall(world, { calleeInit, relayOnly = false } = {}) {
  const [alice, bashir] = await world.peers(2);
  await world.guild({ name: "Calls", members: [alice, bashir] });
  await world.dm(alice, bashir);
  // The member relay as the only path (internal/app/ice.go): how a phone
  // behind carrier NAT reaches a desktop, the reported call's shape.
  if (relayOnly) {
    for (const p of [alice, bashir]) {
      p.env.CONCORD_E2E_PEER_RELAY_ONLY = "1";
      await p.restart();
    }
  }
  const a = await alice.open({ viewport: "laptop", watchMedia: true });
  const b = await bashir.open({ viewport: "laptop", watchMedia: true, init: calleeInit });
  await a.openDM("Bashir");
  await a.page.getByRole("button", { name: "Start a call" }).click();
  await bar(a).waitFor({ timeout: 30000 });
  await ringCard(b).waitFor({ timeout: 45000 });
  await ringCard(b).getByRole("button", { name: "Answer" }).click();
  return { a, b };
}

// lostGoodbye: the page's keepalive "I left" never reaches its core (the key
// was held, or the browser dropped it), so the other side hears nothing until
// the new page comes back. pause: how long the Rejoin card sits unclicked.
async function reloadAndRejoin(app, { step, shot, sleep }, { lostGoodbye = false, pause = 0 } = {}) {
  step(`${app.peer.name} reloads mid-call${lostGoodbye ? ", its goodbye lost" : ""}`);
  if (lostGoodbye) {
    await app.page.route("**/rpc", (route) =>
      (route.request().postData() || "").includes('"LeaveVoice"') ? route.abort() : route.continue(),
    );
  }
  await app.reload();
  if (lostGoodbye) await app.page.unroute("**/rpc");
  await rejoinCard(app).waitFor({ timeout: 30000 });
  if (pause) await sleep(pause);
  if (shot) await shot(app, "after reload");
  step(`${app.peer.name} takes Rejoin`);
  await rejoinCard(app).getByRole("button", { name: "Rejoin" }).click();
  await bar(app).waitFor({ timeout: 45000 });
}

for (const who of ["caller", "callee"]) {
  test(`a 1:1: the ${who} reloads and takes Rejoin, and both hear each other`, async (t) => {
    const { waitFor, sleep } = t;
    const { a, b } = await dmCall(t.world);
    await hears(b, waitFor, sleep, "Alice");
    await hears(a, waitFor, sleep, "Bashir");
    const [r, o] = who === "caller" ? [a, b] : [b, a];
    for (let round = 1; round <= 2; round++) {
      await reloadAndRejoin(r, round === 1 ? t : { ...t, shot: null });
      await hears(r, waitFor, sleep, `${o.peer.name} after the rejoin`);
      await hears(o, waitFor, sleep, `${r.peer.name} after the rejoin (round ${round})`);
    }
  }, { timeout: 420000 });
}

for (const who of ["caller", "callee"]) {
  test(`a 1:1: the ${who} reloads, its goodbye lost, and takes Rejoin after a while: both hear`, async (t) => {
    const { waitFor, sleep } = t;
    const { a, b } = await dmCall(t.world);
    await hears(b, waitFor, sleep, "Alice");
    await hears(a, waitFor, sleep, "Bashir");
    const [r, o] = who === "caller" ? [a, b] : [b, a];
    await reloadAndRejoin(r, { ...t, shot: null }, { lostGoodbye: true, pause: 8000 });
    await hears(r, waitFor, sleep, `${o.peer.name} after the rejoin`);
    await hears(o, waitFor, sleep, `${r.peer.name} after the rejoin`);
  }, { timeout: 420000 });
}

for (const who of ["caller", "callee"]) {
  test(`relay-only 1:1, ${who} reloads: after Rejoin both hear`, async (t) => {
    const { waitFor, sleep } = t;
    const { a, b } = await dmCall(t.world, { relayOnly: true });
    await hears(b, waitFor, sleep, "Alice");
    await hears(a, waitFor, sleep, "Bashir");
    const [r, o] = who === "caller" ? [a, b] : [b, a];
    for (const lostGoodbye of [false, true]) {
      await reloadAndRejoin(r, { ...t, shot: null }, { lostGoodbye, pause: 3000 });
      await hears(r, waitFor, sleep, `${o.peer.name} after the rejoin`);
      await hears(o, waitFor, sleep, `${r.peer.name} after the rejoin`);
    }
  }, { timeout: 420000 });
}

test("a 1:1 with a far side that keeps its connection: the reloaded caller is heard", async (t) => {
  const { waitFor, sleep } = t;
  const { a, b } = await dmCall(t.world, { calleeInit: staleAnswerer });
  await hears(b, waitFor, sleep, "Alice");
  await hears(a, waitFor, sleep, "Bashir");
  await reloadAndRejoin(a, { ...t, shot: null }, { lostGoodbye: true, pause: 3000 });
  await hears(a, waitFor, sleep, "Bashir after the rejoin");
  await hears(b, waitFor, sleep, "Alice after the rejoin");
}, { timeout: 420000 });

test("a voice room: one reloads and takes Rejoin, and both hear each other", async (t) => {
  const { world, waitFor, sleep } = t;
  const [alice, bashir] = await world.peers(2);
  await world.guild({ name: "Studio", members: [alice, bashir], channels: [{ name: "Lounge", type: "voice" }] });
  const a = await alice.open({ viewport: "laptop", watchMedia: true });
  const b = await bashir.open({ viewport: "laptop", watchMedia: true });
  for (const app of [a, b]) {
    await app.openGuild("Studio");
    await room(app, "Lounge").click();
    await bar(app).waitFor({ timeout: 45000 });
  }
  await hears(b, waitFor, sleep, "Alice");
  await hears(a, waitFor, sleep, "Bashir");
  for (const [r, o] of [[a, b], [b, a]]) {
    await reloadAndRejoin(r, { ...t, shot: null });
    await hears(r, waitFor, sleep, o.peer.name);
    await hears(o, waitFor, sleep, `${r.peer.name} after the rejoin`);
  }
}, { timeout: 420000 });

test("a 1:1: one reloads while the other is muted; after Rejoin and unmute both hear", async (t) => {
  const { step, waitFor, sleep } = t;
  const { a, b } = await dmCall(t.world);
  await hears(b, waitFor, sleep, "Alice");
  await hears(a, waitFor, sleep, "Bashir");
  step("Bashir mutes");
  await b.page.getByRole("button", { name: "Mute", exact: true }).first().click();
  await reloadAndRejoin(a, { ...t, shot: null });
  await hears(b, waitFor, sleep, "Alice after her rejoin");
  step("Bashir unmutes");
  await b.page.getByRole("button", { name: "Unmute", exact: true }).first().click();
  await hears(a, waitFor, sleep, "Bashir unmuted");
  await hears(b, waitFor, sleep, "Alice still");
}, { timeout: 420000 });
