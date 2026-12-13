// audiodevices.js: the microphone and speaker follow the hardware, the way a
// calling app should.
//
// devices.js opens a device when asked; this file decides WHICH device, again,
// every time something is plugged in or pulled out. Three rules, in order:
//
//   1. A device you picked by name is yours. While it is connected it is the
//      one in use; when it disconnects the call falls back to the system
//      default, and when it comes back the call goes back to it.
//   2. A headset or headphones connected mid-call take the call over (and the
//      toast offers Undo), unless rule 1 has a connected device to keep.
//   3. Otherwise "Default" means the OS default as it is NOW, not as it was
//      when the call started: a default that moved, or a track the OS ended,
//      reopens the microphone on the current default.
//
// Every switch is a replaceTrack on the existing senders (voice.js
// setInputDevice), so nothing renegotiates and the gap is the time it takes
// the OS to open the new device.
//
// The decision is a pure function (decideInput / decideOutput) so it can be
// tested without a browser; the store and the call follower below are the
// thin glue around it.

// The native call-audio plugin (Android), reached through the runtime global
// like devices.js does; this file imports nothing so it runs under plain node.
const routePlugin = () => (typeof window !== "undefined" ? window.Capacitor?.Plugins?.CallAudio : null);
const canRouteAudio = () => !!routePlugin()?.setRoute;

// ---- pure: what the lists mean ----

// Chromium's aliases for "whatever the OS picks", not devices of their own.
const VIRTUAL = new Set(["", "default", "communications"]);
export const isVirtual = (id) => VIRTUAL.has(id || "");

// What a headset or a pair of headphones calls itself. Android's WebView
// names a wired headset's mic "Headset earpiece" and a Bluetooth one
// "Bluetooth headset"; desktops report the product name.
const HEADSETISH =
  /head ?(set|phone)|earpiece|earphone|ear ?bud|airpods|\bbuds\b|hands-?free|bluetooth|\bbt\b|wireless|usb|jabra|plantronics|\bpoly\b|hyperx|arctis|steelseries|razer|corsair|sennheiser|bose|beats|wh-1000|wf-1000/i;
// Things that match the above but are not on anybody's head.
const NOT_WORN = /built-?in|internal|speakerphone|microphone array|webcam|camera|monitor of/i;
export const looksLikeHeadset = (label) => !!label && HEADSETISH.test(label) && !NOT_WORN.test(label);

const real = (list) => (list || []).filter((d) => !isVirtual(d.id));
const has = (list, id) => !!id && (list || []).some((d) => d.id === id);

// defaultOf: the physical device the OS default currently points at, when the
// platform says (Chromium's "default" entry shares its groupId and is labelled
// "Default - <name>"). null when it can't be told.
export function defaultOf(list) {
  const d = (list || []).find((x) => x.id === "default");
  if (!d) return real(list)[0] || null;
  const name = (d.label || "").replace(/^Default\s*-\s*/i, "");
  return (
    real(list).find((x) => d.groupId && x.groupId === d.groupId) ||
    real(list).find((x) => name && x.label === name) ||
    null
  );
}

// A fingerprint of where the default points; it changing is "the OS default
// moved" (a headset became the default, the default device was unplugged).
const defaultSig = (list) => {
  const d = (list || []).find((x) => x.id === "default");
  if (d) return `${d.groupId || ""}|${d.label || ""}`;
  return real(list)[0]?.id || "";
};

const named = (d) => d?.label || "";

// Whether a list can be compared against at all: before the microphone is
// allowed, an engine shows anonymous entries (empty ids and names), and every
// device "appears" the moment names are revealed. Only a named list says what
// is new.
const comparable = (list) => real(list).length > 0 && real(list).every((d) => d.id && d.label);

