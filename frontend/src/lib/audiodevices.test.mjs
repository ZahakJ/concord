// The microphone and speaker follow the hardware (lib/audiodevices.js).
//
// The owner opened a call, plugged in a headset, and Concord carried on with
// the laptop's microphone. Then the Voice & video panel needed "Show device
// names" pressed several times before it showed any. Both are covered here:
// the device-selection rules, the call follower driving a mesh, and the
// device-name pipeline that used to need the clicks.
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { dirname, join } from "node:path";
import {
  decideInput,
  decideOutput,
  namesState,
  looksLikeHeadset,
  defaultOf,
  shape,
  latest,
  NAMES_COPY,
} from "./audiodevices.js";

let failures = 0;
const check = (name, ok, extra = "") => {
  if (!ok) {
    failures++;
    console.log("  FAIL", name, extra);
  }
};
const tick = () => new Promise((r) => setTimeout(r, 0));

// ---- the lists ----
const laptop = { id: "mic-laptop", label: "Built-in Microphone", groupId: "g-laptop" };
const usb = { id: "mic-usb", label: "Blue Yeti", groupId: "g-yeti" };
const jabra = { id: "mic-jabra", label: "Jabra Evolve2 65", groupId: "g-jabra" };
const androidHeadset = { id: "mic-hs", label: "Headset earpiece", groupId: "g-hs" };
const def = (d) => ({ id: "default", label: `Default - ${d.label}`, groupId: d.groupId });

// ---- 1. Default follows the system ----
{
  const prev = [def(laptop), laptop, usb];
  const next = [def(usb), laptop, usb]; // the OS default moved to the Yeti
  const d = decideInput({ pref: "", active: "", prev, next });
  check("default: a moved OS default reopens the mic on it", d?.target === "" && d.reason === "default-changed");
  check("default: and names where it went", d?.device?.id === "mic-usb");
  check("default: nothing moved, nothing happens", decideInput({ pref: "", active: "", prev, next: prev }) === null);
  check(
    "default: the OS ending the track reopens on the default",
    decideInput({ pref: "", active: "", prev, next: prev, trackEnded: true })?.reason === "default-changed",
  );
  check("defaultOf resolves the alias by groupId", defaultOf(next)?.id === "mic-usb");
}

// ---- 2. An explicit choice is respected ----
{
  const prev = [def(laptop), laptop, usb];
  const next = [def(jabra), laptop, usb, jabra]; // a headset arrives and becomes default
  check(
    "explicit: a new headset does not take a picked, connected device's place",
    decideInput({ pref: "mic-usb", active: "mic-usb", prev, next }) === null,
  );
  check(
    "explicit: nor does the default moving",
    decideInput({ pref: "mic-usb", active: "mic-usb", prev: [def(laptop), laptop, usb], next: [def(usb), laptop, usb] }) === null,
  );
}

// ---- 3. A reappearing device is reselected ----
{
  const gone = decideInput({ pref: "mic-usb", active: "mic-usb", prev: [def(laptop), laptop, usb], next: [def(laptop), laptop] });
  check("reappear: the picked device leaving falls back to the default", gone?.target === "" && gone.reason === "gone");
  const back = decideInput({ pref: "mic-usb", active: "", prev: [def(laptop), laptop], next: [def(laptop), laptop, usb] });
  check("reappear: and coming back is picked again", back?.target === "mic-usb" && back.reason === "returned");
  check(
    "reappear: picked device present at the first look is used",
    decideInput({ pref: "mic-usb", active: "", prev: null, next: [laptop, usb] })?.target === "mic-usb",
  );
}

// ---- 4. A new headset switches automatically ----
{
  const prev = [def(laptop), laptop];
  const next = [def(laptop), laptop, jabra]; // Linux: the default alias does not move
  const d = decideInput({ pref: "", active: "", prev, next });
  check("headset: a new headset takes the call", d?.target === "mic-jabra" && d.reason === "new-headset");
  check(
    "headset: Android's wired headset counts",
    decideInput({ prev: [laptop], next: [laptop, androidHeadset] })?.target === "mic-hs",
  );
  check("headset: an Undo is remembered", decideInput({ prev, next, declined: new Set(["mic-jabra"]) }) === null);
  check("headset: not where the OS routes natively", decideInput({ prev, next, autoHeadset: false }) === null);
  check(
    "headset: a webcam's mic is not a headset",
    decideInput({ prev, next: [...prev, { id: "cam", label: "USB Camera Microphone", groupId: "c" }] }) === null,
  );
  // Before the mic is allowed, entries are anonymous; when names appear every
  // device looks new. That must not read as "a headset was just plugged in".
  const anon = [{ id: "", label: "", groupId: "" }];
  check("headset: a permission grant is not a plug-in", decideInput({ prev: anon, next }) === null);
  // The headset in use leaving: back to the default.
  const left = decideInput({ pref: "", active: "mic-jabra", prev: next, next: prev });
  check("headset: unplugging it goes back to the default", left?.target === "" && left.reason === "gone");
  check("labels", looksLikeHeadset("Pixel Buds Pro") && looksLikeHeadset("Bluetooth headset") && !looksLikeHeadset("Speakerphone"));
}

