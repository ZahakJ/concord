// Zero-dependency test for the notification-level model (`npm test` runs it).
import {
  EMPTY,
  normalize,
  migrateMutes,
  resolve,
  setChannel,
  setGuild,
  setDefault,
  defaultLevel,
  wantsAlert,
  showsBadge,
  isLevel,
  levelLabel,
  shouldNotify,
  notificationTitle,
  chimeFor,
  chimeGate,
  nativePolicy,
  directPick,
  muteTap,
  CHIME_GAP_MS,
  CHATTER_GAP_MS,
} from "./notifs.js";

let failures = 0;
const assert = (cond, msg) => {
  if (!cond) {
    console.error("FAIL:", msg);
    failures++;
  }
};
const eq = (a, b, msg) => assert(JSON.stringify(a) === JSON.stringify(b), `${msg}\n  got ${JSON.stringify(a)}\n  exp ${JSON.stringify(b)}`);

// ---- reading stored state ----
eq(normalize(undefined), EMPTY, "nothing stored reads as empty");
eq(normalize({ channels: { a: "none" } }), { channels: { a: "none" }, guilds: {} }, "a stored level survives");
eq(
  normalize({ channels: { a: "loud", b: "mentions" }, guilds: { g: true } }),
  { channels: { b: "mentions" }, guilds: {} },
  "junk from an older build is dropped, not trusted",
);
assert(isLevel("mentions") && !isLevel("loud"), "level ids are checked");
assert(levelLabel("none") === "Nothing", "levels have labels");

// ---- migrating the old mute list ----
// The whole point: an upgrading user's muted channels must stay exactly as
// muted as they were, with no prompt and no surprise noise.
eq(
  migrateMutes(EMPTY, { a: true, b: true }).channels,
  { a: "none", b: "none" },
  "an old mute becomes 'none'",
);
eq(migrateMutes(EMPTY, { a: false }).channels, {}, "an unmuted channel migrates to nothing");
eq(
  migrateMutes({ channels: { a: "mentions" }, guilds: {} }, { a: true }).channels,
  { a: "mentions" },
  "a level already chosen here wins — migration is idempotent",
);
eq(migrateMutes(EMPTY, null).channels, {}, "no mute list, nothing to migrate");

// ---- resolving down the chain ----
const st = { channels: { c1: "none" }, guilds: { g1: "mentions" } };
eq(resolve(st, "c1", "g1"), "none", "a channel setting wins over its server");
eq(resolve(st, "c2", "g1"), "mentions", "an unset channel follows its server");
eq(resolve(st, "c2", "g2"), "all", "an unset server is 'all'");
eq(resolve(EMPTY, "c", "g"), "all", "nothing set anywhere is 'all'");

// ---- writing ----
eq(setChannel(EMPTY, "c", "mentions").channels, { c: "mentions" }, "a channel level is pinned");
eq(setChannel(st, "c1", null).channels, {}, "clearing a channel puts it back on its server");
eq(setChannel(st, "c1", "bogus").channels, {}, "an unknown level clears rather than corrupts");
assert(setChannel(EMPTY, "c", "none") !== EMPTY, "writes are pure — the input is not mutated");
eq(EMPTY, { channels: {}, guilds: {} }, "EMPTY is still empty after a write");

eq(setGuild(EMPTY, "g", "none").guilds, { g: "none" }, "a server default is stored");
eq(setGuild(st, "g1", "all").guilds, {}, "'all' is the default, so it stores nothing");
// A per-channel override that just repeats the new server default is noise.
eq(
  setGuild({ channels: { c1: "none", c2: "mentions" }, guilds: {} }, "g", "none", ["c1", "c2"]),
  { channels: { c2: "mentions" }, guilds: { g: "none" } },
  "channel overrides that merely echo the new server default are dropped",
);
eq(
  setGuild({ channels: { c1: "all" }, guilds: { g: "none" } }, "g", "all", ["c1"]),
  { channels: {}, guilds: {} },
  "clearing a server back to 'all' also clears channels pinned to 'all'",
);

