// Run with: node src/lib/localpeers.test.mjs
import { emptyLine, localPeerRows } from "./localpeers.js";

let fails = 0;
function eq(got, want, what) {
  if (JSON.stringify(got) !== JSON.stringify(want)) {
    fails++;
    console.error("FAIL:", what, "\n  got ", JSON.stringify(got), "\n  want", JSON.stringify(want));
  }
}

// The empty line said "No peers seen yet" while the header said members were
// reachable and the core held connections.
eq(emptyLine({ connected: 0, reachable: 0 }), "No peers seen yet.", "truly nobody");
for (const s of [{ connected: 2 }, { reachable: 1 }, { connected: 1, reachable: 3 }]) {
  eq(emptyLine(s).startsWith("No peers"), false, `connected ${JSON.stringify(s)} never reads as no peers`);
}
eq(emptyLine({ loading: true, connected: 0 }), "Looking…", "while it is read again");

// One row per device; this account left out.
const rows = localPeerRows(
  [
    { fingerprint: "me", peerId: "p0" },
    { fingerprint: "a", peerId: "p1", devices: ["p1", "p2"] },
    { fingerprint: "b", peerId: "p3" },
  ],
  "me",
);
eq(rows.map((r) => r.peerId), ["p1", "p2", "p3"], "devices spread out, self out");

if (fails) {
  console.error(`${fails} failed`);
  process.exit(1);
}
console.log("localpeers: ok");
