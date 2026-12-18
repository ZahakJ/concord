// The voice room's soundboard plays bundled recordings, not oscillators: a
// press plays the presser's own copy of the file at once, sends the ~30-byte
// trigger, and every other client plays ITS own copy. Every one of the ten
// files decodes in a real engine. And an engine that cannot decode Opus (some
// WebKitGTK builds, older Safari) plays the synthesized sound instead of
// nothing — Bashir's page below is that engine.
import { test } from "../harness.mjs";

const room = (app, name) => app.page.locator(".channel", { hasText: name }).first();
const bar = (app) => app.page.locator(".voice-bar, .voice-line");

async function joinRoom(app, guild, name) {
  await app.openGuild(guild);
  await room(app, name).click();
  await bar(app).waitFor({ timeout: 45000 });
}

// What the page played: every buffer the soundboard decoded is tagged with its
// id (lib/sounds.js), and every oscillator start is counted.
function listen() {
  window.__sfx = [];
  window.__osc = 0;
  const start = AudioBufferSourceNode.prototype.start;
  AudioBufferSourceNode.prototype.start = function (...a) {
    if (this.buffer && this.buffer.concordSfx) window.__sfx.push(this.buffer.concordSfx);
    return start.apply(this, a);
  };
  const ostart = OscillatorNode.prototype.start;
  OscillatorNode.prototype.start = function (...a) {
    window.__osc++;
    return ostart.apply(this, a);
  };
}

// An engine with no Opus decoder, refusing the way WebKit does.
function noOpus() {
  BaseAudioContext.prototype.decodeAudioData = function (_bytes, _ok, err) {
    const e = new DOMException("Unable to decode audio data", "EncodingError");
    if (err) setTimeout(() => err(e));
    return Promise.reject(e);
  };
}

const IDS = ["airhorn", "drumroll", "rimshot", "trombone", "applause", "crickets", "crash", "slowclap", "dun", "ooh"];

test("soundboard: presses play bundled files here and there, and fall back to synthesis without Opus", async ({
  world,
  assert,
  step,
  waitFor,
  sleep,
  shot,
}) => {
  const [alice, bashir] = await world.peers(2);
  await world.guild({ name: "Studio", members: [alice, bashir], channels: [{ name: "Lounge", type: "voice" }] });
  const a = await alice.open({ viewport: "laptop", watchMedia: true, init: listen });
  const b = await bashir.open({ viewport: "laptop", watchMedia: true });
  await b.ctx.addInitScript(listen);
  await b.ctx.addInitScript(noOpus);
  await b.reload();

  await joinRoom(a, "Studio", "Lounge");
  await joinRoom(b, "Studio", "Lounge");
  await b.waitForMedia("audio");

  step("Alice opens the board: ten named chips with SVG glyphs, no emoji");
  // Joining leaves her in #general with the call floating; go to the room.
  await a.page.getByRole("button", { name: "Return" }).first().click();
  await a.page.getByRole("button", { name: "Soundboard" }).first().click();
  const board = a.page.locator(".sfx-board");
  await board.waitFor();
  const chips = board.locator(".sfx-grid:not(.mine) .sfx");
  assert.equal(await chips.count(), 10, "ten built-in chips");
  assert.equal(await board.locator(".sfx-grid:not(.mine) .sfx-glyph svg").count(), 10, "each chip has an SVG glyph");
  const text = await board.locator(".sfx-grid:not(.mine)").innerText();
  assert.ok(!/\p{Extended_Pictographic}/u.test(text), `no emoji on the built-in chips: ${text}`);
  await shot(a, "soundboard open");

  step("Alice presses Airhorn: she hears the file, Bashir (no Opus) hears the synthesized horn");
  const bOsc = await b.page.evaluate(() => window.__osc);
  await a.page.getByRole("button", { name: "Airhorn", exact: true }).click();
  await waitFor(async () => (await a.page.evaluate(() => window.__sfx)).includes("airhorn"), {
    timeout: 10000,
    message: "Alice's airhorn file to play",
  });
  await waitFor(async () => (await b.page.evaluate(() => window.__osc)) >= bOsc + 3, {
    timeout: 20000,
    message: "Bashir's synthesized airhorn (three sawtooths)",
  });
  assert.deepEqual(await b.page.evaluate(() => window.__sfx), [], "Bashir played no file he could not decode");

  step("every one of the ten files decodes and plays, by keyboard 1-9 and 0");
  await board.locator(".sfx").first().focus();
  for (let i = 0; i < IDS.length; i++) {
    await sleep(1100); // the board's one-second cooldown
    await a.page.keyboard.press(String((i + 1) % 10));
  }
  await waitFor(
    async () => {
      const got = await a.page.evaluate(() => window.__sfx);
      return IDS.every((id) => got.includes(id));
    },
    { timeout: 15000, message: "all ten files to play" },
  );
});
