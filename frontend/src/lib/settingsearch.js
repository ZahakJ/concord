// settingsearch.js — find any setting by name, and land on it.
//
// Nine pages and about eighty controls is past the point where a person can be
// expected to remember that "read receipts" lives under Privacy and "ringtone"
// under Notifications. Search answers that: type a few letters, pick the row,
// and the dialog goes to the page, scrolls the row to the middle of the pane
// and lights it for a moment so the eye knows where to land.
//
// The index is a table, not a crawl of the DOM, because only one page is ever
// mounted. Each entry names the page (`kind`, a SETTINGS_ITEMS kind) and the
// row's title exactly as the page prints it — that string is what the jump
// looks for on arrival, and settingsearch.test.mjs fails the build if a title
// stops appearing in its page's source. `keys` are the other words somebody
// might type for the same thing ("dark mode" for Theme). They are search
// terms, never shown. `when` marks a row only some installs draw ("mobile":
// a phone; "native": an app with the OS notifier), so a search never offers a
// row the page will not have. `or` names the row to land on instead when the
// page draws the entry's own row only in some states.
import { settingsItem } from "./settingsnav.js";

export const SETTINGS_INDEX = [
  // ---- Account ----
  { kind: "account", title: "Backup & restore", keys: "export import copy history save" },
  { kind: "account", title: "Recovery phrase", keys: "mnemonic seed 24 words secret restore" },
  { kind: "account", title: "Passphrase", keys: "password change unlock" },
  { kind: "account", title: "About & updates", keys: "version update upgrade install release built-in rendezvous" },
  { kind: "account", title: "Sign out", keys: "log out logout lock leave" },

  // ---- Your profile ----
  { kind: "profile", title: "Display name", keys: "name nickname username" },
  { kind: "profile", title: "Availability", keys: "online idle do not disturb invisible presence" },
  { kind: "profile", title: "Status", keys: "custom status message" },
  { kind: "profile", title: "About me", keys: "bio description" },
  { kind: "profile", title: "Birthday (optional)", keys: "birthday date of birth" },
  { kind: "profile", title: "Edit banner", keys: "banner header cover image" },

  // ---- Appearance ----
  { kind: "appearance", title: "Theme", keys: "dark mode light mode system pack colours colors" },
  { kind: "appearance", title: "Accent", keys: "colour color tint highlight" },
  { kind: "appearance", title: "Corners", keys: "shape radius round square" },
  { kind: "appearance", title: "Typeface", keys: "font text family" },
  { kind: "appearance", title: "Density", keys: "compact cozy comfortable spacing" },
  { kind: "appearance", title: "Interface scale", keys: "zoom size bigger smaller text size" },
  { kind: "appearance", title: "Underline links", keys: "links accessibility" },
  { kind: "appearance", title: "Colour names by role", keys: "color role names" },
  { kind: "appearance", title: "Clock", keys: "time 24 hour 12 hour timestamp format" },
  { kind: "appearance", title: "Eastern Arabic digits", keys: "numbers numerals hindi arabic indic digits ٠١٢٣ أرقام" },
  { kind: "appearance", title: "Layout", keys: "sidebar rail navigation" },
  { kind: "appearance", title: "Motion", keys: "animation reduce reduced motion" },
  { kind: "appearance", title: "Sweeping highlights", keys: "effects shimmer" },
  { kind: "appearance", title: "Your profile's look", keys: "profile effect card" },

  // ---- Notifications & sounds ----
  { kind: "notifications", title: "Do Not Disturb", keys: "dnd quiet silence mute pings" },
  { kind: "notifications", title: "Default for guilds", keys: "notification level all messages only mentions nothing mute" },
  { kind: "notifications", title: "Default for direct messages", keys: "dm notification level all messages only mentions nothing mute" },
  { kind: "notifications", title: "Volume", keys: "sound loud quiet" },
  { kind: "notifications", title: "Sound effects", keys: "soundboard chips" },
  { kind: "notifications", title: "Blip on every message", keys: "sound arrive message" },
  { kind: "notifications", title: "Call ringtone", keys: "ring ringing incoming call" },
  { kind: "notifications", title: "Test the speakers", keys: "speaker test chime" },
  { kind: "notifications", title: "Alert words", keys: "keywords highlight mention" },
  { kind: "notifications", title: "Show notifications", keys: "system notifications banners permission", when: "native" },
  { kind: "notifications", title: "Stay connected", keys: "background battery keep alive", when: "mobile" },

  // ---- Voice & video ----
  { kind: "devices", title: "Microphone", keys: "mic input audio" },
  { kind: "devices", title: "Mic activation", keys: "push to talk voice activity ptt" },
  { kind: "devices", title: "Speaker", keys: "output headphones audio" },
  { kind: "devices", title: "Camera", keys: "webcam video" },
  { kind: "devices", title: "Speaking ring", keys: "speaking ring colour color glow pulse talking indicator" },
  { kind: "devices", title: "Advanced audio", keys: "noise suppression gate echo boost quality" },

  // ---- Privacy & safety ----
  { kind: "privacy", title: "Typing indicators", keys: "typing" },
  { kind: "privacy", title: "Read receipts", keys: "seen read ticks" },
  { kind: "privacy", title: "Preview cards for links you send", keys: "link preview embed" },
  { kind: "privacy", title: "Notification shows", keys: "lock screen notification content preview" },
  { kind: "privacy", title: "Rich presence", keys: "music listening mpris status" },
  { kind: "privacy", title: "Hide my IP on calls", keys: "ip address relay turn" },
  { kind: "privacy", title: "No third-party call servers", keys: "stun google ice" },
  { kind: "privacy", title: "Let others peek at my screen share", keys: "peek screen share" },
  { kind: "privacy", title: "Let others peek at my camera", keys: "peek camera webcam" },
  { kind: "privacy", title: "Preview voice channels on hover", keys: "peek hover voice" },
  { kind: "privacy", title: "Game title search", keys: "steam valve games" },
  { kind: "privacy", title: "Game box art", keys: "steam valve covers" },
  { kind: "privacy", title: "GIF search", keys: "gifs tenor giphy" },
  { kind: "privacy", title: "Require post-quantum delivery", keys: "quantum offline mailbox kem" },
  { kind: "privacy", title: "Show deleted messages", keys: "deleted trash" },
  { kind: "privacy", title: "Message requests", keys: "requests strangers dm" },
  { kind: "privacy", title: "Blocked users", keys: "block blocked" },
  { kind: "privacy", title: "Empty trash", keys: "deleted purge erase" },
  { kind: "privacy", title: "Delete everything on this device", keys: "wipe erase reset factory" },

  // ---- Bookings ----
  { kind: "bookings", title: "Booking page", keys: "public calendar schedule" },
  { kind: "bookings", title: "Office hours", keys: "availability hours schedule" },
  { kind: "bookings", title: "Upcoming bookings", keys: "appointments meetings" },

  // ---- Connection ----
  { kind: "connection", title: "Rendezvous server", keys: "server address node host" },
  { kind: "connection", title: "Fixed port", keys: "port firewall nat" },
  { kind: "connection", title: "Use public DHT nodes", keys: "dht discovery fallback" },
  { kind: "connection", title: "Stats & diagnostics", keys: "stats peers network storage health" },
  // Drawn only once the file link is on (the core reads no file before), so
  // until then the search lands on that link's own switch.
  { kind: "offgrid", title: "Read a file", or: "File / USB", keys: "off-grid offline usb stick import bundles carried no internet blackout" },

  // ---- Your devices ----
  { kind: "linkDevice", title: "Link a new device", keys: "add phone laptop qr pair" },

  // ---- Agents ----
  // Revoke is a row only once there is an agent, so it is a word for this
  // one, which the page always has.
  { kind: "agents", title: "Add an agent", keys: "ai bot assistant claude model pair revoke remove stop" },
];

