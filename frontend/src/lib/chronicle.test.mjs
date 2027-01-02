// Run with: node lib/chronicle.test.mjs
import {
  archiveEndsEarly,
  fmtBytes,
  fmtCount,
  rangeLabel,
  dateInput,
  nanoOfDate,
  policyFor,
  TIERS,
  DEFAULT_UI,
  historyBytes,
  estimateLine,
  leftBehind,
  histogramBars,
  channelRows,
  sortRows,
  phaseLabel,
  progressPct,
  resultLines,
  billNotes,
  replaceNotice,
  sameExport,
  splitPlaceholders,
  foldName,
  channelTypeOf,
  landingFor,
  archiveRunStarts,
  clonePlan,
  archiveToken,
  diskLine,
  diskShort,
} from "./chronicle.js";
import { parseAttachTokens } from "./attachments.js";

let fails = 0;
const ok = (cond, msg) => {
  if (!cond) {
    console.error("FAIL:", msg);
    fails++;
  }
};

// --- sizes: the same wording the backend's humanBytes produces ---
ok(fmtBytes(0) === "0 bytes", "zero bytes");
ok(fmtBytes(512) === "512 bytes", "bytes below a kilobyte stay bytes");
ok(fmtBytes(2048) === "2 KB", "kilobytes are whole");
ok(fmtBytes(5 << 20) === "5.0 MB", "megabytes carry one decimal");
ok(fmtBytes(3 * (1 << 30)) === "3.0 GB", "gigabytes carry one decimal");
ok(fmtBytes(undefined) === "0 bytes", "a missing size does not print NaN");
ok(fmtCount(1234567).includes("1"), "counts are grouped, not raw");

// --- ranges ---
const JAN2019 = Date.UTC(2019, 0, 15) * 1e6;
const AUG2026 = Date.UTC(2026, 7, 3) * 1e6;
ok(rangeLabel(JAN2019, AUG2026).includes("–"), "a real span reads as a range");
ok(rangeLabel(JAN2019, JAN2019).indexOf("–") === -1, "one month does not repeat itself");
ok(rangeLabel(0, 0) === "", "an empty channel has no range");
ok(rangeLabel(JAN2019, 0) !== "", "a half-known range still says what it knows");

// --- date inputs: local calendar days, and an EXCLUSIVE end ---
const day = nanoOfDate("2020-06-15");
ok(dateInput(day) === "2020-06-15", "a date round-trips through the input");
const end = nanoOfDate("2020-06-15", true);
ok(end - day === 86400 * 1e9, "the end of a day is midnight on the next one");
ok(nanoOfDate("") === 0, "an empty field means unbounded");
ok(nanoOfDate("not-a-date") === 0, "junk means unbounded, never NaN");
ok(dateInput(0) === "", "an unbounded edge shows an empty field");

// --- the policy the RPCs receive ---
const full = policyFor(DEFAULT_UI);
ok(full.includeImages && full.includeVideo && full.includeOther, "the default tier takes everything");
ok(full.maxAttachmentBytes === 5 << 20, "the default ceiling rides along");
ok(full.includeReactions === true && full.includeEmoji === true, "reactions and emoji default on");
ok(!("excludeChannels" in full), "an empty exclude list is not sent");
ok(!("fromNano" in full) && !("toNano" in full), "an unbounded range is not sent");

const imagesOnly = policyFor({ ...DEFAULT_UI, tier: "images" });
ok(imagesOnly.includeImages === true, "images-only keeps images");
ok(imagesOnly.includeVideo === false && imagesOnly.includeOther === false, "images-only drops the rest");

const noneTier = policyFor({ ...DEFAULT_UI, tier: "none" });
ok(!noneTier.includeImages && !noneTier.includeVideo && !noneTier.includeOther, "the none tier takes nothing");
ok(!("maxAttachmentBytes" in noneTier), "a ceiling on a tier that takes nothing is not sent");

const trimmed = policyFor({ ...DEFAULT_UI, source: "  Old place  ", description: "   " });
ok(trimmed.source === "Old place", "the source label is trimmed");
ok(!("description" in trimmed), "a blank description is not sent");

const excluded = policyFor({ ...DEFAULT_UI, exclude: ["c-voice"], reactions: false, emoji: false });
ok(excluded.excludeChannels.length === 1, "excluded channels are sent");
ok(excluded.includeReactions === false, "a switched-off toggle is sent as false, not omitted");
ok(policyFor({ ...DEFAULT_UI, exclude: ["a"] }).excludeChannels !== DEFAULT_UI.exclude, "the exclude list is copied, not aliased");
ok(TIERS.length === 3, "three tiers, and the wizard's radios enumerate them");

