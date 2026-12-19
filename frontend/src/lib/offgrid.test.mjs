import { statusLine, strandedLine, usable } from "./offgrid.js";

let failures = 0;
const eq = (name, got, want) => {
  if (got !== want) {
    console.error(`  FAIL ${name}: got ${JSON.stringify(got)}, want ${JSON.stringify(want)}`);
    failures++;
  }
};

const file = { caps: { range: "wherever you carry it" }, status: { state: "available" } };
eq("available usable", usable(file), true);
eq("reach shown", statusLine(file), "Reach: wherever you carry it");
eq("queue shown", statusLine({ ...file, enabled: true, queued: 3 }), "3 waiting to be carried");
eq("error first", statusLine({ ...file, error: "disk full" }), "Problem: disk full");
eq("missing hardware not usable", usable({ status: { state: "no-hardware" } }), false);
eq("enabled stays switchable off", usable({ enabled: true, status: { state: "no-hardware" } }), true);
eq("one behind", strandedLine({ behind: 1 }).startsWith("A member is a commit behind"), true);
eq("two behind", strandedLine({ behind: 2 }).startsWith("A member is 2 commits behind"), true);

if (failures) process.exit(1);
console.log("offgrid: ok");
