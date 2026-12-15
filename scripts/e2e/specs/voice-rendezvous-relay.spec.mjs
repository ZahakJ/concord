// A call whose webviews may use no path but the rendezvous's relay
// (cmd/rendezvous/turn.go, docs/CALL-RELAY.md) connects and carries audio both
// ways. The relay is staged, as on a node not yet advertised: each core asks
// for it with the development switch CONCORD_DEV_STAGED_RELAY=1. "Hide my IP"
// makes each page relay-only, and the member relay is switched off on both, so
// the rendezvous relay is the only path there is. The selected pair is relay
// to relay at the relay's own addresses (198.18.0.0/15, never the member
// relay's 192.0.2.0/24), and received RTP keeps growing on both ends.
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

// RTP packets received and sent, audio only, over the page's live connections.
const rtp = (app) =>
  app.page.evaluate(async () => {
    const t = { rx: 0, tx: 0 };
    for (const pc of window.__pcs || []) {
      if (pc.connectionState === "closed") continue;
      (await pc.getStats()).forEach((r) => {
        if (r.kind !== "audio") return;
        if (r.type === "inbound-rtp") t.rx += r.packetsReceived || 0;
        if (r.type === "outbound-rtp") t.tx += r.packetsSent || 0;
      });
    }
    return t;
  });

test("relay-only ICE through the rendezvous relay: the call connects and RTP flows both ways", async ({ world, assert, waitFor, sleep, step }) => {
  assert.ok(world.gateway, "the harness names the rendezvous's gateway");
  const [alice, bashir] = await world.peers(2);
  await world.guild({ name: "Relay", members: [alice, bashir] });
  await world.dm(alice, bashir);

  // No member relay: the rendezvous's is the only one.
  for (const p of [alice, bashir]) await p.rpc("SetMediaRelay", false);
  for (const p of [alice, bashir]) {
    p.env.CONCORD_GUEST_BASE = world.gateway;
    p.env.CONCORD_DEV_STAGED_RELAY = "1";
    await p.restart();
  }
  for (const p of [alice, bashir]) {
    const cfg = await p.rpc("CallIceServers");
    assert.ok(cfg.relayAvailable, `${p.name}'s core was given the staged relay: ${JSON.stringify(cfg.status)}`);
  }
  const a = await alice.open({ viewport: "laptop", watchMedia: true, prefs: { hideCallIp: true } });
  const b = await bashir.open({ viewport: "laptop", watchMedia: true, prefs: { hideCallIp: true } });

  step("Alice calls, Bashir answers");
  await a.openDM("Bashir");
  await a.page.getByRole("button", { name: "Start a call" }).click();
  await bar(a).waitFor({ timeout: 30000 });
  await ringCard(b).waitFor({ timeout: 45000 });
  await ringCard(b).getByRole("button", { name: "Answer" }).click();

  for (const app of [a, b]) {
    await waitFor(async () => /Voice connected/.test(await bar(app).innerText()), {
      timeout: 45000,
      message: `${app.peer.name}'s call to connect through the rendezvous relay`,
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
      assert.match(p.localAddr, /^198\.(18|19)\.\d+\.\d+$/, `relayed by the rendezvous relay: ${JSON.stringify(p)}`);
      assert.match(p.remoteAddr, /^198\.(18|19)\.\d+\.\d+$/, `the far end allocated on the same relay: ${JSON.stringify(p)}`);
      assert.notEqual(p.localAddr, p.remoteAddr, "each allocation has an address of its own");
      assert.equal(p.proto, "tcp", "the page reaches the relay over TURN/TCP");
    }
  }

  step("RTP keeps arriving on both ends for 30 s");
  let last = [await rtp(a), await rtp(b)];
  for (let i = 0; i < 6; i++) {
    await sleep(5000);
    const now = [await rtp(a), await rtp(b)];
    for (const [k, who] of [[0, "Alice"], [1, "Bashir"]]) {
      assert.ok(now[k].rx > last[k].rx, `${who} still receiving RTP at ${(i + 1) * 5} s`);
      assert.ok(now[k].tx > last[k].tx, `${who} still sending RTP at ${(i + 1) * 5} s`);
    }
    last = now;
  }
  step(`RTP packets: Alice ${last[0].rx} in / ${last[0].tx} out, Bashir ${last[1].rx} in / ${last[1].tx} out`);
  // Thirty seconds of Opus is 1,500 packets each way; most of them arrived.
  // (Sent and received are not compared: a page's sent count starts with its
  // track, before the far end answers.)
  for (const [k, who] of [[0, "Alice"], [1, "Bashir"]]) {
    assert.ok(last[k].rx >= 1200, `${who} received ${last[k].rx} RTP packets through the relay`);
  }
}, { timeout: 240000 });

test("a core without the development switch is not given the staged relay", async ({ world, assert }) => {
  const [alice] = await world.peers(1);
  alice.env.CONCORD_GUEST_BASE = world.gateway;
  await alice.restart();
  const cfg = await alice.rpc("CallIceServers");
  assert.ok(!cfg.relayAvailable, `an unadvertised relay was handed to a release core: ${JSON.stringify(cfg)}`);
}, { timeout: 120000 });