// ---- what a level does ----
assert(wantsAlert("all", { mention: false }), "'all' pings on an ordinary message");
assert(wantsAlert("all", { mention: true }), "'all' pings on a mention");
assert(!wantsAlert("mentions", { mention: false }), "'mentions' stays quiet for chatter");
assert(wantsAlert("mentions", { mention: true }), "'mentions' pings when it's you");
assert(!wantsAlert("none", { mention: true }), "'none' is silent even for a mention");

// Do Not Disturb used to be decoration. It silences every level, including a
// direct mention — that is what a user setting it is asking for.
assert(!wantsAlert("all", { mention: true, dnd: true }), "DND silences a mention");
assert(!wantsAlert("all", { mention: false, dnd: true }), "DND silences everything");

// …but it must not hide where you'd got to.
assert(showsBadge("all") && showsBadge("mentions"), "unread still shows at 'all' and 'mentions'");
assert(!showsBadge("none"), "'none' hides the badge, exactly as muting used to");

// ---- when an allowed alert becomes an OS notification ----
const desk = { hidden: false, focused: true, mobile: false };
assert(shouldNotify({ ...desk, hidden: true }), "hidden: chatter notifies");
assert(shouldNotify({ ...desk, hidden: true, direct: true }), "hidden: a DM notifies");
assert(!shouldNotify({ ...desk, focused: false }), "unfocused: chatter waits for the badge");
assert(shouldNotify({ ...desk, focused: false, direct: true }), "unfocused: a DM notifies, exactly like a mention");
assert(!shouldNotify({ ...desk, direct: true }), "focused: never — the app is in front of them");
assert(!shouldNotify({ ...desk, focused: false, mobile: true, direct: true }), "a visible phone counts as focused");
assert(shouldNotify({ hidden: true, focused: false, mobile: true }), "a backgrounded phone notifies");

eq(notificationTitle({ sender: "Ada", kind: "dm" }), "Ada (direct message)", "a DM says so");
eq(notificationTitle({ sender: "Ada", kind: "group", place: "Book club" }), "Ada in Book club", "a group DM names the group");
eq(
  notificationTitle({ sender: "Ada", channel: "general", place: "Dee Guild" }),
  "Ada in #general · Dee Guild",
  "a guild message names channel and guild",
);
eq(
  notificationTitle({ sender: "Ada", mention: true, channel: "general", place: "Dee Guild" }),
  "@ Ada in #general · Dee Guild",
  "a mention keeps its lead",
);
assert(
  notificationTitle({ sender: "Ada", kind: "dm" }) !== notificationTitle({ sender: "Ada", channel: "general", place: "G" }),
  "a DM and a guild message are told apart",
);

// ---- the received-message sound ----
// Another channel or DM, or the app in the background: a sound. The channel on
// screen: none. A plain message in an "All messages" channel used to make none.
const here = { alert: true, onScreen: true };
const away = { alert: true, onScreen: false };
eq(chimeFor({ ...away }), "message", "a plain message in another channel sounds");
eq(chimeFor({ ...away, mention: true }), "mention", "a mention elsewhere pings");
eq(chimeFor({ ...away, dm: true }), "dm", "a DM elsewhere chimes");
eq(chimeFor({ ...away, dm: true, mention: true }), "dm", "a DM keeps its own chime when it also names you");
eq(chimeFor({ ...here }), null, "the channel on screen stays silent");
eq(chimeFor({ ...here, dm: true }), null, "the DM on screen stays silent");
eq(chimeFor({ ...here, mention: true }), null, "a mention on screen stays silent: you are reading it");
eq(chimeFor({ ...here, background: true }), "message", "the open channel sounds once the app is in the background");
eq(chimeFor({ ...away, alert: false }), null, "nothing a level silenced makes a sound");
eq(chimeFor({ ...here, alert: false, background: true }), null, "nor in the background");
eq(chimeFor({ ...away, background: true, trayCarries: true }), null, "the Android tray's own sound is not doubled");
eq(chimeFor({ ...away, background: false, trayCarries: true }), "message", "a tray in the foreground does not silence the app");

