// The call matrix, rooms with more than two people: a group DM call that is
// joined late, left and rejoined; switching between two voice channels;
// three people entering one channel inside 100 ms (glare); and one person on
// two linked devices. Each page speaks its own tone (scripts/e2e/callkit.mjs),
// so "who hears whom" is measured, not inferred from tiles.
import { test } from "../harness.mjs";
import {
  answer,
  bar,
  callFromHeader,
  decline,
  expectHeard,
  expectRooms,
  fixme,
  groupDM,
  hangUp,
  heard,
  joinBanner,
  joinRoom,
  noTwoCalls,
  open,
  ringCard,
  room,
  startDMCall,
  stayQuiet,
  teardown,
} from "../callkit.mjs";

async function crew(world) {
  const peers = await world.peers(3);
  await world.guild({ name: "Calls", members: peers });
  const g = await groupDM(world, peers[0], peers.slice(1), { name: "Crew" });
  const apps = await Promise.all(peers.map((p) => open(p)));
  return { peers, g, apps };
}

test("6a: a group DM call — one declines and joins late, one leaves and rejoins", async ({ world, assert, step, shot }) => {
  const { peers, g, apps } = await crew(world);
  const [a, b, c] = apps;

  step("Alice calls Crew: Bashir and Chen are both rung");
  await startDMCall(a, "Crew");
  await ringCard(b).waitFor({ timeout: 45000 });
  await ringCard(c).waitFor({ timeout: 45000 });

  step("Chen declines (the call goes on), Bashir answers");
  await decline(c);
  await answer(b);
  await expectHeard(a, ["Bashir"]);
  await expectHeard(b, ["Alice"]);
  await expectHeard(c, [], { hold: 0 });
  assert.equal(await bar(c).count(), 0, "declining put Chen in the call");
  await expectRooms(peers, peers, { [g.channelId]: ["Alice", "Bashir"] });

  step("Chen joins late from the conversation: nobody is rung, all three hear each other");
  await c.openDM("Crew");
  await callFromHeader(c);
  await bar(c).waitFor({ timeout: 30000 });
  await expectHeard(a, ["Bashir", "Chen"]);
  await expectHeard(b, ["Alice", "Chen"]);
  await expectHeard(c, ["Alice", "Bashir"]);
  await stayQuiet(apps, 3000);
  await shot(c, "three in the group call");

  step("Bashir leaves: Alice and Chen keep each other, Bashir hears nobody");
  await hangUp(b);
  await expectHeard(a, ["Chen"]);
  await expectHeard(c, ["Alice"]);
  await expectHeard(b, [], { hold: 0 });
  await expectRooms(peers, peers, { [g.channelId]: ["Alice", "Chen"] });

  step("Bashir rejoins: no ring, all three again");
  await b.openDM("Crew");
  await callFromHeader(b);
  await bar(b).waitFor({ timeout: 30000 });
  await stayQuiet(apps, 3000);
  await expectHeard(a, ["Bashir", "Chen"]);
  await expectHeard(b, ["Alice", "Chen"]);
  await expectHeard(c, ["Alice", "Bashir"]);
  await expectRooms(peers, peers, { [g.channelId]: ["Alice", "Bashir", "Chen"] });
  await teardown(apps, peers);
}, { timeout: 420000 });

// The owner's rule (2026-12-12): whoever leaves a group DM call is offered it
// back on a "Join call" banner, and going back rings nobody. The call ends
// only when the last person leaves.
fixme("6b: a group DM call — the leaver rejoins from the Join call banner; the room lives until the last one leaves", async ({ world, step }) => {
  const { peers, g, apps } = await crew(world);
  const [a, b, c] = apps;
  await startDMCall(a, "Crew");
  await ringCard(b).waitFor({ timeout: 45000 });
  await ringCard(c).waitFor({ timeout: 45000 });
  await answer(b);
  await answer(c);
  await expectHeard(a, ["Bashir", "Chen"]);

  step("Alice, who placed the call, leaves: Bashir and Chen carry on");
  await hangUp(a);
  await expectHeard(b, ["Chen"]);
  await expectHeard(c, ["Bashir"]);
  await expectRooms(peers, peers, { [g.channelId]: ["Bashir", "Chen"] });

  step("Alice rejoins from the banner: nobody is rung");
  await a.openDM("Crew");
  await joinBanner(a).click({ timeout: 30000 });
  await bar(a).waitFor({ timeout: 30000 });
  await stayQuiet(apps, 4000);
  await expectHeard(a, ["Bashir", "Chen"]);

  step("Bashir and Chen leave: Alice alone still holds the room");
  await hangUp(b);
  await hangUp(c);
  await expectRooms(peers, peers, { [g.channelId]: ["Alice"] });
  await teardown(apps, peers);
}, { timeout: 420000 }, "group leave/rejoin banner not on main yet; reported to the voice builder");

