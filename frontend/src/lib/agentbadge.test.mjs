// The agent tag and the pairing command (`npm test` runs it). The command is
// pasted into a shell, so the model text must never carry anything but a name.
import { agentTag, pairCommand, pairReady, AGENT_RUNTIMES, AGENT_MODES } from "./agentbadge.js";

let failures = 0;
const check = (name, ok) => {
  if (!ok) {
    console.error("  FAIL " + name);
    failures++;
  }
};

check("no tag for a normal member", agentTag({ fingerprint: "AB12" }) === null);
check("no tag for nothing", agentTag(null) === null);
check("no tag for an empty owner", agentTag({ agentOf: "" }) === null);
check("label names the owner", agentTag({ agentOf: "ABCDEF0123456789", agentOfName: "Owner" })?.label === "BOT · Owner");
check(
  "label falls back to the short fingerprint",
  agentTag({ agentOf: "ABCDEF0123456789", agentOfName: "" })?.label === "BOT · ABCDEF012",
);
check("title says whose", agentTag({ agentOf: "x", agentOfName: "Owner" })?.title.includes("Owner's"));

check("claude omits --runtime", pairCommand("c0de", "claude", "") === "concord agent pair c0de");
check("local", pairCommand("c0de", "local", "") === "concord agent pair c0de --runtime local");
check("model appended", pairCommand("c0de", "local", " llama3.2:3b ") === "concord agent pair c0de --runtime local --model llama3.2:3b");
check("model on claude", pairCommand("c0de", "claude", "opus") === "concord agent pair c0de --model opus");
check("path-like model ok", pairCommand("c0de", "local", "provider/model-1.5") === "concord agent pair c0de --runtime local --model provider/model-1.5");
check("a runtime with no preset is left off", pairCommand("c0de", "opencode", "") === "concord agent pair c0de");
check("semicolon refused", pairCommand("c0de", "claude", "x; rm -rf ~") === "concord agent pair c0de");
check("substitution refused", pairCommand("c0de", "local", "$(id)") === "concord agent pair c0de --runtime local");
check("too long refused", pairCommand("c0de", "claude", "a".repeat(81)) === "concord agent pair c0de");

check("a flag is not a model", pairCommand("c0de", "claude", "--help") === "concord agent pair c0de");
check("an unknown runtime is left off", pairCommand("c0de", "x; id", "") === "concord agent pair c0de");
check("local is not ready without a model", !pairReady("local", "") && !pairReady("local", "$(id)") && pairReady("local", "tiny"));
check("claude is ready without one", pairReady("claude", ""));

check("two runtimes", AGENT_RUNTIMES.map((r) => r.value).join() === "claude,local");
check("three modes", AGENT_MODES.map((m) => m.value).join() === "off,owner,anyone");

console.log(failures === 0 ? "agentbadge.test.mjs: OK" : `agentbadge.test.mjs: ${failures} failure(s)`);
process.exit(failures ? 1 : 0);