// --- the estimate line ---
const est = {
  messages: 1880,
  chunkBytes: 300000,
  manifestBytes: 12000,
  attachmentBytes: 2 << 20,
};
ok(historyBytes(est) === 312000, "history is index plus pages");
const line = estimateLine(est);
ok(line.startsWith("Will import 1,880 messages: about "), `estimate line counts messages exactly: ${line}`);
ok(!line.includes("~"), "no tilde on an exact count");
ok(line.includes("history") && line.includes("attachments"), "estimate line names both halves");
ok(estimateLine({ messages: 1, chunkBytes: 10, manifestBytes: 0 }).includes("1 message:"), "one message is singular");
ok(!estimateLine({ messages: 5, chunkBytes: 10 }).includes("attachments"), "no attachments, no attachment clause");
ok(estimateLine({ messages: 0 }) === "Nothing to import under this policy", "an empty policy says so plainly");
ok(estimateLine(null) === "", "no estimate yet renders nothing");

// --- what is being left behind ---
const stats = { messages: 2000, attachmentBytes: 40 << 20 };
const left = leftBehind(est, stats);
ok(left.messages === 120, "left-behind messages are the difference");
ok(left.bytes === (40 << 20) - (2 << 20), "left-behind bytes are the difference");
ok(left.text.startsWith("Leaving 120 messages and "), `left-behind reads as a sentence: ${left.text}`);
ok(leftBehind({ messages: 2000, attachmentBytes: 40 << 20 }, stats).text === "", "a full import leaves nothing behind");
ok(leftBehind({ messages: 3000, attachmentBytes: 0 }, stats).messages === 0, "never negative when the estimate overshoots");
ok(leftBehind(est, null).text === "", "no scan, no claim");

// --- the histogram ---
const bars = histogramBars({ histogram: [10, 5, 4, 1], localHistogram: [10, 5, 0, 0] });
ok(bars.length === 4, "four size classes");
ok(bars[0].pct === 50, "percentages are of the count");
ok(bars[2].local === 0, "the local tally rides beside the total");
ok(histogramBars({}).every((b) => b.pct === 0), "an export with no attachments draws no bars");

// --- the channel table ---
const scan = {
  channels: [
    { id: "c-general", name: "general", messages: 1200, attachmentBytes: 900, firstNano: JAN2019, lastNano: AUG2026 },
    { id: "c-plans", name: "plans", messages: 800, attachmentBytes: 100, firstNano: JAN2019, lastNano: AUG2026 },
    { id: "c-voice", name: "lounge", type: "voice", messages: 0, attachmentBytes: 0 },
  ],
};
const rows = channelRows(scan, ["c-voice"]);
ok(rows.length === 3, "every channel is listed, included or not");
ok(rows.find((r) => r.id === "c-voice").included === false, "an excluded channel is listed as excluded");
ok(rows.find((r) => r.id === "c-general").included === true, "the rest are included by default");
ok(channelRows(null).length === 0, "no scan, no rows");

ok(foldName("  General  Chat ") === "general chat", "names fold the way the importer matches them");
ok(channelTypeOf("GUILD_VOICE") === "voice", "an export voice room is a voice room");
ok(channelTypeOf("news") === "announcement", "news maps to announcement");
ok(channelTypeOf("text") === "text", "unknown types become text");
{
  const guild = [
    { name: "general", type: "text", parent: "" },
    { name: "Lounge", type: "voice", parent: "" },
  ];
  const intoGeneral = landingFor({ name: "General", type: "text" }, guild);
  ok(intoGeneral.existing && intoGeneral.label === "#general (existing)", `general lands in existing: ${intoGeneral.label}`);
  const intoNew = landingFor({ name: "plans", type: "text" }, guild);
  ok(!intoNew.existing && intoNew.label === "#plans (new)", `plans is new: ${intoNew.label}`);
  const lounge = landingFor({ name: "lounge", type: "voice" }, guild);
  ok(lounge.existing && lounge.label === "Lounge (existing)", `voice lounge matches by name+type: ${lounge.label}`);
  const notVoice = landingFor({ name: "lounge", type: "text" }, guild);
  ok(!notVoice.existing, "a text lounge does not land in a voice Lounge");
}

