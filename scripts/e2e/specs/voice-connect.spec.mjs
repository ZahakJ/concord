// A fresh 1:1 between two people on two nodes, answered from the ring, must
// reach a working connection: ICE completes on both sides, the bar stops
// saying "Connecting…", and each hears the other. The plain case, and the
// ways the first seconds of a real call go wrong: both dialling at once, a
// microphone slow to open, a node that has just restarted, and signalling
// that is lost in one direction for a while.
import fs from "node:fs";
import path from "node:path";
import { test } from "../harness.mjs";

const bar = (app) => app.page.locator(".voice-bar");
const ringCard = (app) => app.page.locator(".ring-card:not(.invite)");

async function pair(world) {
  const [alice, bashir] = await world.peers(2);
  await world.guild({ name: "Calls", members: [alice, bashir] });
  await world.dm(alice, bashir);
  return { alice, bashir };
}

const ice = (app) =>
  app.page.evaluate(() => (window.__pcs || []).filter((pc) => pc.connectionState !== "closed").map((pc) => pc.iceConnectionState));

// Both ends connected, by every measure the report was about.
async function connects(a, b, { waitFor, assert }, timeout = 30000) {
  const t0 = Date.now();
  for (const app of [a, b]) {
    await waitFor(async () => (await ice(app)).some((s) => s === "connected" || s === "completed"), {
      timeout,
      message: `ICE to complete on ${app.peer.name}'s side`,
    });
    await waitFor(async () => /Voice connected/.test(await bar(app).innerText()), {
      timeout,
      message: `${app.peer.name}'s bar to stop saying Connecting…`,
    });
  }
  await a.waitForMedia("audio");
  await b.waitForMedia("audio");
  assert.equal(await a.page.getByText("Connecting…").count(), 0, "nothing on the caller's screen still says Connecting…");
  assert.equal(await b.page.getByText("Connecting…").count(), 0, "nothing on the callee's screen still says Connecting…");
  return Date.now() - t0;
}

async function ringAndAnswer(a, b) {
  await a.openDM("Bashir");
  await a.page.getByRole("button", { name: "Start a call" }).click();
  await bar(a).waitFor({ timeout: 30000 });
  await ringCard(b).waitFor({ timeout: 45000 });
  await ringCard(b).getByRole("button", { name: "Answer" }).click();
}

// Swallows this page's outgoing signalling while window.__dropSignals is true:
// the RPC reports success and the blob goes nowhere, which is what a write on
// a connection that has died without saying so looks like from here.
async function lossySignals(app) {
  await app.page.evaluate(() => {
    const real = window.fetch.bind(window);
    window.__dropSignals = false;
    window.__dropped = 0;
    window.fetch = (url, init) => {
      if (window.__dropSignals && typeof init?.body === "string" && init.body.includes('"RelaySignal"')) {
        window.__dropped++;
        return Promise.resolve(new Response(JSON.stringify({ result: null }), { status: 200, headers: { "Content-Type": "application/json" } }));
      }
      return real(url, init);
    };
  });
}
const dropping = (app, on) => app.page.evaluate((v) => (window.__dropSignals = v), on);