// ---- 5. The speaker comes with the headset ----
{
  const outLaptop = { id: "out-laptop", label: "Speakers", groupId: "g-laptop" };
  const outJabra = { id: "out-jabra", label: "Jabra Evolve2 65", groupId: "g-jabra" };
  const d = decideOutput({ prev: [outLaptop], next: [outLaptop, outJabra], pairWith: "g-jabra" });
  check("speaker: paired with the headset's mic", d?.target === "out-jabra");
  check("speaker: a picked speaker stays", decideOutput({ pref: "out-laptop", active: "out-laptop", prev: [outLaptop], next: [outLaptop, outJabra], pairWith: "g-jabra" }) === null);
  check("speaker: gone falls back", decideOutput({ active: "out-jabra", prev: [outLaptop, outJabra], next: [outLaptop] })?.target === "");
  check("speaker: back is picked again", decideOutput({ pref: "out-jabra", active: "", prev: [outLaptop], next: [outLaptop, outJabra] })?.target === "out-jabra");
}

// ---- 6. Device names: one grant, no button, never "several clicks" ----
{
  // Microphone allowed, camera never: the old panel's single "labelled" flag
  // over all three kinds kept "Show device names" up forever here.
  const s = shape([
    { kind: "audioinput", deviceId: "default", label: "Default", groupId: "a" },
    { kind: "audioinput", deviceId: "m1", label: "Jabra", groupId: "a" },
    { kind: "audiooutput", deviceId: "o1", label: "Speakers", groupId: "b" },
    { kind: "videoinput", deviceId: "c1", label: "", groupId: "c" },
  ]);
  check("names: audio named with an unnamed camera", s.audioNamed && !s.cameraNamed);
  check("names: no button once the mic is allowed", namesState({ audioNamed: s.audioNamed, permission: "prompt" }) === "ok");
  const before = shape([{ kind: "audioinput", deviceId: "", label: "", groupId: "" }]);
  check("names: before any grant, one ask", namesState({ audioNamed: before.audioNamed, permission: "prompt" }) === "ask");
  check("names: allowed but hidden opens quietly", namesState({ audioNamed: false, permission: "granted" }) === "quiet");
  check("names: the copy says Concord", /Concord/.test(NAMES_COPY.sub) && NAMES_COPY.button === "Allow microphone to choose devices");
}

// latest(): the newest enumeration wins even when an older one lands after it.
{
  let release;
  const slow = new Promise((r) => (release = r));
  const calls = [];
  const load = latest((n) => (n === 1 ? slow : Promise.resolve(n)));
  calls.push(load(1), load(2));
  release(1);
  const [a, b] = await Promise.all(calls);
  check("latest: the overtaken result is not fresh", a.fresh === false && b.fresh === true && b.out === 2);
}

// ---- the store + follower against a fake mediaDevices ----

function fakeMedia() {
  const listeners = new Set();
  const m = {
    granted: false,
    devices: [],
    enumerateCalls: 0,
    delays: [],
    async enumerateDevices() {
      m.enumerateCalls++;
      const snap = m.devices.map((d) => (m.granted ? d : { ...d, deviceId: "", label: "", groupId: "" }));
      const wait = m.delays.shift() || 0;
      if (wait) await new Promise((r) => setTimeout(r, wait));
      return snap;
    },
    async getUserMedia(c) {
      m.gum = (m.gum || 0) + 1;
      m.lastConstraints = c;
      if (c.video && m.cameraRefused) throw Object.assign(new Error("no"), { name: "NotAllowedError" });
      m.granted = true;
      return { getTracks: () => [{ stop() {} }], getAudioTracks: () => [] };
    },
    addEventListener(t, fn) {
      if (t === "devicechange") listeners.add(fn);
    },
    removeEventListener(t, fn) {
      listeners.delete(fn);
    },
    plug(list) {
      m.devices = list;
      for (const fn of listeners) fn();
    },
  };
  return m;
}
const mic = (d) => ({ kind: "audioinput", deviceId: d.id, label: d.label, groupId: d.groupId });

let n = 0;
async function fresh(media) {
  Object.defineProperty(globalThis, "navigator", {
    value: { mediaDevices: media, permissions: undefined },
    configurable: true,
    writable: true,
  });
  globalThis.localStorage = new Map();
  globalThis.localStorage.getItem = (k) => globalThis.localStorage.get(k) ?? null;
  globalThis.localStorage.setItem = (k, v) => globalThis.localStorage.set(k, v);
  return import(`./audiodevices.js?case=${++n}`);
}

