// The call matrix, one-to-one DM calls: every way a DM call can be answered,
// refused, missed, crossed, raced and restarted ends with the right people in
// the call, the right voices heard (each page speaks its own tone; see
// scripts/e2e/callkit.mjs) and nothing left behind.
import { test } from "../harness.mjs";
import {
  answer,
  bar,
  callFromHeader,
  callLine,
  decline,
  expectBar,
  expectHeard,
  expectRooms,
  fixme,
  hangUp,
  joinBanner,
  noTwoCalls,
  open,
  ringCard,
  startDMCall,
  stayQuiet,
  teardown,
  waitingFor,
} from "../callkit.mjs";

async function setup(world, n = 2) {
  const peers = await world.peers(n);
  await world.guild({ name: "Calls", members: peers });
  const dm = await world.dm(peers[0], peers[1]);
  return { peers, dm };
}

test("1a: Alice calls Bashir in their DM and he answers", async ({ world, assert, step, shot }) => {
  const { peers, dm } = await setup(world, 3);
  const [alice, bashir] = peers;
  const [a, b, c] = await Promise.all(peers.map((p) => open(p)));

  step("Alice calls: she is Calling…, Bashir alone is rung, by name");
  await startDMCall(a, "Bashir");
  await expectBar(a, /Calling…/);
  await ringCard(b).waitFor({ timeout: 45000 });
  assert.match(await ringCard(b).innerText(), /Alice[\s\S]*is calling you/);
  assert.equal(await ringCard(c).count(), 0, "Chen is not rung for somebody else's DM");
  assert.equal(await ringCard(a).count(), 0, "the caller is not rung by her own call");

  step("Bashir answers: both connected, each hears the other and nobody else");
  await answer(b);
  await expectHeard(a, ["Bashir"]);
  await expectHeard(b, ["Alice"]);
  await expectHeard(c, [], { hold: 0 });
  await expectBar(a, /Voice connected/);
  await expectBar(b, /Voice connected/);
  assert.equal(await ringCard(b).count(), 0, "the ring card is gone once answered");
  await expectRooms([alice, bashir], peers, { [dm.channelId]: ["Alice", "Bashir"] });
  await noTwoCalls(peers, peers);
  await shot(b, "answered");

  step("Alice hangs up, then Bashir: the call is over everywhere");
  await teardown([a, b, c], peers);
});

// The owner's rule (2026-12-12): a decline does not end the caller's room.
// Alice stays in it, told she is waiting for Bashir; Bashir is offered the
// call back as a "Join call" banner, and joining from it rings nobody.
fixme("1b: Bashir declines Alice's DM call; her room stays, and he can join it without a ring", async ({ world, step }) => {
  const { peers, dm } = await setup(world);
  const [a, b] = await Promise.all(peers.map((p) => open(p)));

  await startDMCall(a, "Bashir");
  await ringCard(b).waitFor({ timeout: 45000 });
  step("Bashir declines: Alice is still in her room, waiting for him; nobody hears anything");
  await decline(b);
  await callLine(a, "Bashir declined").waitFor({ timeout: 30000 });
  await waitingFor(a, "Bashir").waitFor({ timeout: 30000 });
  if (!(await bar(a).count())) throw new Error("the decline ended Alice's room");
  if (await bar(b).count()) throw new Error("declining put Bashir in the call");
  await expectRooms(peers, peers, { [dm.channelId]: ["Alice"] });
  await expectHeard(a, [], { hold: 0 });

  step("Bashir changes his mind: Join call from the banner, and nobody is rung");
  await b.openDM("Alice");
  await joinBanner(b).click({ timeout: 30000 });
  await bar(b).waitFor({ timeout: 30000 });
  await expectHeard(a, ["Bashir"]);
  await expectHeard(b, ["Alice"]);
  await stayQuiet([a, b], 6000);
  await teardown([a, b], peers);
}, {}, "decline ends the caller's room; reported to the voice builder");

test("1b': a declined DM call is not joined by the decline, and leaves no audio", async ({ world, step }) => {
  const { peers } = await setup(world);
  const [a, b] = await Promise.all(peers.map((p) => open(p)));
  await startDMCall(a, "Bashir");
  await ringCard(b).waitFor({ timeout: 45000 });
  step("Bashir declines: he is in no call, Alice is told, nobody hears anything");
  await decline(b);
  await callLine(a, "Bashir declined").waitFor({ timeout: 30000 });
  if (await bar(b).count()) throw new Error("declining put Bashir in the call");
  await expectHeard(a, [], { hold: 0 });
  await expectHeard(b, [], { hold: 0 });
  await stayQuiet([b], 6000);
  await teardown([a, b], peers);
});