test("7: Alice switches between two voice channels; each room hears exactly its own people", async ({ world, step, waitFor }) => {
  const peers = await world.peers(4);
  const g = await world.guild({
    name: "Studio",
    members: peers,
    channels: [
      { name: "Lounge", type: "voice" },
      { name: "Den", type: "voice" },
    ],
  });
  const { Lounge: lounge, Den: den } = g.channels;
  const [a, b, c, d] = await Promise.all(peers.map((p) => open(p)));

  step("Bashir in Lounge; Chen and Dana in Den; Alice joins Lounge");
  await joinRoom(b, "Studio", "Lounge");
  await joinRoom(c, "Studio", "Den");
  await joinRoom(d, "Studio", "Den");
  await joinRoom(a, "Studio", "Lounge");
  await expectHeard(a, ["Bashir"]);
  await expectHeard(b, ["Alice"]);
  await expectHeard(c, ["Dana"]);
  await expectHeard(d, ["Chen"]);
  await expectRooms(peers, peers, { [lounge]: ["Alice", "Bashir"], [den]: ["Chen", "Dana"] });

  for (const [to, here, there] of [
    ["Den", ["Chen", "Dana"], ["Bashir"]],
    ["Lounge", ["Bashir"], ["Chen", "Dana"]],
  ]) {
    step(`Alice switches to ${to}`);
    await room(a, to).click();
    await waitFor(async () => (await bar(a).first().innerText()).includes(to), { timeout: 30000, message: `Alice's bar to name ${to}` });
    await expectHeard(a, here);
    for (const [app, name] of [
      [b, "Bashir"],
      [c, "Chen"],
      [d, "Dana"],
    ]) {
      const inHere = here.includes(name);
      const mates = (inHere ? here : there).filter((n) => n !== name);
      await expectHeard(app, inHere ? [...mates, "Alice"] : mates);
    }
    await expectRooms(peers, peers, {
      [to === "Den" ? den : lounge]: [...here, "Alice"],
      [to === "Den" ? lounge : den]: there,
    });
    await noTwoCalls(peers, peers);
  }
  await teardown([a, b, c, d], peers);
}, { timeout: 420000 });

// Everyone presses the same room inside 100 ms: every pair offers to each
// other at once, and the glare rule has to settle each pair into one
// connection. Twice, so a rejoin after a simultaneous leave is covered too.
test("8: three people join a voice channel within 100 ms and everyone hears everyone", async ({ world, step, sleep, log }) => {
  const peers = await world.peers(3);
  const g = await world.guild({ name: "Studio", members: peers, channels: [{ name: "Lounge", type: "voice" }] });
  const apps = await Promise.all(peers.map((p) => open(p)));
  for (const app of apps) await app.openGuild("Studio");
  const names = peers.map((p) => p.name);

  for (const round of [1, 2]) {
    step(`round ${round}: all three press Lounge at once`);
    const t0 = Date.now();
    await Promise.all(apps.map((app, i) => sleep(i * 40).then(() => room(app, "Lounge").click())));
    log(`clicks spread over ${Date.now() - t0} ms`);
    await Promise.all(apps.map((app) => bar(app).waitFor({ timeout: 45000 })));
    for (const [i, app] of apps.entries()) await expectHeard(app, names.filter((_, j) => j !== i), { timeout: 90000 });
    await expectRooms(peers, peers, { [g.channels.Lounge]: names });
    step(`round ${round}: all three leave at once`);
    await Promise.all(apps.map((app) => hangUp(app)));
    await expectRooms(peers, peers, {});
  }
  await teardown(apps, peers);
}, { timeout: 420000 });

// Calling yourself is not a thing: Notes has no call button. And one person
// joining a room from a second device moves the call there: the others never
// hear two of them, and the two devices never play each other. The handoff UI is
// voice-own-devices.spec.mjs.
test("10: no call to yourself; joining from a second device moves the call, and nobody ever hears two of you", async ({ world, step, waitFor, sleep }) => {
  const [alice, bashir] = await world.peers(2);
  const g = await world.guild({ name: "Studio", members: [alice, bashir], channels: [{ name: "Lounge", type: "voice" }] });
  const phone = await world.linkDevice(alice, { name: "AlicePhone" });
  await world.settleGuild({ id: g.id, name: g.name }, [alice, phone]);
  const a = await open(alice);

  step("Notes, the conversation with yourself, offers no call");
  const notes = (await alice.guilds()).find((x) => x.kind === "dm" && x.dmNotes);
  if (!notes) throw new Error("Alice has no Notes");
  await a.openDM(notes.name);
  await sleep(1000);
  if (await a.page.getByRole("button", { name: /^(Start a call|Live.*Join)/ }).count()) throw new Error("Notes offers a call to yourself");
  const p = await open(phone);
  const b = await open(bashir);

  step("Bashir and Alice's laptop in Lounge");
  await joinRoom(b, "Studio", "Lounge");
  await joinRoom(a, "Studio", "Lounge");
  await expectHeard(b, ["Alice"]);
  await expectHeard(a, ["Bashir"]);

  step("Alice joins from the phone too: the call moves; Bashir never hears two Alices, and her devices never hear each other");
  const samples = [];
  let on = true;
  const sampler = (async () => {
    while (on) {
      samples.push((await heard(b).catch(() => [])).join(","));
      for (const app of [a, p]) {
        const x = await heard(app).catch(() => []);
        if (x.some((n) => n.startsWith("Alice"))) samples.push(`!${app.peer.name} plays ${x}`);
      }
      await sleep(300);
    }
  })();
  await joinRoom(p, "Studio", "Lounge");
  await bar(a).waitFor({ state: "detached", timeout: 30000 });
  await expectHeard(p, ["Bashir"]);
  await expectHeard(b, ["AlicePhone"]);
  on = false;
  await sampler;
  const bad = samples.filter((x) => x.startsWith("!") || x.split(",").filter((n) => n.startsWith("Alice")).length > 1);
  if (bad.length) throw new Error(`during the move: ${JSON.stringify([...new Set(bad)])}`);
  await expectHeard(a, [], { hold: 0 });
  await waitFor(async () => (await a.page.locator(".ring-card.own-device-call").count()) === 1, {
    timeout: 30000,
    message: "the laptop to say the call is on the phone",
  });
  await teardown([a, p, b], [alice, bashir]);
}, { timeout: 420000 });
