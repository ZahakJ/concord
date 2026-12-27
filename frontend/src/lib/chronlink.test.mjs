// Run with: node src/lib/chronlink.test.mjs
import {
  extractCodes,
  codeMatch,
  parseMessageLink,
  postURL,
  linkLine,
  lineText,
  cardState,
  cleanDiscordName,
  validDiscordName,
  linksByAuthor,
  confirmReady,
  rowName,
  linkedFace,
  liveNoticeSeed,
  liveNoticeShown,
  liveNoticeDismiss,
  claimOffer,
  linkedElsewhere,
  nextLine,
  linkSelf,
  confirmedForMe,
} from "./chronlink.js";

let fails = 0;
function ok(cond, what) {
  if (!cond) {
    fails++;
    console.error("FAIL:", what);
  }
}

const CODE = "ABCDE-FGHIJ-KLMNO-PQRS2";

// Codes come out of pasted text whatever the case or grouping, and only
// after the marker.
{
  ok(extractCodes(`CONCORD-LINK ${CODE}`)[0] === CODE, "the plain line");
  ok(extractCodes(`hi\nconcord-link ${CODE.toLowerCase()} thanks`)[0] === CODE, "lower case in a sentence");
  ok(extractCodes("CONCORD-LINK: ABCDEFGHIJKLMNOPQRS2")[0] === CODE, "ungrouped, with a colon");
  ok(extractCodes(CODE).length === 0, "a bare code without the marker is not taken");
  ok(extractCodes("CONCORD-LINK ABCDE-FGHIJ-KLMNO-PQRS1").length === 0, "1 is not base32");
  ok(codeMatch(`CONCORD-LINK ${CODE}`, CODE) === "ok", "the right code");
  ok(codeMatch("CONCORD-LINK AAAAA-AAAAA-AAAAA-AAAAA", CODE) === "other", "another claim's code");
  ok(codeMatch(`CONCORD-LINK ${CODE} CONCORD-LINK AAAAA-AAAAA-AAAAA-AAAAA`, CODE) === "other", "two codes is not this post");
  ok(codeMatch("it's me", CODE) === "none", "no code");
}

// Message links: Discord's own hosts, three numeric parts, a DM has no post.
{
  const l = parseMessageLink("https://discord.com/channels/123/456/789");
  ok(l.ok && l.server === "123" && l.post === "123/456/789", "a server message");
  ok(parseMessageLink(" https://ptb.discord.com/channels/1/2/3/ ").ok, "ptb and a trailing slash");
  const dm = parseMessageLink("https://discord.com/channels/@me/2/3");
  ok(dm.ok && dm.dm && dm.post === "", "a direct message records no post");
  for (const bad of ["", "http://discord.com/channels/1/2/3", "https://discord.com.evil/channels/1/2/3", "https://discord.com/channels/1/2", "javascript:alert(1)//discord.com/channels/1/2/3"]) {
    ok(!parseMessageLink(bad).ok, `refused: ${bad}`);
  }
  ok(postURL("1/2/3") === "https://discord.com/channels/1/2/3", "See the post");
  ok(postURL("1/2/3?x") === "" && postURL("") === "" && postURL("../x/y") === "", "nothing else becomes a link");
}

// The link line, by basis, and for a member who left.
{
  const base = { confirmed: Date.UTC(2026, 11, 13, 12) / 1000, seated: true };
  const post = lineText(linkLine({ ...base, basis: "post" }, "Malik", "Avicenna"));
  ok(post === "Linked to Malik. Confirmed by Avicenna from a Discord post on 13 December 2026.", post);
  const word = lineText(linkLine({ ...base, basis: "word" }, "Malik", "Avicenna"));
  ok(word.includes("Confirmed by Avicenna on their own word on 13 December 2026."), word);
  const self = lineText(linkLine({ ...base, basis: "self" }, "Avicenna", "Avicenna"));
  ok(self === "Linked by Avicenna to themselves on 13 December 2026.", self);
  const gone = lineText(linkLine({ ...base, basis: "word", seated: false }, "Malik", "Avicenna"));
  ok(gone === "Linked to Malik, who is no longer a member.", gone);
  const inv = (x) => lineText(linkLine({ ...base, basis: "invite", ...x }, "Malik", "Avicenna"));
  ok(inv({ unconfirmed: true }) === "Linked to Malik by a personal invite from Avicenna. Not yet confirmed in Discord.", inv({ unconfirmed: true }));
  ok(inv({ confirmedBy: "discord" }) === "Linked to Malik by a personal invite from Avicenna. Confirmed in Discord on 13 December 2026.", inv({ confirmedBy: "discord" }));
  ok(inv({ confirmedBy: "owner" }).includes("Confirmed by Avicenna by hand on 13 December 2026."), inv({ confirmedBy: "owner" }));
  ok(linkLine({ ...base, basis: "post" }, "M", "A").some((p) => p.name === "M"), "the names are parts of their own");
  ok(!/verified/i.test(post + word + self + gone), "never 'verified'");
}