// ---- the gate: one sound per burst, the louder kind wins, chatter is paced ----
{
  const g = {};
  assert(chimeGate(g, "message", "c1", 0), "the first note plays");
  assert(chimeGate(g, "dm", "d1", 100), "a DM right after a note still chimes");
  assert(!chimeGate(g, "mention", "c2", 200), "a mention inside the DM's burst does not");
  assert(!chimeGate(g, "dm", "d1", 300), "nor a second DM in the same burst");
  assert(chimeGate(g, "dm", "d1", 300 + CHIME_GAP_MS), "after the gap a DM chimes again");
  const h = {};
  assert(chimeGate(h, "message", "busy", 0), "a busy channel's first note plays");
  assert(!chimeGate(h, "message", "busy", 2000), "the same channel two seconds later is quiet");
  assert(chimeGate(h, "message", "other", 4000), "another channel is not held back by it");
  assert(chimeGate(h, "message", "busy", CHATTER_GAP_MS + 1), "the busy channel sounds again after the chatter gap");
  assert(chimeGate(h, "mention", "busy", CHATTER_GAP_MS + 100), "a mention in it is not paced as chatter");
  assert(!chimeGate({}, null, "x", 0), "no kind, no sound");
}

// ---- what the Android notifier is told ----
{
  const notifs = { channels: { d2: "none", d3: "mentions" }, guilds: { gdm4: "none" } };
  const dms = [
    { channelId: "d1", guildId: "gdm1" },
    { channelId: "d2", guildId: "gdm2" },
    { channelId: "d3", guildId: "gdm3" },
    { channelId: "d4", guildId: "gdm4" },
  ];
  eq(
    nativePolicy({ notifs, dms }),
    { dnd: false, dmDefault: "all", loud: [], quiet: ["d3"], silent: ["d2", "d4"] },
    "nativePolicy keeps Nothing apart from Only @mentions, set or inherited: only the first silences a call",
  );
  eq(nativePolicy({ notifs: EMPTY, dms, dnd: true }), { dnd: true, dmDefault: "all", loud: [], quiet: [], silent: [] }, "Do Not Disturb travels");
}

// An archived guild falls back to "none": silent by default, a chosen level
// still holds, and choosing "All messages" there is stored (it is no longer
// the default), while "Nothing" is the one left unstored.
eq(resolve(EMPTY, "c", "g", "none"), "none", "an archived guild with no level is silent");
eq(resolve({ channels: {}, guilds: { g: "mentions" } }, "c", "g", "none"), "mentions", "a chosen guild level holds when archived");
eq(resolve({ channels: { c: "all" }, guilds: {} }, "c", "g", "none"), "all", "a chosen channel level holds when archived");
eq(setGuild(EMPTY, "g", "all", [], "none").guilds, { g: "all" }, "'all' is stored for an archived guild");
eq(setGuild({ channels: {}, guilds: { g: "all" } }, "g", "none", [], "none").guilds, {}, "'none' is an archived guild's default");

// ---- one tap on the bell ----
eq(muteTap("all", "all"), "none", "muteTap silences");
eq(muteTap("mentions", "none"), "none", "muteTap silences a channel louder than its guild");
eq(muteTap("none", "mentions"), null, "muteTap hands a muted channel back to its guild");
eq(muteTap("none", "none"), "all", "muteTap pins All where the guild is silent, or the tap would do nothing");