// The owner's rule (2026-12-12): leaving a DM call does not end it for the
// other. Bashir, still in it, sees "Waiting for Alice"; Alice gets a "Join
// call" banner, and going back through it rings nobody.
fixme("1e: Alice leaves the DM call; Bashir waits for her and she rejoins from the banner without a ring", async ({ world, step }) => {
  const { peers, dm } = await setup(world);
  const [a, b] = await Promise.all(peers.map((p) => open(p)));
  await startDMCall(a, "Bashir");
  await ringCard(b).waitFor({ timeout: 45000 });
  await answer(b);
  await expectHeard(a, ["Bashir"]);

  step("Alice hangs up: Bashir is still in the call, waiting for her, hearing nobody");
  await hangUp(a);
  await waitingFor(b, "Alice").waitFor({ timeout: 30000 });
  await expectHeard(b, [], { hold: 0 });
  await expectRooms(peers, peers, { [dm.channelId]: ["Bashir"] });

  step("Alice rejoins from the Join call banner: no ring anywhere, both hear each other");
  await a.openDM("Bashir");
  await joinBanner(a).click({ timeout: 30000 });
  await bar(a).waitFor({ timeout: 30000 });
  await stayQuiet([a, b], 4000);
  await expectHeard(a, ["Bashir"]);
  await expectHeard(b, ["Alice"]);
  await expectBar(b, /Voice connected/);
  await teardown([a, b], peers);
}, {}, "Waiting for / Join call banner not on main yet; reported to the voice builder");

test("1c: Bashir ignores Alice's DM call until it rings out", async ({ world, assert, step }) => {
  const { peers } = await setup(world);
  const [a, b] = await Promise.all(peers.map((p) => open(p)));

  await startDMCall(a, "Bashir");
  await ringCard(b).waitFor({ timeout: 45000 });
  const rangAt = Date.now();
  step("nobody answers: both sides stop on the same clock, and nobody is left in the room");
  await bar(a).waitFor({ state: "detached", timeout: 75000 });
  await ringCard(b).waitFor({ state: "detached", timeout: 30000 });
  const rang = (Date.now() - rangAt) / 1000;
  assert.ok(rang < 60, `rang for ${rang}s`);
  await callLine(a, "You called — no answer").waitFor({ timeout: 30000 });
  await stayQuiet([a, b], 6000);
  await teardown([a, b], peers);
});

