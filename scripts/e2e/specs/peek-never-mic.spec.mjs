// The proof that a peek never carries sound. Alice and Bashir are in Lounge,
// talking (fake microphones), and Alice shares her screen WITH sound: the
// share's audio is an input device, the way "Monitor of <output>" is on
// Linux, which is everything her speakers play, Bashir's voice included.
// Carol, a member who never joins, peeks at the share and then opens it in
// the viewer, for fifteen seconds. Not one byte of audio may reach her, her
// page may hold no audio receiver, sender or section, her microphone is never
// asked for, and on Alice's side the only connections carrying a microphone
// are the ones to people in the room.
import { test } from "../harness.mjs";
import { withPeek, joinRoom, channelId, pcReport, trips, peekState } from "../peekkit.mjs";

test("a peek carries the picture and never a sound", async ({ world, assert, step, waitFor, log, sleep, shot }) => {
  const [alice, bashir, carol] = await world.peers(3, { names: ["Alice", "Bashir", "Carol"] });
  await world.guild({ name: "Studio", members: [alice, bashir, carol], channels: [{ name: "Lounge", type: "voice" }] });
  const a = await alice.open({ viewport: "laptop", watchMedia: true });
  const b = await bashir.open({ viewport: "laptop", watchMedia: true });
  const c = await carol.open({ viewport: "laptop", watchMedia: true });
  await withPeek(a, { shareAudio: true });
  await withPeek(b);
  await withPeek(c);
  const lounge = await channelId(carol, "Lounge");

  step("Alice and Bashir talk in Lounge; Alice shares her screen with sound");
  await joinRoom(a, "Studio", "Lounge");
  await joinRoom(b, "Studio", "Lounge");
  await a.waitForMedia("audio");
  await b.waitForMedia("audio");
  await a.page.getByRole("button", { name: "Share screen" }).first().click();
  await b.waitForMedia("video");
  // The share really carries audio to the room: mic + share sound to Bashir.
  await waitFor(async () => (await pcReport(a)).some((p) => p.state !== "closed" && p.liveAudioSenders >= 2), {
    timeout: 30000,
    message: "Alice's share to carry its sound to Bashir",
  });
  await c.openGuild("Studio");
  await waitFor(() => c.page.evaluate((ch) => window.__concordPeek.roomSources(ch).some((s) => s.kind === "screen"), lounge), {
    timeout: 30000,
    message: "Carol to hear that Alice's screen can be peeked",
  });
  const micLinks = async () => (await pcReport(a)).filter((p) => p.state !== "closed" && p.liveAudioSenders > 0).length;
  assert.equal(await micLinks(), 1, "before: Alice's microphone goes to Bashir alone");

  step("Carol peeks, then opens the viewer, for fifteen seconds");
  assert.ok(await c.page.evaluate((ch) => window.__concordPeek.startPeek(ch), lounge), "the peek started");
  try {
    await waitFor(async () => (await peekState(c))?.state === "live", { timeout: 30000, message: "Carol's peek to go live" });
  } catch (e) {
    log(`Carol: ${JSON.stringify(await peekState(c))}; Alice serves: ${JSON.stringify(await a.page.evaluate(() => window.__concordPeek.serving()))}`);
    throw e;
  }
  await c.waitForMedia("video");
  await c.page.evaluate(() => window.__concordPeek.setPeekTier("view"));
  const during = [];
  for (let i = 0; i < 15; i++) {
    await sleep(1000);
    during.push(await micLinks());
    // Carol: nothing audio, at any moment.
    const cr = await pcReport(c);
    for (const p of cr) {
      assert.equal(p.audioReceivers, 0, "Carol's page holds an audio receiver");
      assert.equal(p.inAudio, 0, "audio bytes reached Carol");
      assert.equal(p.sdpAudio, false, "an audio section in Carol's descriptions");
      assert.equal(p.trackSenders, 0, "Carol's page sends a track");
    }
  }
  await shot(c, "Carol watching");
  const cr = await pcReport(c);
  log(`Carol's pcs: ${JSON.stringify(cr)}`);
  assert.ok(cr.some((p) => p.inVideo > 0), "Carol received the picture");
  const media = await c.page.evaluate(() => ({
    audioEls: document.querySelectorAll("audio").length,
    withAudio: (window.__mediaEls || []).filter((el) => el.srcObject?.getAudioTracks?.().length).length,
    gum: window.__gum || 0,
  }));
  assert.equal(media.audioEls, 0, "an <audio> element on Carol's page");
  assert.equal(media.withAudio, 0, "a media element on Carol's page holds an audio track");
  assert.equal(media.gum, 0, "Carol's microphone was asked for");

  // Alice: the connection to Carol is one video sender and nothing else.
  const ar = await pcReport(a);
  log(`Alice's pcs: ${JSON.stringify(ar)}`);
  const peekPcs = ar.filter((p) => p.state !== "closed" && p.peek);
  assert.equal(peekPcs.length, 1, "Alice serves exactly one peek connection");
  assert.equal(peekPcs[0].videoSenders, 1, "one video sender to Carol");
  assert.equal(peekPcs[0].audioSenders, 0, "an audio sender to Carol");
  assert.equal(peekPcs[0].outAudio, 0, "audio bytes sent to Carol");
  assert.ok(peekPcs[0].outVideo > 0, "video bytes sent to Carol");
  assert.ok(during.every((n) => n === 1), `during: Alice's microphone links ${JSON.stringify(during)}, want only Bashir's`);

  step("Carol stops; Alice's microphone still goes only to Bashir");
  await c.page.evaluate(() => window.__concordPeek.endPeek());
  await waitFor(async () => !(await pcReport(a)).some((p) => p.state !== "closed" && p.peek), {
    timeout: 5000,
    message: "Alice to close the peek",
  });
  assert.equal(await micLinks(), 1, "after: Alice's microphone goes to Bashir alone");
  for (const app of [a, b, c]) assert.equal(await trips(app), 0, `${app.peer.name}'s tripwire fired`);
});