// Lower-case, accents folded, "&" read as "and", runs of space collapsed: what
// somebody types and what a title says should meet in the middle.
export function norm(s) {
  return String(s || "")
    .normalize("NFKD")
    .replace(/[̀-ͯ]/g, "")
    .toLowerCase()
    .replace(/&/g, " and ")
    .replace(/[^\p{L}\p{N}']+/gu, " ")
    .trim();
}

// searchSettings ranks the index against a query. Every word of the query has
// to be found somewhere (title, keys, or the page's own name), so "call ip"
// narrows rather than widens. Within that, a title that starts with the query
// beats a title with a word starting with it, beats the query anywhere in the
// title, beats a match only in the hidden keys or the page name. Ties keep
// table order, which is page order, which is the order of the rail.
export function searchSettings(query, { limit = 12, has = () => true } = {}) {
  const q = norm(query);
  if (!q) return [];
  const words = q.split(" ");
  const out = [];
  SETTINGS_INDEX.forEach((e, i) => {
    if (e.when && !has(e.when)) return;
    const page = settingsItem(e.kind);
    const title = norm(e.title);
    const hay = `${title} ${norm(e.keys)} ${norm(page?.title)}`;
    if (!words.every((w) => hay.includes(w))) return;
    let score = 10;
    if (title.startsWith(q)) score = 100;
    else if ((" " + title).includes(" " + q)) score = 80;
    else if (title.includes(q)) score = 60;
    else if (words.every((w) => title.includes(w))) score = 50;
    else if (words.every((w) => norm(e.keys).includes(w))) score = 30;
    out.push({ ...e, page: page?.title || "", icon: page?.icon || "gear", hue: page?.hue || "", score, i });
  });
  out.sort((a, b) => b.score - a.score || a.i - b.i);
  return out.slice(0, limit);
}

// ---- the jump ---------------------------------------------------------------
//
// Picking a result usually changes page, and the page that has the row does not
// exist yet when the click lands. So the wish is parked here and the arriving
// page (RailShell, on mount) collects it. One slot: a second pick replaces the
// first, and a page that finds a wish for some other page leaves it alone.
let pending = null;

export function requestJump(entry) {
  pending = { kind: entry.kind, title: entry.title, or: entry.or || "" };
}

export function takeJump(kind) {
  if (!pending || pending.kind !== kind) return null;
  const j = pending;
  pending = null;
  return j;
}

// findTarget looks for the row that prints `title` inside `root`, skipping the
// dialog's own header (its title would match a page-named entry) and the rail.
// It returns the element to light: the whole row for a row, the card under a
// section heading (never the heading with it: a square wash around a label and
// a rounded card left the card's corners poking out), the field for a field.
export function findTarget(root, title) {
  if (!root) return null;
  const want = norm(title);
  const walker = root.ownerDocument.createTreeWalker(root, NodeFilter.SHOW_TEXT);
  let loose = null;
  for (let n = walker.nextNode(); n; n = walker.nextNode()) {
    const host = n.parentElement;
    if (!host || host.closest(".sheet-top, [data-nav-rail], .set-search")) continue;
    const got = norm(n.textContent);
    if (!got) continue;
    if (got === want) return targetFor(host);
    if (!loose && got.startsWith(want) && got.length - want.length < 24) loose = host;
  }
  return loose ? targetFor(loose) : null;
}

function targetFor(host) {
  if (host.closest(".sec-label")) {
    const sec = host.closest("section, .grp");
    return sec?.querySelector(":scope > .card") || sec || host;
  }
  return (
    host.closest(".row, .field, .set-target, fieldset, label") ||
    host.closest("section, .grp") ||
    host
  );
}

// landOn scrolls a target to the middle of its scroller and lights it. The
// light is two classes with colour transitions, not a keyframe: set-jump fades
// a tint in, set-jump-out fades it away after 1.5 seconds. Under reduced
// motion transitions are zeroed and what is left is a plain tint that stays
// for the same time — the cue survives, the movement does not.
export function landOn(el, { reduced = false } = {}) {
  if (!el) return false;
  el.scrollIntoView({ block: "center", behavior: reduced ? "auto" : "smooth" });
  // Keyboard users arrive ON the control, not just near it.
  // The control, never the ⓘ beside the title: focusing that opens its
  // explanation over the very row being pointed at.
  const help = "[data-help-affordance], .dot";
  const pick = (sel) => [...el.querySelectorAll(sel)].find((c) => !c.closest(help) && !c.disabled);
  const ctl = el.matches("input, button, select, textarea")
    ? el
    : pick("input:not([type=hidden]), select, textarea, [role=switch], [role=radio][aria-checked=true]") ||
      pick("button, [tabindex]:not([tabindex='-1'])");
  ctl?.focus?.({ preventScroll: true });
  el.classList.remove("set-jump-out");
  el.classList.add("set-jump");
  clearTimeout(el._setJump);
  el._setJump = setTimeout(() => {
    el.classList.add("set-jump-out");
    el._setJump = setTimeout(() => el.classList.remove("set-jump", "set-jump-out"), 700);
  }, 1500);
  return true;
}

// runJump waits for a freshly mounted page to draw the row (pages fill in
// asynchronously — devices are enumerated, prefs are read) and then lands on
// it. Gives up quietly after about two seconds: the page is open either way.
// `or` is the entry's stand-in row, taken only when its own row is absent.
export function runJump(getRoot, title, opts, or = "") {
  const t0 = Date.now();
  const tick = () => {
    const el = findTarget(getRoot(), title) || (or && Date.now() - t0 > 300 ? findTarget(getRoot(), or) : null);
    if (el) return void landOn(el, opts);
    if (Date.now() - t0 < 2000) setTimeout(tick, 60);
  };
  requestAnimationFrame(tick);
}

// The surface a jump searches: the topmost dialog's scrolling pane on a
// desktop, the dialog itself on a phone (which has no pane).
export function topSettingsRoot(doc = document) {
  const dialogs = doc.querySelectorAll('[data-modal-overlay] [role="dialog"]');
  const d = dialogs[dialogs.length - 1];
  return d?.querySelector(":scope > .pane") || d || null;
}