const byCount = sortRows(rows, "messages", -1);
ok(byCount[0].id === "c-general", "descending by count puts the biggest first");
ok(sortRows(rows, "messages", 1)[0].id === "c-voice", "ascending flips it");
ok(sortRows(rows, "name", 1)[0].name === "general", "name sorts alphabetically");
ok(sortRows(rows, "messages", -1) !== rows, "sorting returns a new array");
// Stability: two channels with the same count fall back to the name.
const tied = sortRows(
  [
    { id: "b", name: "beta", messages: 5 },
    { id: "a", name: "alpha", messages: 5 },
  ],
  "messages",
  -1,
);
ok(tied[0].name === "alpha", "a tie breaks on the name, so the order never jitters");

// --- files the archive names but does not hold ---
{
  const one = splitPlaceholders("look at this\n[attachment not exported: holiday.mov, 42.0 MB]");
  ok(one.text === "look at this", "the body loses the placeholder line");
  ok(one.files.length === 1 && one.files[0].name === "holiday.mov", "the file is named");
  ok(one.files[0].size === "42.0 MB", "and sized");

  const sizeless = splitPlaceholders("[attachment not exported: mystery.bin]");
  ok(sizeless.text === "", "a body that was nothing but a placeholder empties out");
  ok(sizeless.files[0].size === "", "a file of unknown size says nothing rather than 0");

  const many = splitPlaceholders(
    "three of them\n[attachment not exported: a.png, 2 KB]\n[attachment not exported: b.png, 2 KB]\n[attachment not exported: c.png]",
  );
  ok(many.files.length === 3, "every placeholder is picked up");
  ok(many.text === "three of them", "and none of them are left in the text");

  const imposter = splitPlaceholders("[attachment not exported: nice try] but with words after");
  ok(imposter.files.length === 0, "a line that only looks like one is not one");
  ok(imposter.text.includes("nice try"), "so it renders as the text somebody wrote");

  // A name with brackets in it is still the stub, name whole (walkthrough of
  // 0.69.42, item 3: it stood in the body as raw text).
  const bracket = splitPlaceholders("look\n[attachment not exported: scan [2].pdf]\n[attachment not exported: a [b] c.png, 3 KB]");
  ok(bracket.files.length === 2 && bracket.text === "look", "bracketed names are stubs, not text");
  ok(bracket.files[0].name === "scan [2].pdf" && bracket.files[0].size === "", "the bracketed name is whole");
  ok(bracket.files[1].name === "a [b] c.png" && bracket.files[1].size === "3 KB", "and sized when it has a size");

  ok(splitPlaceholders("").text === "", "empty content is safe");
  ok(splitPlaceholders(null).files.length === 0, "missing content is safe");
  ok(splitPlaceholders("plain words").text === "plain words", "ordinary text is untouched");
}

// --- the running job ---
ok(phaseLabel("reading") === "Reading messages", "phases read as sentences");
ok(phaseLabel("who-knows") === "Working", "an unknown phase still says something");
ok(progressPct({ phase: "reading", done: 50, total: 200 }) === 25, "the bar fills by done/total");
ok(progressPct({ phase: "done" }) === 100, "done is full");
ok(progressPct({ phase: "attaching", done: 0, total: 0 }) === -1, "a phase with no total is indeterminate");
ok(progressPct(null) === -1, "no status is indeterminate");
ok(progressPct({ phase: "reading", done: 500, total: 200 }) === 100, "the bar never overflows");