test("a fresh 1:1 answered from the ring connects", async ({ world, assert, waitFor, shot }) => {
  const { alice, bashir } = await pair(world);
  const a = await alice.open({ viewport: "laptop", watchMedia: true });
  const b = await bashir.open({ viewport: "laptop", watchMedia: true });
  await ringAndAnswer(a, b);
  await connects(a, b, { waitFor, assert });
  await shot(b, "answered and connected");
  // The liveness beat runs in a worker on both sides. The worker is built
  // from a Blob and never fetched from the core's port (1618a9ee, K3), so it
  // is the page's policy that must let a blob: worker start: if it refused,
  // the beat would fall back to the page's own timer, which a hidden page
  // slows to once a minute.
  for (const app of [a, b]) {
    await waitFor(async () => app.page.workers().some((w) => w.url().startsWith("blob:")), {
      timeout: 10000,
      message: `${app.peer.name}'s beat worker to be running`,
    });
  }
  // The local call log (internal/calllog) recorded the call on both sides:
  // the connection, its states and the pair it settled on, by kind. Never an
  // address, a peer ID, a candidate line or an SDP.
  for (const app of [a, b]) {
    const file = path.join(app.peer.home, "calls.log");
    let lines = [];
    await waitFor(
      async () => {
        lines = fs.existsSync(file) ? fs.readFileSync(file, "utf8").trim().split("\n").filter(Boolean) : [];
        return lines.some((l) => JSON.parse(l).ev === "pair");
      },
      { timeout: 10000, message: `${app.peer.name}'s call log to record the selected pair` },
    );
    const evs = new Set(lines.map((l) => JSON.parse(l).ev));
    for (const ev of ["call.start", "pc.new", "pc.state", "ice.state", "pair"]) assert.ok(evs.has(ev), `${app.peer.name}'s call log has ${ev}: ${[...evs]}`);
    const text = lines.join("\n");
    assert.doesNotMatch(text, /\b\d{1,3}(\.\d{1,3}){3}\b/, `no IPv4 address in ${app.peer.name}'s call log`);
    assert.doesNotMatch(text, /12D3Koo|candidate:|a=fingerprint|ice-pwd|ice-ufrag/, `no peer ID, candidate line or SDP in ${app.peer.name}'s call log`);
    assert.equal(fs.statSync(file).mode & 0o777, 0o600, `${app.peer.name}'s call log is owner-only`);
  }
});

test("both call each other at the same moment: one call, connected", async ({ world, assert, waitFor }) => {
  const { alice, bashir } = await pair(world);
  const a = await alice.open({ viewport: "laptop", watchMedia: true });
  const b = await bashir.open({ viewport: "laptop", watchMedia: true });
  await a.openDM("Bashir");
  await b.openDM("Alice");
  await Promise.all([
    a.page.getByRole("button", { name: "Start a call" }).click(),
    b.page.getByRole("button", { name: "Start a call" }).click(),
  ]);
  await bar(a).waitFor({ timeout: 30000 });
  await bar(b).waitFor({ timeout: 30000 });
  await connects(a, b, { waitFor, assert });
  assert.equal(await ringCard(a).count(), 0, "nobody is still being rung");
  assert.equal(await ringCard(b).count(), 0, "nobody is still being rung");
});

test("the callee's microphone is slow to open: the call still connects", async ({ world, assert, waitFor }) => {
  const { alice, bashir } = await pair(world);
  const a = await alice.open({ viewport: "laptop", watchMedia: true });
  const b = await bashir.open({ viewport: "laptop", watchMedia: true });
  // A permission prompt, or a sound server waking a device: several seconds.
  await b.page.evaluate(() => {
    const real = navigator.mediaDevices.getUserMedia.bind(navigator.mediaDevices);
    navigator.mediaDevices.getUserMedia = async (c) => {
      await new Promise((r) => setTimeout(r, 8000));
      return real(c);
    };
  });
  await ringAndAnswer(a, b);
  await bar(b).waitFor({ timeout: 30000 });
  await connects(a, b, { waitFor, assert });
});

test("the caller's node has just restarted: the call still connects", async ({ world, assert, waitFor }) => {
  const { alice, bashir } = await pair(world);
  const b = await bashir.open({ viewport: "laptop", watchMedia: true });
  await alice.restart(); // closes her pages too: she opens the app again and calls
  const a = await alice.open({ viewport: "laptop", watchMedia: true });
  await ringAndAnswer(a, b);
  await connects(a, b, { waitFor, assert }, 45000);
});

