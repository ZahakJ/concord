// The name guard (docs/MIGRATION-DISCORD.md 2.16), as it is drawn. The core
// decides who collides (app/nameguard.go) and hands each roster row its
// `guard`; everything here only says it. A row reads the member's guard and
// draws the mark: there is nothing to compute per row.

// guardMark is the mark drawn after a colliding name, or "".
export function guardMark(mem) {
  return mem?.guard?.mark || "";
}

// guardSentence is the card's sentence, as parts: { text } and { name } (the
// other name, drawn strong; `author` or `other` says what it opens).
export function guardSentence(g) {
  if (!g || !g.kind) return [];
  switch (g.kind) {
    case "archive":
      return [{ text: "Not the " }, { name: g.name, author: g.author }, { text: " who wrote here before the move." }];
    case "mirror":
      return [{ text: "Not the " }, { name: g.name }, { text: " who writes on the mirrored guild." }];
    case "owner":
      return [{ text: "Not the guild’s owner, " }, { name: g.name, other: g.other }, { text: "." }];
    case "bot":
      return [{ text: "Not the bot " }, { name: g.name, other: g.other }, { text: "." }];
    case "member":
      return [{ text: "Not " }, { name: g.name, other: g.other }, { text: ", who was here first." }];
  }
  return [];
}

// guardTitle is the mark's tooltip and accessible name: the sentence as
// plain text, and what the four characters are.
export function guardTitle(g) {
  const s = guardSentence(g)
    .map((p) => (p.name !== undefined ? p.name : p.text))
    .join("");
  if (!s) return "";
  return `${s} The characters are the start of this account’s fingerprint.`;
}

// nickRefusal is what the nickname field says under a name the core would
// refuse, or "".
export function nickRefusal(g) {
  if (!g || !g.kind) return "";
  switch (g.kind) {
    case "archive":
      return `That reads the same as ${g.name}, a name from this guild’s history. Only the member linked to it can use it here.`;
    case "mirror":
      return `That reads the same as ${g.name}, a name on the mirrored guild. Only the member linked to it can use it here.`;
    case "owner":
      return "That reads the same as the guild owner’s name.";
    case "bot":
      return "That reads the same as the name of a bot in this guild.";
    case "member":
      return `That reads the same as ${g.name}, who has gone by it here longer.`;
  }
  return "";
}

// profileNote is what the profile editor says about a profile name that
// collides somewhere: a profile name is never refused, so it says where the
// mark will follow it.
export function profileNote(clashes) {
  const list = (clashes || []).filter((c) => c?.guard?.mark);
  if (!list.length) return "";
  const where = list.length === 1 ? list[0].guildName || "one guild" : `${list.length} guilds`;
  return `In ${where} this name is already taken, so members there will see ${list[0].guard.mark} after it.`;
}

// mentionTable is the people part of the mention table. A mention names a
// name, not an account, so it carries the name guard's mark (MIGRATION-
// DISCORD 2.16) only when every member who goes by that name is drawn with
// one, and then the first's: a name an unmarked member also holds is left
// as it is typed.
export function mentionTable(members) {
  const by = new Map();
  for (const mm of members || []) {
    if (!mm?.name) continue;
    const e = by.get(mm.name);
    if (!e) by.set(mm.name, { name: mm.name, self: !!mm.isSelf, mark: mm.guard?.mark || "" });
    else {
      e.self = e.self || !!mm.isSelf;
      if (!mm.guard?.mark) e.mark = "";
    }
  }
  return [...by.values()];
}