// The multi-click bug, end to end: the panel subscribes, its meter opens the
// mic (the grant), and the list must come back named with no click at all.
{
  const media = fakeMedia();
  media.devices = [mic(def(laptop)), mic(laptop), mic(jabra)];
  media.delays = [30]; // the first, nameless enumeration is slow to land
  const AD = await fresh(media);
  const seen = [];
  AD.subscribeDevices((s) => seen.push(s));
  // The meter's getUserMedia resolves while the first enumeration is in flight.
  await media.getUserMedia({ audio: true });
  AD.noteGranted("audio");
  await new Promise((r) => setTimeout(r, 60));
  const last = AD.currentDevices();
  check("store: names arrive after the grant with no click", last.audioNamed === true, JSON.stringify(last));
  check(
    "store: the slow nameless read did not overwrite the named one",
    seen.at(-1)?.audioNamed === true && !seen.some((s, i) => i > 0 && !s.audioNamed && seen[i - 1].audioNamed),
  );
  check("store: and the panel offers nothing", AD.namesState({ audioNamed: last.audioNamed, permission: await AD.micPermission() }) === "ok");
}

// The follower: a headset plugged in mid-call swaps the mic and offers Undo.
{
  const media = fakeMedia();
  media.granted = true;
  media.devices = [mic(def(laptop)), mic(laptop)];
  const AD = await fresh(media);
  await AD.refreshDevices();
  const calls = [];
  const mesh = {
    devices: { mic: "", speaker: "" },
    localStream: { getAudioTracks: () => [] },
    async setInputDevice(id) {
      calls.push(id);
      this.devices.mic = id;
    },
    async setOutputDevice(id) {
      this.devices.speaker = id;
    },
  };
  const toasts = [];
  let prefs = { mic: "", speaker: "" };
  const f = AD.followDevices(mesh, { prefs: () => prefs, notify: (text, undo) => toasts.push({ text, undo }) });
  await tick();
  await f.settled();
  check("follow: nothing happens while nothing changes", calls.length === 0, JSON.stringify(calls));

  media.plug([mic(def(laptop)), mic(laptop), mic(jabra)]);
  await new Promise((r) => setTimeout(r, 10));
  await f.settled();
  check("follow: the new headset carries the call", mesh.devices.mic === "mic-jabra", JSON.stringify(calls));
  check("follow: and says so", toasts[0]?.text === "Switched to Jabra Evolve2 65");

  await toasts[0].undo();
  check("follow: Undo goes back", mesh.devices.mic === "");
  media.plug([mic(def(laptop)), mic(laptop), mic(jabra)]);
  await new Promise((r) => setTimeout(r, 10));
  await f.settled();
  check("follow: and stays back", mesh.devices.mic === "" && toasts.length === 1);

  // Picked by name: unplugged falls back, replugged comes back.
  prefs = { mic: "mic-jabra", speaker: "" };
  media.plug([mic(def(laptop)), mic(laptop)]);
  await new Promise((r) => setTimeout(r, 10));
  await f.settled();
  media.plug([mic(def(laptop)), mic(laptop), mic(jabra)]);
  await new Promise((r) => setTimeout(r, 10));
  await f.settled();
  check("follow: a picked device that returns is picked again", mesh.devices.mic === "mic-jabra", JSON.stringify(calls));

  f.stop();
  media.plug([mic(def(laptop)), mic(laptop)]);
  await new Promise((r) => setTimeout(r, 10));
  check("follow: stopped means stopped", mesh.devices.mic === "mic-jabra");
}

// ---- 7. No user-facing string in the call and device UI says "browser" ----
//
// To the person using it Concord is an app; that it runs in a webview, or in
// Brave launched by concord-web, is not theirs to decode. Comments may say
// browser; strings, markup and copy may not.
{
  const here = dirname(fileURLToPath(import.meta.url));
  const files = [
    "../modals/ModalDevices.svelte",
    "../VoicePanel.svelte",
    "../AudioRoutePicker.svelte",
    "./devices.js",
    "./audiodevices.js",
  ];
  for (const f of files) {
    const src = readFileSync(join(here, f), "utf8")
      .replace(/<!--[\s\S]*?-->/g, "")
      .replace(/\/\*[\s\S]*?\*\//g, "")
      .replace(/(^|[^:"'`])\/\/.*$/gm, "$1");
    const hits = src.split("\n").filter((l) => /browser/i.test(l));
    check(`no "browser" in ${f}`, hits.length === 0, hits.join("\n"));
  }
}

if (failures) {
  console.log(`audiodevices: ${failures} failed`);
  process.exit(1);
}
console.log("audiodevices: ok");
