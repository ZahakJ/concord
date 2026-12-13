// The call matrix, calls that meet calls: a ring that reaches somebody who is
// already in a group call, a voice channel or another DM call, two people
// ringing the same person, and leaving a channel to place a DM call. One
// person is in one call at a time, the call they leave goes on without a
// ghost of them, and each page hears exactly the people in its own call
// (each page speaks its own tone; see scripts/e2e/callkit.mjs).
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
  groupDM,
  hangUp,
  joinRoom,
  noTwoCalls,
  open,
  ringCard,
  rosters,
  startDMCall,
  stayQuiet,
  teardown,
} from "../callkit.mjs";

// Alice, with Chen and Dana in a group DM call ("Crew"), and a 1:1 DM with
// Bashir.
async function crewCall(world) {
  const peers = await world.peers(4);
  const [alice, bashir, chen, dana] = peers;
  await world.guild({ name: "Calls", members: peers });
  const dm = await world.dm(bashir, alice);
  const crew = await groupDM(world, alice, [chen, dana], { name: "Crew" });
  const [a, b, c, d] = await Promise.all(peers.map((p) => open(p)));
  await startDMCall(a, "Crew");
  await ringCard(c).waitFor({ timeout: 45000 });
  await ringCard(d).waitFor({ timeout: 45000 });
  await answer(c);
  await answer(d);
  await expectHeard(a, ["Chen", "Dana"]);
  await expectHeard(c, ["Alice", "Dana"]);
  await expectHeard(d, ["Alice", "Chen"]);
  const members = { [crew.channelId]: ["Alice", "Chen", "Dana"], [dm.channelId]: ["Alice", "Bashir"] };
  await expectRooms(peers, peers, { [crew.channelId]: ["Alice", "Chen", "Dana"] }, { members });
  return { peers, dm, crew, members, a, b, c, d };
}

test("3a: Bashir rings Alice while she is in a group call; she answers and leaves the group cleanly", async ({ world, assert, step, shot }) => {
  const { peers, dm, crew, members, a, b, c, d } = await crewCall(world);

  step("Bashir calls Alice: she is rung over her group call, and told answering leaves it");
  await startDMCall(b, "Alice");
  await ringCard(a).waitFor({ timeout: 45000 });
  assert.match(await ringCard(a).innerText(), /Bashir[\s\S]*is calling you[\s\S]*Answering leaves Crew/);
  for (const x of [c, d]) assert.equal(await ringCard(x).count(), 0, `${x.peer.name} is not rung for Alice's DM`);
  // Being rung does not take her out of the group, nor mute it.
  await expectHeard(a, ["Chen", "Dana"], { hold: 0 });
  await expectHeard(c, ["Alice", "Dana"], { hold: 0 });
  await shot(a, "rung in a group call");

  step("Alice answers: she is in the DM with Bashir only; Chen and Dana carry on without her");
  await answer(a);
  await expectHeard(a, ["Bashir"]);
  await expectHeard(b, ["Alice"]);
  await expectHeard(c, ["Dana"]);
  await expectHeard(d, ["Chen"]);
  await expectBar(a, /Voice connected/);
  await expectRooms(peers, peers, { [dm.channelId]: ["Alice", "Bashir"], [crew.channelId]: ["Chen", "Dana"] }, { members });
  await noTwoCalls(peers, peers);
  await stayQuiet([a, b, c, d], 4000);
  await teardown([a, b, c, d], peers);
}, { timeout: 420000 });

test("3b: Bashir rings Alice while she is in a group call; she declines and stays in the group", async ({ world, step }) => {
  const { peers, crew, a, b, c, d } = await crewCall(world);

  await startDMCall(b, "Alice");
  await ringCard(a).waitFor({ timeout: 45000 });
  step("Alice declines: she stays in Crew, hearing Chen and Dana; Bashir is told she declined");
  await decline(a);
  await callLine(b, "Alice declined").waitFor({ timeout: 30000 });
  await expectHeard(a, ["Chen", "Dana"]);
  await expectHeard(c, ["Alice", "Dana"]);
  await expectHeard(d, ["Alice", "Chen"]);
  await expectHeard(b, [], { hold: 0 });
  await expectBar(a, /Voice connected|In call/);
  // Alice is in Crew only, whatever becomes of Bashir's room.
  await noTwoCalls(peers, peers);
  const seen = await rosters(peers[2], peers);
  if (JSON.stringify(seen[crew.channelId]) !== JSON.stringify(["Alice", "Dana"])) {
    throw new Error(`Chen sees Crew as ${JSON.stringify(seen)}`);
  }
  await stayQuiet([a, c, d], 4000);
  await teardown([a, b, c, d], peers);
}, { timeout: 420000 });

