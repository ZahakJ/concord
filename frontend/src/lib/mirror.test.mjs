// mirror.test.mjs: how a row mirrored from Discord is drawn (mirror.js).
import assert from "node:assert/strict";
import {
  isMirrored,
  isUnattributed,
  mirrorMark,
  authorName,
  authorKey,
  originalTime,
  mirrorTip,
  personaCard,
  seamLabel,
  MIRROR_MARK_LABEL,
  UNATTRIBUTED_LABEL,
} from "./mirror.js";
import { continuesGroup } from "./grouping.js";

const BRIDGE = "BRDG 0000";
const nameFor = (fpr, n) => n || fpr;
const t = Date.parse("2026-12-13T10:00:00.000Z");
const mirrored = (pid, name, s = 0, extra = {}) => ({
  id: `${pid}-${s}`,
  sender: BRIDGE,
  senderName: "Concord Bridge",
  kind: "",
  sent: new Date(t + s * 1000).toISOString(),
  mirror: { net: "discord", name, pid, t: t + s * 1000, space: "Benzene", ...extra },
});
const malik = mirrored("aa", "Malikovnikov's Rule");

// TestMirroredRowAlwaysMarked: the mark is the row's, not a preference's.
assert.equal(isMirrored(malik), true);
assert.deepEqual(mirrorMark(malik), { kind: "discord", label: MIRROR_MARK_LABEL });
for (const prefs of [{}, { density: "compact" }, { hideBadges: true }]) {
  assert.ok(mirrorMark({ ...malik, prefs }), "no setting removes the Discord mark");
}
assert.equal(mirrorMark(mirrored("bb", "Sara", 0, { bot: true })).kind, "discord", "a Discord bot's row is marked too");

// Drawn under the Discord author's name, at the time it was written there.
assert.equal(authorName(malik, nameFor), "Malikovnikov's Rule");
assert.equal(originalTime(malik).getTime(), t);
assert.match(mirrorTip(malik, (d) => d.toISOString()), /Discord server Benzene · written 2026-12-13T10:00:00.000Z/);

// A forged origin never reaches the page: the core sends no mirror, and the
// row is the sender's own, unmarked.
const forged = { id: "f", sender: "MEMB 1111", senderName: "Mallory", kind: "", sent: malik.sent };
assert.equal(isMirrored(forged), false);
assert.equal(mirrorMark(forged), null, "a member's row carries no Discord mark");
assert.equal(authorName(forged, nameFor), "Mallory");

// An origin from the bridge that failed a check: the bridge's own name, marked.
const bad = { id: "u", sender: BRIDGE, senderName: "Concord Bridge", kind: "", sent: malik.sent, mirror: { unattributed: true, net: "discord" } };
assert.equal(isMirrored(bad), false);
assert.equal(isUnattributed(bad), true);
assert.deepEqual(mirrorMark(bad), { kind: "unattributed", label: UNATTRIBUTED_LABEL });
assert.equal(authorName(bad, nameFor), "Concord Bridge");
// A view with no name is not drawn as anybody.
assert.equal(isMirrored({ ...malik, mirror: { net: "discord", name: "" } }), false);

// Grouping follows the persona, not the bridge that sent every one of them.
assert.equal(continuesGroup(malik, mirrored("aa", "Malikovnikov's Rule", 30)), true, "one persona groups");
assert.equal(continuesGroup(malik, mirrored("bb", "Sara", 30)), false, "another persona breaks");
const bridgeOwn = { id: "b", sender: BRIDGE, senderName: "Concord Bridge", kind: "", sent: new Date(t + 30000).toISOString() };
assert.equal(continuesGroup(malik, bridgeOwn), false, "the bridge's own row never tucks under a persona");
assert.equal(continuesGroup(bridgeOwn, mirrored("aa", "Malikovnikov's Rule", 40)), false);
assert.notEqual(authorKey(malik), authorKey(bridgeOwn));

// The persona card.
const card = personaCard(mirrored("aa", "Malik", 0, { roles: [{ name: "Chem TA", color: "#ff8800" }, { name: "x", color: "red;}" }], avatar: "javascript:1" }));
assert.equal(card.name, "Malik");
assert.match(card.sub, /^Not a member here\. This is how they appear in the Discord server Benzene\.$/);
assert.deepEqual(card.roles, [{ name: "Chem TA", color: "#ff8800" }, { name: "x", color: "" }], "colours are held to #rrggbb");
assert.equal(card.avatar, "", "a portrait that is not a data image is dropped");
assert.match(personaCard(mirrored("aa", "Malik", 0, { gone: true })).sub, /No longer in/);
assert.equal(personaCard(forged), null);

// The seam under an imported archive.
assert.equal(seamLabel(malik, "2019 – 2026"), "Imported history above · mirrored live from here");
assert.equal(seamLabel(forged, "2019 – 2026"), "imported archive · 2019 – 2026");
assert.equal(seamLabel(null), "imported archive");

console.log("mirror: ok");
