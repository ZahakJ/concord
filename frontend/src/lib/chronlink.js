// chronlink.js — the archive card's logic for linked personas
// (docs/MIGRATION-DISCORD.md 2.2 to 2.8). Pure functions over what the core
// hands the page, so the states, the link line and the checks on what the
// owner pastes are tested without a browser.
//
// The core decides everything that matters (it verifies every record and
// refuses a wrong code or a wrong server itself); what is here is how it
// reads, and the same checks run early so the owner sees a mismatch while
// typing rather than after pressing Confirm.

// The code a claimant posts: four groups of five RFC 4648 base32 letters.
const CODE_RE = /CONCORD-LINK[\s:]+([A-Z2-7]{5}-?[A-Z2-7]{5}-?[A-Z2-7]{5}-?[A-Z2-7]{5})/gi;

// extractCodes finds every CONCORD-LINK code in pasted text, grouped.
export function extractCodes(text) {
  const out = [];
  for (const m of String(text || "").matchAll(CODE_RE)) {
    const c = m[1].replace(/-/g, "").toUpperCase();
    out.push(`${c.slice(0, 5)}-${c.slice(5, 10)}-${c.slice(10, 15)}-${c.slice(15, 20)}`);
    if (out.length >= 8) break;
  }
  return out;
}

// codeMatch: what the pasted text says about the claim's code. "none", "other"
// (a code that is not this claim's) or "ok". A text carrying this code and
// another is "other": the owner signs for one post saying one thing.
export function codeMatch(text, want) {
  const codes = extractCodes(text);
  if (!codes.length) return "none";
  return codes.every((c) => c === want) ? "ok" : "other";
}

const MSG_RE = /^https:\/\/(?:(?:ptb|canary)\.)?discord(?:app)?\.com\/channels\/([0-9]{1,20}|@me)\/([0-9]{1,20})\/([0-9]{1,20})\/?$/;

// parseMessageLink reads a Discord message link. {ok, server, post, dm}: a
// direct message has no server and records no post.
export function parseMessageLink(link) {
  const m = MSG_RE.exec(String(link || "").trim());
  if (!m) return { ok: false };
  if (m[1] === "@me") return { ok: true, dm: true, server: "", post: "" };
  return { ok: true, dm: false, server: m[1], post: `${m[1]}/${m[2]}/${m[3]}` };
}

// postURL is the link "See the post" opens, rebuilt from the recorded
// "<server>/<channel>/<message>" and nothing else.
export function postURL(post) {
  if (!/^[0-9]{1,20}\/[0-9]{1,20}\/[0-9]{1,20}$/.test(post || "")) return "";
  return `https://discord.com/channels/${post}`;
}

// linkDate is the date a link line carries: "13 December 2026".
export function linkDate(unixSeconds) {
  const n = Number(unixSeconds) || 0;
  if (n <= 0) return "";
  return new Date(n * 1000).toLocaleDateString("en-GB", { day: "numeric", month: "long", year: "numeric" });
}

// linkLine is the sentence under a linked persona (2.6), as parts so the
// names can be drawn bold: [{text}, {name}, …]. member and owner are display
// names; the date is the owner's confirmation.
export function linkLine(link, member, owner) {
  if (!link) return [];
  const date = linkDate(link.confirmed);
  const on = date ? ` on ${date}` : "";
  if (link.seated === false) {
    return [{ text: "Linked to " }, { name: member }, { text: ", who is no longer a member." }];
  }
  switch (link.basis) {
    case "invite": {
      // PERSONAL-INVITES 2.11: the owner's word, and how it was confirmed.
      const head = [{ text: "Linked to " }, { name: member }, { text: " by a personal invite from " }, { name: owner }];
      if (link.unconfirmed) return [...head, { text: ". Not yet confirmed in Discord." }];
      if (link.confirmedBy === "owner") return [...head, { text: ". Confirmed by " }, { name: owner }, { text: ` by hand${on}.` }];
      return [...head, { text: `. Confirmed in Discord${on}.` }];
    }
    case "self":
      return [{ text: "Linked by " }, { name: owner }, { text: ` to themselves${on}.` }];
    case "post":
      return [{ text: "Linked to " }, { name: member }, { text: ". Confirmed by " }, { name: owner }, { text: ` from a Discord post${on}.` }];
    case "word":
      return [{ text: "Linked to " }, { name: member }, { text: ". Confirmed by " }, { name: owner }, { text: ` on their own word${on}.` }];
    case "bot":
      // DISCORD-BRIDGE 15.5: the bridge saw the code posted from the
      // author's Discord account. Who checked, and who confirmed; never
      // "verified".
      return [
        { text: "Linked to " },
        { name: member },
        { text: ". Checked by the mirror from a Discord post and confirmed by " },
        { name: owner },
        { text: `${on}.` },
      ];
  }
  return [{ text: "Linked to " }, { name: member }, { text: "." }];
}

// lineText is linkLine as plain text, for a title or a screen reader.
export function lineText(parts) {
  return parts.map((p) => p.text ?? p.name).join("");
}

