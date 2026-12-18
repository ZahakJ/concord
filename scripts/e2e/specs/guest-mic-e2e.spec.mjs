// A guest whose microphone won't open is not stuck (docs/dev/guest-e2e.md).
// A blocked microphone says how to allow it in this browser and offers to
// join listen-only; a listen-only guest hears the host while sending no audio.
// A page with no microphone API at all (an app's built-in browser) says to open
// the link in Safari or Chrome, and its copy button copies the whole link,
// #fragment included.
import { test } from "../harness.mjs";

async function withGuestLinks(world, peer) {
  const port = Number(/\/tcp\/(\d+)\//.exec(world.bootstrap)[1]);
  peer.env.CONCORD_GUEST_BASE = `http://127.0.0.1:${port + 1}`;
  await peer.restart();
}

async function meetingLink(app, waitFor) {
  await app.page.locator('nav[aria-label="Guilds"]').getByRole("button", { name: "Add a guild" }).click();
  await app.page.getByRole("menuitem", { name: /Instant meeting/ }).click();
  const ready = app.page.getByRole("button", { name: "Start the meeting", exact: true });
  const live = app.page.getByRole("dialog", { name: /Your meeting is live/ });
  await waitFor(async () => (await ready.isVisible()) || (await live.isVisible()), { timeout: 30000, message: "a meeting dialog" });
  if (await ready.isVisible()) await ready.click();
  await live.waitFor({ timeout: 30000 });
  const link = (await live.locator("code.link").innerText()).trim();
  await app.closeModals();
  return link;
}

// Runs in the guest's page before its own script. mode "denied": every
// microphone request is refused the way a blocked permission refuses it.
// mode "noapi": the page has no getUserMedia at all, as in an embedded
// browser. Peer connections are recorded for the stats.
function guestStub(mode) {
  window.__pcs = [];
  const OP = window.RTCPeerConnection;
  window.RTCPeerConnection = class extends OP {
    constructor(...a) {
      super(...a);
      window.__pcs.push(this);
    }
  };
  window.__gum = 0;
  if (mode === "denied") {
    navigator.mediaDevices.getUserMedia = async () => {
      window.__gum++;
      throw new DOMException("Permission denied", "NotAllowedError");
    };
  } else if (mode === "noapi") {
    Object.defineProperty(navigator, "mediaDevices", { value: undefined, configurable: true });
  }
}

// An iPhone's Safari, so the blocked-microphone steps are the ones a phone
// guest would read.
const IPHONE_SAFARI =
  "Mozilla/5.0 (iPhone; CPU iPhone OS 18_2 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.2 Mobile/15E148 Safari/604.1";

async function guestIn(world, link, mode, viewport, userAgent) {
  const ctx = await (await world.browser()).newContext({
    viewport,
    userAgent,
    permissions: ["clipboard-read", "clipboard-write"],
  });
  await ctx.addInitScript(guestStub, mode);
  const page = await ctx.newPage();
  await page.goto(link);
  await page.fill("#name", mode === "denied" ? "Listener" : "Webview");
  await page.click("#go");
  await page.locator("#room.on").waitFor({ timeout: 30000 });
  return { ctx, page };
}

const guestAudio = (page) =>
  page.evaluate(async () => {
    const t = { inbound: 0, outbound: 0, connected: false, senders: 0 };
    for (const pc of window.__pcs) {
      if (pc.connectionState === "connected") t.connected = true;
      t.senders += pc.getSenders().filter((s) => s.track?.kind === "audio").length;
      (await pc.getStats()).forEach((r) => {
        if (r.kind !== "audio") return;
        if (r.type === "inbound-rtp") t.inbound += r.bytesReceived || 0;
        if (r.type === "outbound-rtp") t.outbound += r.bytesSent || 0;
      });
    }
    return t;
  });

test("a guest with a blocked microphone is told how to allow it, and can join listen-only and hear the host", async ({ world, assert, step, waitFor, shot }) => {
  const [alice] = await world.peers(1);
  await withGuestLinks(world, alice);
  await world.guild({ name: "Studio", members: [alice] });
  const a = await alice.open({ viewport: "desktop", watchMedia: true });
  const link = await meetingLink(a, waitFor);

  step("a guest whose browser refuses the microphone presses Join call");
  const g = await guestIn(world, link, "denied", { width: 390, height: 844 }, IPHONE_SAFARI);
  await g.page.click("#callBtn");
  const card = g.page.locator("#micFail.on");
  await card.waitFor({ timeout: 10000 });
  assert.equal(await card.locator("#micFailTitle").innerText(), "Microphone access is blocked");
  assert.match(await card.locator("#micFailBody").innerText(), /Website Settings.*Microphone to Allow/, "says how to allow the microphone in Safari");
  assert.equal(await g.page.locator("#copyLink").isVisible(), false, "no open-elsewhere button for a plain refusal");
  assert.equal(await g.page.locator("#stage.on").count(), 0, "not in the call");
  assert.equal(await g.page.getByText("Couldn't use your microphone").count(), 0, "the old dead end is gone");
  await g.page.waitForTimeout(400); // the room's entrance fade
  await shot({ screenshot: (f) => g.page.screenshot({ path: f }) }, "guest mic blocked phone");

  step("Try again asks once more and comes back to the same card");
  const asked = await g.page.evaluate(() => window.__gum);
  await g.page.click("#micRetry");
  await waitFor(async () => (await g.page.evaluate(() => window.__gum)) > asked, { message: "a second microphone request" });
  await card.waitFor();

  step("listen-only joins the call and receives Alice's audio while sending none");
  await g.page.click("#listenBtn");
  await g.page.locator("#stage.on").waitFor({ timeout: 10000 });
  assert.equal(await card.count(), 0, "the card goes away");
  await waitFor(async () => (await a.inbound()).connected >= 1, { timeout: 45000, message: "Alice's peer connection to the guest" });
  await waitFor(async () => (await guestAudio(g.page)).connected, { timeout: 45000, message: "the guest's call to connect" });
  const first = (await guestAudio(g.page)).inbound;
  const later = await waitFor(async () => {
    const t = await guestAudio(g.page);
    return t.inbound > first + 2000 ? t : null;
  }, { timeout: 30000, message: "the guest's inbound audio bytes to rise" });
  assert.equal(later.senders, 0, "no outgoing audio track");
  assert.equal(later.outbound, 0, "no audio bytes sent");
  assert.equal(await g.page.locator("#micBtn").isDisabled(), true, "the mute button is off in listen-only");
  assert.equal(await g.page.locator("#micBtn .t").innerText(), "Listening");
  await shot({ screenshot: (f) => g.page.screenshot({ path: f }) }, "guest listen-only phone");

  step("Alice's call view does not flag the silent guest as a fault");
  await a.page.locator(".voice-bar").getByRole("button", { name: "Open the call" }).click();
  await a.page.waitForTimeout(7000); // past the host's 5 s silence verdict
  assert.equal(await a.page.getByText("Can't hear them").count(), 0, "no \"Can't hear them\" for a listen-only guest");

  step("leaving restores the call button");
  await g.page.click("#hangBtn");
  await g.page.locator("#callBtn").waitFor({ state: "visible" });
  assert.equal(await g.page.locator("#micBtn").isDisabled(), false);

  await g.ctx.close();
});

test("a guest in a browser without a microphone is sent to Safari or Chrome with a working copy button", async ({ world, assert, step, waitFor, shot }) => {
  const [alice] = await world.peers(1);
  await withGuestLinks(world, alice);
  await world.guild({ name: "Studio", members: [alice] });
  const a = await alice.open({ viewport: "desktop" });
  const link = await meetingLink(a, waitFor);

  step("a guest whose page has no microphone API presses Join call");
  const g = await guestIn(world, link, "noapi", { width: 390, height: 844 });
  await g.page.click("#callBtn");
  const card = g.page.locator("#micFail.on");
  await card.waitFor({ timeout: 10000 });
  assert.equal(await card.locator("#micFailTitle").innerText(), "This browser can't use your microphone");
  assert.match(await card.locator("#micFailBody").innerText(), /Open this link in Safari or Chrome/);
  assert.equal(await g.page.locator("#micRetry").isVisible(), false, "no pointless Try again");
  assert.equal(await g.page.locator("#listenBtn").isVisible(), true, "listen-only is still offered");
  await g.page.waitForTimeout(400); // the room's entrance fade
  await shot({ screenshot: (f) => g.page.screenshot({ path: f }) }, "guest in-app browser phone");

  step("Copy link copies the full address, key fragment included");
  await g.page.click("#copyLink");
  await g.page.locator("#copyNote", { hasText: "Link copied" }).waitFor({ timeout: 5000 });
  const copied = await g.page.evaluate(() => navigator.clipboard.readText());
  assert.equal(copied, link, "the clipboard holds the whole link");
  assert.match(copied, /#h=[^&]+&k=/, "with its fragment");
  await shot({ screenshot: (f) => g.page.screenshot({ path: f }) }, "guest link copied phone");

  await g.ctx.close();
});
