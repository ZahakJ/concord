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

export const AGENT_MODES = [
  { value: "off", label: "Off" },
  { value: "owner", label: "Answers me" },
  { value: "anyone", label: "Answers anyone" },
  { value: "all", label: "Answers everything" },
];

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
export function pairCommand(runtime, model) {
  let cmd = "concord agent pair";
  if (runtime !== "claude" && AGENT_RUNTIMES.some((r) => r.value === runtime)) cmd += ` --runtime ${runtime}`;
  if (validModel(model)) cmd += ` --model ${String(model).trim()}`;
  return cmd;
}
