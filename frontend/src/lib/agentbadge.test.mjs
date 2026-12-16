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
  agentOnline,
  agentsLine,
  agentAnswerCount,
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

// The overview's Agents row: who is paired and who is up, in one line.
check("no agents, no line", agentsLine([]) === "" && agentsLine(null) === "");
check("one up", agentsLine([{ name: "Scout", online: true }]) === "Scout · online");
check("one down", agentsLine([{ name: "Scout" }]) === "Scout · offline");
check("two, one up", agentsLine([{ name: "Scout", online: true }, { name: "Ledger" }]) === "Scout, Ledger · 1 online");
check("two, both up", agentsLine([{ name: "Scout", online: true }, { name: "Ledger", online: true }]) === "Scout, Ledger · all online");
check("four, none up", agentsLine([{ name: "A" }, { name: "B" }, { name: "C" }, { name: "" }]) === "A, B +2 · none online");
check("an unnamed agent is said so", agentsLine([{ name: "", online: true }]) === "Unnamed · online");
check("adopt is appended last", pairCommand("local", "tiny", true) === "concord agent pair --runtime local --model tiny --adopt");
check("adopt on the default runtime", pairCommand("claude", "", true) === "concord agent pair --adopt");
check("adopt only when asked", pairCommand("claude", "", "yes") === "concord agent pair");
check("every mode says what it is", AGENT_MODES.every((m) => m.sub && m.sub.length < 60));
{
  const gs = [
    { id: "dm", channels: [{ id: "d", type: "text" }] },
    { id: "g1", channels: [{ id: "a", type: "text" }, { id: "b", type: "text" }, { id: "v", type: "voice" }] },
    { id: "g2", channels: [{ id: "c", type: "text" }] },
  ];
  const ag = { dm: "dm", guilds: ["g1"], channels: { b: "off" }, default: "anyone" };
  check("counts text channels it answers in, where it is a member", agentAnswerCount(ag, gs) === 1);
  check("none where it is nowhere", agentAnswerCount({ dm: "dm", guilds: [] }, gs) === 0);
}
// Presence rides the pairing chat.
const chats = [{ id: "dm1", dmPeerOnline: true }, { id: "dm2", dmPeerOnline: false }];
check("up through its pairing chat", agentOnline({ dm: "dm1" }, chats) === true);
check("down through its pairing chat", agentOnline({ dm: "dm2" }, chats) === false);
check("no pairing chat known is down", agentOnline({ dm: "gone" }, chats) === false && agentOnline(null, null) === false);

console.log(failures === 0 ? "agentbadge.test.mjs: OK" : `agentbadge.test.mjs: ${failures} failure(s)`);
process.exit(failures ? 1 : 0);
