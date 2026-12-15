# Proposal: Add an agent

## What

A way for any Concord user to give an AI agent a seat in their chats, in about
a minute, without writing a bridge.

1. In the app: **Settings → Agents → Add an agent**. The app shows one command.
2. On the machine that will run the agent: `concord agent pair`, then paste
   the code when it asks (it is read from stdin, never from the command line)
   (Claude Code; or `--runtime local --model <name>`, or
   `-- a command of your own`). It creates the agent's own identity, joins a
   pairing DM with the owner, prints its fingerprint and waits.
3. Back in the app: "*Scout* wants to be your agent", with the fingerprint to
   compare against the terminal. **Approve.** From then on the pairing DM
   admits nobody else. Closing the dialog instead drops the pairing: the code
   is dead and the stranger is not left in a chat.
4. Pick channels. Each is **Off** (the default), **Answers me**, or
   **Answers anyone**. The agent answers @mentions there, as threaded replies.
5. In the owner's guilds, the agent's bot badge names its owner for everyone:
   `Bot · <owner's name>`. It is the guild owner's own bot mark, nothing new.
6. **Revoke** is one button, next to the agent, in the same place.

## Why

A bot that answers through an AI agent is already possible with
`concord --bot`, and it works well: its own identity, least privilege, never
speaks as its owner. But standing one up means a custom bridge script, a
passphrase file, channel ids on a command line and a manual invite. This makes
that setup a product: the same shape, with the choices that are easy to get
wrong made once, in the core.

## How

Almost all of it is what Concord already has.

| Need | Reused |
|---|---|
| The agent's identity, its limits | `concord --bot`: its line protocol is the agent's whole reach |
| Pairing | `NewDMInvite`: the pairing code is a one-time DM invite |
| Owner trusts the agent | `VerifyFingerprint`, on Approve |
| Agent trusts the owner | the bot `verify` command, on the code the operator typed |
| "It is a bot" | the bot declaration, and the owner's auto mark at admission |
| "Whose bot" | the same owner-signed `bot_mark`, naming its signer (below) |
| Keeping it out of a channel | channel access, "Keep bots out" (keys, not manners) |
| Rooms with a friend and their agent | group DMs, which need verified members: both are |

What is new:

- **"Mine" on a bot mark.** The tag is main's owner-signed `bot_mark`, per
  guild, and nothing else (review 12-14: one tag path). A mark may carry, in
  its existing `Name` field, the signer's own fingerprint: "this bot is mine".
  The fold takes it only when it equals the signer, only on a mark (not an
  unmark), and drops it with the next plain mark, an unmark, or a change of
  owner. So a guild owner can call a bot theirs and nobody else's, and a bot
  can name no owner at all. The owner's app adds it where it owns the guild:
  at admission (the auto mark), on Approve for guilds the agent is already
  in, and when an owner marks their own agent by hand. On Revoke it re-marks
  the agent plainly. `Name` already exists on `govOp`, so an older build
  relays the op byte for byte and folds it as a plain mark: every build agrees
  on who is a bot.
- **`concord agent`**: pairing, the policy file, and the loop that hands an
  @mention to a runtime and posts the answer. It drives the existing bot
  protocol in-process, so it can do nothing a bot script cannot.
- **Control over the pairing DM.** The app sets policy by sending the agent
  plain lines (`!agent allow <channel> owner`, `!agent join <invite>`,
  `!agent revoke`). They are visible in the DM, which makes it the audit log.
  The agent reads them from the DM's stored history, so a line sent while it
  was off (a revoke above all) still counts. Each is applied once, by message
  id, and marked ✅ or ❌. A line that gives something (`approve`, `allow`,
  `join`) needs the DM to hold only the two of them and must not be older than
  a line already handled. A line that takes something away (`deny`, `revoke`)
  is always obeyed: neither a third account in the DM nor a wrong clock keeps
  an agent answering after its owner said stop.
- **The owner's devices agree through the pairing seals.** Approve seals the
  pairing DM to the agent, and every device of the account holds the seal
  (live frame and own-device hello). A device lists an agent by its seal, and
  Revoke narrows the seal to nobody, which takes the agent off every device's
  list. A seal only narrows: never reopened, never pointed at another account.
- **UI**: the setup dialog, the Agents page, and the owner's name on the bot
  badge.