for (const who of ["callee", "caller"]) {
  test(`the ${who}'s signalling is lost for the first seconds: the call connects once it gets through`, async ({ world, assert, waitFor, sleep, step }) => {
    const { alice, bashir } = await pair(world);
    const a = await alice.open({ viewport: "laptop", watchMedia: true });
    const b = await bashir.open({ viewport: "laptop", watchMedia: true });
    const lossy = who === "callee" ? b : a;
    await lossySignals(lossy);
    await dropping(lossy, true);
    await ringAndAnswer(a, b);
    await bar(b).waitFor({ timeout: 30000 });
    step(`nothing the ${who} sends arrives for 30 s, past the point where the mesh stops promising`);
    await sleep(30000);
    assert.ok((await lossy.page.evaluate(() => window.__dropped)) > 0, "signalling was being lost");
    // The whole connection, not ICE alone: one side can finish its ICE checks
    // on the strength of the other's offer while its own answer is going
    // nowhere, and that is not a call.
    for (const app of [a, b]) {
      const up = await app.page.evaluate(() => (window.__pcs || []).some((pc) => pc.connectionState === "connected"));
      assert.ok(!up, `no connection on ${app.peer.name}'s side while the signalling was lost`);
    }
    step("the path heals: the call connects without anybody touching it");
    await dropping(lossy, false);
    const took = await connects(a, b, { waitFor, assert }, 45000);
    step(`connected ${Math.round(took / 1000)} s after the signalling came back`);
  }, { timeout: 240000 });
}

// The live report came and went: one call hung on "Connecting…", the next
// connected. So the same two people call each other over and over, with the
// timing a person gives it (who calls, how soon it is answered, who hangs up,
// how soon the next call follows), and every one of them must connect.
// E2E_CALL_ROUNDS sets how many (default 6; the flake hunt runs it at 24+).
test("call after call between the same two people: every one connects", async ({ world, assert, waitFor, sleep, step }) => {
  const rounds = Number(process.env.E2E_CALL_ROUNDS || 6);
  const { alice, bashir } = await pair(world);
  const a = await alice.open({ viewport: "laptop", watchMedia: true });
  const b = await bashir.open({ viewport: "laptop", watchMedia: true });
  await a.openDM("Bashir");
  await b.openDM("Alice");
  // Deterministic "random": the same run every time, so a failure repeats.
  let seed = 7;
  const rnd = (max) => ((seed = (seed * 1103515245 + 12345) & 0x7fffffff), seed % max);
  const took = [];
  const unrung = [];
  for (let i = 0; i < rounds; i++) {
    const [caller, callee] = i % 3 === 2 ? [b, a] : [a, b];
    const answerAfter = rnd(4000);
    const talk = rnd(3000);
    const gap = rnd(7000);
    const enderFirst = rnd(2) ? caller : callee;
    step(`round ${i + 1}: ${caller.peer.name} calls, answered after ${answerAfter} ms`);
    await caller.page.getByRole("button", { name: "Start a call" }).click({ timeout: 30000 });
    await bar(caller).waitFor({ timeout: 30000 });
    // No ring is its own failure, counted and reported at the end, so the
    // rounds after it still run: the person does what a person does, and
    // joins the call the header shows as live.
    const rang = await ringCard(callee).waitFor({ timeout: 15000 }).then(() => true, () => false);
    await sleep(answerAfter);
    if (rang) await ringCard(callee).getByRole("button", { name: "Answer" }).click();
    else {
      unrung.push(i + 1);
      await callee.page.getByRole("button", { name: "Live · Join" }).first().click({ timeout: 30000 });
    }
    took.push(await connects(caller, callee, { waitFor, assert }));
    await sleep(talk);
    const enderLast = enderFirst === caller ? callee : caller;
    await enderFirst.page.getByRole("button", { name: "End call" }).first().click();
    await bar(enderFirst).waitFor({ state: "detached", timeout: 15000 });
    // The other side: ended for it too (an older build), or still in the
    // call it now leaves.
    await sleep(rnd(1500));
    if (await bar(enderLast).count()) {
      await enderLast.page.getByRole("button", { name: "End call" }).first().click().catch(() => {});
      await bar(enderLast).waitFor({ state: "detached", timeout: 15000 });
    }
    await sleep(gap);
  }
  step(`connect times (ms): ${took.join(" ")}`);
  assert.deepEqual(unrung, [], "every call rang the person called");
}, { timeout: 1800000 });
