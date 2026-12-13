// Once a call is connected the app plays nothing of its own: no ring, no
// ringback, no reconnecting blip still looping under the voices. The owner
// heard a pulsing "dudududu" under both voices on Android; whatever else it
// was, it must not be us. Every Web Audio source the page starts and every
// media element it plays that is not a call's voice is tracked, and 3 s after
// connect none may still be sounding.
import { test } from "../harness.mjs";

const ringCard = (app) => app.page.locator(".ring-card:not(.invite)");

function trackAppSound() {
  const live = new Set();
  window.__appSound = live;
  const start = AudioScheduledSourceNode.prototype.start;
  AudioScheduledSourceNode.prototype.start = function (when, ...rest) {
    const where = (new Error().stack || "").split("\n").slice(2, 5).map((l) => l.trim().replace(/https?:\/\/[^/]+\//, "")).join(" < ");
    const tag = `${this.constructor.name}@${Math.round(performance.now())} ${where}`;
    const ctx = this.context;
    live.add(tag);
    this.addEventListener("ended", () => live.delete(tag));
    // A source whose context was closed never ends, and is silent.
    ctx.addEventListener?.("statechange", () => {
      if (ctx.state === "closed") live.delete(tag);
    });
    return start.call(this, when, ...rest);
  };
  const play = HTMLMediaElement.prototype.play;
  HTMLMediaElement.prototype.play = function () {
    // A call's voice plays a MediaStream; anything else is the app's own.
    if (!this.srcObject) {
      const tag = `media:${(this.currentSrc || this.src || "").slice(0, 40)}@${Math.round(performance.now())}`;
      live.add(tag);
      const done = () => live.delete(tag);
      this.addEventListener("ended", done, { once: true });
      this.addEventListener("pause", done, { once: true });
    }
    return play.apply(this, arguments);
  };
}

const sounding = (app) => app.page.evaluate(() => [...(window.__appSound || [])]);

for (const viewport of ["phone", "laptop"]) {
  test(`a connected DM call plays no app sound of its own (${viewport})`, async ({ world, assert, step, sleep }) => {
    const [alice, bashir] = await world.peers(2);
    await world.guild({ name: "Q", members: [alice, bashir] });
    await world.dm(alice, bashir);
    const a = await alice.open({ viewport, watchMedia: true, init: trackAppSound });
    const b = await bashir.open({ viewport: "laptop", watchMedia: true, init: trackAppSound });
    await a.openDM("Bashir");
    const call = viewport === "phone" ? "Call Bashir" : "Start a call";
    await a.page.getByRole("button", { name: call }).click();
    await ringCard(b).waitFor({ timeout: 45000 });
    await ringCard(b).getByRole("button", { name: "Answer" }).click();
    await a.waitForMedia("audio");
    await b.waitForMedia("audio");

    step("3 s after connect: nothing of the app's own is sounding on either side");
    await sleep(3000);
    for (const [app, who] of [
      [a, `Alice (${viewport})`],
      [b, "Bashir"],
    ]) {
      // Sampled twice, a second apart: a loop restarting a short tone shows
      // up as a source that is always there, whatever its age.
      const first = await sounding(app);
      await sleep(1000);
      const second = await sounding(app);
      assert.deepEqual([first, second], [[], []], `${who} is still playing: ${JSON.stringify([first, second])}`);
    }
  });
}
