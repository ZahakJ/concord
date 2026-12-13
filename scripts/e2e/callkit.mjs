// Shared driving for the call matrix (scripts/e2e/specs/voice-matrix-*.spec.mjs).
//
// Every page in the matrix speaks a steady tone of its own frequency in place
// of the fake microphone's beep, so "who does this page hear" has an exact
// answer: the dominant frequency of every remote voice the page is PLAYING
// (an element that is not paused, not muted, at a volume above zero) names the
// person behind it. Received-but-silenced audio, such as a second device of a
// person the room already plays, does not count as heard.
import { sleep, waitFor } from "./harness.mjs";

// One tone per person, far enough apart (and off each other's low harmonics)
// that an FFT bin of ~6 Hz cannot confuse them.
export const TONES = { Alice: 300, Bashir: 470, Chen: 650, Dana: 830, Emre: 1010, AlicePhone: 1190 };
const SLACK = 25; // Hz either side of a tone that still names its owner

export const bar = (app) => app.page.locator(".voice-bar, .voice-line");
export const ringCard = (app) => app.page.locator(".ring-card:not(.invite)");
export const room = (app, name) => app.page.locator(".channel", { hasText: name }).first();
export const callLine = (app, text) => app.page.locator(".system-msg.call-missed", { hasText: text });

// The init script for a page whose microphone is a steady sine at `hz`.
function toneScript(hz) {
  return `(${function (hz) {
    const md = navigator.mediaDevices;
    if (!md?.getUserMedia) return;
    const orig = md.getUserMedia.bind(md);
    md.getUserMedia = async (c) => {
      const s = await orig(c);
      if (c && c.audio) {
        const ac = new AudioContext();
        const o = ac.createOscillator();
        const g = ac.createGain();
        o.frequency.value = hz;
        g.gain.value = 0.5;
        const d = ac.createMediaStreamDestination();
        o.connect(g).connect(d);
        o.start();
        for (const t of s.getAudioTracks()) {
          s.removeTrack(t);
          t.stop();
        }
        s.addTrack(d.stream.getAudioTracks()[0]);
      }
      return s;
    };
  }})(${hz});`;
}

// open(peer) → an App on a laptop viewport whose microphone is the person's
// tone and whose peer connections are watched. `tone` overrides the name's.
export async function open(peer, { tone, viewport = "laptop" } = {}) {
  const hz = tone || TONES[peer.name];
  if (!hz) throw new Error(`no tone for ${peer.name}`);
  return peer.open({ viewport, watchMedia: true, init: toneScript(hz) });
}

// The dominant frequency of every remote audio track the page is playing.
async function spectrum(app) {
  return app.page.evaluate(async () => {
    const ac = (window.__probeAC ||= new AudioContext());
    if (ac.state === "suspended") await ac.resume().catch(() => {});
    const probes = (window.__probes ||= new Map());
    const live = [];
    for (const el of window.__mediaEls || []) {
      const s = el.srcObject;
      if (!s?.getAudioTracks) continue;
      const playing = !el.paused && !el.muted && el.volume > 0;
      for (const t of s.getAudioTracks()) {
        if (t.readyState !== "live") continue;
        let an = probes.get(t.id);
        if (!an) {
          const src = ac.createMediaStreamSource(new MediaStream([t]));
          an = ac.createAnalyser();
          an.fftSize = 8192;
          an.smoothingTimeConstant = 0.6;
          src.connect(an);
          probes.set(t.id, an);
          an.__new = true;
        }
        live.push({ t, an, playing, enabled: t.enabled });
      }
    }
    if (live.some((x) => x.an.__new)) await new Promise((r) => setTimeout(r, 500));
    const out = [];
    for (const { an, playing, enabled } of live) {
      an.__new = false;
      const bins = new Float32Array(an.frequencyBinCount);
      an.getFloatFrequencyData(bins);
      const hzPer = ac.sampleRate / an.fftSize;
      let best = -Infinity;
      let at = 0;
      for (let i = Math.floor(150 / hzPer); i < Math.min(bins.length, 2000 / hzPer); i++) {
        if (bins[i] > best) {
          best = bins[i];
          at = i;
        }
      }
      out.push({ hz: Math.round(at * hzPer), db: Math.round(best), playing: playing && enabled });
    }
    return out;
  });
}