// ---- the default for guilds and for direct messages ----
{
  const quiet = { channels: {}, guilds: {}, defaults: { guilds: "mentions" } };
  eq(normalize(quiet), quiet, "normalize keeps a chosen default");
  eq(normalize({ defaults: { guilds: "loud", dms: "none", x: "all" } }).defaults, { dms: "none" }, "normalize drops junk defaults");
  for (const junk of [null, "mentions", 3, { guilds: "loud" }]) eq(normalize({ defaults: junk }), EMPTY, "no usable default stores no key");
  eq(migrateMutes(quiet, { a: true }).defaults, quiet.defaults, "migrating mutes keeps the default");

  for (const kind of ["", "dm", "meeting", undefined]) eq(defaultLevel(EMPTY, kind), "all", `defaultLevel is "all" with none chosen (kind ${kind})`);
  eq(defaultLevel(quiet, ""), "mentions", "defaultLevel: a guild follows the guild default");
  eq(defaultLevel(quiet, "dm"), "all", "defaultLevel: a DM does not follow the guild default");
  eq(defaultLevel({ defaults: { dms: "none" } }, "dm"), "none", "defaultLevel: a DM follows its own");
  eq(defaultLevel({ defaults: { guilds: "none", dms: "none" } }, undefined), "all", "defaultLevel: a place not listed yet still pings");

  eq(setDefault(EMPTY, "guilds", "mentions"), quiet, "setDefault stores the choice");
  eq(setDefault(quiet, "guilds", "all"), EMPTY, "setDefault back to 'all' stores nothing");
  eq(setDefault(quiet, "dms", "none").defaults, { guilds: "mentions", dms: "none" }, "setDefault leaves the other one");
  eq(quiet.defaults, { guilds: "mentions" }, "setDefault does not mutate its input");
  eq(setChannel(quiet, "c", "none").defaults, quiet.defaults, "setChannel keeps the default");

  const loud = setGuild(quiet, "g", "all", ["c"], defaultLevel(quiet, ""));
  eq(loud, { channels: {}, guilds: { g: "all" }, defaults: quiet.defaults }, "setGuild stores 'all' under a quieter default, and keeps the default");
  eq(resolve(loud, "c", "g", defaultLevel(loud, "")), "all", "a guild set to All stays loud");
  eq(resolve(loud, "c", "g2", defaultLevel(loud, "")), "mentions", "a guild with no level follows the default");
  eq(setGuild(loud, "g", "mentions", [], "mentions").guilds, {}, "the default's own level is the one left unstored");

  // What the manual tells: a level that is the default is following it, so it
  // moves when the default does.
  const same = setGuild(quiet, "g", "mentions", [], defaultLevel(quiet, ""));
  const moved = setDefault(same, "guilds", "all");
  eq(resolve(moved, "c", "g", defaultLevel(moved, "")), "all", "a level equal to the default follows a new default");

  const dms = [
    { channelId: "d1", guildId: "g1" },
    { channelId: "d2", guildId: "g2" },
  ];
  eq(
    nativePolicy({ notifs: { channels: { d2: "all" }, guilds: {}, defaults: { dms: "none" } }, dms }),
    { dnd: false, dmDefault: "none", loud: ["d2"], quiet: [], silent: [] },
    "nativePolicy sends the DM default itself, and lists only the DMs at another level",
  );
  eq(
    nativePolicy({ notifs: { channels: { d2: "none" }, guilds: {}, defaults: { dms: "mentions" } }, dms }),
    { dnd: false, dmDefault: "mentions", loud: [], quiet: [], silent: ["d2"] },
    "nativePolicy: a DM at Nothing is told apart from a default of Only @mentions",
  );
  eq(nativePolicy({ notifs: quiet, dms }).dmDefault, "all", "nativePolicy ignores the guild default");

  // A level picked on a DM: the one it falls back to is following it.
  eq(directPick("none", "none"), null, "directPick: the default's own level is not pinned");
  eq(directPick("all", "none"), "all", "directPick: any other level is");

  // The settings text: a DM left on All messages has nothing stored, so it
  // follows a quieter default until All messages is picked on it again.
  const long = setChannel(EMPTY, "d1", directPick("all", defaultLevel(EMPTY, "dm")));
  const hush = setDefault(long, "dms", "none");
  eq(resolve(hush, "d1", "g1", defaultLevel(hush, "dm")), "none", "a DM left on All messages follows a new default");
  const again = setChannel(hush, "d1", directPick("all", defaultLevel(hush, "dm")));
  eq(resolve(again, "d1", "g1", defaultLevel(again, "dm")), "all", "picking All messages again keeps it loud");
}

if (failures) {
  console.error(`\n${failures} notifs test(s) failed`);
  process.exit(1);
}
console.log("notifs.js: all tests passed");