// The card's states.
{
  const links = linksByAuthor([{ author: 3, member: "BOB", basis: "word", confirmed: 1, seated: true }]);
  ok(cardState({ authorIx: 3, links, mine: [], viewer: "ME" }).state === "linked", "linked to someone else");
  ok(cardState({ authorIx: 3, links, mine: [], viewer: "BOB" }).state === "linkedMe", "linked to the viewer");
  const pend = cardState({ authorIx: 1, links, mine: [{ author: 1, state: "pending", code: CODE }], viewer: "ME" });
  ok(pend.state === "pending" && pend.pending.code === CODE, "the viewer's pending claim");
  const un = cardState({ authorIx: 1, links, mine: [], viewer: "ME" });
  ok(un.state === "unclaimed" && un.canClaim, "unclaimed, claimable");
  ok(!cardState({ authorIx: 1, links, mine: [], viewer: "ME", seated: false }).canClaim, "only a seated member may claim");
  ok(!cardState({ authorIx: 1, links, mine: [], viewer: "ME", conflict: true }).canClaim, "a persona in conflict is not offered");
  const dec = cardState({ authorIx: 1, links, mine: [{ author: 1, state: "declined" }], viewer: "ME" });
  ok(dec.state === "unclaimed" && dec.note === "declined" && dec.canClaim, "declined, and may claim again");
  const unl = cardState({ authorIx: 1, links, mine: [{ author: 1, state: "unlinked", claimId: "c1" }], viewer: "ME" });
  ok(unl.note === "unlinked" && unl.noteClaim === "c1", "unlinked by the owner, with the claim to leave for good");
  {
    const off = rowName({ look: false }, "Malikovnikov's Rule", "Malik");
    ok(off.name === "Malikovnikov's Rule" && !off.importedAs, "look off: the archive's name");
    const on = rowName({ look: true }, "Malikovnikov's Rule", "Malik");
    ok(on.name === "Malik" && on.importedAs === "Malikovnikov's Rule", "look on: current name, archive name kept");
    const none = rowName(null, "ada", "Malik");
    ok(none.name === "ada" && !none.importedAs, "no link: the archive's name");
    const same = rowName({ look: true }, "Malik", "Malik");
    ok(same.name === "Malik" && !same.importedAs, "the same name is not said twice");
  }
  {
    // The one-time line for members linked before this build: seeded from
    // the first read of a guild's links, never again; one line per own drawn
    // link, gone once dismissed.
    const links = [
      { author: 1, member: "ME", look: true },
      { author: 2, member: "ME", look: false },
      { author: 3, member: "OTHER", look: true },
    ];
    const seeded = liveNoticeSeed(null, "g1", links, "ME");
    ok(liveNoticeShown(seeded, "g1", 1), "an own drawn link gets the line");
    ok(!liveNoticeShown(seeded, "g1", 2) && !liveNoticeShown(seeded, "g1", 3), "not an undrawn link, nor another member's");
    ok(liveNoticeSeed(seeded, "g1", [...links, { author: 4, member: "ME", look: true }], "ME") === null, "a guild is seeded once: a later link gets no line");
    const gone = liveNoticeDismiss(seeded, "g1", 1);
    ok(gone && !liveNoticeShown(gone, "g1", 1), "dismissed for good");
    ok(liveNoticeSeed(gone, "g1", links, "ME") === null, "dismissed is not seeded again");
    ok(liveNoticeDismiss(gone, "g1", 1) === null, "a second dismiss changes nothing");
    const empty = liveNoticeSeed(null, "g2", [], "ME");
    ok(!liveNoticeShown(empty, "g2", 0) && liveNoticeSeed(empty, "g2", links, "ME") === null, "a guild first read with no link stays quiet");
    ok(liveNoticeSeed(null, "g1", null, "ME") === null, "a failed read seeds nothing");
    ok(!liveNoticeShown("not json", "g1", 1), "a damaged note shows nothing");
  }
  {
    // A confirmed link draws the live picture and colour even when the live
    // name equals the archive's (Fable review, 0.69.19).
    const arc = { name: "Malik", avatar: "arc.png", color: "#111111" };
    const live = { name: "Malik", image: "live.png", color: "#222222" };
    const same = linkedFace({ look: true }, arc, live);
    ok(same.image === "live.png" && same.color === "#222222" && same.name === "Malik" && !same.importedAs && same.live, "same name: live picture and colour, no imported-as");
    const diff = linkedFace({ look: true }, { ...arc, name: "Malikovnikov" }, live);
    ok(diff.image === "live.png" && diff.name === "Malik" && diff.importedAs === "Malikovnikov", "other name: live face, archive name kept");
    const off = linkedFace({ look: false }, arc, live);
    ok(off.image === "arc.png" && off.color === "#111111" && !off.live, "look off: the archive's face");
    const none = linkedFace(null, arc, null);
    ok(none.image === "arc.png" && none.name === "Malik", "no link: the archive's face");
    const blank = linkedFace({ look: true }, arc, { name: "", image: "", color: "#333333" });
    ok(blank.name === "Malik" && blank.image === "" && blank.color === "#333333", "live member with no picture: no archive portrait either");
  }
  const exp = cardState({ authorIx: 1, links, mine: [{ author: 1, state: "expired", claimId: "c2" }], viewer: "ME" });
  ok(exp.state === "unclaimed" && exp.note === "expired" && exp.canClaim, "expired unanswered, and may ask again");
  ok(cardState({ authorIx: 1, links, mine: [{ author: 1, state: "withdrawn" }], viewer: "ME" }).note === "", "a withdrawal is not a note");
}