const nameOf = (hz) => Object.entries(TONES).find(([, f]) => Math.abs(f - hz) <= SLACK)?.[0] || `?${hz}Hz`;

// heard(app) → the sorted names of everyone this page is playing a voice of.
export async function heard(app) {
  const s = await spectrum(app);
  return [...new Set(s.filter((x) => x.playing && x.db > -75).map((x) => nameOf(x.hz)))].sort();
}

// expectHeard(app, names): waits until the page plays exactly these voices,
// and then checks it still does a few seconds later (a voice that is about to
// drop out, or a ghost about to arrive, fails here rather than in the next
// case).
export async function expectHeard(app, names, { timeout = 60000, hold = 3000 } = {}) {
  const want = [...names].sort().join(",");
  let last = "";
  await waitFor(
    async () => {
      last = (await heard(app)).join(",");
      return last === want;
    },
    { timeout, interval: 700, message: `${app.peer.name} to hear [${want}] (hears [${last}])` },
  );
  if (hold) {
    await sleep(hold);
    const again = (await heard(app)).join(",");
    if (again !== want) throw new Error(`${app.peer.name} heard [${want}], then [${again}] ${hold} ms later`);
  }
}

// barText(app): the call bar's words, "" when the page is in no call.
export async function barText(app) {
  if (!(await bar(app).count())) return "";
  return (await bar(app).first().innerText().catch(() => "")).replace(/\s+/g, " ").trim();
}

// The rooms this observer's node hears people in: {channelId: [names]}, by
// display name of the peers given (others shown as fingerprints).
export async function rosters(observer, peers) {
  const byFpr = Object.fromEntries(peers.map((p) => [p.fingerprint, p.name]));
  const out = {};
  for (const e of await observer.rpc("VoiceRosters")) {
    (out[e.channelId] ||= new Set()).add(byFpr[e.fingerprint] || e.fingerprint.slice(0, 8));
  }
  return Object.fromEntries(Object.entries(out).map(([k, v]) => [k, [...v].sort()]));
}

// expectRooms(observers, peers, want): every observer's node agrees that the
// rooms hold exactly `want` ({channelId: [names]}; a room not named must be
// empty), not counting the observer itself (a node does not hear its own
// heartbeat). That is also "nobody is in two calls": one name in two rooms
// fails it.
//
// members: {channelId: [names]} for rooms not every observer belongs to (a DM,
// a group DM). A node only hears the rooms of conversations it is in, so an
// observer outside one says nothing about it.
export async function expectRooms(observers, peers, want, { timeout = 45000, members = {} } = {}) {
  for (const o of observers) {
    const sees = (ch) => !members[ch] || members[ch].includes(o.name);
    const exp = {};
    for (const [ch, names] of Object.entries(want)) {
      const others = names.filter((n) => n !== o.name).sort();
      if (others.length && sees(ch)) exp[ch] = others;
    }
    let got = {};
    await waitFor(
      async () => {
        got = Object.fromEntries(Object.entries(await rosters(o, peers)).filter(([ch]) => sees(ch)));
        return JSON.stringify(sortKeys(got)) === JSON.stringify(sortKeys(exp));
      },
      { timeout, interval: 1000, message: `${o.name}'s rooms to be ${JSON.stringify(exp)} (are ${JSON.stringify(got)})` },
    );
  }
}
const sortKeys = (o) => Object.fromEntries(Object.entries(o).sort(([a], [b]) => a.localeCompare(b)));

// noTwoCalls(observers, peers): nobody appears in two rooms at once, in any
// observer's view, right now.
export async function noTwoCalls(observers, peers) {
  for (const o of observers) {
    const r = await rosters(o, peers);
    const seen = {};
    for (const [ch, names] of Object.entries(r)) {
      for (const n of names) {
        if (seen[n] && seen[n] !== ch) throw new Error(`${o.name} sees ${n} in two calls: ${JSON.stringify(r)}`);
        seen[n] = ch;
      }
    }
  }
}

// Clicks the DM header's call button, whichever it is: "Start a call", or the
// "Live · Join" a call in progress puts there.
export async function callFromHeader(app) {
  const btn = app.page.getByRole("button", { name: /^(Start a call|Live.*Join)/ }).first();
  await btn.click({ timeout: 20000 });
}

