// A reaction pill's name and its who-reacted sentence: curated shortcode
// first, Unicode's name once the full table is in, guild emoji by their own
// name, and the "You, Brahma and 2 others" wording.
import { EMOJI_TABLE } from "./emojitable.js";
import { installFullEmoji, emojiLabel } from "./emoji.js";
import { reactionName, labelAddsToCode, othersText, reactorOrder, reactorNames, summarise, reactionAria, withTally } from "./reactors.js";

let failures = 0;
const eq = (got, want, msg) => {
  if (JSON.stringify(got) !== JSON.stringify(want)) {
    console.error(`  FAIL ${msg}: got ${JSON.stringify(got)}, want ${JSON.stringify(want)}`);
    failures++;
  }
};

// Before the full table lands: the curated shortcode, read aloud.
eq(reactionName("👍"), { code: "thumbsup", label: "thumbsup", custom: false }, "👍 before install");
eq(reactionName("🔥"), { code: "fire", label: "fire", custom: false }, "🔥 before install");
eq(emojiLabel("😄"), "smile", "curated label before install");

installFullEmoji(EMOJI_TABLE);

// After: Unicode's name, the curated code kept.
eq(reactionName("👍"), { code: "thumbsup", label: "thumbs up", custom: false }, "👍");
eq(reactionName("😂").label, "face with tears of joy", "😂 label");
eq(reactionName("😂").code, "joy", "😂 keeps its curated code");
eq(reactionName("❤️").label, "red heart", "❤️ with VS16");
eq(reactionName("❤").label, "red heart", "❤ without VS16");
eq(reactionName("👍🏾").label, "thumbs up", "a toned thumbs up is a thumbs up");
eq(reactionName("👍🏾").code, "thumbsup", "toned code");
eq(reactionName("🇯🇵").label, "flag: Japan", "flags keep Unicode's casing");
// A char nothing names is "emoji", never blank — the aria-label must say something.
eq(reactionName("x"), { code: "", label: "emoji", custom: false }, "unknown char");
eq(reactionName(""), { code: "", label: "emoji", custom: false }, "empty");
eq(reactionName(undefined).label, "emoji", "undefined");

// Guild emoji: by their own name, whether or not the guild still has them.
eq(reactionName(":party_parrot:"), { code: "party_parrot", label: "party parrot", custom: true }, "custom");
eq(reactionName(":A:").custom, false, "not a custom key: uppercase, one char");
eq(reactionName(":x:").custom, false, "too short to be a guild emoji");

// The label is shown under the code only when it says something new.
eq(labelAddsToCode(reactionName("🔥")), false, ":fire: / fire");
eq(labelAddsToCode(reactionName("👍")), false, ":thumbsup: / thumbs up is the same words");
eq(labelAddsToCode(reactionName("😂")), true, ":joy: / face with tears of joy");
eq(labelAddsToCode({ code: "sweat_smile", label: "sweat smile" }), false, "underscores vs spaces");

// Names: the viewer first, as You; unknown fingerprints shortened.
const book = { aa: "Avicenna", bb: "Brahma", cc: "Ilyas", dd: "Sina" };
const nameOf = (f) => book[f] || "";
eq(reactorNames(["bb", "aa", "cc"], "aa", nameOf), ["You", "Brahma", "Ilyas"], "you first");
eq(reactorNames(["dd", "cc", "bb"], "aa", nameOf), ["Brahma", "Ilyas", "Sina"], "not you; by name, not stored order");
eq(reactorOrder(["dd", "aa", "bb"], "aa", nameOf), ["aa", "bb", "dd"], "fingerprints in the same order");
eq(reactorNames(["0123456789abcdef"], "aa", nameOf), ["012345678"], "unknown fingerprint");
eq(reactorNames(null, "aa", nameOf), [], "no list");

// The sentence.
eq(summarise([]).text, "", "nobody");
eq(summarise(["Avicenna"]).text, "Avicenna", "one");
eq(summarise(["Avicenna", "Brahma"]).text, "Avicenna and Brahma", "two");
eq(summarise(["Avicenna", "Brahma", "Ilyas"]).text, "Avicenna, Brahma and Ilyas", "three in full");
eq(summarise(["Avicenna", "Brahma", "Ilyas", "Sina"]), {
  shown: ["Avicenna", "Brahma"],
  rest: 2,
  text: "Avicenna, Brahma and 2 others",
}, "four");
eq(summarise(["a", "b", "c", "d", "e", "f"]).text, "a, b and 4 others", "six");
eq(summarise(["a", "b", "c"], 1).text, "a and 2 others", "keep one");
eq(othersText(1), "1 other", "singular");
eq(othersText(3), "3 others", "plural");

// The accessible name.
eq(reactionAria("thumbs up", ["You", "Brahma", "Ilyas", "Sina"]), "thumbs up, reacted by You, Brahma and 2 others", "aria");
eq(reactionAria("fire", []), "fire", "aria with nobody");
eq(reactionAria("fire", ["Malik", "Sara"], 4), "fire, 4 on Discord, and Malik and Sara here", "aria with Discord's count");
eq(reactionAria("fire", [], 4), "fire, 4 on Discord", "aria with Discord's count alone");

// A mirrored row: Discord's counts beside members' reactions, one pill per
// emoji; emoji only Discord has after, most counted first.
eq(withTally({ "👍": ["a"] }, null), [["👍", ["a"], 0]], "no tally");
eq(
  withTally({ "👍": ["a"], "🔥": ["b"] }, { "🔥": 2, ":benzene:": 1, "😂": 5, "x": 0 }),
  [["👍", ["a"], 0], ["🔥", ["b"], 2], ["😂", [], 5], [":benzene:", [], 1]],
  "tally merged",
);
eq(withTally(null, { "👍": 3 }), [["👍", [], 3]], "Discord's only");

if (failures) {
  console.error(`reactors: ${failures} failure(s)`);
  process.exit(1);
}
console.log("reactors: ok");
