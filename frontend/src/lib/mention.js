// mention.js: whether a row addresses the person on this device. The core's
// inbox scan asks the same question (internal/app/inbox.go, inboxReason), and
// the two are held to one table of cases (internal/app/testdata/
// mention_cases.json, read by mention.test.mjs and by the Go test).
import { containsMention } from "./markdown.js";

// mentionsSelf: self is this device's fingerprint, name its display name,
// roles a function giving the role names it holds where the row landed.
export function mentionsSelf(m, { self, name, roles }) {
  if (m.kind !== "" && m.kind !== "guest") return false;
  // A row a bridge mirrored mentions nobody here: its @words were written on
  // Discord, to Discord's members (DISCORD-BRIDGE 6.1). Any origin counts,
  // honoured or not.
  if (m.origin || m.mirror) return false;
  // Nor does an unsigned copy from another member's history: nothing proves
  // who wrote it (the core's MentionReasons says the same).
  if (m.unverified) return false;
  // @everyone / @here ping every member, but ONLY a real member may wield
  // them. A guest is chat-scoped; their message is relayed under the host's
  // key, so without this guard a guest typing "@everyone" would ping the
  // whole guild.
  if (m.kind === "" && /(^|\s)@(everyone|here)\b/.test(m.content) && m.sender !== self) return true;
  // A direct @mention of you still notifies (a guest greeting you by name is
  // fine: one ping to one person). A role you hold counts too, but only from
  // a real member, for the same reason @everyone is guarded.
  const names = [name];
  if (m.kind === "" && m.sender !== self) names.push(...roles());
  return containsMention(m.content, names);
}
