// Leaving a call and joining it again must leave both people hearing each
// other. Reported live: after a leave and a rejoin the one who rejoined heard
// the other, and was not heard. Bytes arriving prove nothing here (a muted or
// silent track still sends packets), so these read the received audio's energy.
import { test } from "../harness.mjs";

const room = (app, name) => app.page.locator(".channel", { hasText: name }).first();
const bar = (app) => app.page.locator(".voice-bar, .voice-line");
const ringCard = (app) => app.page.locator(".ring-card:not(.invite)");

// Sound received over the live connections: total energy and packets.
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

// Resolves once `app` is receiving audible sound: energy grows across a window.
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

async function joinRoom(app) {
  await app.openGuild("Studio");
  await room(app, "Lounge").click();
  await bar(app).waitFor({ timeout: 45000 });
}
const leave = async (app) => {
  await app.page.getByRole("button", { name: /^(Leave voice|Disconnect|Leave call|End call)$/ }).first().click();
  await bar(app).waitFor({ state: "detached", timeout: 15000 });
};

async function studio(world, prefs) {
  const [alice, bashir] = await world.peers(2);
  await world.guild({ name: "Studio", members: [alice, bashir], channels: [{ name: "Lounge", type: "voice" }] });
  const a = await alice.open({ viewport: "laptop", watchMedia: true, unlock: false });
  if (prefs) {
    await a.ctx.addInitScript((p) => {
      try {
        const cur = JSON.parse(localStorage.getItem("concord.prefs") || "{}");
        localStorage.setItem("concord.prefs", JSON.stringify({ ...cur, ...p }));
      } catch {}
    }, prefs);
  }
  await a.unlock();
  const b = await bashir.open({ viewport: "laptop", watchMedia: true });
  return { alice, bashir, a, b };
}

async function leaveAndRejoin({ a, b }, { waitFor, sleep, step }, pause) {
  await joinRoom(a);
  await joinRoom(b);
  await hears(b, waitFor, sleep, "Alice");
  await hears(a, waitFor, sleep, "Bashir");
  for (let round = 1; round <= 2; round++) {
    step(`Alice leaves and joins again (${round}), ${pause ? `after ${pause} ms` : "at once"}`);
    await leave(a);
    if (pause) await sleep(pause);
    await room(a, "Lounge").click();
    await bar(a).waitFor({ timeout: 45000 });
    await hears(a, waitFor, sleep, "Bashir");
    await hears(b, waitFor, sleep, "Alice after her rejoin");
  }
}

test("leave and rejoin a voice channel: both still hear each other", async (t) => {
  await leaveAndRejoin(await studio(t.world), t, 4000);
}, { timeout: 420000 });

test("leave and rejoin at once: both still hear each other", async (t) => {
  await leaveAndRejoin(await studio(t.world), t, 0);
}, { timeout: 420000 });

test("leave and rejoin with the mic chain on (boost, gate, noise reduction)", async (t) => {
  await leaveAndRejoin(await studio(t.world, { micGain: 1.5, micGate: 0.01, micNr: "low" }), t, 1500);
}, { timeout: 420000 });

test("a 1:1: the one who left rejoins the live call, and both hear each other", async ({ world, step, waitFor, sleep }) => {
  const [alice, bashir] = await world.peers(2);
  await world.guild({ name: "Calls", members: [alice, bashir] });
  await world.dm(alice, bashir);
  const a = await alice.open({ viewport: "laptop", watchMedia: true });
  const b = await bashir.open({ viewport: "laptop", watchMedia: true });
  await a.openDM("Bashir");
  await a.page.getByRole("button", { name: "Start a call" }).click();
  await bar(a).waitFor({ timeout: 30000 });
  await ringCard(b).waitFor({ timeout: 45000 });
  await ringCard(b).getByRole("button", { name: "Answer" }).click();
  await hears(b, waitFor, sleep, "Alice");
  await hears(a, waitFor, sleep, "Bashir");
  for (const pause of [4000, 300]) {
    step(`Alice leaves; Bashir stays; Alice rejoins the live call after ${pause} ms`);
    await leave(a);
    await sleep(pause);
    if (await bar(b).count() !== 1) throw new Error("Bashir's call ended when Alice left");
    await a.page.getByRole("button", { name: "Live · Join" }).first().click();
    await bar(a).waitFor({ timeout: 30000 });
    await hears(a, waitFor, sleep, "Bashir");
    await hears(b, waitFor, sleep, "Alice after her rejoin");
  }
}, { timeout: 420000 });

test("a 1:1 ended by both and called again rings, and both hear each other", async ({ world, step, waitFor, sleep }) => {
  const [alice, bashir] = await world.peers(2);
  await world.guild({ name: "Calls", members: [alice, bashir] });
  await world.dm(alice, bashir);
  const a = await alice.open({ viewport: "laptop", watchMedia: true });
  const b = await bashir.open({ viewport: "laptop", watchMedia: true });
  await a.openDM("Bashir");
  for (let round = 1; round <= 3; round++) {
    step(`call ${round}`);
    await a.page.getByRole("button", { name: "Start a call" }).click();
    await bar(a).waitFor({ timeout: 30000 });
    await ringCard(b).waitFor({ timeout: 45000 });
    await ringCard(b).getByRole("button", { name: "Answer" }).click();
    await hears(b, waitFor, sleep, "Alice");
    await hears(a, waitFor, sleep, "Bashir");
    // The one who leaves first alternates; the other is the last one out.
    const [first, last] = round % 2 ? [a, b] : [b, a];
    await leave(first);
    await sleep(1000);
    await leave(last);
    await sleep(round === 2 ? 300 : 2500);
  }
}, { timeout: 420000 });
