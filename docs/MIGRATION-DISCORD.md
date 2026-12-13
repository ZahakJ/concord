# Moving a Discord server to Concord

This is the design for bringing a Discord community across with its history and
its people: a member installs Concord, joins, and finds their old messages there
as their own. It was written for Benzene, a server of about 685,000 messages in
47 channels, and it applies to any server whose owner can export it.

Three things move, and they are different in kind. The **history** is the
server's messages; it moves as an imported archive, which works today (see
`internal/chronimport` and `internal/app/chronimport.go`). The **layout** is the
channels, categories, topics and threads; it is created by the same import. The
**people** are the hard part: a Discord account and a Concord key have nothing in
common, and nothing Discord gives an exporter proves that one person holds both.
Most of this document is about that.

Sections marked **[security review]** decide who may speak as whom. They are to
be reviewed before any of them is built.

## 1. What the import does today

The owner exports the server with DiscordChatExporter (JSON, with media) and
imports the directory from the guild menu, **Import a chat archive**. The import is
owner-only and offline: nothing is fetched, a file the export did not bring
becomes a line naming it, and the result is one archive, signed by the owner,
that sits above each channel's live history. Importing again replaces it.

After the Benzene preview the import carries: every conversational message,
including bot answers to slash commands and messages that were only an embed or
a sticker; replies, with a quote of what they answer; reactions; pins; edits;
the bot tag; channel topics; threads placed after their parent channel; and,
from an export with media, every author's portrait, redrawn small enough to
travel with the archive. Search reaches the whole archive.

Every picture and file the import seals is stored on the owner's device
pinned, in the same step, and is never evicted: an archive is not a cache, and
it does not count against the 1 GiB attachment cache. Before 0.69.11 it did,
so an import kept only its first gigabyte of files. The wizard shows the room
an import needs against the disk's free space and will not start one that does
not fit. When it finishes it looks up every file it wrote and reports any that
are not held. A file a member cannot fetch shows as a named placeholder with a
Retry button, not as a broken picture. Importing the same export again replaces
the archive and stores every file afresh.

What it does not carry, and why:

| Not carried | Why |
|---|---|
| Join, boost and pin notices | They are not conversation. Counted, never imported. |
| Who reacted | Counts only. The reactors are mostly not members. |
| Roles and permissions | Discord roles do not map onto Concord's; the owner sets roles once people have joined. |
| Sidebar order from DiscordChatExporter | DCE records no channel position, so its files come in alphabetical order. An export that records `position` imports in sidebar order (the preview's converter does). |
| Voice and stage history | Joins and leaves only; the channel is created, empty. |
| Private channels the exporter could not read | Not in the export. |

Every archived author is a **name**, shown with a quiet "imported" mark. It is
never matched against the members of the guild, an @mention in an archived body
never resolves, and an archived row cannot be replied to or reacted to. That is
deliberate, and the linking below is the only way it changes.

## 1a. The guild sidecar (guild.json) **[security review]**

DiscordChatExporter writes messages and nothing about the server. An exporter
that knows the server writes `guild.json` beside the channel files, with its
pictures under `assets/`; with it, the import clones the server, not only its
history. Schema version 1 (internal/chronimport/sidecar.go): `guild` (name,
description, icon, banner, splash), `categories` (id, name, position),
`channels` (id, name, Discord numeric type, parentId, position, topic, nsfw,
rateLimitPerUser, availableTags, appliedTags), `roles` (id, name, colour,
position, icon), `members` (id, roles), `emojis` and `stickers` (id, name,
file). Every path is relative to the export root.

What it makes: every category, in order, the empty ones too; every channel in
Discord's sidebar order (voice after text-like, per category), with topic and
slow mode; forums with their tags; threads and forum posts as threads under
their parent, posts carrying their tags; the guild icon, banner and
description; roles with names, colours and order and **no permissions**; the
emoji pack under the names reactions use; raster stickers in the guild's GIF
pack and as pictures on the messages that used them. Each archived message
carries its author's role ids (chunk field `g`, highest first), which the
archive view resolves to a name colour and a role list on the author's card.
Display only: archive authors are not members and nothing reads `g` to grant.
Archived pins are listed in the Pins tab (`ChroniclePins`, local pages only).

Not carried, and said so in the dry run: the invite splash, the NSFW mark,
role icons and hoist (Concord has none of these), Lottie stickers.

Untrusted-input rules: the sidecar is opened with the no-links, no-escape walk
(`OpenLocalAsset`) and read under an 8 MiB cap. Its structure is walked
without building it; each array's count cap is enforced as the array is
walked, so an element past the cap is stepped over and never decoded, and
nested lists (a member's roles, a channel's tags) are capped the same way.
What a hostile file can make the importer allocate is therefore bounded by the
caps, not by how many entries it lists. A wrong version is refused. Every picture goes through
`ReadImageAsset`: the same walk, a byte cap (2 MiB art and stickers, 256 KiB
emoji), the type from magic bytes, the dimensions from the header capped at
4096 px (1024 for emoji) before anything decodes it, then `imgmeta.Strip` and
the gate the settings screen uses. Over a cap is skipped and counted.

## 2. Linking a Discord account to a Concord key **[security review]**

### 2.1 What a link means

A link says: *the Discord account that wrote these messages posted, in the
server, a statement signed by this Concord key, naming that account.* It does
not say the two are the same person in any stronger sense. Discord accounts are
shared, sold and stolen, and the export is a record the owner made with his own
token, not something Discord signed. So a link is shown as **"linked by their
own Discord post"**, never as verified, and a member can always see the post it
rests on.

Linking is opt-in, per member. Nobody is linked by name similarity, by the
owner's guess or by default.

### 2.2 The claim

In the guild, a member chooses **Link my Discord history** and types their
Discord username (the handle, not the display name). Concord produces one line
to paste into Discord:

```
CONCORD-LINK v1 g=7f3a9c1e d=ibn_sina k=Q2ZK…43 chars…Xw t=1797120000 n=K7Q2M4XD s=…86 chars…
```

| Field | Meaning |
|---|---|
| `g` | The first 8 hex characters of the Concord guild id. Scopes the claim to one community. |
| `d` | The Discord username being claimed, lower-cased. |
| `k` | The member's account public key, base64url (32 bytes). The fingerprint is derived from it, so the claim is checkable by anyone with no lookup. |
| `t` | When the claim was made, unix seconds. |
| `n` | 40 random bits, base32. Makes every claim unique, so a claim can be named and withdrawn. |
| `s` | Ed25519 signature, base64url, by the account key. |

The signature covers a fixed domain string and every field, with the **full**
guild id and the Discord server id rather than their short forms:

```
concord-discord-link/v1\n<full guild id>\n<discord server id>\n<d>\n<base64url k>\n<t>\n<n>
```

The line is about 220 characters, well under Discord's limit, and survives being
copied through a phone keyboard because it is plain ASCII. The guild knows the
Discord server id because the owner records it when he starts the migration
(the export carries it too).

It is signed by the **account** key, not a device key. A phone that holds only
a device key asks the account's desktop to sign, or shows the claim as
unavailable; a device-key claim would have to carry its certificate and no
longer fit on one line. This is a point for review: the alternative is a longer,
two-message claim.

### 2.3 Checking a claim

The importer looks for lines matching the claim grammar in every message of the
final export and keeps a claim only if all of these hold:

1. It parses exactly, `v1`, with every field present once and no others.
2. `g` matches the guild being imported into, and the full ids in the signed
   string match the guild and the export's Discord server id.
3. `d` equals the username the export records **on the message that carries the
   claim**, compared case-insensitively. This is the check that binds the post
   to the account.
4. The Discord message's timestamp is no earlier than `t` minus five minutes
   and no later than `t` plus thirty days.
5. The signature verifies under `k`.

A claim that fails any check is ignored and listed in the import report with the
reason, so the owner can tell a member what went wrong.

### 2.4 What each check prevents

- **Copying someone else's claim.** Alice posts her claim; Mallory pastes the
  same line from his own account. Check 3 fails: the claim names `alice`, the
  post is Mallory's. Without check 3, Mallory's history would be attributed to
  Alice's key, which is the attack worth worrying about, since he could write
  anything first and link it to her after.
- **Claiming another person's key.** Mallory cannot produce a signature by
  Alice's key, so he can only ever link accounts he posts from to keys he holds.
- **Replay across communities.** A claim for another guild or another Discord
  server fails check 2.
- **Old claims.** A claim found long after it was made fails check 4. That
  bounds the damage of a key that was later lost or replaced, and it means a
  claim posted for a migration that stalled does not quietly come back to life.
- **Display-name lookalikes.** Display names are never compared. Only the
  username the export records on the claim's own message counts.

What it does not prevent: someone who controls a Discord account at the moment
they post can link it to a key they hold. A stolen account can be linked by the
thief. Two rules limit that:

- If one Discord account carries valid claims for **two different keys**, the
  link is not made automatically. The owner sees both claims and decides, and
  the archive shows the account unlinked until he does. "Latest wins" would let
  a thief who posts last take over.
- One key may claim several Discord accounts. People have alts, and linking two
  accounts to one person harms nobody else.

### 2.5 Where links are kept

Links do **not** go into the archive manifest. The manifest's format is version
1 and is verified by re-encoding its fields, so a field an older build does not
know would break its signature on every older peer. Links travel as their own
record, a **link table**, signed by the owner and carried like the manifest
(gossiped on the guild's meta topic and in sync):

```
{ "v": 1, "chronicle": "<archive id>", "links": [
    { "author": 12, "discord": "ibn_sina", "claim": "<the claim line>",
      "post": "<discord message id>", "postedAt": 1797120400 } ],
  "signer": "...", "signerKey": "...", "sig": "..." }
```

Each entry carries the **whole claim**, so every member's client checks the
member's own signature itself and does not take the owner's word for it. The
owner's signature vouches only for what a member cannot check: that the post
was made by that account, as his export recorded. An older build ignores the
record and keeps showing names.

A member withdraws a link by signing `concord-discord-unlink/v1\n<guild id>\n<n>`
with the same key; every client drops the entry with that nonce. The owner may
also remove an entry, for a dispute or an anonymisation request.

### 2.6 How a link is shown

A linked author keeps the archive's name, with a small link mark. Hovering or
tapping it says *"Linked by their own Discord post to **Avicenna**"* and opens
the member's card, with the claim's post date. A member who is linked sees their
archived messages marked as theirs and can filter search by **from: me**.
Mentions in archived bodies still do not resolve: the text is what someone wrote
in another place.

### 2.7 Without a claim

An author with no valid claim stays an archive name. Nothing is inferred from a
matching display name, a matching avatar or the owner's knowledge of who is who.

### 2.8 Claims after the final export

The archive is fixed once imported, but the link table is separate, so links
can be added later without importing again. Two ways, in order of strength:

1. **The Discord bot sees the claim** (section 4). The bot reads the post as it
   is made, with the author id Discord's gateway authenticates, runs the checks
   in 2.3, and hands the result to the owner's client, which adds the entry.
   Shown the same way.
2. **The owner confirms it by hand.** The member submits the claim and a link to
   their Discord message; the owner opens it in Discord, sees who posted it, and
   approves. The entry records that it was confirmed by the owner, and is shown
   as **"linked, confirmed by the owner"**.

Re-importing a fresh export (which replaces the archive) also picks up every
claim made since, and is the right move if the server stayed active.

## 3. Onboarding

The order for Benzene:

1. **Announce.** The owner posts the migration in Discord with the pinned
   instructions below, and creates the Benzene guild in Concord.
2. **Claim window**, two to four weeks. Members install Concord, join with the
   invite, make their claim, and post it in `#concord-link`.
3. **Final export.** The owner runs DiscordChatExporter with media over the whole
   server. Claims posted before this are in it.
4. **Import** from the guild menu, **Import a chat archive**. The report lists the links
   made, the claims refused and why, and any conflicts to decide.
5. **Late joiners** link through the bot or the owner (2.8).

### 3.1 The invite

A migration invite is an ordinary Concord invite with a landing channel and a
note: *"Benzene, moved from Discord. Your old messages are here."* A new member
lands in the channel where the archive is busiest for them if they are linked,
and in `#welcome` otherwise.

### 3.2 The first screen

Right after joining, a card at the top of the channel:

> **Were you in Benzene on Discord?** Link your account and your old messages
> show as yours. [Link my Discord history] [Not now]

Link opens the claim: the username field, the generated line with a copy button,
and one sentence on where to paste it. Until the import or the bot picks it up,
the card says the claim is waiting, and offers to copy it again.

### 3.3 After the link

Once a link exists, the member is shown, once:

> **12,345 of your Discord messages are linked.** Your first was in #salon on
> 25 March 2021. [Take me there]
>
> Use your Discord name and picture here? **Malikovnikov's Rule** [Use name]
> [Use picture] [Keep mine]

Both are opt-in, previewed, and one-time; nothing about the member's profile
changes without a tap. The picture is the archive's small portrait, so it is
offered only when the export had media.

## 4. The Discord side (design only)

### 4.1 Pinned post

In a channel `#concord-link`, read-only except for posting claims:

> Benzene is moving to Concord. To keep your messages as yours:
> 1. Install Concord and join with this link: …
> 2. In Benzene, choose **Link my Discord history** and type your Discord
>    username.
> 3. Paste the line it gives you here, from this account.
>
> The line names your Discord username and your Concord key and is signed by
> it. Posting it here is what links the two. It says nothing else about you.
> Nothing happens to your Discord account.

### 4.2 Bot

A bot, run by the owner, that only reads `#concord-link`:

- On each message, it applies the checks in 2.3 against the author Discord
  reports for the message, and reacts ✅ or ❌, replying with the reason on a
  failure ("this claim names `alice`; you are `mallory`"; "expired").
- It appends every valid claim, with the message id, author id and username, to
  a log the owner's Concord client imports as link entries (2.8).
- It needs the message-content intent for one channel, no other permission, and
  holds no Concord key. It deletes nothing, so the post stays visible as the
  evidence the link rests on.

The bot is a convenience; the export alone is enough for everyone who claims
before the final export.

## 5. Privacy

- A member who does not opt in stays an archive author: a name, a portrait if
  the export had one, and their messages. Nothing about them is matched,
  inferred or published beyond what the old server's members could already read.
- Posting a claim publishes, in Discord, that the account holds that Concord key.
  The claim page says so before the line is shown.
- **Anonymisation on request.** A member may ask the owner to anonymise them in
  the archive. The owner adds their Discord id to an `anonymise.txt` file in the
  export directory and imports again. Two modes:
  - *name*: their author entry becomes "Former member" with no portrait, and
    exact `@name` mentions of them in other messages become `@former member`;
  - *remove*: their messages are left out too, and replies to them quote
    "a message that was removed".

  Re-importing replaces the archive for everyone, but copies of pages a member
  already fetched stay on that member's device until evicted. The request form
  says this plainly.
- The importer never fetches anything, so neither the migration nor reading the
  archive tells Discord's servers who is reading what.

## 6. Recommendations

1. Build the claim (2.2, 2.3) and the link table (2.5) together, after review.
   They are small; the review is the long part.
2. Ship the onboarding card (3.2) and the post-link offer (3.3) with them. A link
   no member is asked to make is a link nobody makes.
3. Run the claim window before the final export, and rely on the export rather
   than the bot for the bulk. Build the bot only if late joiners turn out to be
   many.
4. Add `anonymise.txt` support to the importer before announcing, so the answer
   to "can I be left out" is yes on day one.
5. Ask the owner's exporter (or a small helper) to record channel positions and
   categories next to the DCE export; the importer already honours `position`.

## 7. For the reviewer

The parts that decide who speaks as whom:

- the claim grammar and the signed string (2.2), including the choice of the
  account key over device keys;
- the five checks, especially check 3, the username on the claim's own message
  (2.3);
- the conflict rule for one Discord account claimed by two keys (2.4);
- the link table's split of trust between the member's signature and the
  owner's (2.5), and the unlink;
- the owner-confirmed path for late claims and how it is labelled (2.8);
- that a link never makes archived mentions resolve or archived rows
  interactive (2.6).
