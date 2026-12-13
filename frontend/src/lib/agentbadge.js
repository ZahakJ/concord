// What an agent looks like in chat, and the one command that starts it.
//
// An agent is its own account that somebody vouches for. Everywhere it shows,
// the tag names that somebody, so nobody has to wonder whose bot it is and the
// bot can never be taken for the person.

// The tag for a member row, or null when the member is not an agent.
export function agentTag(member) {
  if (!member?.agentOf) return null;
  const owner = member.agentOfName || String(member.agentOf).slice(0, 9);
  return {
    label: `BOT · ${owner}`,
    // Anyone can take the same display name; the fingerprint is the owner's
    // own, and is what to compare.
    title: `An agent of ${owner}'s (fingerprint ${String(member.agentOf)}). It is its own account: ${owner} vouches for it, and it cannot act as them.`,
  };
}

// The runtimes the app offers are the ones `concord agent` starts with their
// tools proven off. Any other agent program runs as a command of the
// operator's own (`-- command`), which the docs describe.
export const AGENT_RUNTIMES = [
  { value: "claude", label: "Claude Code" },
  { value: "local", label: "Local model" },
];

export const AGENT_MODES = [
  { value: "off", label: "Off" },
  { value: "owner", label: "Answers me" },
  { value: "anyone", label: "Answers anyone" },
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
