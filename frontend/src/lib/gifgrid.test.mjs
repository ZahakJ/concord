// What the GIF dialog and the phone's GIF tab share (lib/gifgrid.js).
import { ratio, balance, matchPack, explain, gifFileName, DEAD_END } from "./gifgrid.js";

let failures = 0;
const eq = (got, want, msg) => {
  if (JSON.stringify(got) !== JSON.stringify(want)) {
    console.error(`FAIL: ${msg}: got ${JSON.stringify(got)}, want ${JSON.stringify(want)}`);
    failures++;
  }
};

eq(ratio({ w: 400, h: 300 }), 400 / 300, "aspect");
eq(ratio({ w: 0, h: 0 }), 4 / 3, "unknown is 4:3");
eq(ratio({ w: 1000, h: 10 }), 2.2, "clamped wide");
eq(ratio({ w: 10, h: 1000 }), 0.55, "clamped tall");

const tall = { w: 100, h: 180 }, wide = { w: 200, h: 100 };
const cols = balance([tall, wide, wide, wide], 2);
eq(cols[0].length + cols[1].length, 4, "every tile placed");
eq(cols[0][0], tall, "first tile in the first column");
eq(cols[1].length, 3, "the short column takes the next ones");
// A longer list keeps the shorter one's placement.
const a = balance([tall, wide, wide], 2), b = balance([tall, wide, wide, tall], 2);
eq([a[0].length, a[1].length], [b[0].length, b[1].length - 1], "paging only adds");

const pack = [{ name: "party parrot", tags: ["bird"] }, { name: "cat", tags: ["happy", "dance"] }];
eq(matchPack(pack, "").length, 2, "no query");
eq(matchPack(pack, "Bird").map((x) => x.name), ["party parrot"], "tags match, any case");
eq(matchPack(pack, "cat dance").map((x) => x.name), ["cat"], "every term");
eq(matchPack(pack, "dog").length, 0, "no match");

eq(explain(null), "", "no status");
eq(explain({ status: "upstream" }, "Giphy").includes("Giphy"), true, "names the node's source");
eq(explain({ status: "unavailable", detail: "no key" }), "Your rendezvous is reachable but can't search: no key.", "the node's detail");
eq(DEAD_END.has("off") && DEAD_END.has("no_rendezvous") && !DEAD_END.has("rate_limited"), true, "dead ends");

eq(gifFileName({ name: "party parrot" }), "party-parrot.gif", "name");
eq(gifFileName({ title: "../../etc" }), "etc.gif", "nothing path-like");
eq(gifFileName({}), "gif.gif", "fallback");

if (failures) {
  console.error(`gifgrid: ${failures} failure(s)`);
  process.exit(1);
}
console.log("gifgrid: ok");