// decideInput: given what is plugged in now and before, where should the call's
// microphone be? Returns null for "leave it", else { target, reason, device }:
// target "" is the system default, anything else an exact device id.
//
//   pref       the device the person picked ("" = Default)
//   active     the device the call is using now ("" = the default)
//   prev/next  audioinput lists, [{ id, label, groupId }] (prev null: first look)
//   declined   ids an Undo turned down; not auto-picked again while connected
//   autoHeadset whether rule 2 applies here (off where the OS routes natively)
//   trackEnded the live track was ended by the OS (device gone or reset)
export function decideInput({
  pref = "",
  active = "",
  prev = null,
  next = [],
  declined = new Set(),
  autoHeadset = true,
  trackEnded = false,
} = {}) {
  const find = (id) => (next || []).find((d) => d.id === id) || null;
  // 1. The picked device, while it is here.
  if (pref && has(next, pref)) {
    if (active !== pref) return { target: pref, reason: "returned", device: find(pref) };
    return trackEnded ? { target: pref, reason: "reopen", device: find(pref) } : null;
  }
  // 2. A headset that just arrived.
  if (prev && autoHeadset && comparable(prev)) {
    const fresh = real(next).filter((d) => !has(prev, d.id) && !declined.has(d.id));
    const movedTo = defaultSig(prev) !== defaultSig(next) ? defaultOf(next) : null;
    const headset =
      fresh.find((d) => looksLikeHeadset(d.label)) ||
      // Unnamed, but the OS made it the default the moment it arrived.
      fresh.find((d) => movedTo && d.id === movedTo.id && !d.label) ||
      null;
    if (headset && headset.id !== active) return { target: headset.id, reason: "new-headset", device: headset };
  }
  // The device in use is gone: back to the default.
  if (active && !has(next, active)) return { target: "", reason: "gone", device: defaultOf(next) };
  // 3. Following the default.
  if (!active) {
    const moved = prev && comparable(prev) && defaultSig(prev) !== defaultSig(next);
    if (moved || trackEnded) return { target: "", reason: "default-changed", device: defaultOf(next) };
    return null;
  }
  return trackEnded ? { target: active, reason: "reopen", device: find(active) } : null;
}

// decideOutput: the same for the speaker, where the platform can route one
// (setSinkId). `pairWith` is the groupId of a headset the microphone just
// moved to, so its earphones come with it. "" stays the default, which
// Chromium already follows by itself.
export function decideOutput({
  pref = "",
  active = "",
  prev = null,
  next = [],
  declined = new Set(),
  autoHeadset = true,
  pairWith = "",
} = {}) {
  const find = (id) => (next || []).find((d) => d.id === id) || null;
  if (pref && has(next, pref)) return active !== pref ? { target: pref, reason: "returned", device: find(pref) } : null;
  if (autoHeadset) {
    const paired = pairWith && real(next).find((d) => d.groupId === pairWith);
    if (paired && paired.id !== active) return { target: paired.id, reason: "new-headset", device: paired };
    if (prev && comparable(prev)) {
      const fresh = real(next).filter((d) => !has(prev, d.id) && !declined.has(d.id));
      const phones = fresh.find((d) => looksLikeHeadset(d.label));
      if (phones && phones.id !== active) return { target: phones.id, reason: "new-headset", device: phones };
    }
  }
  if (active && !has(next, active)) return { target: "", reason: "gone", device: defaultOf(next) };
  return null;
}

// ---- pure: device names ----
//
// A platform shows device names only after the microphone has been allowed
// once (cameras after the camera). What the Voice & video panel offers:
//
//   "ok"     names are showing — nothing to offer, ever
//   "quiet"  the microphone is allowed but names are still hidden (some
//            engines only show them while a stream is open): open and close
//            the mic once without asking anybody anything
//   "ask"    never allowed: one button, "Allow microphone to choose devices"
//
// Only AUDIO names count. The old panel hid every name behind one flag over
// all three kinds, so a person who had allowed the mic but never the camera
// was shown the button forever, and pressing it asked for the camera too.
export function namesState({ audioNamed, permission }) {
  if (audioNamed) return "ok";
  return permission === "granted" ? "quiet" : "ask";
}

// What the panel says about it. "Concord", never "your browser": to the person
// using it this is an app, whatever engine it runs on.
export const NAMES_COPY = {
  button: "Allow microphone to choose devices",
  sub: "Concord can show your devices once you've allowed the microphone.",
  denied: "Concord can't use the microphone, so it can't show your devices. Allow the microphone for Concord, then try again.",
};

// latest(fn): wrap an async loader so that only the most recently STARTED call
// may deliver. Two enumerations in flight (the panel opening, a devicechange,
// a permission grant) used to land in whatever order they finished, and an
// older, nameless list could overwrite the fresh one that followed a grant.
export function latest(fn) {
  let seq = 0;
  return async (...args) => {
    const my = ++seq;
    const out = await fn(...args);
    return my === seq ? { out, fresh: true } : { out, fresh: false };
  };
}

// ---- the device store: one listener for the whole app ----

const BUCKET = { audioinput: "mic", audiooutput: "speaker", videoinput: "camera" };
const md = () => (typeof navigator !== "undefined" ? navigator.mediaDevices : null);

