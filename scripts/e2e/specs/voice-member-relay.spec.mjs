// A call whose webviews may use no path but the member relay (relay-only ICE,
// the member relay the only server) still connects and carries audio: the
// selected candidate pair is relay to relay on both ends, at the relay's
// synthetic address, and received audio keeps growing for 30 seconds. Both
// peers are desktops, so one of them relays (the lower peer ID): its own
// webview allocates on loopback, the other's through a tunnel stream on the
// libp2p connection between the two cores. This is the path a phone behind
// carrier NAT takes to a desktop.
import { test } from "../harness.mjs";

const bar = (app) => app.page.locator(".voice-bar");
const ringCard = (app) => app.page.locator(".ring-card:not(.invite)");

// The selected candidate pair of every live connection on the page.
const paths = (app) =>
  app.page.evaluate(async () => {
    const out = [];
    for (const pc of window.__pcs || []) {
      if (pc.connectionState === "closed") continue;
      const st = await pc.getStats();
      st.forEach((r) => {
        if (r.type !== "transport" || !r.selectedCandidatePairId) return;
        const p = st.get(r.selectedCandidatePairId);
        const l = st.get(p?.localCandidateId);
        const rc = st.get(p?.remoteCandidateId);
        out.push({ local: l?.candidateType, localAddr: l?.address, proto: l?.relayProtocol, remote: rc?.candidateType, remoteAddr: rc?.address });
      });
    }
    return out;
  });

test("relay-only ICE: the call connects through the member relay and audio flows", async ({ world, assert, waitFor, sleep, step }) => {
  const [alice, bashir] = await world.peers(2);
  await world.guild({ name: "Relay", members: [alice, bashir] });
  await world.dm(alice, bashir);

  for (const p of [alice, bashir]) {
    const st = await p.rpc("GetMediaRelay");
    assert.deepEqual(st, { available: true, on: true }, `${p.name}'s own-call relay is on by default`);
  }

  // Relay-only ICE with the member relay as the only server (internal/app/ice.go).
  for (const p of [alice, bashir]) {
    p.env.CONCORD_E2E_PEER_RELAY_ONLY = "1";
    await p.restart();
  }
  const a = await alice.open({ viewport: "laptop", watchMedia: true });
  const b = await bashir.open({ viewport: "laptop", watchMedia: true });

  step("Alice calls, Bashir answers");
  await a.openDM("Bashir");
  await a.page.getByRole("button", { name: "Start a call" }).click();
  await bar(a).waitFor({ timeout: 30000 });
  await ringCard(b).waitFor({ timeout: 45000 });
  await ringCard(b).getByRole("button", { name: "Answer" }).click();

  for (const app of [a, b]) {
    await waitFor(async () => /Voice connected/.test(await bar(app).innerText()), {
      timeout: 45000,
      message: `${app.peer.name}'s call to connect through the member relay`,
    });
  }
  await a.waitForMedia("audio");
  await b.waitForMedia("audio");

  for (const app of [a, b]) {
    const ps = await paths(app);
    assert.ok(ps.length >= 1, `${app.peer.name} has a selected candidate pair`);
    for (const p of ps) {
      assert.equal(p.local, "relay", `${app.peer.name}'s side of the pair is relayed: ${JSON.stringify(p)}`);
      assert.equal(p.remote, "relay", `the far side of ${app.peer.name}'s pair is relayed: ${JSON.stringify(p)}`);
      assert.match(p.localAddr, /^192\.0\.2\.\d+$/, `relayed by the member relay, not some other TURN: ${JSON.stringify(p)}`);
      assert.match(p.remoteAddr, /^192\.0\.2\.\d+$/, `the far end allocated on the same relay: ${JSON.stringify(p)}`);
      assert.notEqual(p.localAddr, p.remoteAddr, "each allocation has an address of its own");
      assert.equal(p.proto, "tcp", "the webview reaches the relay over TURN/TCP on loopback");
    }
  }

  step("audio keeps arriving for 30 s");
  let last = [await a.inbound(), await b.inbound()];
  for (let i = 0; i < 6; i++) {
    await sleep(5000);
    const now = [await a.inbound(), await b.inbound()];
    assert.ok(now[0].audio > last[0].audio, `Alice still receiving audio at ${(i + 1) * 5} s`);
    assert.ok(now[1].audio > last[1].audio, `Bashir still receiving audio at ${(i + 1) * 5} s`);
    last = now;
  }
  step(`received audio bytes: Alice ${last[0].audio}, Bashir ${last[1].audio}`);
}, { timeout: 240000 });

test("relay-only ICE with the relay switched off on both: no path, nothing pretends", async ({ world, assert, sleep }) => {
  const [alice, bashir] = await world.peers(2);
  await world.guild({ name: "Relay", members: [alice, bashir] });
  await world.dm(alice, bashir);
  for (const p of [alice, bashir]) await p.rpc("SetMediaRelay", false);
  for (const p of [alice, bashir]) {
    assert.deepEqual(await p.rpc("GetMediaRelay"), { available: true, on: false });
  }
  for (const p of [alice, bashir]) {
    p.env.CONCORD_E2E_PEER_RELAY_ONLY = "1";
    await p.restart();
  }
  const a = await alice.open({ viewport: "laptop", watchMedia: true });
  const b = await bashir.open({ viewport: "laptop", watchMedia: true });
  await a.openDM("Bashir");
  await a.page.getByRole("button", { name: "Start a call" }).click();
  await bar(a).waitFor({ timeout: 30000 });
  await ringCard(b).waitFor({ timeout: 45000 });
  await ringCard(b).getByRole("button", { name: "Answer" }).click();
  await bar(b).waitFor({ timeout: 30000 });
  await sleep(15000);
  for (const app of [a, b]) {
    const up = await app.page.evaluate(() => (window.__pcs || []).some((pc) => pc.connectionState === "connected"));
    assert.ok(!up, `${app.peer.name} has no connection without a relay to carry it`);
  }
}, { timeout: 180000 });