// --- the completion summary ---
const lines = resultLines({
  imported: 1880,
  channels: 2,
  channelsCreated: 2,
  channelsReused: 0,
  attachmentsSealed: 3,
  attachmentBytesSealed: 1000,
  placeholders: 2,
  emojiImported: 0,
  skippedByPolicy: 120,
  skippedMalformed: 0,
  chunks: 4,
  chunkBytes: 300000,
  manifestBytes: 12000,
});
ok(lines[0].startsWith("1,880 messages imported"), "the count leads");
ok(lines.some((l) => l === "Into 2 new channels"), `structural matches add up: ${lines[1]}`);
ok(!lines.some((l) => l.includes("custom emoji")), "a zero is not printed as a line");
ok(lines.some((l) => l.includes("left out by the policy")), "what the policy dropped is reported");
ok(resultLines(null).length === 0, "no result, no lines");
ok(resultLines({ imported: 3, chunks: 1, chunkBytes: 10, manifestBytes: 0 }).some((l) => /of history on each member's device$/.test(l)), "the size, in plain words");
ok(resultLines({ imported: 3, chunks: 1, chunkBytes: 4000, manifestBytes: 0 }, 5000).some((l) => /the estimate was about 5/.test(l)), "a size unlike the estimate says so");
ok(!resultLines({ imported: 3, chunks: 1, chunkBytes: 4000, manifestBytes: 0 }, 4000).some((l) => /estimate/.test(l)), "and one like it does not");
ok(resultLines({ imported: 3, channelsReused: 1, channels: 1 })[1] === "Into 1 existing channel", "one existing channel, said once");
ok(
  resultLines({ imported: 300, skippedDuplicates: 100, chunks: 1 }).some((l) => l.startsWith("100 repeated in more than one file")),
  "duplicates folded together are reported",
);

// --- importing over an archive ---
ok(policyFor({ ...DEFAULT_UI, replace: true }).replaceArchive === true, "the say-so rides the policy");
ok(!("replaceArchive" in policyFor(DEFAULT_UI)), "and is absent unless given");
ok(replaceNotice(null) === "", "no archive, nothing to warn about");
ok(
  replaceNotice({ source: "Test Guild", messages: 1981 }).includes("“Test Guild” (1,981 messages). Importing replaces it"),
  "the warning names the archive it replaces",
);

// --- the bill's small print ---
{
  const notes = billNotes({
    malformed: 4,
    duplicates: 1,
    fileErrors: [
      { file: "garbage.json", reason: "x" },
      { file: "cut.json", reason: "y", partial: true },
    ],
  }).join(" ");
  ok(notes.includes("4 entries could not be read"), `malformed counted: ${notes}`);
  ok(notes.includes("1 message appears in more than one file"), `duplicates counted: ${notes}`);
  ok(notes.includes("1 file could not be opened at all (garbage.json)"), `unopened named: ${notes}`);
  ok(notes.includes("1 file ends partway") && notes.includes("(cut.json)"), `a cut-off file is not "unopened": ${notes}`);
  ok(!/opened at all \([^)]*cut\.json/.test(notes), "the cut-off file is not listed as unopened");
  ok(billNotes({}).length === 0 && billNotes(null).length === 0, "nothing to say, nothing said");
}
{
  const split = resultLines({
    imported: 10,
    channels: 3,
    channelsCreated: 2,
    channelsReused: 2,
    chunks: 1,
    chunkBytes: 0,
    manifestBytes: 0,
  });
  ok(
    split[1].includes("Into 4 channels") &&
      split[1].includes("2 new") &&
      split[1].includes("2 existing") &&
      split[1].includes("1 received no messages"),
    `created+reused is the match count, not a parenthetical that disagrees: ${split[1]}`,
  );
}

// A reply in the archive starts its own run, so its quote sits above the name.
{
  const W = 5 * 60 * 1000;
  const t = 1_600_000_000_000 * 1e6;
  const a = { author: "Ada", nano: t };
  ok(archiveRunStarts(null, a, W), "the first row starts a run");
  ok(!archiveRunStarts(a, { author: "Ada", nano: t + 1e9 }, W), "the same author a second later continues the run");
  ok(archiveRunStarts(a, { author: "Ada", nano: t + 1e9, replyTo: "x" }, W), "a reply starts a run even from the same author");
  ok(archiveRunStarts(a, { author: "Grace", nano: t + 1e9 }, W), "another author starts a run");
  ok(archiveRunStarts(a, { author: "Ada", nano: t + 10 * 60e9 }, W), "a long pause starts a run");
  ok(archiveRunStarts(a, { author: "Ada", nano: t + 1e9, bot: true }, W), "a bot of the same name is not the same speaker");
}

// clonePlan: the dry run of the server a guild.json describes.
{
  const plan = clonePlan({
    guildName: "Benzene", icon: true, banner: true, splash: true, description: true,
    categories: ["Info", "Chat", "Empty"],
    channels: [
      { type: "text", name: "general", slowmode: 10 },
      { type: "text", name: "memes", nsfw: true },
      { type: "voice", name: "Lounge" },
      { type: "forum", name: "help" },
      { type: "thread", name: "Crash", parent: "help" },
      { type: "announcement", name: "news" },
    ],
    roles: [{ name: "Admin", color: "#e91e63", icon: true }, { name: "Mod" }],
    emojis: 2, emojisMissing: 1, stickers: 1, stickersUnsupported: 1, members: 2,
  });
  ok(plan.made.join("|") === "3 categories|2 text channels|1 announcement channel|1 forum|1 voice room|1 thread or forum post|2 roles|2 emoji|1 sticker",
    "clonePlan lists what will be made: " + plan.made.join("|"));
  ok(plan.art.join(",") === "icon,banner,description", "clonePlan names the guild art");
  ok(plan.slow === 1, "clonePlan counts slow mode");
  ok(plan.behind.length === 5 && /splash/.test(plan.behind[0]) && /age-restricted mark on 1 channel/.test(plan.behind[1]),
    "clonePlan says what cannot come: " + plan.behind.join(";"));
  ok(clonePlan(null) === null, "no sidecar, no plan");
  const lines = resultLines({ imported: 5, channels: 1, channelsCreated: 1, chunks: 1, chunkBytes: 10, manifestBytes: 10,
    clone: { roles: 3, emojis: 1, stickers: 1, forumTags: 2, slowMode: 1, art: 1, notes: ["The invite splash was not carried: Concord has no invite splash."] } });
  ok(lines.some((l) => /^3 roles/.test(l)) && lines.some((l) => /splash/.test(l)), "resultLines reports the clone");
}

// archiveToken: a chunk's bare token must parse as the picture it is.
{
  const bare = `concord://attach/v1/${"ab".repeat(32)}/${"k".repeat(75)}/png/160x160`;
  ok(parseAttachTokens(bare).length === 0, "a bare token is not markdown");
  ok(parseAttachTokens(archiveToken(bare)).length === 1, "archiveToken makes a bare picture token parse");
  ok(archiveToken(`![image](${bare})`) === `![image](${bare})`, "a wrapped token is left alone");
  ok(archiveToken("concord://file/v1/x").startsWith("[file]("), "a file token is wrapped as a file");
}

// diskLine / diskShort: an import that will not fit is refused before it starts.
{
  const GB = 2 ** 30;
  ok(diskShort({ diskNeeded: 20 * GB, diskFree: 5 * GB }), "20 GB into 5 GB free does not fit");
  ok(!diskShort({ diskNeeded: 2 * GB, diskFree: 5 * GB }), "2 GB into 5 GB fits");
  ok(!diskShort({ diskNeeded: 2 * GB, diskFree: -1 }), "unknown free space does not refuse");
  ok(/only/.test(diskLine({ diskNeeded: 20 * GB, diskFree: 5 * GB })), "the line says how short it is");
  ok(diskLine({}) === "", "no estimate, no line");
}

// The same server imported again is an update in place, and says so.
{
  const arc = { source: "Benzene, imported 13 December 2026", messages: 694381 };
  ok(sameExport(arc, "Benzene"), "the same server is recognised");
  ok(!sameExport(arc, "Other"), "another server is not");
  const same = replaceNotice(arc, "Benzene");
  ok(/updates it in place/.test(same) && /reused/.test(same) && !/empty of it/.test(same), "the update says what it does");
  ok(/empty of it/.test(replaceNotice(arc, "Other")), "a different export still warns");
  const known = { ...arc, discordServer: "1000" };
  ok(sameExport(known, "Benzene", "1000"), "the same server id is the same export");
  ok(!sameExport(known, "Benzene", "2000"), "another server id is not, whatever the name");
  ok(/links/.test(replaceNotice(known, "Benzene", "1000")), "links are promised when the ids agree");
  ok(!/links/.test(replaceNotice(arc, "Benzene")), "and not when the server is not known");
  ok(/empty of it/.test(replaceNotice(known, "Benzene", "2000")), "another server keeps the warning");
}

// An archive read that ends short of the channel's last message is a gap,
// never a seamless join to today (walkthrough 071).
{
  const chan = { lastNano: 1647000000000000000 };
  ok(archiveEndsEarly([{ nano: 1621300000000000000 }], chan), "May 2021 against March 2022 is a gap");
  ok(!archiveEndsEarly([{ nano: 1647000000000000000 - 300 }], chan), "JSON rounding is not a gap");
  ok(!archiveEndsEarly([], chan), "nothing read is not a gap");
  ok(!archiveEndsEarly([{ nano: 1 }], {}), "an index without a last time is not a gap");
}

console.log(fails ? `chronicle.js: ${fails} FAILED` : "chronicle.js: all tests passed");
process.exit(fails ? 1 : 0);

