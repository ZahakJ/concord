// The bot owner label and the pairing command (`npm test` runs it). The command is
// pasted into a shell, so the model text must never carry anything but a name.
import {
  botOwnerLabel,
  pairCommand,
  pairReady,
  runtimePrivacyNote,
  agentChannelMode,
  AGENT_RUNTIMES,
  AGENT_MODES,
} from "./agentbadge.js";

let failures = 0;
const check = (name, ok) => {
  if (!ok) {
    console.error("  FAIL " + name);
    failures++;
  }
};

check("no owner for a plain bot", botOwnerLabel("", "") === null && botOwnerLabel(undefined, "Owner") === null);
check("names the owner", botOwnerLabel("ABCDEF0123456789", "Owner")?.name === "Owner");
check("falls back to the short fingerprint", botOwnerLabel("ABCDEF0123456789", "")?.name === "ABCDEF012");
check("title says whose", botOwnerLabel("x", "Owner")?.title.includes("Owner's bot"));
check(
  "title carries the owner's fingerprint, which a copied name cannot",
  botOwnerLabel("ABCDEF0123456789", "Owner")?.title.includes("ABCDEF0123456789"),
);

check("claude says where the words go", runtimePrivacyNote("claude").includes("Anthropic") && runtimePrivacyNote("claude").includes("other members"));
check("local says they stay", runtimePrivacyNote("local").includes("local"));
check("every runtime offered has a note", AGENT_RUNTIMES.every((r) => runtimePrivacyNote(r.value) !== ""));
check("claude omits --runtime", pairCommand("claude", "") === "concord agent pair");
check("local", pairCommand("local", "") === "concord agent pair --runtime local");
check("model appended", pairCommand("local", " llama3.2:3b ") === "concord agent pair --runtime local --model llama3.2:3b");
check("model on claude", pairCommand("claude", "opus") === "concord agent pair --model opus");
check("path-like model ok", pairCommand("local", "provider/model-1.5") === "concord agent pair --runtime local --model provider/model-1.5");
check("a runtime with no preset is left off", pairCommand("opencode", "") === "concord agent pair");
check("semicolon refused", pairCommand("claude", "x; rm -rf ~") === "concord agent pair");
check("substitution refused", pairCommand("local", "$(id)") === "concord agent pair --runtime local");
check("too long refused", pairCommand("claude", "a".repeat(81)) === "concord agent pair");

check("a flag is not a model", pairCommand("claude", "--help") === "concord agent pair");
check("an unknown runtime is left off", pairCommand("x; id", "") === "concord agent pair");
check("local is not ready without a model", !pairReady("local", "") && !pairReady("local", "$(id)") && pairReady("local", "tiny"));
check("claude is ready without one", pairReady("claude", ""));

check("two runtimes", AGENT_RUNTIMES.map((r) => r.value).join() === "claude,local");
check("four modes", AGENT_MODES.map((m) => m.value).join() === "off,owner,anyone,all");

// A channel not chosen about is on, unless the pairing predates the default
// and its owner had chosen; a choice always wins; a mode not known is not shown.
const fresh = { default: "anyone", channels: { c1: "off", c2: "owner", c4: "bogus" } };
check("unchosen is on", agentChannelMode(fresh, "c3") === "anyone");
check("off is kept", agentChannelMode(fresh, "c1") === "off");
check("owner is kept", agentChannelMode(fresh, "c2") === "owner");
check("an unknown mode falls back", agentChannelMode(fresh, "c4") === "anyone");
const old = { default: "off", channels: { c1: "anyone" } };
check("an older chosen pairing is off elsewhere", agentChannelMode(old, "c2") === "off");
check("its choice stands", agentChannelMode(old, "c1") === "anyone");
check("a view with no default is on", agentChannelMode({ channels: {} }, "c1") === "anyone");

console.log(failures === 0 ? "agentbadge.test.mjs: OK" : `agentbadge.test.mjs: ${failures} failure(s)`);
process.exit(failures ? 1 : 0);