// What the claim sheet sends.
{
  ok(cleanDiscordName("  @Malik ") === "malik", "trimmed, no @, lower case");
  ok(validDiscordName("malik") && validDiscordName(""), "a name, or nothing");
  ok(!validDiscordName("a‮b") && !validDiscordName("a".repeat(65)), "no bidi controls, no overlong names");
}

// The owner's Confirm sheet.
{
  ok(confirmReady({ basis: "self", mine: true }).ok, "his own claim, as his own");
  ok(!confirmReady({ basis: "word", mine: true }).ok, "his own claim is not on his word");
  ok(confirmReady({ basis: "word", mine: false }).ok, "on his word, nothing to paste");
  const post = { basis: "post", mine: false, code: CODE, pasted: `CONCORD-LINK ${CODE}`, link: "https://discord.com/channels/9/2/3" };
  ok(confirmReady(post).ok, "a post with the code and a link");
  ok(!confirmReady({ ...post, pasted: "hello" }).ok, "no code");
  ok(/different code/.test(confirmReady({ ...post, pasted: "CONCORD-LINK AAAAA-AAAAA-AAAAA-AAAAA" }).why), "another code");
  ok(!confirmReady({ ...post, link: "nope" }).ok, "no link");
  ok(/another Discord server/.test(confirmReady({ ...post, mapServer: "8" }).why), "the wrong server");
  ok(confirmReady({ ...post, mapServer: "8", link: "https://discord.com/channels/@me/2/3" }).dm, "a DM passes the server check, recording nothing");
}

// DISCORD-BRIDGE 15.5: checked by the mirror, confirmed by the owner, never "verified".
{
  const bot = lineText(linkLine({ basis: "bot", confirmed: 1797392269, seated: true }, "Malik", "Avicenna"));
  if (!/Checked by the mirror from a Discord post and confirmed by Avicenna/.test(bot) || /verified/i.test(bot)) throw new Error(`bot line: ${bot}`);
  if (confirmReady({ basis: "bot", checked: false }).ok) throw new Error("bot without a check is ready");
  if (!confirmReady({ basis: "bot", checked: true }).ok) throw new Error("bot with a check is not ready");
  console.log("chronlink.js: the mirror's check reads as checked, not verified");
}

