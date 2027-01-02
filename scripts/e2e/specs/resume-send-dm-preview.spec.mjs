// A report from a phone whose page is served by a desktop core: after a long
// time away, (A) a message sent in the open chat did not show until the chat
// was left and opened again, and (B) the direct-message list kept showing the
// other person's older message as the last one, though he had written since.
//
// This is plain Concord with no phone shell around the page: its event stream
// is cut off silently while it is hidden (what a frozen socket looks like from
// inside, as in resume-after-freeze), then the page comes back. It checks
// what the page itself does with that.
import { test, waitFor, scaled } from "../harness.mjs";

function freezeRig() {
  const Real = window.EventSource;
  window.__streams = [];
  window.EventSource = class extends Real {
    constructor(...a) {
      super(...a);
      this.__dead = false;
      window.__streams.push(this);
    }
    addEventListener(name, fn, o) {
      const self = this;
      super.addEventListener(name, function (e) {
        if (!self.__dead) return fn.call(this, e);
      }, o);
    }
    removeEventListener() {}
  };
  window.__killStreams = () => window.__streams.forEach((s) => (s.__dead = true));
  let hidden = false;
  Object.defineProperty(document, "hidden", { configurable: true, get: () => hidden });
  Object.defineProperty(document, "visibilityState", { configurable: true, get: () => (hidden ? "hidden" : "visible") });
  window.__setHidden = (h) => {
    hidden = h;
    document.dispatchEvent(new Event("visibilitychange"));
  };
}

async function openFrozenable(peer, opts = {}) {
  const app = await peer.open({ ...opts, unlock: false });
  await app.ctx.addInitScript(freezeRig);
  await app.unlock();
  return app;
}

async function away(a, whileAway) {
  await a.page.evaluate(() => {
    window.__setHidden(true);
    window.__killStreams();
  });
  await whileAway();
  await a.page.waitForTimeout(scaled(3500)); // longer than a flick between tabs
  await a.page.evaluate(() => window.__setHidden(false));
}

test("back after a long time away, my message shows in the open chat at once", async ({ world, step, shot }) => {
  const [alice, bashir] = await world.peers(2);
  const g = await world.guild({ name: "Resume", members: [alice, bashir] });
  const ch = g.allChannels[0];
  const a = await openFrozenable(alice, { viewport: "phone" });
  await a.openChannel(ch.name, "Resume");
  await a.settled();
  await a.send("before I left");

  step("Alice's page is away, its stream dead; Bashir writes meanwhile");
  await away(a, async () => {
    await bashir.send(ch.id, "said while you were away");
    await alice.waitForMessage(ch.id, "said while you were away");
  });

  step("back: she sends in the open chat, without leaving it");
  await a.send("sent after coming back");
  await a.waitForMessage("said while you were away", { timeout: scaled(15000) });
  await bashir.waitForMessage(ch.id, "sent after coming back");

  step("and the chat is live");
  await bashir.send(ch.id, "and live again");
  await a.waitForMessage("and live again", { timeout: scaled(15000) });
  await shot(a, "alice's chat after resume");
});

test("the message list shows my newest message, live and after a long time away", async ({ world, step, shot }) => {
  const [alice, bashir] = await world.peers(2);
  await world.guild({ name: "Shared", members: [alice, bashir] });
  const { channelId: dmId } = await world.dm(bashir, alice);
  const a = await openFrozenable(alice, { viewport: "phone" });
  const row = () => a.page.locator(".dm-item").filter({ has: a.page.locator(".dm-name", { hasText: bashir.name }) }).first();
  const rowSays = (text) =>
    waitFor(async () => ((await row().textContent().catch(() => "")) || "").includes(text), {
      timeout: scaled(20000),
      message: `the list row to read "${text}"`,
    });

  step("Alice answers in the DM; the list shows her own message");
  await a.openDM(bashir.name);
  await a.send("my newer words");
  await a.back();
  await rowSays("You: my newer words");

  step("live: Bashir writes while she looks at the list");
  await bashir.send(dmId, "his live line");
  await rowSays("his live line");

  step("away: Bashir writes again, she comes back, then answers");
  await away(a, async () => {
    await bashir.send(dmId, "his line while away");
    await alice.waitForMessage(dmId, "his line while away");
  });
  await rowSays("his line while away");
  await a.openDM(bashir.name);
  await a.send("mine after coming back");
  await shot(a, "alice's DM after resume, her message shown");
  await a.back();
  await rowSays("You: mine after coming back");
  await shot(a, "alice's message list after resume");
});