export async function startDMCall(app, name) {
  await app.openDM(name);
  await callFromHeader(app);
  await bar(app).waitFor({ timeout: 30000 });
}

export async function joinRoom(app, guild, name) {
  await app.openGuild(guild);
  await room(app, name).click();
  await bar(app).waitFor({ timeout: 45000 });
}

// hangUp(app): the call bar's hang-up (End call / Leave call), then the bar goes.
export async function hangUp(app) {
  await app.page.getByRole("button", { name: /^(End call|Leave call|Leave voice|Disconnect)$/ }).first().click();
  await bar(app).waitFor({ state: "detached", timeout: 20000 });
}

// answer / decline the ring card.
export async function answer(app) {
  await ringCard(app).getByRole("button", { name: "Answer" }).click();
  await bar(app).waitFor({ timeout: 30000 });
}
export async function decline(app) {
  await ringCard(app).getByRole("button", { name: "Decline" }).click();
  await ringCard(app).waitFor({ state: "detached", timeout: 10000 });
}

// groupDM(world, owner, others) → the group DM's guild row on `owner`, once
// every member holds it with everyone in it.
export async function groupDM(world, owner, others, { name } = {}) {
  for (const p of others) await owner.rpc("VerifyFingerprint", p.fingerprint);
  const g = await owner.rpc("CreateGroupDM", others.map((p) => p.fingerprint));
  if (name) await owner.rpc("RenameDM", g.id, name);
  for (const p of [owner, ...others]) {
    await waitFor(
      async () => {
        const x = (await p.guilds()).find((y) => y.id === g.id);
        return x && (x.dmMembers ?? 0) >= others.length + 1 && (!name || x.name === name);
      },
      { timeout: 90000, message: `${p.name} to hold the group DM with everyone in it` },
    );
  }
  return { id: g.id, channelId: g.channels?.[0]?.id, name: name || g.name };
}

// stayQuiet(apps, ms): through `ms`, none of these pages shows a ring card.
export async function stayQuiet(apps, ms = 6000) {
  const end = Date.now() + ms;
  while (Date.now() < end) {
    for (const a of apps) if (await ringCard(a).count()) throw new Error(`${a.peer.name} is being rung`);
    await sleep(500);
  }
}

// expectBar(app, re): the call bar's words match `re` (waits for it).
export async function expectBar(app, re, { timeout = 45000 } = {}) {
  let t = "";
  await waitFor(
    async () => {
      t = await barText(app);
      return re.test(t);
    },
    { timeout, interval: 400, message: `${app.peer.name}'s call bar to match ${re} (reads "${t}")` },
  );
}

// teardown(apps, peers): everyone still in a call hangs up; then nobody is in
// any room, nobody plays a voice, and no peer connection is left up.
export async function teardown(apps, peers) {
  for (const a of apps) if (await bar(a).count()) await hangUp(a);
  await expectRooms(peers, peers, {});
  for (const a of apps) {
    await expectHeard(a, [], { hold: 0, timeout: 20000 });
    await waitFor(async () => (await a.inbound()).connected === 0, {
      timeout: 30000,
      message: `${a.peer.name} to hold no media connection`,
    });
    if (await ringCard(a).count()) throw new Error(`${a.peer.name} is still being rung after teardown`);
  }
}

// fixme(name, fn, opts, why): a matrix case that fails on the app as it is,
// reported to whoever is fixing it (`why` says where). It is registered only
// under E2E_FIXME=1, so the suite stays green until the fix lands and the case
// is turned back into a plain test().
import { test } from "./harness.mjs";
export function fixme(name, fn, opts = {}, why = "") {
  if (process.env.E2E_FIXME) test(`${name} [fixme: ${why}]`, fn, opts);
}

// The banner a person who left a DM call (or declined its ring) is offered to
// go back in without ringing anybody.
export const joinBanner = (app) => app.page.getByRole("button", { name: /^Join call/ }).first();
// "Waiting for <name>" on the side still in the call.
export const waitingFor = (app, name) => app.page.getByText(`Waiting for ${name}`).and(app.page.locator(":not(.sr-only)")).first();
