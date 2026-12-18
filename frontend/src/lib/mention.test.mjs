// mention.test.mjs: the client's mention rule against the table the core's
// inbox scan is held to (internal/app/testdata/mention_cases.json), so the
// unread badge, the sound and the inbox agree, mirrored rows above all.
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { mentionsSelf } from "./mention.js";

const cases = JSON.parse(readFileSync(new URL("../../../internal/app/testdata/mention_cases.json", import.meta.url), "utf8"));
for (const c of cases.rows) {
  const m = { kind: "", sender: "OTHR 1111", content: c.content };
  if (c.mirrored) m.origin = { net: "discord" };
  assert.equal(mentionsSelf(m, { self: cases.self, name: cases.name, roles: () => cases.roles }), c.mention, `${JSON.stringify(c)}`);
  // The drawn form of a mirrored row carries m.mirror, not m.origin.
  if (c.mirrored) {
    const drawn = { kind: "", sender: "OTHR 1111", content: c.content, mirror: { name: "x" } };
    assert.equal(mentionsSelf(drawn, { self: cases.self, name: cases.name, roles: () => cases.roles }), false);
  }
}
console.log(`mention: ${cases.rows.length} cases agree with the core's table`);

// An unsigned copy from another member's history addresses nobody: the core
// refuses it a mention too (MentionReasons, review §40 N3).
for (const content of ["hey @ada, look", "@everyone the release is out", "calling @Moderator now"]) {
  const m = { kind: "", sender: "OTHR 1111", content, unverified: true };
  assert.equal(mentionsSelf(m, { self: cases.self, name: cases.name, roles: () => cases.roles }), false, content);
}
