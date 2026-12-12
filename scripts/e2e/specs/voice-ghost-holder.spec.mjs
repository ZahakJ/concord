// A node in a call's room with no running page behind it. A suspended phone
// tab kept its event stream attached, so its node went on announcing itself:
// the caller saw the person "in the call" and connecting forever, the call
// counted as answered without ringing, and no other window or device of the
// account could take it. These prove the page's liveness report ends such a
// call, that presence alone answers nothing, that an own device with no
// connection does not silence the ring, that a sibling window stops ringing
// when one answers, and that a peer no offer reaches leaves the stage.
import { test } from "../harness.mjs";

const bar = (app) => app.page.locator(".voice-bar, .voice-line");
const ringCard = (app) => app.page.locator(".ring-card:not(.invite)");
const callButton = (app) => app.page.getByRole("button", { name: /^(Start a call|Live · Join)$/ }).first();
const livePcs = (app) => app.page.evaluate(() => (window.__pcs || []).filter((p) => p.connectionState !== "closed").length);
const records = async (peer, dm) => (await peer.messages(dm.channelId)).filter((m) => /^call/.test(m.kind)).map((m) => `${m.kind}:${m.content}`);

async function pair(world) {
  const [alice, bashir] = await world.peers(2);
  await world.guild({ name: "Calls", members: [alice, bashir] });
  const dm = await world.dm(alice, bashir);
  return { alice, bashir, dm };
}

async function startCall(app, name) {
  await app.openDM(name);
  await app.page.getByRole("button", { name: "Start a call" }).click();
  await bar(app).waitFor({ timeout: 30000 });
}

// Stops the page's JavaScript and leaves its sockets open: what a phone
// browser does to a tab it suspends, as far as the node can tell.
async function freeze(app) {
  const cdp = await app.ctx.newCDPSession(app.page);
  await cdp.send("Debugger.enable");
  await cdp.send("Debugger.pause");
  return () => cdp.send("Debugger.resume").catch(() => {});
}

test("a page that stops running does not go on holding the call", async ({ world, assert, step, waitFor, shot }) => {
  const { alice, bashir, dm } = await pair(world);
  const a = await alice.open({ viewport: "laptop", watchMedia: true });
  const pc = await bashir.open({ viewport: "laptop", watchMedia: true });
  const phone = await bashir.open({ viewport: "phone", watchMedia: true });

  step("Alice calls, Bashir answers in his phone's browser");
  await startCall(a, "Bashir");
  await ringCard(phone).waitFor({ timeout: 45000 });
  await ringCard(phone).getByRole("button", { name: "Answer" }).click();
  await a.waitForMedia("audio");

  step("the phone suspends the tab: its node gives the room up, and Alice is told he left");
  const resume = await freeze(phone);
  await a.page.getByText("Bashir left the call").and(a.page.locator(":not(.sr-only)")).first().waitFor({ timeout: 60000 });
  assert.equal(await bar(a).count(), 1, "Alice is still in the call, as when anyone leaves a 1:1");
  await waitFor(async () => (await bashir.rpc("VoiceHeldElsewhere", "probe")) === "", {
    timeout: 30000,
    message: "Bashir's node to stop holding the call",
  });
  await shot(a, "after the frozen page was dropped");

  step("Bashir's PC can take the call the phone dropped: it is not refused, and they hear each other");
  // The call the frozen page lost rings the pages that are still here, while
  // the caller is in the room; answering there or Live · Join both take it.
  await pc.openDM("Alice");
  await ringCard(pc).getByRole("button", { name: "Answer" }).or(pc.page.getByRole("button", { name: "Live · Join" })).first().click({ timeout: 30000 });
  await bar(pc).waitFor({ timeout: 30000 });
  await a.waitForMedia("audio");
  await pc.waitForMedia("audio");
  assert.equal((await pc.page.getByText("You're already in this call in another window").count()), 0, "the PC was not refused");

  step("both leave; Alice calls again: it rings Bashir's PC");
  await pc.page.getByRole("button", { name: "End call" }).first().click();
  await bar(pc).waitFor({ state: "detached", timeout: 15000 });
  await a.page.getByRole("button", { name: "End call" }).first().click();
  await bar(a).waitFor({ state: "detached", timeout: 15000 });
  await a.openDM("Bashir");
  await waitFor(async () => (await callButton(a).getAttribute("aria-label")) === "Start a call", {
    timeout: 30000,
    message: "Alice's DM to stop showing a live call",
  });
  await callButton(a).click();
  await bar(a).waitFor({ timeout: 30000 });
  await ringCard(pc).waitFor({ timeout: 45000 });
  assert.deepEqual((await records(alice, dm)).filter((r) => r.startsWith("call-missed")), [], "no missed call was recorded");
  await resume();
}, { timeout: 420000 });