test("4: Alice calls Bashir while he is in a voice channel with Chen; he answers and moves, leaving no ghost", async ({ world, assert, step, waitFor, shot }) => {
  const peers = await world.peers(3);
  const [alice, bashir, chen] = peers;
  const g = await world.guild({ name: "Studio", members: peers, channels: [{ name: "Lounge", type: "voice" }] });
  const dm = await world.dm(alice, bashir);
  const lounge = g.channels.Lounge;
  const [a, b, c] = await Promise.all(peers.map((p) => open(p)));

  step("Bashir and Chen in Lounge");
  await joinRoom(b, "Studio", "Lounge");
  await joinRoom(c, "Studio", "Lounge");
  await expectHeard(b, ["Chen"]);
  await expectHeard(c, ["Bashir"]);

  step("Alice calls Bashir: he is rung, told answering leaves Lounge, and answers");
  await startDMCall(a, "Bashir");
  await ringCard(b).getByText("Answering leaves Lounge · Studio").waitFor({ timeout: 45000 });
  assert.equal(await ringCard(c).count(), 0);
  await answer(b);
  await expectHeard(a, ["Bashir"]);
  await expectHeard(b, ["Alice"]);

  step("Chen is alone in Lounge: no voice, no connection, no Bashir in the roster or the sidebar");
  await expectHeard(c, []);
  await waitFor(async () => (await c.inbound()).connected === 0, { timeout: 30000, message: "Chen to drop his link to Bashir" });
  await expectRooms(peers, peers, { [lounge]: ["Chen"], [dm.channelId]: ["Alice", "Bashir"] }, { members: { [dm.channelId]: ["Alice", "Bashir"] } });
  await waitFor(async () => (await c.page.locator(".vc-member", { hasText: "Bashir" }).count()) === 0, {
    timeout: 30000,
    message: "Bashir to leave Lounge's member list on Chen's side",
  });
  await noTwoCalls(peers, peers);
  await shot(c, "Lounge after Bashir moved");
  await teardown([a, b, c], peers);
});

// From a voice channel, the DM header offers no "Start a call" (DESIGN: a
// second call button would mean leaving the first, so it waits). The way to
// call is to hang up and call; if a direct call button is ever offered, the
// spec uses it, and the move must be just as clean.
test("5: Alice is in a voice channel and then calls Bashir in their DM; she leaves the channel", async ({ world, step, log }) => {
  const peers = await world.peers(3);
  const [, , chen] = peers;
  const g = await world.guild({ name: "Studio", members: peers, channels: [{ name: "Lounge", type: "voice" }] });
  const dm = await world.dm(peers[0], peers[1]);
  const lounge = g.channels.Lounge;
  const [a, b, c] = await Promise.all(peers.map((p) => open(p)));

  await joinRoom(a, "Studio", "Lounge");
  await joinRoom(c, "Studio", "Lounge");
  await expectHeard(a, ["Chen"]);

  step("Alice opens her DM with Bashir and calls him");
  await a.openDM("Bashir");
  const direct = a.page.getByRole("button", { name: /^Start a call/ });
  if (await direct.count()) {
    log("the DM header offers a call while Alice is in Lounge: using it");
    await direct.first().click();
  } else {
    log("no call button in the DM while in Lounge (by design): Alice hangs up first");
    await hangUp(a);
    await callFromHeader(a);
  }
  await expectBar(a, /Calling…/);
  await ringCard(b).waitFor({ timeout: 45000 });
  await expectHeard(c, []);
  await expectRooms([chen], peers, { [lounge]: ["Chen"] });

  await answer(b);
  await expectHeard(a, ["Bashir"]);
  await expectHeard(b, ["Alice"]);
  await expectHeard(c, []);
  await expectRooms(peers, peers, { [lounge]: ["Chen"], [dm.channelId]: ["Alice", "Bashir"] }, { members: { [dm.channelId]: ["Alice", "Bashir"] } });
  await noTwoCalls(peers, peers);
  await teardown([a, b, c], peers);
});