test("1d: Alice calls Bashir while he is offline, and he sees it when he is back", async ({ world, step, waitFor }) => {
  const { peers } = await setup(world);
  const [alice, bashir] = peers;
  await bashir.stop();
  const a = await open(alice);
  await waitFor(
    async () => {
      const g = (await alice.guilds()).find((x) => x.kind === "dm" && x.dmPeer === bashir.fingerprint);
      return g && !g.dmPeerOnline;
    },
    { timeout: 90000, message: "Bashir to show offline" },
  );
  step("Alice calls: her bar says They're offline, and nothing is heard");
  await startDMCall(a, "Bashir");
  await expectBar(a, /They're offline/);
  await expectHeard(a, [], { hold: 0 });
  await hangUp(a);

  step("Bashir comes back: a missed call, and no ring for a call that is over");
  await bashir.start();
  await bashir.unlock();
  const b = await open(bashir);
  await b.openDM("Alice");
  await callLine(b, "Missed call from Alice").waitFor({ timeout: 60000 });
  await stayQuiet([b], 6000);
  await teardown([a, b], peers);
});

// Case 2: both press call at the same moment. The DM has one room, so the two
// dials are one call: no second call, no ring left sounding, no deadlock of
// two people each "Calling…" the other.
test("2a: crossing calls — Alice and Bashir call each other at the same instant", async ({ world, step, shot }) => {
  const { peers, dm } = await setup(world);
  const [a, b] = await Promise.all(peers.map((p) => open(p)));
  await a.openDM("Bashir");
  await b.openDM("Alice");

  step("both press Start a call together");
  await Promise.all([callFromHeader(a), callFromHeader(b)]);
  await bar(a).waitFor({ timeout: 30000 });
  await bar(b).waitFor({ timeout: 30000 });

  step("it is one call: connected, each hears the other, nobody is rung");
  await expectHeard(a, ["Bashir"]);
  await expectHeard(b, ["Alice"]);
  await expectBar(a, /Voice connected/);
  await expectBar(b, /Voice connected/);
  await stayQuiet([a, b], 6000);
  await expectRooms(peers, peers, { [dm.channelId]: ["Alice", "Bashir"] });
  await shot(a, "crossed");
  await teardown([a, b], peers);
});

test("2b: crossing calls — Bashir is being rung and calls Alice back from the header instead of answering", async ({ world, step }) => {
  const { peers, dm } = await setup(world);
  const [a, b] = await Promise.all(peers.map((p) => open(p)));

  await startDMCall(a, "Bashir");
  await ringCard(b).waitFor({ timeout: 45000 });
  step("Bashir opens the DM and presses its call button: he joins Alice's call");
  await b.openDM("Alice");
  await callFromHeader(b);
  await bar(b).waitFor({ timeout: 30000 });
  await expectHeard(a, ["Bashir"]);
  await expectHeard(b, ["Alice"]);
  await expectBar(a, /Voice connected/);
  await expectBar(b, /Voice connected/);
  await stayQuiet([a, b], 6000);
  await expectRooms(peers, peers, { [dm.channelId]: ["Alice", "Bashir"] });
  await teardown([a, b], peers);
});

// Case 9: the caller gives up at the very moment the callee answers. Either
// outcome is honest — they connect, or the call is over for both — but a
// callee left alone in a dead room ("Connecting…" to nobody), or a ring that
// turns round and rings the caller, is not.
// Fails on main 2026-12-12: Bashir's answer becomes a new call that rings
// Alice back; reported to the voice builder (agent a9fd3670248afe5ff).
fixme("9: Alice hangs up while Bashir is answering", async ({ world, step, sleep, waitFor, log }) => {
  const { peers } = await setup(world);
  const [a, b] = await Promise.all(peers.map((p) => open(p)));

  await startDMCall(a, "Bashir");
  await ringCard(b).waitFor({ timeout: 45000 });
  await sleep(1500);
  step("Answer and End call in the same instant");
  const hang = a.page.getByRole("button", { name: /^(End call|Leave call)$/ }).first();
  const ans = ringCard(b).getByRole("button", { name: "Answer" });
  await Promise.all([hang.click(), ans.click()]);
  await bar(a).waitFor({ state: "detached", timeout: 20000 });

  step("Bashir is not left in a dead call, and nobody is rung: not the caller, not the callee");
  // The answer is still on its way into the room for a moment; give it time
  // to have its say before looking.
  await sleep(3000);
  await stayQuiet([a, b], 8000);
  await waitFor(async () => (await bar(b).count()) === 0, {
    timeout: 30000,
    message: "Bashir's call to end once the caller has gone",
  });
  log("Bashir's call ended after the race");
  await teardown([a, b], peers);
}, {}, "the answer rings the caller back; reported to the voice builder");

// Case 11: the callee's whole app (core and page) restarts mid-call. The caller
// holds the call behind Reconnecting…; the callee comes back and rejoins from
// the conversation, and they hear each other again in the same call.
test("11: Bashir's app restarts mid-call and he rejoins", async ({ world, step, waitFor, shot }) => {
  const { peers, dm } = await setup(world);
  const [alice, bashir] = peers;
  const a = await open(alice);
  let b = await open(bashir);

  await startDMCall(a, "Bashir");
  await ringCard(b).waitFor({ timeout: 45000 });
  await answer(b);
  await expectHeard(a, ["Bashir"]);
  await expectHeard(b, ["Alice"]);

  step("Bashir's app restarts: Alice is still in the call, hearing nobody");
  await bashir.restart();
  await expectHeard(a, [], { hold: 0, timeout: 30000 });
  if (!(await bar(a).count())) throw new Error("Alice's call ended while Bashir's app restarted");
  await shot(a, "other side restarting");

  step("Bashir comes back and rejoins from the DM: same call, both hear each other");
  b = await open(bashir);
  await b.openDM("Alice");
  await callFromHeader(b);
  await bar(b).waitFor({ timeout: 30000 });
  await expectHeard(a, ["Bashir"]);
  await expectHeard(b, ["Alice"]);
  await expectBar(a, /Voice connected/);
  await expectBar(b, /Voice connected/);
  await expectRooms(peers, peers, { [dm.channelId]: ["Alice", "Bashir"] });
  await waitFor(async () => (await ringCard(a).count()) === 0, { timeout: 5000, message: "Alice is not rung by the rejoin" });
  await teardown([a, b], peers);
}, { timeout: 420000 });