test("a second window stops ringing the moment the first answers", async ({ world, step, waitFor }) => {
  const { alice, bashir } = await pair(world);
  const a = await alice.open({ viewport: "laptop", watchMedia: true });
  const pc = await bashir.open({ viewport: "laptop", watchMedia: true });
  const phone = await bashir.open({ viewport: "phone", watchMedia: true });
  await startCall(a, "Bashir");
  await ringCard(pc).waitFor({ timeout: 45000 });
  await ringCard(phone).waitFor({ timeout: 45000 });

  step("the phone window answers; the PC window's ring card goes at once");
  await ringCard(phone).getByRole("button", { name: "Answer" }).click();
  await ringCard(pc).waitFor({ state: "detached", timeout: 5000 });
  await a.waitForMedia("audio");

  step("and it stays gone while the call goes on, through several heartbeats");
  await waitFor(async () => /Voice connected/.test(await bar(a).innerText()), { timeout: 30000, message: "Alice connected" });
  for (let i = 0; i < 4; i++) {
    await new Promise((r) => setTimeout(r, 3000));
    if (await ringCard(pc).count()) throw new Error("the PC window rang again for a call its own node is in");
  }
}, { timeout: 300000 });

test("a node in the room with nobody behind it answers nothing and silences nothing", async ({ world, assert, step, waitFor, sleep, shot }) => {
  const [alice, bashir] = await world.peers(2);
  const ghost = await world.linkDevice(bashir, { name: "BashirPhone" });
  await world.guild({ name: "Calls", members: [alice, bashir] });
  const dm = await world.dm(alice, bashir);
  await waitFor(async () => (await ghost.guilds()).some((x) => x.id === dm.id), {
    timeout: 120000,
    interval: 1000,
    message: "Bashir's second device to hold the DM",
  });
  const a = await alice.open({ viewport: "laptop", watchMedia: true });
  const pc = await bashir.open({ viewport: "laptop", watchMedia: true });

  step("Bashir's second device sits in the DM's room with no page and no connection");
  await ghost.rpc("JoinVoice", dm.channelId);
  // It says it has no connection, as a page-less shell would.
  await ghost.rpc("VoiceBeat", "", 0);
  // Long enough that it cannot be a device still placing or answering a call.
  await sleep(42000);

  step("Alice joins: presence alone does not make it a connected call");
  await a.openDM("Bashir");
  await callButton(a).click();
  await bar(a).waitFor({ timeout: 30000 });
  for (let i = 0; i < 4; i++) {
    assert.doesNotMatch(await bar(a).innerText(), /Voice connected|\d:\d\d/, "no connection yet, so not connected and no clock");
    await sleep(500);
  }

  step("Bashir's PC rings although his own device is in the room, and answers");
  await ringCard(pc).waitFor({ timeout: 20000 });
  await shot(pc, "ringing beside an own ghost device");
  await ringCard(pc).getByRole("button", { name: "Answer" }).click();
  await a.waitForMedia("audio");
  await pc.waitForMedia("audio");
  await waitFor(async () => /Voice connected[\s\S]*\d:\d\d/.test(await bar(a).innerText()), {
    timeout: 30000,
    message: "Alice's bar to say connected with a clock, now that a connection is up",
  });

  step("the device no offer reaches leaves both stages");
  for (const app of [a, pc]) {
    await waitFor(async () => (await livePcs(app)) === 1, {
      timeout: 120000,
      interval: 1000,
      message: `${app.peer.name} to drop the connection to the ghost`,
    });
    assert.equal(await app.page.locator(".conn", { hasText: /Connecting|Couldn't connect/ }).count(), 0, "no stuck tile");
  }
  await a.waitForMedia("audio");
  await pc.waitForMedia("audio");
  await shot(a, "ghost dropped from the stage");

  step("Alice hangs up: one call is recorded, for the time it was really connected");
  await a.page.getByRole("button", { name: "End call" }).first().click();
  await bar(a).waitFor({ state: "detached", timeout: 15000 });
  await waitFor(async () => (await records(alice, dm)).length === 1, { timeout: 15000, message: "Alice's call record" });
  assert.match((await records(alice, dm))[0], /^call:ended:\d+$/);
}, { timeout: 600000 });

test("a call into a room that never connects ends by itself and records no call", async ({ world, assert, step, waitFor, sleep }) => {
  const [alice, bashir] = await world.peers(2);
  await world.guild({ name: "Calls", members: [alice, bashir] });
  const dm = await world.dm(alice, bashir);
  const a = await alice.open({ viewport: "laptop", watchMedia: true });

  step("Bashir's node is in the room with no page at all");
  await bashir.rpc("JoinVoice", dm.channelId);
  await sleep(4000);
  await a.openDM("Bashir");
  await callButton(a).click();
  await bar(a).waitFor({ timeout: 30000 });
  await waitFor(async () => /Connecting…/.test(await bar(a).innerText()), { timeout: 15000, message: "Alice's bar to say Connecting…" });

  step("no connection ever comes up: Alice's side leaves, told why, with nothing recorded as a call");
  await bar(a).waitFor({ state: "detached", timeout: 100000 });
  await a.page.getByText("Couldn't connect the call with Bashir").first().waitFor({ timeout: 10000 });
  assert.deepEqual((await records(alice, dm)).filter((r) => r.startsWith("call:")), [], "no answered call was recorded");
}, { timeout: 300000 });
