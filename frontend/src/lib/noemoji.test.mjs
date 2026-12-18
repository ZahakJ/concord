// noemoji.test.mjs — Concord's own interface speaks in its icon set and in
// words, never in emoji or Unicode pictographs.
//
// Run: node src/lib/noemoji.test.mjs
//
// An emoji renders differently on every platform, sits off the type's baseline,
// and reads as decoration rather than as part of the app; a ↪ or a ✓ in a
// button is the same problem in a smaller font. Buttons, labels, toasts, empty
// states, menus and previews use Icon.svelte or plain words instead.
//
// What legitimately shows emoji is listed below, file by file, with the
// reason. Comments are not scanned. A new hit fails with its file and line:
// either draw it with Icon.svelte, say it in words, or — when the emoji is
// the user's own content or a picker of it — add it here with the reason.
import assert from "node:assert/strict";
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

const SRC = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");

// Emoji, and the pictograph and arrow blocks that stand in for icons.
const PICTO = /[\p{Extended_Pictographic}←-⇿⌀-⏿■-◿☀-➿⬀-⯿]/gu;

// file (relative to src/) → { chars: "*" or a string of the allowed chars, why }
const ALLOW = {
  "lib/emoji.js": { chars: "*", why: "the emoji data set itself" },
  "lib/emojitable.js": { chars: "*", why: "the emoji data set itself" },
  "lib/emojifull.svelte.js": { chars: "*", why: "the emoji data set itself" },
  "EmojiPicker.svelte": { chars: "*", why: "the emoji picker" },
  "lib/polls.js": { chars: "*", why: "poll options are voted with reactions" },
  "Message.svelte": { chars: "👍❤😂😮😢🔥", why: "the quick-reaction emoji (DEFAULT_QUICK, SHEET_QUICK)" },
  "StatusPopover.svelte": { chars: "*", why: "status emoji the member picks for their own status" },
  "modals/ModalProfile.svelte": { chars: "*", why: "avatar emoji the member picks for their own face" },
  "modals/ModalForumSettings.svelte": { chars: "🙂", why: "placeholder of a field that takes an emoji" },
  "modals/ModalStats.svelte": { chars: "🏆⭐💯❤👏", why: "names the reactions that count as props" },
  "modals/NotifySample.svelte": { chars: "🍜", why: "a sample message body: user content" },
  "lib/sfxrecipe.js": { chars: "*", why: "the soundboard's emoji, picked by the member for their sound" },
  "lib/sounds.js": { chars: "*", why: "soundboard emoji: user content" },
  "GameShelf.svelte": { chars: "🎮", why: "matches the status emoji a member set" },
  "MemberPanel.svelte": { chars: "🎮", why: "matches the status emoji a member set" },
  "ProfilePopover.svelte": { chars: "🎮", why: "matches the status emoji a member set" },
  "lib/systemnote.js": { chars: "*", why: "parses notes the core writes into messages (wire text)" },
  "lib/banners.js": { chars: "*", why: "particles of a banner's animated art, not chrome" },
  "lib/guildbanners.js": { chars: "*", why: "particles of a banner's animated art, not chrome" },
  "lib/burst.js": { chars: "*", why: "celebration particles, not chrome" },
  "lib/fxtoken.js": { chars: "*", why: "send-effect particles, not chrome" },
  "EventCard.svelte": { chars: "●✦", why: "celebration particles, not chrome" },
  "PollView.svelte": { chars: "🏆✓", why: "celebration particles, not chrome" },
  "Composer.svelte": { chars: "⌘□", why: "⌘ is the Mac key's own name; □ is inside a kaomoji the member sends" },
  "App.svelte": { chars: "⌘", why: "the Mac key's own name" },
  "ChatHeader.svelte": { chars: "⌘", why: "the Mac key's own name" },
  "FormatBar.svelte": { chars: "⌘", why: "the Mac key's own name" },
  "BannerStudio.svelte": { chars: "⌘", why: "the Mac key's own name" },
  "modals/RichEditor.svelte": { chars: "⌘", why: "the Mac key's own name" },
  "modals/ModalCompose.svelte": { chars: "⌘", why: "the Mac key's own name" },
  "modals/ModalNewPost.svelte": { chars: "⌘", why: "the Mac key's own name" },
  "lib/shortcuts.js": { chars: "⌘", why: "the Mac key's own name" },
  "modals/ModalInbox.svelte": { chars: "📅", why: "reads inbox entries older builds stored with it" },
};

// Comments are prose for the next reader, not interface.
function stripComments(text, file) {
  let s = text.replace(/\/\*[\s\S]*?\*\//g, (m) => m.replace(/[^\n]/g, " "));
  if (file.endsWith(".svelte")) s = s.replace(/<!--[\s\S]*?-->/g, (m) => m.replace(/[^\n]/g, " "));
  // A line comment: `//` at the start of a line or after whitespace, which a
  // URL's `://` never is.
  return s.replace(/(^|\s)\/\/.*$/gm, "$1");
}

function walk(dir, out = []) {
  for (const f of fs.readdirSync(dir, { withFileTypes: true })) {
    const p = path.join(dir, f.name);
    if (f.isDirectory()) {
      if (f.name === "releases" || f.name === "node_modules") continue;
      walk(p, out);
    } else if (/\.(svelte|js)$/.test(f.name) && !/\.test\./.test(f.name)) out.push(p);
  }
  return out;
}

const bad = [];
for (const p of walk(SRC)) {
  const rel = path.relative(SRC, p).split(path.sep).join("/");
  const allow = ALLOW[rel];
  if (allow?.chars === "*") continue;
  const lines = stripComments(fs.readFileSync(p, "utf8"), rel).split("\n");
  lines.forEach((line, i) => {
    for (const [ch] of line.matchAll(PICTO)) {
      if (allow && allow.chars.includes(ch)) continue;
      bad.push(`${rel}:${i + 1}: ${JSON.stringify(ch)} in ${line.trim().slice(0, 100)}`);
    }
  });
}

// The rule bites: a stray glyph in a button is caught.
{
  const probe = stripComments('<button>Copied ✓</button> // ok ✓', "x.svelte");
  assert.equal([...probe.matchAll(PICTO)].length, 1, "a glyph in markup is found and one in a comment is not");
}

assert.equal(bad.length, 0, `emoji or pictographs in interface strings (use Icon.svelte or words):\n${bad.join("\n")}`);
console.log(`noemoji: ok (${Object.keys(ALLOW).length} allowlisted files)`);