// shape: enumerateDevices' answer as { mic, speaker, camera, audioNamed,
// cameraNamed }, each list [{ id, label, groupId }] in the order given.
export function shape(all, { outputs = true } = {}) {
  const out = { mic: [], speaker: [], camera: [], audioNamed: false, cameraNamed: false };
  for (const d of all || []) {
    const b = BUCKET[d.kind];
    if (!b || (b === "speaker" && !outputs)) continue;
    out[b].push({ id: d.deviceId, label: d.label || "", groupId: d.groupId || "" });
  }
  // Named when every real entry has a name; an empty list has nothing hidden.
  const allNamed = (l) => real(l).every((d) => d.label) && !l.some((d) => d.id === "" && !d.label);
  out.audioNamed = allNamed(out.mic) && allNamed(out.speaker);
  out.cameraNamed = allNamed(out.camera);
  return out;
}

let snapshot = shape([]);
let loaded = false;
const subs = new Set();
let listening = false;
const canPickOutput =
  typeof HTMLMediaElement !== "undefined" && typeof HTMLMediaElement.prototype.setSinkId === "function";

const enumerate = latest(async () => {
  const m = md();
  if (!m?.enumerateDevices) return [];
  try {
    return await m.enumerateDevices();
  } catch {
    return [];
  }
});

// refreshDevices re-reads the hardware and tells every subscriber. A result
// overtaken by a later refresh is dropped (see latest).
export async function refreshDevices() {
  const { out, fresh } = await enumerate();
  if (!fresh) return snapshot;
  snapshot = shape(out, { outputs: canPickOutput });
  loaded = true;
  for (const fn of subs) {
    try {
      fn(snapshot);
    } catch (err) {
      console.warn("devices subscriber", err);
    }
  }
  return snapshot;
}

export const currentDevices = () => snapshot;
export const devicesLoaded = () => loaded;

function listen() {
  if (listening) return;
  const m = md();
  if (!m?.addEventListener) return;
  listening = true;
  m.addEventListener("devicechange", () => refreshDevices());
  // Allowing the microphone (here, in a call, or from the OS settings) is the
  // moment names appear; watch the permission too, where it can be watched.
  permissionStatus().then((st) => {
    if (st) st.onchange = () => refreshDevices();
  });
}

// subscribeDevices(fn): fn(snapshot) now (once loaded) and on every change.
// Returns an unsubscribe. The devicechange listener is installed on first use
// and stays for the life of the page, call or no call.
export function subscribeDevices(fn) {
  listen();
  subs.add(fn);
  if (loaded) fn(snapshot);
  else refreshDevices();
  return () => subs.delete(fn);
}

// ---- microphone permission ----

const GRANTED_KEY = "concord.micAllowed";

function permissionStatus() {
  try {
    return navigator.permissions?.query?.({ name: "microphone" }).catch(() => null) || Promise.resolve(null);
  } catch {
    return Promise.resolve(null);
  }
}

// micPermission: "granted" | "denied" | "prompt". Engines without the
// Permissions API for the mic fall back to whether a stream has ever opened.
export async function micPermission() {
  const st = await permissionStatus();
  if (st?.state) return st.state;
  try {
    return localStorage.getItem(GRANTED_KEY) ? "granted" : "prompt";
  } catch {
    return "prompt";
  }
}

// noteGranted: a stream of this kind just opened, so its names are visible
// now. devices.js calls it on every successful open — the settings meter, a
// call, a test — and the lists refresh with names without anyone pressing
// anything.
export function noteGranted(kind) {
  if (kind === "audio") {
    try {
      localStorage.setItem(GRANTED_KEY, "1");
    } catch {
      /* private mode: the Permissions API still answers */
    }
  }
  if (loaded || subs.size) refreshDevices();
}

// ---- following the hardware during a call ----

