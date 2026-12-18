// A 1:1 call on a network that drops every UDP packet: guest Wi-Fi that
// passes only TCP. Nothing is forced; ICE runs with the ordinary policy. With
// no UDP the cores reach each other over libp2p's TCP transport, and the call
// must find the member relay, which the webview reaches over TURN/TCP on
// loopback and which carries media over that TCP connection, and connect
// through it.
//
// Meaningful only under a real UDP block: `make e2e-udp-blocked` runs it in a
// network namespace whose firewall drops all UDP (scripts/e2e/udp-blocked.sh)
// and sets E2E_UDP_BLOCKED=1. Without that the spec only says so and passes.
//
// `make e2e-https-only` runs it on a harsher network still: nothing out but
// tcp/443. The rendezvous answers only there, on its guest gateway, and the
// cores reach it by a libp2p WebSocket the gateway hands to the node
// (cmd/rendezvous/p2pws.go); no core can dial another directly, so the two
// meet through the rendezvous's relay, and the call's member relay rides that.
import dgram from "node:dgram";
import net from "node:net";
import { test } from "../harness.mjs";

const bar = (app) => app.page.locator(".voice-bar");
const ringCard = (app) => app.page.locator(".ring-card:not(.invite)");

// True when a datagram to loopback cannot be sent: the firewall drops output
// UDP, which the kernel reports to the sender as EPERM.
const udpBlocked = () =>
  new Promise((resolve) => {
    const s = dgram.createSocket("udp4");
    s.send(Buffer.from("x"), 9, "127.0.0.1", (err) => {
      s.close();
      resolve(!!err);
    });
  });

// True when a TCP connection to host:port does not open within 2 s.
const tcpUnreachable = (host, port) =>
  new Promise((resolve) => {
    const c = net.connect({ host, port });
    const done = (v) => {
      c.destroy();
      resolve(v);
    };
    c.setTimeout(2000, () => done(true));
    c.once("connect", () => done(false));
    c.once("error", () => done(true));
  });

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
        out.push({ local: l?.candidateType, localProto: l?.protocol, relayProto: l?.relayProtocol, localAddr: l?.address, remote: rc?.candidateType, remoteAddr: rc?.address });
      });
    }
    return out;
  });

test("no UDP (and, under https-only, nothing but tcp/443 behind a NAT): a 1:1 call connects through the member relay over TCP", async ({ world, assert, waitFor, sleep, step }) => {
  if (process.env.E2E_UDP_BLOCKED !== "1") {
    step("not under a UDP block (run it with `make e2e-udp-blocked`): nothing to check");
    return;
  }
  assert.ok(await udpBlocked(), "the namespace's firewall drops UDP");
  if (process.env.E2E_HTTPS_ONLY === "1") {
    const rawPort = Number(process.env.E2E_BASE_PORT || 47300);
    assert.ok(await tcpUnreachable(process.env.E2E_RDV_WS_HOST, rawPort), "the rendezvous's libp2p port is out of reach");
    assert.match(world.bootstrap, /\/tcp\/443\/ws\//, "the cores know the rendezvous only by its HTTPS door");
    step(`HTTPS only: the cores bootstrap from ${world.bootstrap}`);
  }

  const [alice, bashir] = await world.peers(2);
  await world.guild({ name: "Guest Wi-Fi", members: [alice, bashir] });
  await world.dm(alice, bashir);
  const a = await alice.open({ viewport: "laptop", watchMedia: true });
  const b = await bashir.open({ viewport: "laptop", watchMedia: true });

  step("Alice calls, Bashir answers");
  await a.openDM("Bashir");
  await a.page.getByRole("button", { name: "Start a call" }).click();
  await bar(a).waitFor({ timeout: 30000 });
  await ringCard(b).waitFor({ timeout: 45000 });
  await ringCard(b).getByRole("button", { name: "Answer" }).click();
  const t0 = Date.now();
  for (const app of [a, b]) {
    await waitFor(async () => /Voice connected/.test(await bar(app).innerText()), {
      timeout: 45000,
      message: `${app.peer.name}'s call to connect with no UDP`,
    });
  }
  step(`connected ${Date.now() - t0} ms after the answer`);
  await a.waitForMedia("audio");
  await b.waitForMedia("audio");

  for (const app of [a, b]) {
    const ps = await paths(app);
    step(`${app.peer.name}'s path: ${JSON.stringify(ps)}`);
    assert.ok(ps.length >= 1, `${app.peer.name} has a selected candidate pair`);
    // A relay candidate's own protocol is that of its allocation, which the
    // member relay keeps inside itself; what goes on the wire is how the
    // webview reaches the relay (relayProtocol).
    for (const p of ps) {
      const wire = p.local === "relay" ? p.relayProto : p.localProto;
      assert.equal(wire, "tcp", `${app.peer.name} reaches the far side over TCP: ${JSON.stringify(p)}`);
      assert.equal(p.local, "relay", `${app.peer.name}'s path is the member relay: ${JSON.stringify(p)}`);
      assert.match(p.localAddr, /^192\.0\.2\.\d+$/, `relayed by the member relay: ${JSON.stringify(p)}`);
    }
  }

  step("audio keeps arriving for 15 s");
  let last = [await a.inbound(), await b.inbound()];
  for (let i = 0; i < 3; i++) {
    await sleep(5000);
    const now = [await a.inbound(), await b.inbound()];
    assert.ok(now[0].audio > last[0].audio, `Alice still receiving audio at ${(i + 1) * 5} s`);
    assert.ok(now[1].audio > last[1].audio, `Bashir still receiving audio at ${(i + 1) * 5} s`);
    last = now;
  }
}, { timeout: 240000 });