On the wire: nothing new on the profile frame. One optional field on the
pairing DM's `agent_seal` frame was already there; `bot_mark` reuses `Name`.
No schema change.

### Where "whose" cannot be carried

`bot_mark` exists only in guilds (channel access folds no DM). So:

- **A guild somebody else owns**: the agent is a plain bot there. Its owner
  did not sign that guild's marks, and letting a guild owner name a third
  party as a bot's owner would let them pin a bot on anyone.
- **DMs and group DMs**: no bot marks at all. The agent shows the way any bot
  does in a DM (its own declaration). The pairing DM holds only the owner and
  the agent; a group DM needs every member to have verified the agent's
  fingerprint. A second, DM-only owner tag was left out on purpose: it would
  be the second tag path, with its own signing and revocation, for the case
  where everyone in the room already checked who the bot is.

## Security

| Rule | How it holds |
|---|---|
| Never acts as its owner | A separate account, made by `concord agent pair` in its own data directory. Pairing refuses a directory that holds a person's profile. The owner signs a statement *about* the agent; nothing lets the agent sign for the owner. |
| Never holds the owner's keys | Nothing of the owner's leaves the owner's app. The pairing code is a DM invite. |
| Reads no DM it is not in | It is an ordinary member under MLS. In a guild, a restricted channel that keeps bots out wraps no key for it. |
| Runs no code from chat | A message reaches the runtime as data on stdin, never as an argument and never through a shell. The runtime starts in an empty scratch directory without the agent's environment. The Claude Code preset starts with every tool off, no MCP servers, no slash commands and no saved session; the local preset talks only to a loopback address and follows no redirect. Control lines are a closed list, obeyed only from the owner's fingerprint in the pairing DM, never from an edited or relayed message, and never shown to the model. |
| Nobody else steers it | An approved pairing DM admits only that agent and its owner (enforced at admission, on the owner's side). Should a third account be in it anyway, the agent takes no `approve`, `allow` or `join` there and stops chatting in it. |
| Every power is opt-in per channel | The policy starts empty: the agent answers nowhere. "Answers anyone" is a second, separate choice. |
| Stays with its owner | The agent leaves any guild or chat its owner is not a member of, so a third party who verified it cannot put it to work elsewhere. An agent is added to a guild, never to somebody's DM. |
| Replies cannot ping or loop | `@` in a reply is defused, so an agent cannot ping `@everyone` or set off another agent. One call at a time and a time limit; the owner is served first and a member holds at most two places in the queue. |
| One tap to revoke | The owner's app takes its name off the agent's marks in the guilds it owns, closes the pairing DM on every device of the account, and tells the agent, which leaves its guilds and refuses to start again. |

## Known gaps, and questions for review

- **Control lines ride chat text.** Simple and auditable, but it is a command
  channel inside a message body. A dedicated frame type would be stricter. Which
  do you prefer?
- **The node still decrypts every channel it holds a key for.** The policy
  limits what reaches the model, not what reaches the process. The real wall is
  channel access, which exists.
- **Revoke cannot remove a member.** An agent that ignores `!agent revoke` loses
  its owner's name but stays in a guild until someone who may kick it does.
  The Agents page says so.
- **How DMs show an agent** (above) is the open question for review.
- **No memory.** Each mention stands alone. Context is a later, separate opt-in.
- **Channel settings are per device** of the owner: another device lists the
  agent (by its seal) but not where it was told to answer.
- **No OpenCode preset yet.** One was written from OpenCode's documentation
  and taken out again: its tools-off config could not be run here, and a
  preset that says "tools off" without proof is worse than none. OpenCode
  works today as `-- command`, where its tools are the operator's to turn
  off. The preset is about twenty lines once somebody has run that config
  against a real install.
- **The Claude Code preset was not run against a live model here.** Its flags
  were checked against the installed CLI's help. What is tested: the agent
  loop, the custom-command and local runtimes (against a stub server), and the
  whole flow between three real peers with a stand-in runtime.
- **Order is by the owner's clock.** A stale `allow` is told from a new one by
  its timestamp. A clock set back makes the agent refuse an `allow` (❌, set
  it again); it never makes it ignore a `deny` or a `revoke`.
- **The queue is the only rate limit.** In an "Answers anyone" channel every
  member can have the model run.
- **Not in scope**: calls, attachments, an in-app "run it on this computer"
  button (the desktop build could spawn the command itself later).
