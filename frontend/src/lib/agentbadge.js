// Whose bot a bot is, and the one command that starts an agent.
//
// A bot's owner shows only where the guild's owner marked it as their own bot
// (bot_mark; the mark can name its signer and nobody else). The pill is the
// one bot badge (BotBadge.svelte), with the name added.

// The owner part of the badge, or null for a plain bot.
export function botOwnerLabel(owner, ownerName) {
  if (!owner) return null;
  const name = ownerName || String(owner).slice(0, 9);
  return {
    name,
    // Anyone can take the same display name; the fingerprint is the owner's
    // own, and is what to compare.
    title: `${name}'s bot: the guild's owner marked it as their own (fingerprint ${String(owner)}). It is its own account and cannot act as them.`,
  };
}

// The runtimes the app offers are the ones `concord agent` starts with their
// tools proven off. Any other agent program runs as a command of the
// operator's own (`-- command`), which the docs describe.
export const AGENT_RUNTIMES = [
  { value: "claude", label: "Claude Code" },
  { value: "local", label: "Local model" },
];

// Where what the agent is asked goes. With "Answers anyone", that is every
// member's @mention, not only the owner's, so the dialog says it up front.
export function runtimePrivacyNote(runtime) {
  if (runtime === "claude")
    return "Claude Code sends what the agent is asked to Anthropic. Where it answers anyone, that includes other members' messages.";
  if (runtime === "local") return "A local model keeps what the agent is asked on the machine it runs on.";
  return "";
}

// How an agent answers in one channel: what its owner chose there, else its
// default. An agent answers @mentions like any member unless turned off; only
// a pairing from before that default, whose owner had chosen channels, has
// "off" as its default.
export function agentChannelMode(agent, channelId) {
  const chosen = agent?.channels?.[channelId];
  if (AGENT_MODES.some((m) => m.value === chosen)) return chosen;
  return agent?.default === "off" ? "off" : "anyone";
}

// `sub` is the mode in one line: the Agents page prints all four as its
// glossary, and the per-channel picker shows them under each choice.
export const AGENT_MODES = [
  { value: "off", label: "Off", sub: "Says nothing there." },
  { value: "owner", label: "Answers me", sub: "Only your own @mentions and replies." },
  { value: "anyone", label: "Answers anyone", sub: "Any member who @mentions it or replies to it." },
  { value: "all", label: "Answers everything", sub: "Every message there, unprompted." },
];
// What a channel is until its owner chooses.
export const AGENT_DEFAULT_MODE = "anyone";

// The model name is typed by a person and ends up in a command they paste into
// a shell, so only a plain model-name alphabet is let through. Anything else is
// left off rather than quoted: a wrong command is obvious, a clever one is not.
const MODEL_OK = /^[A-Za-z0-9][A-Za-z0-9._:/-]{0,79}$/;

export function validModel(model) {
  return MODEL_OK.test(String(model ?? "").trim());
}

// A local model has no default, so its command is not ready without one.
export function pairReady(runtime, model) {
  return runtime !== "local" || validModel(model);
}

// The code is not part of it: `concord agent pair` asks for the code and
// reads it from standard input, so it never sits in a shell's history or in
// the process list.
//
// `adopt` is for a bot that already runs as `concord --bot`: it becomes the
// agent and keeps its account (docs/BOTS.md, "Adopting a bot you already run").
export function pairCommand(runtime, model, adopt = false) {
  let cmd = "concord agent pair";
  if (runtime !== "claude" && AGENT_RUNTIMES.some((r) => r.value === runtime)) cmd += ` --runtime ${runtime}`;
  if (validModel(model)) cmd += ` --model ${String(model).trim()}`;
  if (adopt === true) cmd += " --adopt";
  return cmd;
}

// How many text channels an agent answers in, across the guilds it is in:
// the row's "answers in 3 channels".
export function agentAnswerCount(agent, guilds) {
  let n = 0;
  for (const g of guilds || []) {
    if (g.id === agent?.dm || !(agent?.guilds || []).includes(g.id)) continue;
    for (const c of g.channels || []) if (c.type === "text" && agentChannelMode(agent, c.id) !== "off") n++;
  }
  return n;
}

// Whether an agent is up. Its presence rides the pairing chat it shares with
// its owner, which is a DM like any other in the guild list.
export function agentOnline(agent, guilds) {
  const dm = (guilds || []).find((g) => g.id === agent?.dm);
  return !!dm?.dmPeerOnline;
}

// The one line that says who is paired and who is up: "Scout · online",
// "Scout, Ledger · 1 online", "Scout, Ledger +2 · none online".
export function agentsLine(agents) {
  const list = agents || [];
  if (!list.length) return "";
  const names = list.slice(0, 2).map((a) => a.name || "Unnamed").join(", ");
  const more = list.length > 2 ? ` +${list.length - 2}` : "";
  const up = list.filter((a) => a.online).length;
  let state;
  if (list.length === 1) state = up ? "online" : "offline";
  else if (up === list.length) state = "all online";
  else state = up ? `${up} online` : "none online";
  return `${names}${more} · ${state}`;
}
