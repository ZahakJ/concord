// Send effects play once, at the moment: only a message the live stream armed
// plays, it plays once, and an arm not taken promptly lapses (the reader was
// up in history, and scrolling down later must not replay it). `npm test`.
import { armFx, takeFx, encodeFx, FX_EFFECTS } from "./fxtoken.js";
import { MAX_PARTICLES } from "./burst.js";

let failures = 0;
const ok = (cond, msg) => {
  if (!cond) {
    console.error("  FAIL " + msg);
    failures++;
  }
};

const hearts = `❤️ ${encodeFx("hearts")}`;

ok(!takeFx("m0"), "a message nobody armed (history, a reload) does not play");

armFx("m1", hearts);
ok(takeFx("m1"), "an armed message plays");
ok(!takeFx("m1"), "and only once");
armFx("m1", hearts);
ok(!takeFx("m1"), "a message that played is not armed again (a replayed live event)");

armFx("m2", "just words");
ok(!takeFx("m2"), "a message without an effect is never armed");
armFx("m3", `🎆 [fx](concord://fx/v1/nope)`);
ok(!takeFx("m3"), "an unknown effect is never armed");

const realNow = Date.now;
try {
  armFx("m4", hearts);
  const t = realNow();
  Date.now = () => t + 60_000;
  ok(!takeFx("m4"), "an arm not taken within seconds lapses (scroll-down later plays nothing)");
} finally {
  Date.now = realNow;
}

ok(["confetti", "fireworks", "hearts"].every((n) => typeof FX_EFFECTS[n]?.play === "function"), "every effect has a player");
ok(MAX_PARTICLES > 0 && MAX_PARTICLES <= 120, "particles per effect are capped");

if (failures) {
  console.error(`fxtoken: ${failures} failure(s)`);
  process.exit(1);
}
console.log("fxtoken: ok");