// The owner's own persona is one tap; a member's code flow is the way in for
// one who joined without a personal invite; nobody else is offered a claim.
{
  ok(claimOffer({ isOwner: true, canClaim: true }) === "self", "the owner: This is me");
  ok(claimOffer({ isOwner: false, canClaim: true }) === "code", "a member: the code flow");
  ok(claimOffer({ isOwner: true, canClaim: false }) === "" && claimOffer({ isOwner: false, canClaim: false }) === "", "no claim, no offer");
  ok(claimOffer({ isOwner: true, canClaim: true, ownerLinked: true }) === "", "the owner already linked elsewhere: nothing offered");
  const ls = linksByAuthor([{ author: 0, member: "OWN" }, { author: 3, member: "ALI" }]);
  ok(linkedElsewhere(ls, 1, "OWN") === true, "linked to author 0, looking at 1: elsewhere");
  ok(linkedElsewhere(ls, 0, "OWN") === false, "looking at his own linked name: not elsewhere");
  ok(linkedElsewhere(ls, 1, "BOB") === false && linkedElsewhere(ls, 1, "") === false, "not linked: not elsewhere");
  const self = nextLine({ offer: "self", owner: "Avicenna", guild: "Benzene" });
  ok(/at once/.test(self) && !/code/.test(self), `the owner's next line: ${self}`);
  const code = nextLine({ offer: "code", owner: "Avicenna", guild: "Benzene", bridgeOn: false });
  ok(/code/.test(code) && /Benzene on Discord/.test(code) && /Avicenna then confirms/.test(code), `a member's next line: ${code}`);
  const mirror = nextLine({ offer: "code", owner: "Avicenna", guild: "Benzene", bridgeOn: true });
  const over = nextLine({ offer: "code", owner: "Avicenna", guild: "Benzene", bridgeOn: false, ended: true });
  ok(!/Discord|Post/.test(over) && /Send it to Avicenna/.test(over), `after the end, no post in Discord: ${over}`);
  ok(/mirror checks who posted it/.test(mirror), `with the mirror: ${mirror}`);
  for (const l of [self, code, mirror]) ok(!/server|verified/i.test(l), `no server, no verified: ${l}`);
}

// linkSelf: claim with no name, then confirm on basis self with nothing pasted;
// a claim already pending is confirmed as it is, not made twice.
{
  const calls = [];
  const fake = {
    chronicleLinkClaim: async (...a) => (calls.push(["claim", ...a]), { claimId: "c1", code: "X" }),
    chronicleLinkConfirm: async (...a) => calls.push(["confirm", ...a]),
  };
  const id = await linkSelf(fake, { guild: "g", chronicle: "ch", author: 3, me: "F" });
  ok(id === "c1", "returns the claim");
  ok(JSON.stringify(calls) === JSON.stringify([["claim", "g", "ch", 3, ""], ["confirm", "g", "F", "c1", "self", "", ""]]), `one claim, one self confirm: ${JSON.stringify(calls)}`);
  calls.length = 0;
  await linkSelf(fake, { guild: "g", chronicle: "ch", author: 3, me: "F", pending: "old" });
  ok(calls.length === 1 && calls[0][0] === "confirm" && calls[0][3] === "old", "a pending claim is confirmed, not repeated");
  let threw = false;
  try {
    await linkSelf({ chronicleLinkClaim: async () => ({}), chronicleLinkConfirm: async () => ok(false, "confirmed without a claim") }, { guild: "g", chronicle: "ch", author: 1, me: "F" });
  } catch {
    threw = true;
  }
  ok(threw, "no claim id, no confirm");
}

// The member is told when the owner confirms her request (walkthrough 6).
{
  const prev = [{ author: 7, state: "pending", claimId: "c" }, { author: 3, state: "expired" }];
  const got = confirmedForMe(prev, [{ author: 7, member: "ME", name: "Noor" }, { author: 3, member: "ME", name: "x" }], "ME");
  ok(got.length === 1 && got[0].author === 7 && got[0].name === "Noor", "a pending request turned link is news");
  ok(confirmedForMe(prev, [{ author: 7, member: "OTHER" }], "ME").length === 0, "linked to someone else is not mine");
  ok(confirmedForMe([], [{ author: 7, member: "ME" }], "ME").length === 0, "a link already known is not news");
  ok(confirmedForMe(prev, [], "").length === 0, "no viewer, nothing");
}

console.log(fails ? `chronlink.js: ${fails} FAILED` : "chronlink.js: all tests passed");
process.exit(fails ? 1 : 0);
