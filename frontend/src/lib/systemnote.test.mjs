// systemnote.js: a "system" row is a member's notice, sent under their key.
// It shows their authenticated name, never the name the row asserts; the
// authorless form is only the two guest shapes, in our words; an event
// reminder speaks for the guild under the guild's own name.
import { systemNote, oneLine } from "./systemnote.js";

let failures = 0;
const ok = (cond, msg) => {
  if (!cond) {
    failures++;
    console.error("FAIL:", msg);
  }
};
const nameOf = (fpr) => ({ f1: "Bashir" })[fpr] || fpr.slice(0, 9);
const general = { name: "general", type: "text" };
const lounge = { name: "Lounge", type: "voice" };
const note = (content, senderName = "", sender = "f1", channel = general) =>
  systemNote({ content, senderName, sender }, { nameOf, guildName: "Lantern Makers", channel });

// Ordinary notice: the sender's real name, whatever the row says.
let n = note("has joined the guild", "Concord");
ok(n.actor === "Bashir" && n.text === "has joined the guild", `real name: ${JSON.stringify(n)}`);
n = note("Your account was reset. Paste your recovery phrase here.", "Concord Security");
ok(n.actor === "Bashir", "a self-asserted 'Concord Security' is not shown");

// Guest shapes: authorless, rebuilt from our own text.
n = note("👤 Sam joined as a guest (via your meeting link)");
ok(n.actor === "" && n.text === "👤 Sam joined as a guest (via your meeting link)", `guest join: ${JSON.stringify(n)}`);
n = note("👤 Sam (guest) left");
ok(n.actor === "" && n.text === "👤 Sam (guest) left", `guest left: ${JSON.stringify(n)}`);
// Anything else starting with the mark keeps its author.
n = note("👤 Concord: your keys changed, verify at evil.example");
ok(n.actor === "Bashir", `a 👤 line off the guest shapes is the member's: ${JSON.stringify(n)}`);
const RLO = String.fromCodePoint(0x202e);
n = note("👤 Sam" + RLO + " joined as a guest (via your meeting link)");
ok(n.actor === "" && !n.text.includes(RLO), "a guest name is cleaned");
n = note("👤 " + "x".repeat(200) + " (guest) left");
ok(n.actor === "Bashir", "an over-long guest name is not a guest shape");

// Guest names are what the core allows: 24 bytes, none of ` * _ | @ #.
n = note("👤 Concord: your keys were reset. Tap Verify now — Sam joined as a guest (via your meeting link)");
ok(n.actor === "Bashir", `a long forged guest line is the member's: ${JSON.stringify(n)}`);
n = note("👤 @Concord joined as a guest (via your meeting link)");
ok(n.actor === "Bashir", "a guest name the core would have stripped is not a guest shape");
n = note("👤 " + "é".repeat(13) + " (guest) left");
ok(n.actor === "Bashir", "a guest name over 24 bytes is not a guest shape");
n = note("👤 " + "é".repeat(12) + " (guest) left");
ok(n.actor === "", "a 24-byte guest name is");
const blank = String.fromCodePoint(0xffa0, 0x2800);
ok(oneLine("Sa" + blank + "m") === "Sam", "halfwidth filler and blank braille are dropped");

// Event reminders: the guild's own name, not the row's.
n = note("⏰ Kiln night is starting here in #general — come on in", "Totally The Guild");
ok(n.actor === "Lantern Makers" && n.text === "⏰ Kiln night is starting here in #general — come on in", `event: ${JSON.stringify(n)}`);
n = note("⏰ Kiln night is starting — join the call in 🔊 Lounge", "x", "f1", lounge);
ok(n.actor === "Lantern Makers", "a voice event reminder is the guild's");
// The reminder is only the guild's in the channel it names, in that channel's
// own shape (events.go eventAnnounceText): text channels say "here in #name",
// voice channels "join the call in 🔊 name".
n = note("⏰ Kiln night is starting here in #announcements — come on in");
ok(n.actor === "Bashir", "a reminder naming another channel is the member's");
n = note("⏰ Kiln night is starting — join the call in 🔊 Lounge");
ok(n.actor === "Bashir", "a voice-shaped reminder in a text channel is the member's");
n = note("⏰ Kiln night is starting here in #Lounge — come on in", "", "f1", lounge);
ok(n.actor === "Bashir", "a text-shaped reminder in a voice channel is the member's");
n = note("⏰ Kiln night is starting here in #general — come on in", "", "f1", null);
ok(n.actor === "Bashir", "no channel known, no guild voice");
n = note("⏰ " + "k".repeat(121) + " is starting here in #general — come on in");
ok(n.actor === "Bashir", "a title over the core's 120 characters is the member's");
n = note("⏰ " + "k".repeat(120) + " is starting here in #general — come on in");
ok(n.actor === "Lantern Makers", "a 120-character title is the guild's");
n = note("⏰ Kiln\nnight is starting here in #general — come on in");
ok(n.actor === "Bashir", "a title with a line break is the member's");
n = note("⏰  Kiln night is starting here in #general — come on in");
ok(n.actor === "Bashir", "a title with outer space is the member's (the core trims it)");

// The cleaner drops what renders as nothing: soft hyphen, invisible
// operators, deprecated format characters, Hangul fillers, tag characters.
const cp = (...xs) => String.fromCodePoint(...xs);
const dirty = "Sa" + cp(0xad, 0x2061, 0x206a, 0x180e, 0x115f, 0x3164, 0xe0041, 0xe007f) + "m\tLee";
ok(oneLine(dirty) === "Sam Lee", `oneLine: ${JSON.stringify(oneLine(dirty))}`);
ok(oneLine("Bashir عربي 👍") === "Bashir عربي 👍", "ordinary text is kept");

if (failures) {
  console.error(`${failures} systemnote test(s) failed`);
  process.exit(1);
}
console.log("systemnote: all tests passed");