// cardState is which of the card's states (2.6) a persona is in for this
// viewer. mine is the viewer's claims (ChronicleLinkMine); links the guild's
// links by author index; queue the owner's pending claims, or null.
export function cardState({ authorIx, links, mine, conflict = false, viewer, seated = true }) {
  const link = links?.[authorIx] || null;
  const own = (mine || []).filter((c) => c.author === authorIx);
  const pending = own.find((c) => c.state === "pending") || null;
  if (link) {
    return { state: link.member === viewer ? "linkedMe" : "linked", link, pending: null };
  }
  if (pending) return { state: "pending", link: null, pending };
  // What became of the viewer's last claim on this persona, newest first in
  // the list the core returns.
  const last = own.find((c) => c.state === "declined" || c.state === "unlinked" || c.state === "expired") || null;
  return {
    state: "unclaimed",
    link: null,
    pending: null,
    canClaim: seated && !conflict,
    note: last ? last.state : "",
    // The claim the note is about: after the owner's unlink, the card offers
    // to leave it for good.
    noteClaim: last ? last.claimId : "",
    conflict,
  };
}

// cleanDiscordName is what the claim sheet sends: what the core signs is
// lower-cased and trimmed, without a leading @.
export function cleanDiscordName(s) {
  return String(s || "")
    .trim()
    .replace(/^@/, "")
    .toLowerCase();
}

// Characters no username has: controls, line and paragraph separators, and
// the bidi overrides that make a name read as another.
const BAD_NAME = new RegExp("[\\u0000-\\u001f\\u007f-\\u009f\\u2028\\u2029\\u200e\\u200f\\u202a-\\u202e\\u2066-\\u2069]");

// validDiscordName mirrors the core's bound, for an early word in the sheet.
export function validDiscordName(s) {
  const v = cleanDiscordName(s);
  return new TextEncoder().encode(v).length <= 64 && !BAD_NAME.test(v);
}

// linksByAuthor indexes ChronicleLinks by author.
export function linksByAuthor(list) {
  const out = {};
  for (const l of list || []) out[l.author] = l;
  return out;
}

// confirmReady says whether the owner's Confirm sheet may be submitted, and
// if not, the one line that says why.
export function confirmReady({ basis, mine, code, pasted, link, mapServer, checked = false }) {
  if (mine) return basis === "self" ? { ok: true } : { ok: false, why: "Your own claim is confirmed as your own." };
  if (basis === "word") return { ok: true };
  if (basis === "bot") return checked ? { ok: true } : { ok: false, why: "The mirror has not seen this request's code from the author's Discord account." };
  if (basis !== "post") return { ok: false, why: "Choose what you base the link on." };
  const m = codeMatch(pasted, code);
  if (m === "none") return { ok: false, why: "Paste the text of the Discord message. It has no CONCORD-LINK code yet." };
  if (m === "other") return { ok: false, why: "That message carries a different code. It is not this request's post." };
  const l = parseMessageLink(link);
  if (!l.ok) return { ok: false, why: "Paste the message link (Copy Message Link in Discord)." };
  if (mapServer && l.server && l.server !== mapServer) return { ok: false, why: "That message is in another Discord server than the export's." };
  return { ok: true, dm: l.dm };
}

// rowName is how an archived row names its author (2.10). With the member's
// current look on, the row carries the member's current name and the archive's
// name after it, in plain text, always: a reader sees who the export said
// wrote it without opening anything. Otherwise the archive's name alone.
export function rowName(link, archiveName, currentName) {
  const arc = archiveName || "unknown";
  if (link?.look && currentName && currentName !== arc) return { name: currentName, importedAs: arc };
  return { name: arc, importedAs: "" };
}

// claimOffer is what an unclaimed persona's card offers its viewer. The
// owner made the export, so his own persona is one tap ("self": claim and
// confirm on basis self together, 2.5). A member is normally linked by the
// personal invite they joined with; asking by code is for one who joined
// without one ("code"). Anyone else is offered nothing.
export function claimOffer({ isOwner, canClaim }) {
  if (!canClaim) return "";
  return isOwner ? "self" : "code";
}

// nextLine is the one plain sentence under a claim that says what happens
// after the tap.
export function nextLine({ offer, owner, guild, bridgeOn }) {
  if (offer === "self") return "Your old messages show the link at once. Your name and picture stay as they are.";
  const where = guild ? `${guild} on Discord` : "the old Discord guild";
  if (bridgeOn) {
    return `Next you get a short code. Post it in ${where} from the account that wrote these messages: the mirror checks who posted it, and ${owner} confirms.`;
  }
  return `Next you get a short code. Post it in ${where}, or send it to ${owner}, from the account that wrote these messages. ${owner} then confirms.`;
}

// linkSelf is the owner's one tap: his own claim on the persona, made now
// unless one is already pending, and confirmed at once as his own. No code
// and no post (2.5). Returns the claim id.
export async function linkSelf(api, { guild, chronicle, author, me, pending = "" }) {
  let claimId = pending;
  if (!claimId) {
    const res = await api.chronicleLinkClaim(guild, chronicle, author, "");
    claimId = res?.claimId || "";
    if (!claimId) throw new Error("The claim was not made.");
  }
  await api.chronicleLinkConfirm(guild, me, claimId, "self", "", "");
  return claimId;
}
