// A meeting with two browser guests, everyone behind one address and every
// connection relay-only through the rendezvous's relay, as a production
// meeting is. The host's connections to both guests come up and audio
// reaches each guest. On 2026-12-20 the second guest of a real meeting heard
// nothing: the host gave all its connections one relay credential of two
// allocations, the relay held one address to four, and the guest page never
// gathered again after a refusal (docs/CALL-RELAY.md, "Meetings").
//
// Needs the relay listed for the guest page: run with
// E2E_RDV_TURN_ADVERTISE=1. Skipped without it.
import { test } from "../harness.mjs";

function guestTap() {
  window.__pcs = [];
  const OP = window.RTCPeerConnection;
  if (OP) {
    window.RTCPeerConnection = class extends OP {
      constructor(...a) {
        super(...a);
        window.__pcs.push(this);
      }
    };
  }
}

const guestAudio = (page) =>
  page.evaluate(async () => {
    let bytes = 0;
    let relayed = true;
    for (const pc of window.__pcs || []) {
      if (pc.connectionState === "closed") continue;
      const st = await pc.getStats();
      st.forEach((r) => {
        if (r.type === "inbound-rtp" && r.kind === "audio") bytes += r.bytesReceived || 0;
        if (r.type === "transport" && r.selectedCandidatePairId) {
          const p = st.get(r.selectedCandidatePairId);
          if (st.get(p?.localCandidateId)?.candidateType !== "relay") relayed = false;
        }
      });
    }
    return { bytes, relayed };
  });

test("two browser guests behind the host's own address both connect through the relay and hear the host", async ({ world, assert, step, waitFor, sleep, shot }) => {
  if (process.env.E2E_RDV_TURN_ADVERTISE !== "1") {
    step("E2E_RDV_TURN_ADVERTISE is not set: the guest page is given no relay, skipped");
    return;
  }
  const [alice] = await world.peers(1);
  await alice.rpc("SetMediaRelay", false);
  alice.env.CONCORD_GUEST_BASE = world.gateway;
  await alice.restart();
  const cfg = await alice.rpc("CallIceServers");
  assert.ok(cfg.relayAvailable, `the host was given the relay: ${JSON.stringify(cfg.status)}`);
  await world.guild({ name: "Studio", members: [alice] });
  const a = await alice.open({ viewport: "desktop", watchMedia: true });

  step("Alice starts an instant meeting");
  await a.page.locator('nav[aria-label="Guilds"]').getByRole("button", { name: "Add a guild" }).click();
  await a.page.getByRole("menuitem", { name: /Instant meeting/ }).click();
  const ready = a.page.getByRole("button", { name: "Start the meeting", exact: true });
  const live = a.page.getByRole("dialog", { name: /Your meeting is live/ });
  await waitFor(async () => (await ready.isVisible()) || (await live.isVisible()), { timeout: 30000, message: "a meeting dialog" });
  if (await ready.isVisible()) await ready.click();
  await live.waitFor({ timeout: 30000 });
  const link = (await live.locator("code.link").innerText()).trim();
  await a.closeModals();

  const guests = [];
  for (const name of ["Bibi", "Jojo"]) {
    step(`${name} opens the link and joins the call`);
    const ctx = await (await world.browser()).newContext({ permissions: ["microphone", "camera"] });
    await ctx.addInitScript(guestTap);
    const page = await ctx.newPage();
    await page.goto(link);
    await page.fill("#name", name);
    await page.click("#go");
    await page.locator("#room.on").waitFor({ timeout: 30000 });
    await page.click("#callBtn");
    guests.push({ name, ctx, page });
  }

  for (const g of guests) {
    await waitFor(async () => (await g.page.locator("#callStat").innerText()).includes("connected"), {
      timeout: 60000,
      message: `${g.name}'s call to connect (status: ${await g.page.locator("#callStat").innerText().catch(() => "?")})`,
    });
  }
  await waitFor(async () => (await a.inbound()).connected >= 2, { timeout: 60000, message: "Alice's connections to both guests" });

  step("each guest hears the host, over the relay");
  for (const g of guests) {
    const first = await guestAudio(g.page);
    await sleep(3000);
    const then = await guestAudio(g.page);
    assert.ok(then.bytes > first.bytes, `${g.name} receives the host's audio: ${first.bytes} then ${then.bytes} bytes`);
    assert.ok(then.relayed, `${g.name}'s path is relayed`);
  }
  await shot(a, "host with two guests");
  for (const g of guests) await g.ctx.close();
}, { timeout: 240000 });
