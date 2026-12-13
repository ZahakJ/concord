import { isVoiceClip } from "./voicemsg.js";
import { fmtTime, nextSpeed, SPEEDS, speedLabel, keyAction, bufferedEnd, seekFraction, clamp01 } from "./mediaplayer.js";

let failures = 0;
const eq = (got, want, msg) => {
  if (got !== want) {
    console.error(`FAIL: ${msg}\n   got:  ${got}\n   want: ${want}`);
    failures++;
  }
};

eq(fmtTime(0), "0:00", "zero");
eq(fmtTime(7.9), "0:07", "seconds are floored");
eq(fmtTime(65), "1:05", "minutes");
eq(fmtTime(3723), "1:02:03", "hours");
eq(fmtTime(Infinity), "0:00", "a recorder's Infinity");
eq(fmtTime(NaN), "0:00", "NaN");
eq(fmtTime(-3), "0:00", "negative");

let r = 1;
const seen = [];
for (let i = 0; i < SPEEDS.length; i++) seen.push((r = nextSpeed(r)));
eq(seen.at(-1), 1, "the ladder comes back round to 1");
eq(new Set(seen).size, SPEEDS.length, "every speed once");
eq(nextSpeed(3), SPEEDS[0], "an odd speed restarts the ladder");
eq(speedLabel(1.25), "1.25×", "label");

const k = (key, mods = {}) => keyAction({ key, ...mods });
eq(k(" "), "toggle", "space plays");
eq(k("k"), "toggle", "k plays");
eq(k("ArrowLeft"), "back", "left seeks back");
eq(k("ArrowRight"), "forward", "right seeks on");
eq(k("ArrowUp"), "louder", "up");
eq(k("ArrowDown"), "quieter", "down");
eq(k("m"), "mute", "m");
eq(k("F"), "fullscreen", "f");
eq(k("Tab"), "", "Tab is left alone");
eq(k("f", { ctrlKey: true }), "", "a modifier belongs to the app");
eq(k("k", { metaKey: true }), "", "Cmd-K is the switcher, not play");

const ranges = (...p) => ({ length: p.length, start: (i) => p[i][0], end: (i) => p[i][1] });
eq(bufferedEnd(ranges([0, 4], [10, 20]), 2), 4, "the range holding t");
eq(bufferedEnd(ranges([0, 4], [10, 20]), 12), 20, "a later range when t is in it");
eq(bufferedEnd(ranges([0, 4], [10, 20]), 6), 6, "no island beyond");
eq(bufferedEnd(null, 3), 3, "no ranges");

eq(seekFraction(150, 100, 200), 0.25, "a quarter in");
eq(seekFraction(50, 100, 200), 0, "before the start");
eq(seekFraction(400, 100, 200), 1, "past the end");
eq(seekFraction(150, 100, 0), 0, "no width");
eq(clamp01(NaN), 0, "NaN clamps to 0");

// Which audio gets the voice-message player and which the file player.
eq(isVoiceClip({ mime: "audio/webm", name: "Voice message [4s AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA].webm" }), true, "a recorded clip");
eq(isVoiceClip({ mime: "audio/ogg", name: "Voice message.ogg" }), true, "a recorded clip with no envelope");
eq(isVoiceClip({ mime: "audio/mpeg", name: "song.mp3" }), false, "a song is a file");
eq(isVoiceClip({ mime: "audio/mp4", name: "Voice message from Tuesday.m4a" }), false, "a file merely named so");
eq(isVoiceClip({ mime: "video/webm", name: "Voice message.webm" }), false, "not audio");

if (failures) {
  console.error(`mediaplayer.test.mjs: ${failures} failure(s)`);
  process.exit(1);
}
console.log("mediaplayer.test.mjs: ok");