// Bashir is busy in a 1:1 with Chen when Alice rings him. He lets it ring:
// his call with Chen is not interrupted for a moment, and Alice's ring runs
// out as any unanswered ring does.
test("12: Alice rings Bashir while he is in a DM call with Chen; he lets it ring out", async ({ world, assert, step }) => {
  const peers = await world.peers(3);
  const [alice, bashir, chen] = peers;
  await world.guild({ name: "Calls", members: peers });
  const dmAB = await world.dm(alice, bashir);
  const dmBC = await world.dm(bashir, chen);
  const [a, b, c] = await Promise.all(peers.map((p) => open(p)));

  await startDMCall(b, "Chen");
  await ringCard(c).waitFor({ timeout: 45000 });
  await answer(c);
  await expectHeard(b, ["Chen"]);
  await expectHeard(c, ["Bashir"]);

  step("Alice calls Bashir: he is rung, told it would leave Chen; Chen hears him throughout");
  await startDMCall(a, "Bashir");
  await ringCard(b).waitFor({ timeout: 45000 });
  assert.match(await ringCard(b).innerText(), /Alice[\s\S]*Answering leaves Chen/);
  await expectHeard(c, ["Bashir"], { hold: 0 });
  await expectHeard(b, ["Chen"], { hold: 0 });
  await expectRooms([bashir], peers, { [dmAB.channelId]: ["Alice"], [dmBC.channelId]: ["Bashir", "Chen"] });

  step("nobody answers Alice: her ring runs out; Bashir and Chen never notice");
  await bar(a).waitFor({ state: "detached", timeout: 75000 });
  await ringCard(b).waitFor({ state: "detached", timeout: 30000 });
  await expectHeard(b, ["Chen"]);
  await expectHeard(c, ["Bashir"]);
  await expectHeard(a, [], { hold: 0 });
  await expectRooms(peers, peers, { [dmBC.channelId]: ["Bashir", "Chen"] }, { members: { [dmBC.channelId]: ["Bashir", "Chen"] } });
  await teardown([a, b, c], peers);
});

// Two people ring Alice at once. She sees one ring at a time; answering one
// puts her in that call only, and the other ring, still sounding, says
// answering it would leave the first. She declines it.
test("13: Bashir and Chen ring Alice at the same time; she answers one and declines the other", async ({ world, assert, step }) => {
  const peers = await world.peers(3);
  await world.guild({ name: "Calls", members: peers });
  await world.dm(peers[1], peers[0]);
  await world.dm(peers[2], peers[0]);
  const [a, b, c] = await Promise.all(peers.map((p) => open(p)));

  step("both call Alice together");
  await Promise.all([startDMCall(b, "Alice"), startDMCall(c, "Alice")]);
  await ringCard(a).waitFor({ timeout: 45000 });
  const first = /Bashir/.test(await ringCard(a).innerText()) ? "Bashir" : "Chen";
  const other = first === "Bashir" ? "Chen" : "Bashir";
  const [fa, oa] = first === "Bashir" ? [b, c] : [c, b];

  step(`Alice answers ${first}; ${other}'s ring then shows, saying it would leave ${first}`);
  await answer(a);
  await expectHeard(a, [first]);
  await expectHeard(fa, ["Alice"]);
  await expectHeard(oa, [], { hold: 0 });
  await ringCard(a).getByText(other).waitFor({ timeout: 30000 });
  assert.match(await ringCard(a).innerText(), new RegExp(`Answering leaves ${first}`));

  step(`Alice declines ${other}: she stays with ${first}, and ${other} is told`);
  await decline(a);
  await callLine(oa, "Alice declined").waitFor({ timeout: 30000 });
  await expectHeard(a, [first]);
  await expectHeard(fa, ["Alice"]);
  await expectHeard(oa, [], { hold: 0 });
  await noTwoCalls(peers, peers);
  await teardown([a, b, c], peers);
});
