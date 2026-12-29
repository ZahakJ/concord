// chatlist.test.mjs — pinned and archived chat ordering.
import assert from "node:assert/strict";
import { arrange, canPin, movePin, archivedUnread, MAX_PINS, chatIdOf, guildPrefKey, isGuildArchived, splitGuilds, guildKinds, unsetLevel } from "./chatlist.js";
import { resolve, setGuild } from "./notifs.js";

const dm = (id, extra = {}) => ({ id: "g" + id, channels: [{ id }], ...extra });
const ids = (l) => l.map((d) => d.dmNotes ? "notes" : chatIdOf(d)).join(",");
const notes = { id: "n", dmNotes: true };
const list = [notes, dm("a"), dm("b"), dm("c"), dm("d")];

// No prefs: unchanged.
assert.equal(ids(arrange(list, {}).main), "notes,a,b,c,d");

// Pinned float up in their own order, below Notes; others keep activity order.
let r = arrange(list, { c: { p: true, k: 2 }, d: { p: true, k: 1 } });
assert.equal(ids(r.main), "notes,d,c,a,b");

// Archived leave the main list and keep order; archive beats pin.
r = arrange(list, { a: { a: true }, c: { p: true, a: true, k: 1 }, d: { p: true, k: 1 } });
assert.equal(ids(r.main), "notes,d,b");
assert.equal(ids(r.archived), "a,c");

// Notes can never be archived or pinned away.
r = arrange(list, { n: { a: true } });
assert.equal(ids(r.main), "notes,a,b,c,d");

// Equal keys are ordered deterministically.
assert.equal(ids(arrange(list, { b: { p: true, k: 1 }, a: { p: true, k: 1 } }).main), "notes,a,b,c,d");

// Cap.
const many = Array.from({ length: MAX_PINS + 2 }, (_, i) => dm("x" + i));
const prefs = {};
many.slice(0, MAX_PINS).forEach((d, i) => (prefs[chatIdOf(d)] = { p: true, k: i }));
assert.equal(canPin(many, prefs).ok, false);
assert.match(canPin(many, prefs).message, /up to 10/);
delete prefs.x0;
assert.equal(canPin(many, prefs).ok, true);

// Moving a pin one step.
const pins = arrange(list, { a: { p: true, k: 1 }, b: { p: true, k: 2 }, c: { p: true, k: 3 } }).pinned;
assert.deepEqual(movePin(pins, "c", -1), ["a", "c", "b"]);
assert.deepEqual(movePin(pins, "a", -1), ["a", "b", "c"]);
assert.deepEqual(movePin(pins, "c", 1), ["a", "b", "c"]);

// Chat ids are chosen by a DM's creator: only the record map's own entries
// count, never one it inherits.
const inherited = Object.create({ e: { p: true, k: 1 }, f: { a: true } });
r = arrange([notes, dm("e"), dm("f"), dm("constructor"), dm("__proto__")], inherited);
assert.equal(ids(r.main), "notes,e,f,constructor,__proto__");
assert.equal(r.archived.length, 0);

// Archived unread total.
assert.equal(archivedUnread([dm("a"), dm("b")], (d) => (chatIdOf(d) === "a" ? 3 : 0)), 3);
console.log("chatlist.test.mjs ok");

// Guilds: archived under "guild:<id>", a key apart from every chat's, and split
// out of the rail keeping order. A chat record with the guild's bare id does
// not archive the guild, nor does a guild record archive a chat.
assert.equal(guildPrefKey("G1"), "guild:G1");
{
  const gs = [{ id: "G1" }, { id: "G2" }, { id: "G3" }];
  const p = { "guild:G2": { a: true, aa: 5 }, G3: { a: true }, "guild:G1": { a: false, aa: 9 } };
  assert.equal(isGuildArchived(p, "G2"), true);
  assert.equal(isGuildArchived(p, "G1"), false);
  assert.equal(isGuildArchived(p, "G3"), false);
  assert.equal(isGuildArchived(p, ""), false);
  assert.equal(isGuildArchived({ "guild:__proto__": { a: true } }, "__proto__"), true);
  assert.equal(isGuildArchived({}, "toString"), false);
  const s = splitGuilds(gs, p);
  assert.deepEqual(s.shown.map((g) => g.id), ["G1", "G3"]);
  assert.deepEqual(s.archived.map((g) => g.id), ["G2"]);
  assert.equal(ids(arrange([dm("G2")], p).archived), "");
}

// unsetLevel, on the guild list as the core sends it: an ordinary guild has no
// `kind` key at all (GuildView's omitempty).
{
  const gs = JSON.parse('[{"id":"G1"},{"id":"D1","kind":"dm"},{"id":"M1","kind":"meeting"},{"id":"G2"}]');
  const prefs = { "guild:G2": { a: true } };
  const notifs = { channels: {}, guilds: {}, defaults: { guilds: "mentions", dms: "none" } };
  const kinds = guildKinds(gs);
  const unset = (id, n = notifs) => unsetLevel(n, prefs, () => kinds, id);
  assert.deepEqual([...kinds], [["G1", ""], ["D1", "dm"], ["M1", "meeting"], ["G2", ""]], "guildKinds: a guild without a kind is a guild");
  assert.equal(unset("G1"), "mentions", "a guild without a kind follows the guild default");
  assert.equal(unset("M1"), "mentions");
  assert.equal(unset("D1"), "none", "a DM follows its own default");
  assert.equal(unset("G2"), "none", "an archived guild stays silent");
  assert.equal(unset("NEW"), "all", "one not listed yet still pings");
  assert.equal(unset("G1", { channels: {}, guilds: {} }), "all", "no default chosen");
  assert.equal(unset("G2", { channels: {}, guilds: {} }), "none");
  assert.equal(unsetLevel({ channels: {}, guilds: {} }, prefs, () => assert.fail("the list was read"), "G1"), "all", "no default chosen: the guild list is not read");

  const loud = setGuild(notifs, "G1", "all", [], unset("G1"));
  assert.deepEqual(loud.guilds, { G1: "all" }, "All messages is stored under a quieter default");
  assert.equal(resolve(loud, "c", "G1", unset("G1", loud)), "all");
}