// followDevices keeps a live call's microphone (and speaker, where routable)
// on the right device as hardware comes and goes. Returns stop().
//
//   mesh      the VoiceMesh (setInputDevice / setOutputDevice / openMic)
//   prefs()   { mic, speaker }: what the person picked ("" = Default)
//   notify(text, undo)  show "Switched to X" with an Undo button
//
// On Android the native CallAudio plugin routes headsets itself (the WebView
// can't), so rule 2 is left to it here and its own route changes are what
// the toast reports.
export function followDevices(mesh, { prefs = () => ({}), notify = () => {} } = {}) {
  const native = canRouteAudio();
  const declined = { mic: new Set(), speaker: new Set() };
  let prev = loaded ? snapshot : null;
  let stopped = false;
  let running = Promise.resolve();
  let again = false;
  let busy = false;
  const watched = new WeakSet();

  // The OS ending the track (the device was pulled, or reset) is a change
  // too, and on some engines it arrives before, or instead of, devicechange.
  const watchTrack = () => {
    const t = mesh.localStream?.getAudioTracks?.()[0];
    if (!t || watched.has(t)) return;
    watched.add(t);
    t.addEventListener?.("ended", () => kick({ trackEnded: true }));
  };

  async function step(next, { trackEnded = false } = {}) {
    const p = prefs() || {};
    // An Undo stays in force only while the device it refused is plugged in.
    for (const k of ["mic", "speaker"]) {
      for (const id of declined[k]) if (!has(next[k], id)) declined[k].delete(id);
    }
    const micActive = mesh.devices?.mic || "";
    const noMic = !mesh.localStream;
    // Listen-only because the microphone was refused: plugging hardware in is
    // no reason to ask again. Listen-only because there was no microphone at
    // all: one arriving is exactly the reason.
    const refused = noMic && /NotAllowed|Security/.test(mesh.micError || "");
    const mic = refused
      ? null
      : decideInput({
          pref: p.mic || "",
          active: micActive,
          prev: prev?.mic || null,
          next: next.mic,
          declined: declined.mic,
          autoHeadset: !native,
          trackEnded,
        });
    let pairWith = "";
    if (mic && !stopped && !prev && mic.reason === "gone" && !noMic) {
      // First look, and the picked device is absent: the mic already opened
      // on the default (devices.js falls back), so only the books change.
      mesh.devices.mic = "";
    } else if (mic && !stopped) {
      try {
        if (noMic) {
          mesh.devices.mic = mic.target;
          await mesh.openMic?.();
        } else {
          await mesh.setInputDevice(mic.target);
        }
      } catch (err) {
        console.warn("mic follow", err);
      }
      if (mic.reason === "new-headset") pairWith = mic.device?.groupId || "";
    } else if (noMic && !refused && mesh.micError && next.mic.length && !(prev?.mic?.length) && !stopped) {
      // There was no microphone at the join, and now there is one.
      mesh.devices.mic = p.mic && has(next.mic, p.mic) ? p.mic : "";
      await mesh.openMic?.().catch?.(() => {});
    }
    let out = null;
    const outActive = mesh.devices?.speaker || "";
    if (canPickOutput && next.speaker.length) {
      out = decideOutput({
        pref: p.speaker || "",
        active: outActive,
        prev: prev?.speaker || null,
        next: next.speaker,
        declined: declined.speaker,
        autoHeadset: !native,
        pairWith,
      });
      if (out && !stopped) {
        try {
          await mesh.setOutputDevice(out.target);
        } catch (err) {
          console.warn("speaker follow", err);
        }
      }
    }
    watchTrack();
    // One toast for one switch, named by whichever half moved to a headset.
    const moved = [mic, out].find((x) => x?.reason === "new-headset");
    if (moved && !stopped) {
      const name = named(moved.device) || "your headset";
      notify(`Switched to ${name}`, async () => {
        if (mic?.reason === "new-headset") {
          declined.mic.add(mic.target);
          await mesh.setInputDevice(micActive).catch(() => {});
        }
        if (out?.reason === "new-headset") {
          declined.speaker.add(out.target);
          await mesh.setOutputDevice(outActive).catch(() => {});
        }
      });
    }
    prev = next;
  }

  function kick(opts = {}) {
    if (stopped) return;
    if (busy) {
      again = true;
      return;
    }
    busy = true;
    running = (async () => {
      try {
        let o = opts;
        do {
          again = false;
          const next = o.trackEnded ? await refreshDevices() : snapshot;
          await step(next, o);
          o = {};
        } while (again && !stopped);
      } finally {
        busy = false;
      }
    })();
  }

  const unsub = subscribeDevices(() => kick());
  watchTrack();

  // Android: the native layer moved the call to a headset that just
  // connected (or back off one that left). Say so, with the way back.
  let routeSub = null;
  const plugin = routePlugin();
  if (native && plugin?.addListener) {
    plugin.start?.().catch(() => {});
    Promise.resolve(
      plugin.addListener("routeChange", (e) => {
        if (stopped || e?.reason !== "connected") return;
        const was = e.previous;
        notify(`Switched to ${e.name || ROUTE_NAMES[e.route] || "your headset"}`, async () => {
          if (was) await plugin.setRoute({ route: was, pinned: true }).catch(() => {});
        });
      }),
    ).then((h) => {
      routeSub = h;
      if (stopped) h?.remove?.();
    });
  }

  return {
    stop() {
      stopped = true;
      unsub();
      routeSub?.remove?.();
    },
    // For tests: resolves when the current pass is done.
    settled: () => running,
  };
}

const ROUTE_NAMES = { headset: "your headset", bluetooth: "Bluetooth", speaker: "the speaker", earpiece: "the phone" };
