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

Sections marked **[security review]** decide who may speak as whom and are to
be reviewed before any of them is built. Sections marked **[reviewed** *date***]**
have been, and may be built as written. Section 2 was reviewed together with
`docs/PERSONAL-INVITES.md`, which specifies the link table both documents use.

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

## 2. Linking a Discord account to a Concord key **[reviewed 2026-12-13]**

Reviewed and rewritten on 13 December 2026, after the import of Benzene and
together with `docs/PERSONAL-INVITES.md`. There is **one** link mechanism. Its
table, its unlink records and its conflict rules are specified once, in
PERSONAL-INVITES 8.2 and 8.3, and built once, as stage S3 there. This section
specifies what is built on that table first: the member's claim made inside
Concord and confirmed by the owner by hand, the owner linking himself, and two
what a link changes on the rows (2.10) and one thing a linked member may
choose (2.9). The personal invite adds
`invite` evidence to the same table later; the signed line posted in Discord
adds `claim` evidence later still (2.12).

What the review changed, in short:

| Was | Now | Why |
|---|---|---|
| A 220-character signed line pasted into Discord, read out of the final export | A claim signed and carried inside Concord, and a short code posted in Discord for the owner to look at | The export is done and no claim is in it. A claim made now can only arrive after import, so that path is the first one, not the last. |
| "A phone that holds only a device key asks the desktop to sign" | Removed | Every device of an account holds the account key (`internal/identity`); every signed record in the code is signed with it. |
| The claim signs guild, Discord server, username, time | The claim signs guild, the persona's name and portrait, a claim id and the key | The manifest holds no Discord ids, so a member's client cannot check a Discord id. It can check the name and portrait the member was shown. Same rule as the invite's acceptance (PERSONAL-INVITES 1.5). |
| Time windows on a claim (check 4) | None | Nothing a member signs carries a date, and no rule depends on one (PERSONAL-INVITES 8.2). Counts are capped instead. |
| A link table with one claim per entry, an unlink by nonce | The table of PERSONAL-INVITES 8.2, with a third evidence kind, `hand` | One table for every path. |
| "A linked author keeps the archive's name" | A confirmed link draws the persona's rows, archived and mirrored, with the member's live name and picture; the archive's name stays on the row (2.10) | Decided by the owner, 16 December 2026: the claim and his confirmation are the opt-in, and a member who does not want it leaves the persona. Safe on the conditions stated in 2.10. |

### 2.1 What a link means

A link says two things, signed by two parties:

- the **member's account key** signed: *I accept being shown as the archived
  author with this name and this portrait, in this guild*;
- the **owner** signed the table that says: *that author is this member*, and
  on what he bases it.

Every member's client checks the first signature itself. It takes the owner's
word for the second, because nobody else can check it: the archive is a record
the owner made with his own token, and the owner could have written anything
into it. A link therefore adds no trusted party and no power the owner did not
have at import. What the member's signature adds is the other half: **the
owner cannot attach a member to an archived author without that member's
consent, and cannot keep them attached once they withdraw it.**

It does not say the two are the same person in any stronger sense. A link is
never shown as "verified". It is shown with the basis the owner recorded
(2.6).

A link is opt-in, per member. Nobody is linked by name similarity, by the
owner's guess or by default. A link confers no permission: no role, no ability
to edit, delete, react to or reply to an archived row, and archived mentions
still do not resolve.

Following PERSONAL-INVITES, one archived author with its name, portrait,
messages and Discord display roles is called a **persona**.

### 2.2 The claim

Any seated member may claim a persona. Two ways in, one sheet:

- on an archived row, click the picture or the name. The **archive card**
  opens (2.6). On an unlinked persona it has the button **This was me**;
- in the guild menu, **Link my Discord history**, which lists the archive's
  authors with a search field and leads to the same card.

The sheet shows the persona's name and portrait as the archive has them, asks
for the member's Discord username (optional, a hint for the owner), and says:

> You are asking **Avicenna** to link you to the messages **Malikovnikov's
> Rule** wrote in Benzene on Discord. He confirms it by hand. Members will see
> the link and that he confirmed it. Your profile does not change. You can
> withdraw at any time.
>
> If you are linked, every member of Benzene can see the Discord username you
> type here and the Discord username and user id the export recorded for
> Malikovnikov's Rule.

The second paragraph is not optional: a linked entry carries `discordTyped`,
and, when the owner has an author map, `discord` and `discordId`, in the
public table (2.4). The field's hint says, too, that the request itself (with
the typed username) reaches every member's device, and that Concord draws a
pending request only for the owner and the claimant.

On **Ask to be linked** the client signs, with the account key, the string

```
"concord-archive-link-claim/v1"
guild id (full) | author name as the manifest has it
| SHA-256 of the author's portrait as the manifest has it (or of nothing)
| claim id (16 random bytes) | account pubkey | Discord username as typed, lower-cased (may be empty)
| time the claim was made (unix seconds, 8 bytes big-endian)
```

each field length-prefixed, as every signed string in PERSONAL-INVITES 9.1 is.
The chronicle id and the author index are deliberately not signed, for the
reason given in PERSONAL-INVITES 1.5: a re-import that keeps the author's name
and portrait keeps the link; one that renames the author, as anonymisation
does, voids it. Since 2.17 a client also signs consent v2, which names the
persona by its id, and a renamed author keeps a link made that way.

The **claim record** is that signature with its fields and two unsigned hints:

```json
{ "v": 1, "guild": "<full guild id>", "id": "<claim id>", "key": "<account pubkey>",
  "name": "Malikovnikov's Rule", "portrait": "<sha256 hex>", "discord": "malik",
  "chronicle": "<archive id>", "author": 12, "at": 1797120000,
  "sig": "<Ed25519 by the account key>" }
```

It is gossiped on the guild's meta topic as type `link_claim` and carried in
sync as a set of its own, so it reaches the owner whenever he is next online
and the member need not be. A client stores a claim record only if all hold:

1. the signature verifies under `key`, over the fields as carried;
2. `guild` is this guild and `key` is the account key of a member the guild
   seats now, not banned and not removed;
3. the author at `author` in the named chronicle exists and has exactly the
   signed name and portrait hash;
4. the account has fewer than **4** claims pending in this guild, and the
   guild fewer than **256**;
5. no stored unlink by this key names this claim id (2.8), and neither this
   key's claim nor the id for every key is spent (confirmed, declined,
   withdrawn);
6. `at` is no more than **90 days** ago and no more than a day ahead. A claim
   is good for 90 days; past that no client stores it, and a pending one
   leaves the pending set. That bound is what lets a declined claim leave the
   table's list (2.4) without any client taking it back;
7. the held table's `declined` list has fewer than **8** entries naming this
   key whose `at` is still within the 90 days. That bounds what one account
   can cost the list, as the unlink cap bounds withdrawals;
8. the account's unlinks, its claims held, and the hand evidence the held
   table carries under its key that it has not withdrawn, together with this
   claim, stay below **16**. Every pending claim and every link then has an
   unlink in reserve, and no account holds more than 16 unlinks anywhere.

Expiry is never recorded. It is worked out again from the signed `at` each
time a client reads its claims, so a device whose clock once ran ahead loses
nothing for good. A claim past its 90 days is not served in sync and leaves
the pending set; the claimant's list and card say *"Not answered in 90 days.
Ask again."*, with the button, and the owner's queue shows a line that it
expired for three days, after which the stored row is dropped without a mark.

Claims are stored and spent by **guild, account key and claim id** together.
The id is chosen by the claimant, so another member can sign a claim of his
own with an id he has seen; that is then a second claim, counted against his
own four, and nothing he does with it touches the first. The owner's confirm
and decline name the member with the id.

A pending claim is drawn for two people only: the claimant, on the persona's
card and under **Link my Discord history**, and the owner, in his queue.
Nobody else is shown it, and it changes nothing about how any row is drawn.
It leaves the pending set when it appears as evidence in a table edition, when
the owner declines it (2.4), when the member withdraws it (2.8), or when its
account stops being a member.

The client then shows the member one line to post in Discord:

```
CONCORD-LINK K7Q2M-4XD9F-3APTC-ZR6HN
```

The code is the first 100 bits of `SHA-256("concord-archive-link-code/v1" |
guild id | claim id | account pubkey)`, length-prefixed, in RFC 4648 base32
without padding, grouped by five. It names the claim and nothing else: it does
not reveal the member's Concord key to Discord, it is short enough to type,
and it is not a secret. Its only job is to let the owner see that one Discord
account stands behind one claim.

The sheet says where to post it: in the old server (any channel the owner
reads, `#concord-link` if there is one) or in a direct message to the owner on
Discord, **from the account that wrote the messages**. A member who can no
longer post from that account says so to the owner; see the `word` basis
in 2.4.

### 2.3 What the owner sees

Guild settings, **Migration**, **Link requests**: one row per pending claim.
(Since 2.18 the requests are under **People**, each on its name's sheet.)

| Shown | From |
|---|---|
| The member: name, portrait, fingerprint, when they joined | the roster |
| The persona: name, portrait, a link to its first and latest archived message | the manifest |
| The Discord username the member typed | the claim |
| The Discord account the export recorded for that author: user id and username | the owner's author map (2.11), when he has one |
| The code to look for | computed from the claim |
| A warning when the persona or the same Discord account already has a link or another pending claim | the table and the pending set |

The row has **Confirm…**, **Decline** and nothing automatic.

### 2.4 Confirming by hand: what the owner checks

**Confirm…** opens a sheet that asks on what the owner bases the link. The
answer is recorded in the entry as `basis` and shown to every member.

**`post`: he saw the code posted from that Discord account.** The owner opens
Discord and finds the post. He checks two things with his own eyes, and the
sheet states them as the two things he is signing for:

1. the post's text carries this claim's code. He pastes the text of the
   message; the client extracts the code and refuses to continue unless it is
   exactly the claim's. Comparing by eye is not offered;
2. **the account that posted it is the account that wrote the persona's
   messages.** Not "has the same display name": the same account. In Discord
   he opens the poster's profile from the post and from one of the persona's
   old messages, or uses Copy User ID and compares it with the id the sheet
   shows from the author map. This is the check that binds the post to the
   history, and no software on the Concord side can make it for him.

He then pastes the Discord message link. From
`https://discord.com/channels/<server>/<channel>/<message>` the client records
`<server>/<channel>/<message>` as `post`, and refuses a link whose server id
differs from the author map's `discordServer` when he has a map. A direct
message has no server; its link is not recorded and the basis is still
`post`, with no link for members to follow.

**`word`: he knows it some other way.** A call, a meeting, years of knowing
who is who; or the member has lost the Discord account. No code is needed. The
label says exactly this (2.6). In a guild of friends this is an honest basis
and will be a common one; it is offered as plainly as the first.

**`self`: the persona is the owner's own.** See 2.5.

On confirming, the owner's client adds evidence to the persona's entry in the
link table of PERSONAL-INVITES 8.2 (making the entry if there is none):

```json
{ "kind": "hand", "id": "<claim id>", "accept": "<the claim's signature>",
  "discordTyped": "malik", "at": 1797120000,
  "confirmed": 1797120400, "confirmedBy": "owner",
  "basis": "post", "post": "<server>/<channel>/<message>" }
```

`at` is the claim's own signed time: `accept` covers it, and every client
rebuilds the claim string with it.

and sets the entry's `key`, `author`, and, from the author map when he has
one, `discord` and `discordId`. Without a map those two are absent and the
entry's unit for the conflict rules is the author index alone. He signs the
next edition (`seq` + 1, and above every edition he has signed) and gossips
it. Every client keeps the highest `seq` it has accepted from each signer and
refuses an older edition from that signer, whoever owns the guild at the
time: ownership going A, B, A must not let anyone replay an edition A had
replaced. A hand link is **confirmed from its
first edition**: the owner's confirmation is what creates it, so it never
passes through the unconfirmed state an invite link starts in
(PERSONAL-INVITES 2.7), and the rules about **Not me** and the unconfirmed
budget do not apply to it.

What every client checks for `hand` evidence, in addition to the table checks
of PERSONAL-INVITES 8.2: `accept` verifies under the entry's `key` over the
claim string rebuilt from the guild id, the name and portrait hash **of the
author the entry points at**, `id`, `key` and `discordTyped`; and no stored
unlink names `id`. An entry whose only evidence fails is dropped alone.

The owner's client refuses to confirm while PERSONAL-INVITES 8.3 would make
the result a conflict: another key already linked to that persona or that
Discord id, or another pending claim on it. He must first decline or unlink
the other. There is no "latest wins".

**Decline** adds `{ "member": "<fingerprint>", "id": "<claim id>", "at":
<the claim's at> }` to the table's `declined` list (a new optional top-level
array, at most 256 entries) in the next edition. It names the member with the
id, so it never touches another key's claim. Clients drop the pending claim
named there and keep their own durable mark that it was declined, and the
claimant's card says *"Not confirmed by Avicenna"*. An entry leaves the list
only once its claim is past the 90 days of 2.2, when no client would store it
anyway. A list of 256 claims still fresh refuses a further decline; the
error says what works now, which is removing the member (that drops his
claims), or letting the claim expire. Since no account can claim with 8 fresh
declines on the list (2.2, check 7), filling it takes 32 accounts. A declined
member may claim again, with a new id.

What these checks prevent, and what they do not:

- **Posting someone else's code.** Mallory sees Alice's code in Discord, or
  computes it from her claim record, and posts it from his own account. The
  claim it names is Alice's key on Alice's persona; the poster is not that
  persona's account; check 2 fails. He gains nothing even if the owner slips,
  because the link made would be Alice's.
- **Claiming someone else's persona.** Mallory claims Alice's persona with his
  own key. His code would have to be posted from Alice's Discord account.
- **Replaying a claim record.** It is bound to its guild and its key, and it
  can only ever link that key.
- **A link against the member's will.** No entry without a signature by the
  member's key over that persona's name and portrait.
- **Re-pointing a consent.** The owner cannot move a member's acceptance to
  another author: the name and portrait are under the member's signature. Two
  authors with the same name and the same portrait cannot be told apart by
  this; the owner's tooling flags such pairs (PERSONAL-INVITES 1.5).

Not prevented: whoever controls the Discord account when the code is posted
can link it to a key they hold; a stolen Discord account can be linked by the
thief. An owner who confirms carelessly, or lies, makes a false link. The
first is why two keys on one account never resolve automatically. The second
is the owner's power over his own archive, stated on every link as *confirmed
by him*.

### 2.5 The owner links himself

The owner's claim is one tap. On his own persona's card he sees **This is
me**, which signs his claim (2.2, with no Discord name) and confirms it at
once with the one basis his own claim allows, `self`, asking for no code and
no post: he made the export, so a post from his own Discord account would
show members nothing they are not already taking on his word. The entry is
ordinary `hand` evidence with `basis: "self"`, and it is labelled as what it
is (2.6). A claim of his made before 0.69.18 sits in his queue marked as his,
and **This is me** there confirms it the same way.

Linking does not touch his profile. His name, picture, banner and bio stay as
they are; adopting the old name and picture is a separate act he may or may
not take (2.9).

### 2.6 How a link is shown

*How the row and the cards look is replaced by 2.18 (decision D1): the
"Imported as" section, the archive card's states and the link mark below
are the 0.69.22 behaviour. Who sees a link and what it permits are
unchanged.*

**A linked persona opens its member's profile card.** On any row of a
persona drawn as its member (2.10), archived or mirrored, the picture and the
name open the member's ordinary profile card. Under the card's own content
sits a quiet section, **Imported as *Malikovnikov's Rule***: the link line,
**See the post** where one was recorded, and the controls, in small type and
plain text buttons, with no box or pill around them. The member sees **Use
this name and picture** (2.9) and **Leave this persona** (2.8); the owner sees
**Unlink**; everyone else sees the line alone. Bio and status in the card are
the member's own: the archive has none to show, because a Discord export
carries neither.

**The archive card is for every other persona.** It opens from the picture
and from the name of a row no member is drawn as (unclaimed, pending,
unconfirmed, or linked to an account that is no longer seated), and from
**Link my Discord history**, and shows:

| Persona state | The card shows |
|---|---|
| Unclaimed | *From the imported archive. Not a member here.* For the owner: **This is me** (2.5). For a seated member: a line saying a personal invite is the usual way in, and a quiet **Joined without an invite?** that opens the claim sheet. The sheet asks for no Discord name (0.69.18): the mirror, or the owner, checks the account that posts the code. |
| Claimed by the viewer, pending | *You asked to be linked. Waiting for Avicenna.* The code, **Copy**, **Withdraw**. |
| Linked | The link line below, the member's current name and picture, and **Open profile**. |
| Linked, and the viewer is that member | The same, with **Use this name and picture** (2.9) and **Leave this persona** (2.8). |
| Any state, and the viewer is the owner | Pending claims on this persona with **Confirm…**; on a link, **Unlink**. |

The link line, added to the table of PERSONAL-INVITES 2.11:

| Evidence | Text |
|---|---|
| `hand`, basis `post` | *Linked to **Malik**. Confirmed by **Avicenna** from a Discord post on 13 December 2026.* With **See the post** when a message link was recorded. |
| `hand`, basis `word` | *Linked to **Malik**. Confirmed by **Avicenna** on his own word on 13 December 2026.* |
| `hand`, basis `self` | *Linked by **Avicenna** to himself on 13 December 2026.* |

On an archived row, a confirmed link draws the member: their live name and
picture, the archive's name beside it in plain text, and a small link mark
beside the existing "imported" mark (2.10). There is no switch for it, the
member's or the owner's: the claim and the owner's confirmation are the
opt-in (2.1), and the ways out are the member's **Leave this persona** and the
owner's **Unlink** (2.8). An unconfirmed or conflicting link, or one whose
member is no longer seated, keeps the archive's name and portrait. The
member's profile card, wherever it opens, carries the **Imported as**
section above. A linked member sees their archived rows marked as theirs
and can filter search by **from: me**.

A link whose account is no longer seated (left, removed, banned) is still a
link, drawn with the archive's name and portrait and the line *"Linked to
**Malik**, who is no longer a member."*

### 2.7 Without a link

A persona with no valid entry stays an archive name. Nothing is inferred from
a matching display name, a matching picture or anything the owner knows.

### 2.8 Withdrawing, and the owner's unlink

Unchanged from PERSONAL-INVITES 2.12 and 8.2; restated for `hand` evidence.

- **The member withdraws**, from the card (**Withdraw** on a pending claim,
  **Leave this persona** on a link). The client signs the unlink record of
  PERSONAL-INVITES 8.2 with `kind: "hand"` and the claim id as the evidence
  id. The Discord user id field of that record is **empty for `hand`
  evidence**, because the member never signed one. Every client that holds
  the unlink never honours that claim id again, pending or published,
  whatever any later table says. It does not pass through the owner. The
  archived messages stay, as an unclaimed persona's. **Leave this persona
  ends the whole link**: in one call the client signs an unlink for every
  living piece of evidence the member's entry holds for that author, `hand`
  and `invite` alike, each the member's own signed record. Withdrawing only
  the piece the card showed left the persona drawn on the other (fixed in
  0.69.19).
- **The owner unlinks**, at any time, for any reason: the next edition has no
  entry. It ends a link; it cannot make one. **It lasts until he restores
  it**: the member's acceptance is still a valid signature, and an edition
  carrying the entry again links them again (a client that joins later and
  never saw the edition without it could not tell the difference). The
  member's card says *"Unlinked by Avicenna"*, that he can restore it, and
  offers **Leave this persona**, which signs the member's unlink and ends it
  for good.
- The caps are the ones already set: 16 unlinks per account and 8,192 per
  guild, never evicted. An account at its cap can make no further claim in
  that guild, which is the bound on claim-and-withdraw churn, and a claim is
  refused while the account's unlinks, claims and links would reach 16 (2.2,
  check 8), so the exemption below never takes an account past 16 and only
  matters at the guild cap. **An unlink
  that names evidence the held table carries under that key, or a claim held
  from that key, is stored whatever the caps say**: the caps bound only
  unlinks that name nothing, which is all an attacker joining with fresh keys
  can mint, and a full table must never refuse a member's withdrawal. The
  sync inventory of unlinks is one digest per unlink up to 256, and past that
  a fixed 64 bucket digests; the responder sends every unlink in a bucket that
  differs.

After the member's unlink, the persona can be linked to that member again
only by a new claim with a new id and a new signature.

### 2.9 Use this name and picture

*Replaced by **Use my old picture** (2.18): the profile editor with the
picture filled in. Which picture, and how it is read and cleaned, is as
below.*

Opt-in by the linked member, once, never by the owner and never as a side
effect of linking.

**For an account that already has a profile, linking changes nothing in it.**
That holds for every path: a hand link, the owner's own link, and a personal
invite taken into an existing account (`bind`, or **Use my current account**
in PERSONAL-INVITES 12.6). Only a brand-new account made for a persona starts
with the persona's name and portrait, because it has none of its own
(PERSONAL-INVITES 4.4).

**Use this name and picture**, in the **Imported as** section of the member's
own profile card (or on the archive card), opens a preview: the profile card
as it will look, with two ticks.

- **Name.** With a choice of where: *my profile, everywhere* (`SetProfile`),
  or *only in Benzene* (`SetNickname`).
- **Picture.** The profile picture, which is one for the whole account. The
  preview says so: *"This changes your picture in every guild and
  conversation."*

**Apply…** does not apply. It opens a confirmation: the profile now and the
profile after, side by side (name and picture, and where the name goes),
and **Use them** or **Back**. Nothing is written before that second tap.
There is no Undo; it was dropped on 16 December 2026 in favour of asking
first. The picture it replaces is kept in the member's **past pictures**
(Settings, Your profile), on that device only and never published, so going
back is a tap there; the name is the member's to type again.

The apply takes the picture only if it is the one the preview showed: the
page sends back the preview's hash, and the core refuses when the picture it
reads then differs (a new edition may name another). It makes an ordinary
profile change, signed and announced like any other, and it is not a link to
the archive: later edits to the archive or to the link do not follow into
the profile, and unlinking does not undo it. Banner, bio, status, colours and
frame are never touched; a Discord export carries no bio and no status, so
there is none to offer.

Which picture. The archive carries a portrait redrawn to at most 64 pixels
and 2 KiB, which is soft at card size. Three sources, best first:

1. **The picture the owner attached to the link.** When the owner's client has
   an author map and the export directory still holds the original file, it
   reads that file through `ReadImageAsset` (the no-links walk, the 2 MiB cap,
   the type from magic bytes, dimensions from the header before any decode,
   `imgmeta.Strip`), takes the first frame, crops it square, redraws it at
   256 pixels within the profile's 64 KiB limit, seals it as an ordinary
   attachment and puts its token in the entry as `picture`. This happens only
   for a linked persona, after the member's claim, and the claim sheet says
   that the owner may attach the full-size picture. It is the same picture
   the old server's members already saw. The token is an image attachment
   (`concord://attach/v1/…/jpeg|png/WxH`); any other shape is no picture. The
   owner's client attaches it when it confirms a link, and **Migration →
   Attach full-size pictures** does it for links made before the export was
   located. The author map records where each portrait sits under the asset
   root; a map located before that was recorded needs **Locate again** A
   WebP original is not decoded (the build carries no WebP decoder), so such
   a link gets no attached picture and source 2 applies; DiscordChatExporter
   saves portraits as PNG, and Benzene's are all PNG.
2. **The archive's small portrait.** Always there if the export had media.
   The preview shows it at full card size so the member sees what they get.
3. **None.** The member uploads a picture as anyone does.

The token and its key are in the table, so **every member can fetch the
attached full-size portrait**, as they can the archive's small one. The
member's client treats the attached picture as untrusted input from another
machine: fetched by token, the download itself stopped at 64 KiB (the profile
picture's limit), validated exactly as a
profile picture it was handed by any peer, stripped again, and only then
offered in the preview.

### 2.10 A link draws the member's live profile

Decided by the owner on 16 December 2026, replacing the member's opt-in
switch of 0.69.18 and the owner's guild-wide switch.

A confirmed link draws every row of its persona, archived and mirrored
(2.14), with the member's **live** profile: the name they have in the guild
now (the nickname where one is set, else their profile name) and their
profile picture. Concord has no per-guild picture; when it has one, the row
takes it the same way. The face is resolved by the reading client each time
it draws the row, from the member list and the member's profile record. It
is never written into the link, the table, a record or the row, so a later
change of name, nickname or picture shows on every old and new row at once.
The archive's name stays on the row in plain text: ***Malik*** *· imported as
Malikovnikov's Rule*. The "imported" mark, the link mark, the date header and
the archive's role colour stay. The row stays what it was: not a live
message, not editable, not repliable, mentions unresolved. The archive's
bio and status are nothing to draw: a Discord export carries neither.

A row is drawn as the member only if **all** of these hold, checked by the
reading client each time:

1. the persona's entry is valid, with living evidence, and no conflict
   (PERSONAL-INVITES 8.3 rule 3);
2. the entry is **confirmed**. An unconfirmed invite link never changes how a
   row reads;
3. the account is seated in the guild now.

If any fails, the row is drawn with the archive's name and portrait.
Withdrawal, the owner's unlink, leaving the guild and a ban therefore all
restore the archive's name at once, with no further act.

Who can bind whom is unchanged. Rule 1 is the two signatures a link already
rests on: the member's over their claim (or the invite's acceptance), which
the sheet now says draws their name and picture on those rows, and the
owner's over the table. A member cannot put their face on a persona by their
own act; the owner cannot put a member on a persona without that member's
signed claim; nobody else can do either. No new record is needed, so there is
no new thing to forge.

Is it safe? It reverses "a linked author keeps the archive's name", so the
question is what a false or hostile link could now do to how history reads.

- It changes a label, never a word. The text, dates, order, reactions and
  attachments of the archive are untouched and stay under the owner's
  signature over the manifest.
- The archive's name is always on the row. A reader always sees who the
  export said wrote it, without opening anything. *(Reversed by the owner's
  decision D1, 2.18: the old name is one tap away, behind the dotted time,
  made safe by the name guard of 2.16 and the line each link draws.)*
- It applies only to links the owner confirmed, one key per persona, never to
  a persona in conflict and never to an unconfirmed link. A member who lied
  to the owner to get a link could mislead readers with the link alone; the
  live face adds a face to a lie the owner already signed, and the owner's
  unlink removes both.
- A member who later takes a misleading name ("Avicenna", "Admin") shows it on
  their old rows too. That is the power every member already has over their
  live messages, which also follow the current name, and it is governed the
  same way: nicknames a moderator can set, and removal.
- It cannot outlive the member. Rule 3 returns the rows to the archive's name
  when the account leaves.

**Older builds.** Up to 0.69.18 the look was the member's signed record
(`concord-archive-link-look/v1`, gossiped as `link_look`, synced as
`linkLooks`), the live consent of DISCORD-BRIDGE 8.5 was a second one, and
the table could carry `"look": "archive"`. This build signs none of them and
offers no switch for them. It still verifies, stores and relays the records
older builds send, by their old rules (one per key and evidence, highest `n`
wins, `false` wins a tie, dropped with their evidence), and it carries the
table's `look` field from edition to edition, so older builds keep behaving
as they did among themselves. It reads none of them for drawing. An older
build reading a link no record covers draws the archive's name, as it always
did for a member who had not chosen: the safe direction.

Every link and unlink the owner publishes is also written to the moderation
log as an audit-only governance op, `link_add` or `link_remove`, with the
member's fingerprint in `Target` and the persona's name in `Name` (existing
fields; a new type is wire-safe, a new field is not). "Who linked Malik to
those messages, and when" then has the same answer as "who deleted
#introductions".

### 2.11 What the owner's machine needs

The manifest holds names and portraits and no Discord ids; the mapping from a
Discord id to an author index existed only inside the import run. The author
map of PERSONAL-INVITES 6.1 writes it down at import. Benzene was imported
before that existed, so the first build also needs the map **for an archive
already imported**:

**Migration → Locate the export** takes the export directory, runs the
importer's scan over it without importing anything, and rebuilds the author
table in the order the import did. It accepts the result only if the table
has the same length as the manifest's and every index has the same name and
the same portrait hash; otherwise it says the directory is not the export this
archive was made from and stores nothing. The map is kept in the owner's
sealed store, never in the manifest and never gossiped. It remembers the
export directory so 2.9 can find original pictures.

**The core looks first.** Since 0.69.12 the import wizard keeps the folders
an export was picked from in the account's sealed page values
(`concord.importRecent`); an import before then kept no path anywhere, and
the import job itself was never stored. When the owner's device holds an
archive with no map, the core reads each remembered folder the way Locate
does, in the background (20 seconds after start, or at once when People or a
card asks), one folder at a time, and keeps the map when the folder is the
archive's export. A folder that was missing or held another export is
recorded with its modification time and not read again until it changes, so
a large export is parsed once, not on every start. While it reads, People
and the card say so (`searching`) and offer no Locate; when nothing is
remembered or the folder is gone, Locate stays, saying which folder was
looked in (`ChronicleLocatedExport` `search`: `searching`, `gone`,
`unknown`).

A map found this way is marked `auto` and **serves the owner's device
only**: People, the bot flags and which names can be invited use it at once.
No edition takes anything from it — not the Discord server, the ids, the bot
holds, nor a link entry's Discord account or picture, nor the carry to a new
archive — until the owner adopts it, by **Update the register**
(`ChronicleExportAdopt`) or by minting his first personal invite (an invite
is redeemed into the register, which must name the server and the name).
Adopting publishes the edition that gives the names their ids and holds the
bots back, signed by him. An edition is signed as the owner and tells the whole guild
which names are bots; it rests on his act, never on a folder read in the
background. Locate by hand remains an act of his and is used at once.

Without a map everything in this section still works; the owner loses the
Discord id shown in the queue, the server-id check on the message link, and
the full-size pictures.

### 2.12 What is not in the first build

- **The signed claim line** (`CONCORD-LINK v1 g=… s=…`) posted in Discord and
  found in an export or by a bot: `claim` evidence, PERSONAL-INVITES stage
  S16. It is the path a member can use when they want a link other people can
  check without the owner's word, and the path for a server whose owner runs a
  claim window before exporting. Its grammar moves to that stage and is
  re-derived there from the acceptance string, with the persona's name and
  portrait hash in place of the lower-cased username; the five checks of the
  earlier draft stand, less the time window.
- **The bot** (4.2). Its place is to make check 2 of 2.4 for the owner: it
  reads the author id Discord's gateway reports for the post and matches it to
  the author map. Its result would be recorded as `basis: "bot"`.
- **Personal invites**: `invite` evidence, stages S4 to S8.
- **Carrying links across a re-import.** The signatures survive it by design;
  resolving entries to the new indexes from the new author map is one function
  in the import, done when a second import is actually wanted.

### 2.13 Build order

Three slices. Each ships alone and leaves the product working. Slice 1 is
PERSONAL-INVITES stage S3 plus the hand path; it is **core** (it decides who
is shown as whom) and gets the security code review before release. Nothing
here changes a profile except the explicit act in slice 3.

**Slice 1. The owner links himself and confirms others by hand, on a guild
already imported.**

1. *Records and verification* (`internal/app/chronlink.go`, new). The claim
   string and record (2.2); the code; `hand` evidence and the table of
   PERSONAL-INVITES 8.2 with `invite` and `claim` kinds parsed and not
   produced, `declined`, `look` policy parsed; unlink records with the empty
   Discord id for `hand`. The table is stored, served and verified as raw
   bytes, as manifests are; ingest gates on the effective owner; highest valid
   `seq` wins, and no edition older than one seen from its signer is taken.
2. *Transport.* Meta types `link_table`, `link_claim`, `link_unlink`; the
   three sets in the sync payload and digest, beside `Chronicles`. Any member
   may relay any of them; each proves itself.
3. *Store.* Tables for the current link table per guild, pending claims,
   unlinks; the owner-local author map in the sealed store.
4. *Core RPCs*, on `Service`, then the bridge, Wails, HTTP and mobile
   surfaces:
   - member: `ChronicleAuthors(guild, query, limit)`,
     `ChronicleLinkClaim(guild, chronicle, author, discordName)` returning the
     claim id and code, `ChronicleLinkMine(guild)`,
     `ChronicleLinkWithdraw(guild, claimID)`;
   - owner: `ChronicleLinkQueue(guild)`,
     `ChronicleLinkConfirm(guild, member, claimID, basis, pastedText, messageLink)`,
     `ChronicleLinkDecline(guild, member, claimID)`,
     `ChronicleLinkRemove(guild, author)`,
     `ChronicleLocateExport(guild, dir)`;
   - reading: `ChronicleMessageView` and search hits gain `authorIx` and a
     `link` object (member fingerprint, basis, dates, post, seated);
     `ChronicleLinks(guild)` for the cards and the roster line.
5. *Interface.* The archive card from picture and name with the states of
   2.6; the claim sheet; **Link my Discord history** in the guild menu;
   **Migration → Link requests** and **Locate the export** in guild settings;
   the link mark on archived rows; the roster line; `from: me`.
6. *Tests.* Golden vectors for the claim string, the code, the unlink and the
   table signature. Table ingest: wrong signer, dethroned owner, lower `seq`,
   raw bytes through a stub that drops unknown fields, one bad entry dropped
   alone, signed name or portrait differing from the manifest's, two entries
   for one author shown unlinked. Claims: non-member, banned member, fifth
   pending, replay into another guild, another key's signature. Unlink kills a
   pending claim and a published one, across a later edition that re-adds it
   and for a member who joins afterwards. Confirm refuses a pasted text with
   another claim's code, a message link from another server, and a conflict.
   **The owner's profile record is byte-identical before and after linking
   himself.** Locate the export refuses a directory whose authors differ.
   Decoder fuzzing and caps.
7. *End to end* (the `scripts/e2e` harness, three peers, the invented cast):
   owner imports a fixture export, locates it, claims and confirms his own
   persona; a member claims from the archive card, the owner confirms from a
   pasted post; the third peer, offline throughout, comes online and sees both
   links with their lines; the member leaves the persona and all three show it
   unclaimed; the owner cannot re-publish it.

**Slice 2. The member's live profile on the rows** (2.10). As first built,
the member's look record with its lane and sync set, and the table's `look`
policy with its switch in Migration; since 16 December 2026, the three drawing
rules in one function (`linkDrawn`) used by rows, mirrored rows, search hits
and pins, with the records only relayed for older builds. The `link_add` and
`link_remove` audit ops. *Tests:* each rule alone turns it off; no record and
no table value changes how a row is drawn; a record for evidence the key
does not hold is not stored; an unconfirmed `invite` entry never draws the
member; the archive's name is present in the row's text in every state. *End
to end:* a member is linked, changes their name and nickname, and a second
peer's archived and mirrored rows follow; the member leaves the guild and the
rows revert.

**Slice 3. Use this name and picture** (2.9). The preview and apply; the
owner's `picture` attachment at confirm time and for existing links; since
16 December 2026, a before-and-after confirmation in place of the one Undo,
with the replaced picture kept in the device's past pictures. *Tests:* apply is an ordinary profile record and nothing else is
written; nickname-only leaves the profile untouched; a hostile `picture`
(oversized, wrong type, with metadata) is refused or cleaned before preview;
no picture is ever attached for an unlinked persona.

Then PERSONAL-INVITES S4 onward, unchanged, producing `invite` evidence into
the table slice 1 built.

### 2.14 Through the live mirror (DISCORD-BRIDGE 15)

Added 16 December 2026. With the mirror on, three things in this section
change, all specified in DISCORD-BRIDGE 15 and reviewed with it:

- **Mirrored rows are archive rows.** The owner's link table maps each
  mirrored persona to its archive author (`personas`), and a Discord author
  with no archive entry becomes one (`mirrorAuthors`, indexes after the
  manifest's). Such an author is claimed, confirmed, declined, unlinked and
  drawn as the member exactly as 2.2 to 2.10 say, because all of it names an author
  index. A claim on a mirror author signs its name and the portrait hash of
  nothing, and, from 2.17, the mirror author's pid.
- **A link reaches live rows** as it reaches archived ones (2.10). The claim
  sheet says, while a bridge is on, that what the account posts on Discord
  from now on will show as the member's too; the claim is that consent. The
  `link_live` record of older builds is relayed and not read
  (DISCORD-BRIDGE 8.5).
- **The bot of 2.12 and 4.2 is the bridge.** A code posted in a mirrored
  channel from the claimed author's Discord account, and not by a webhook or
  a bot, is checked by the bridge against the gateway's author id. The owner
  sees *"Checked by the mirror"* in **Link requests** and confirms with one
  tap. Nothing confirms it for him: the switch *Confirm links the mirror
  checked* made his device sign on a bridge's say-so, and was removed on
  16 December 2026; a value an older build stored for it is ignored. The
  evidence is `hand` with `basis: "bot"`;
  the line reads *"Checked by the mirror from a Discord post and confirmed by
  **Avicenna**"*. Pasting the post (`post`) and the owner's word (`word`)
  stay.

### 2.15 Bots are refused where consent is read **[security review]**

Added 16 December 2026. A link says a person wrote a persona's messages, and
until now the only thing that kept a bot from giving that consent was the
bot interface's list of methods a bot may not call, on the bot's own
machine. A bot not run by this build never consults it. So every honest
reader now refuses, wherever a consent is read:

- a consent by a key the guild **marks as a bot**, or by a **bridge's key**
  (the one in force or a former one), is not stored at claim ingest, its
  table entry is not honoured, and the owner's host does not take its
  invite acceptance;
- a person's key is never linked to a persona the **mirror flags as a bot**
  (the persona record of the bridge in force says `bot`). The owner's own
  device also knows, from his located export, which archived authors were
  bots, and refuses those too.

If the bridge in force flips a persona's record to `bot`, every reader
drops the human link to that author at once; a persona record can change
only so often (DISCORD-BRIDGE 15).

The entry is dropped alone, before the conflict count, as an entry with no
living evidence is (2.4). The table that carries it is still stored and
relayed byte for byte: an edition an older build signed with such an entry
in it stays valid, and older builds still draw what they drew. The owner's
client signs no edition the rule would drop, the member's client signs no
such claim or acceptance, and each refusal says why. A bot marked after it
was linked stops being drawn as the persona on the next read; the rule is
over state every member holds (bot marks fold with governance, persona
records carry the flag), so it needs no record of its own.

A bot persona has no honest home yet: re-homing an old bot as a Concord bot
waits for owner-sent offers, which will let a bot key take only a bot
persona, and only through an offer.

### 2.16 Names are guarded **[security review]**

Added 16 December 2026. The hole is an open name in the history: a newcomer
sets their name to an archived author's that nobody has linked, and their
live rows read as that person's. The guard closes it for every name in the
history, by drawing, not by records.

**The fold.** Two names collide when their folds are equal
(`textnorm.NameFold`), which is only ever compared, never shown. It drops
what shows nothing: format characters (zero-width spaces and joiners, the
direction marks, embeddings, overrides and isolates, tags),
default-ignorable and invisible symbol characters, and every kind of space,
thin, hair and narrow no-break included. Then NFKC; a capital I after a
lowercase letter read as l (MaIik) and any other capital I as i (NEIL is
not Nell); the UTS 39 confusable skeleton before and after full case
folding (ß is ss); combining marks dropped after Latin, Greek, Cyrillic,
Arabic and common bases but kept after scripts whose marks are letters
(Thai, Devanagari, kana); the Arabic letters writers vary without changing
a name; and punctuation or symbols at either end (Malik.). The confusables
table is Unicode's, generated into the source
(`internal/textnorm/gen_confusables.go`) and searched by binary search.

**Who collides.** A seated member's shown name (the nickname in the guild,
else the profile name) collides when its fold equals the fold of

- a name in the history, an archived author or a persona the mirror
  publishes, of which the member is not the **confirmed** link (an
  invite link nobody has confirmed does not exempt it: that is the
  unconfirmed state of PERSONAL-INVITES 2.7, now drawn this way);
- the owner's shown name;
- the shown name of an account the guild marks as a bot, or the bridge's;
- the shown name of a member seated earlier.

The holder, the owner and the earlier member are drawn plainly; the
confirmed holder of a name is plain whoever else reads the same, and a bot
is never marked because a person shares its name. *Earlier* is this
device's own order of first seeing each account seated **under the name it
goes by now**: the accounts present the first time it looked share one
rank, a later sighting takes the next, and so does an account whose name
changes, so an early member who renames onto a later member's name is the
later one. Two accounts of one rank with one name are both marked, since
nothing here says which came first. An account that leaves and returns is
seated anew.

**The mark.** Four characters of the account's fingerprint after the name,
in the muted ink of the row's metadata: on rows, in the roster, on the card
and in mentions (a mention names a name, so it carries the mark only when
every member with that name is marked). It accuses nobody; it only lets two
people with one name be told apart. It replaces the *unconfirmed* chip.

**The words** are on the card: *Not the **Malikovnikov's Rule** who wrote
here before the move.*, *Not the guild's owner, **Avicenna**.*, *Not the
bot **Binary**.*, *Not **Sam**, who was here first.* The owner's, the bot's
or the earlier member's name opens that account's card; an archived name is
drawn strong, and its own card is one tap away on its rows.

**Nicknames are refused** with the reason, as they are typed and on save,
by the member's client and for a moderator renaming someone. A profile name
is global and is never refused; the profile editor says in which guilds the
mark will follow it. A nickname another client sends is not refused on
arrival: it is drawn with the mark.

**Cost.** The history is folded once per change of this guild's archive,
table, bridge or persona records, one build at a time, and a persona record
is verified once per sequence number: 7 ms for 4,096 authors on a desktop,
including the link view it reads. A name's fold is remembered by its
string, and a peer's profile name is held to 64 bytes as our own is. A
roster of 300 is judged in about 0.4 ms, and each row reads its member's
guard: nothing is computed per row drawn. During a mirror's first sync of
2,000 personas, a roster refresh after each record costs 2.4 ms, where the
first build of the guard took 45 ms. The link view the guard reads used to decode and
verify the archive's manifest on every call (2.8 ms at 4,096 authors); it
now keeps the manifest it verified beside the hash of the bytes it verified,
and takes 0.17 ms.

Pictures are not compared: a perceptual match is a guess, and one changed
pixel defeats an exact one.

### 2.17 Persona ids, consent v2 and the chained table **[security review]**

Added 16 December 2026, slice 2 of the design that replaces this document
(its 4.2, 4.3, 4.5 and 11.2). It closes a hole in 2.2 found in review: the
claim signs a name and a portrait hash and no persona. A mirror author has
a pid and a name and no portrait, and the check at claim ingest and on the
table compared only name and hash, so two mirror authors with one name, or
two archive authors with one name and portrait ("Deleted User"), were one
consent, and an owner could move a member's acceptance from one to the
other.

**Ids.** The table gains `ids`, one `{author, pid, c}` for every archive
author the owner's author map (2.11) names:

```
pid = HMAC-SHA256(k, "concord-bridge-persona/v1" | "discord" | server id | user)[0:16]
r   = HMAC-SHA256(k, "concord-persona-salt/v1"   | "discord" | server id | user)[0:16]
c   = SHA-256("concord-persona-commit/v1" | r | "discord" | server id | user)
```

every field length-prefixed. `user` is the Discord user id, or `name:` and
the name for an author the export gave no id. `k` is derived on the owner's
device from the account seed (HKDF-SHA256, info
`"concord-persona-key/v1" 0x00 guild id`), so every device of the owner's
account makes the same ids and nothing else can. `r` is never published in
this build; a later proof from Discord publishes it, and every client then
checks that the account opens `c`. A mirror author's pid is the bridge's,
in `mirrorAuthors`. A pid or an author named twice gives no pid to either.

The owner's device adds the ids in its next edition: after an import or a
**Locate**, or when he opens **Link requests** or **Mirrored authors**. A
device without the author map carries the ids the table has and adds none.
A new owner's edition keeps the ids of the archive it is for.

**First seen, kept.** Every client keeps, for each signer and each archive
the guild holds, the slot it first accepted for each pid (in `ids`, in
`personas`, and in `mirrorAuthors`), and, for each signer, the first
commitment for each pid. An edition that moves a pid to another slot, puts
another pid in a held slot, changes or drops a held commitment, or gives one
pid two commitments is not taken; the check and the edition's storing are
one transaction. The device counts such refusals and keeps the last one's
seq and reason, which `ChronicleLinkFork` reports beside a fork. An edition
that leaves ids out is taken, and the links bound to them stop drawing there
until ids come back: the safe direction, and what an owner's older build
does when it signs. Every owner's edition for the archive it holds carries
`ids`, `personas` and `mirrorAuthors` as they are, whoever signed the last.

What this holds, exactly. Within one archive, once a client has taken an
edition, the owner cannot move a pid to another author or slot, give a slot
another pid, or change a pid's commitment, on that client. What it does not
hold: the owner can lie about the mapping on the day he first publishes it,
as he can in the archive; a client that first sees the table later takes
whatever the table says then; slots are per archive, so a re-import starts
them afresh, and an owner who imports again may put a pid at any author of
the new archive (the commitment stays fixed across the import); and the
rule is per signer, so a new owner starts afresh too.

**Consent v2.** A member's client signs, when the table gives the persona a
pid,

```
"concord-persona-consent/v2"
guild id (full) | pid (16 bytes) | author name as shown | SHA-256 of the portrait as shown (or of nothing)
| consent id (16 bytes) | account pubkey | time (unix seconds, 8 bytes) | offer id (16 bytes, or empty)
```

beside the v1 claim string of 2.2, with the same id and time. In the v1
string the typed Discord username, which the sheet no longer asks for, is
replaced by `~` and the pid in hex. The claim record carries `pid` and
`sig2`; a build before this one reads neither and verifies `sig` as it
always did. A client stores a v2 claim only if `sig2` verifies, the v1
string carries the same pid, and the held table gives the claimed author
that pid.

**Evidence.** The owner's device writes the confirmed claim as `hand`
evidence, as before, with `accept2` (the v2 signature) and `name` and
`portrait` (what the member signed) beside it. Every build reads the v1
signature. This build honours a piece whose v1 string carries a pid only
for an author the table gives that pid, under the name and portrait the
member signed; it honours a piece that carries no pid (every link made
before this build) only under the author's current name and portrait, as
before, and never with `name`, `portrait` or `accept2` set. Stripping the
v2 fields therefore does not free a v2 consent from its pid. The kind
`consent` is a piece on the v2 signature alone; this build honours it, an
older build does not know the kind and draws the persona with its old name.
A `consent` piece is withdrawn by the `hand` unlink of its id.

**Re-import.** The import keeps each account's pid and commitment (by its
author-map user) and carries a link by pid before it tries name and
portrait. A renamed author keeps its link if its evidence is bound to
the pid; evidence from before this build still needs the same name and
portrait. A pending v2 claim follows its pid into the new archive.

**The chain and forks.** Each edition names the content id of its signer's
previous one in `prev`. Two editions by one signer at one `seq` are a fork.
A client that sees both keeps the pair as a record,

```json
{ "v": 1, "guild": "<id>", "a": <table>, "b": <table> }
```

the one with the smaller content id first, gossips it (meta type
`link_fork`, and in sync beside the table), and while the table it holds is
at that seq draws only the links both editions hold, for the same author and
key. It logs that two tables were signed, and `ChronicleLinkFork` reports it;
the owner's screen for it comes with People (slice 4). A later edition ends
the fork's hold on drawing; the record stays.

**The bridge's map waits for Apply.** Adoption now fixes something for good,
so the map of archive authors from any bridge, the hosted one included,
waits for **Apply** under **Migration → Mirrored authors** (DISCORD-BRIDGE
15.2). New mirror authors from a hosted bridge are still added without
asking.

**No unbound consent on a twin.** A member's client signs no claim without a
pid for a persona another persona of the archive or the mirror could pass
for (the same name and portrait hash), and none for an author whose pid the
table gives to another author too: the owner can withhold ids, sign from an
older build, or give two twins one pid, and a consent with no pid binds only
a name and a picture. The refusal says the owner has to publish ids first.
Links already made that way still draw (see below).

**A fork of one's own.** When two devices of the owner's account sign one
seq, the owner's device that finds the fork publishes the next edition by
itself, which ends the fork's hold on drawing.

**Upgrading.** Nothing signed before this build is re-signed or invalidated.
A link with v1 evidence keeps drawing everywhere. Finding (a) is closed for
links made from v2 claims, among builds that know v2. A link made before,
including one on a twin made with no pid, still draws and stays exposed
until its member consents again (*Let everyone check this link*, 2.18). Also
open: a personal invite's acceptance (PERSONAL-INVITES 1.5) is still the v1
string, which binds the Discord account and the author's name and picture
but no pid; consent v2 replaces it in slice 5. An older build relays every
new field byte for byte, draws a v2 client's link from its v1 signature,
and drops an entry with only v2 evidence.

**Spike S3, run against 0.69.21** (`scripts/compat-0.69.21.sh`). A table
with `ids`, `prev` and the v2 evidence fields is taken by 0.69.21, served by
sync and the meta lane byte for byte, and its link drawn from v1. A v2 claim
is stored and served byte for byte. An entry with only v2 evidence is
dropped and its table relayed byte for byte. A fork record on the meta lane
or in a sync payload is ignored. A governance op of an unknown type with a
pid in `RoleID` is kept, verified, folded to nothing and relayed with its
signature intact; no build since the governance fold (0.4.0) checks the
shape of `RoleID` or keeps a list of op types.

**Cost.** The cached link view no longer reads the table's bytes to check
its key. With 200 links (`BenchmarkLinkView*`): a cached read 59 µs in
0.69.21, 26 µs now; an archive page's links 118 µs, 81 µs; rebuilding the
view after a change 8.8 ms, unchanged for v1 links and 9.7 ms for v2 links
with ids, one signature check per piece as before.

### 2.18 Slices 3 and 4: the register, People, the clean row and the cards

Added 16 December 2026: slices 3 and 4 of the design that replaces this
document. Slice 4 (its 4.6, 8.2, 8.3) gives the owner a register of which
old names may be asked for, and **People**, his page for all of it; it
decides who may be shown as whom and took the security review. Slice 3 (its
6, 7.3) changes how a brought-over row is drawn and what the cards say; it
adds no record and decides nothing about who is shown as whom.

**The owner's decisions, 16 December 2026.** The owner adopted every
recommendation of the design's decision list:

| | Decision | Adopted |
|---|---|---|
| D1 | How an old message is marked | The dotted time and nothing else. "Imported", "imported as", the link mark and the source's logo leave the row; the old name is one tap away. This reverses the condition of 2.10 that the archive's name is always on the row |
| D2 | Run the small link service | Yes, after a one-day test of the four facts about Discord it leans on (spike S1). The privacy page gains one sentence |
| D3 | Lost-account links and what that account posts later | Shown as the member straight away; the old account is sent a notice and can press **Not me**; the sheet warns when that account still posts |
| D4 | The old account's **Not me** | Ends the link and the owner cannot override it; only a fresh **That's me** brings it back. A third way a link ends, beside the member's leaving and the owner's unlink |
| D5 | May members ask | Yes: anyone seated may tap **This was me**; bots and deleted accounts are held back, and the owner may hold back any name |
| D6 | Is "closed" or "in memory" final | Never reopened, by anyone. Ships last |
| D7 | Links confirmed without the owner | No standing switch; one tap per request and one line for everyone the old account already confirmed |
| D8 | Where the app says "Discord" | Only where someone must act there or agrees to something that happens there: the owner's wizard and Mirror page, the instruction to post or press, the consent about mirrored posts, the composer of a two-way channel. Everywhere else: "before the move", "the old guild", "the old account", "the mirror". No logo anywhere |

Slice 3 builds D1 and D8, and slice 4 builds D5 and D7 (the register's
`mode` and the one-tap and batch links); D2, D3, D4 and D6 are built by the
slices that own them.

#### The register and People **[security review]**

Added 16 December 2026, slice 4 of the design that replaces this document
(its 4.6, 8.2, 8.3 and 11.2). The owner keeps, inside his signed table, which
names of the history a member may ask for, and his page for all of it is
**People**.

**The register.** The table gains `custody`, kept as the bytes it arrived
as:

```json
"custody": { "mode": "ask",
  "entries": [ { "pid": "…", "base": "held", "kind": "bot", "since": 1797120000 } ] }
```

A name's base is `open` (a seated member may ask), `held` (nobody may ask)
or `retired` (nobody, ever; written by a later build). `mode` says what a
name with no entry is: `ask` (open) or `handed` (held). `kind` comes from a
fixed list (held: none or `bot`; retired: `closed` or `memorial`), so the
owner publishes no words about a person. `offer`, `roles` and `keeps` are
carried for later builds; an entry with an offer reads as closed to everyone
until a build can tell its addressee. Entries are keyed by pid, so a name
with no pid follows the mode and cannot be held on its own.

Every client reads it the same way, and every rule is a refusal:

- a request on a name that is not open is **not stored**, at claim ingest,
  on the member's own client before it signs, and in the pending set when
  the register closed the name after the request arrived; the owner's
  client never confirms one. A personal invite is the owner handing a name
  out, so it is refused only for a retired or offered name; holding a name
  cancels the invites still out for it, switching the mode to `handed`
  does not. The owner's own consent passes on a held name only: a
  retired or offered one is closed to him too. The re-consent of a link's
  own member passes on any name but a retired one;
- under a standing fork a name is closed if either edition closes it, and
  the edition that settles the fork keeps the stricter register;
- a deleted account the table gives no pid reads held on every client;
- while the guild's owner has changed and the new one has published no
  table, every name reads closed: a request is refused or hidden, and the
  new owner's device declines nothing by itself. The window ends with his
  first edition, which is his act, since a new owner's edition carries the
  register and the ids but none of the former owner's links;
- a pid named twice, or by a malformed entry, reads as **held**; a
  register that cannot be read, or names more than 2,048 entries or 64
  offers, holds **every** name, and costs the table nothing else: its links
  are taken and drawn as before;
- **holding does not void a link.** The register is read only where a
  request is; only the member's withdrawal or the owner's Unlink ends a
  link.

**The owner's acts.** **Hold back** and **Release** write an explicit entry,
so a name the owner chose keeps its state when he changes the mode. Holding
declines, in the same edition, the requests waiting on the name; going to
`handed` declines the requests on every name it closes. Each change writes
an audit-only line to the moderation log, with the pid in `RoleID` and the
name in `Name`, fields every build relays: `persona_hold`, `persona_open`,
`persona_mode` (and `persona_offer`, reserved). Only the owner's line is
valid. `link_add` and `link_remove` now carry the pid in `RoleID` too.

**Defaults.** The owner's device gives a table with no register one with
mode `ask`, and holds every name its author map or the mirror marks as a
bot (`kind: "bot"`) and every deleted account ("Deleted User") that the
register does not name yet, with a line each. Which mode a guild starts in
is the owner's decision D5; both are built behind the one field.

**A request from an older build.** 0.69.22 shows *This was me* on a held
name and stores the request; its member waits. The owner's device, finding
such a request (at ingest or in its pending set), declines it in its next
edition, gathered for a moment so a burst is one edition. Nothing else is
needed: the decline spends the request on every build. It cannot be used to
fill the declined list: an account with its eight fresh declines is refused
before the register is read, and gets no further one; at most four of one
account's requests wait in the queue; and these declines never take the
last 64 places, which are kept for the owner's acts. The owner's own
**Decline**, **Link** of one of several askers, and **Hold back** are never
refused for a full list: the oldest declines make room. A decline that
leaves the list stays spent on every device that saw it, the owner's among
them, so its request cannot come back to him.

**The ban that holds.** When a ban arrives, from the owner or a moderator,
the owner's device publishes an edition without the banned account's
entries and with their names held, and writes `link_remove` and
`persona_hold`. A ban whose edition never came (the device was off, or the
publish failed) is swept the next time a table arrives on the owner's
device or People opens. Holding a name, by hand or by a ban, also cancels
the personal invites still out for it. The ban dialog says so before it is signed: *Their name comes
off the messages written as …, and that name is held back.*

**Link one, decline the other.** Two members ask for one name: **Link** on
one (`ChronicleLinkPick`) declines every other request on it in the same
edition. The declined member reads *Avicenna linked this name to someone
else.* A plain confirm still refuses while another asks.

**The batch link.** *Link the 12 the mirror checked* links, in one edition,
every request the mirror checked (2.14) whose name nobody else asks for,
that nothing stands against, on an open name, the owner's own excepted. It
is his act, once for the lot; nothing links by itself. The design's wording
(*the old accounts confirmed*) waits for Discord's own signature (slice 6);
until then the line says who checked.

**History and the log.** A line in the moderation log names the name its
pid has in the history, not the name the line carries. A name's **History** is the log's lines for it, in
sentences, oldest first: by pid, and, for lines written before pids were,
by name unless another name reads the same. It is on the name's sheet and
at the foot of its card, for every member. Declines are not in it: a
request is drawn only for its member and the owner, and a public line would
publish who asked. Every client compares the register with the log: an
explicit entry with no line, a line the register contradicts, or a mode
with no matching line, standing for two minutes (an edition and its line
travel apart), is said on People and above the moderation log: *The register
and the moderation log disagree about deuterium.* The two minutes count
from when the device first saw the disagreement, which it records whenever
a table or a name's line arrives and keeps across restarts. Also flagged: a
retired name with no retirement in the log, an offer with no line reserving
it, an entry for a pid no name of the history has, and a register that
cannot be read (every name is then held, and People offers to publish it
again).

**People.** Guild settings, **People**, the owner's only:

- the mode as one sentence, its bold words the control: *Members **may
  ask** for their old messages.* / *I **hand out** old messages myself.*;
- **Waiting for you**: requests (his own first), holders who left, the batch
  link, a fork of his tables (*Two tables were signed at edition 41…*, with
  **Publish the next edition**), editions this device refused for their ids,
  and a register that disagrees with the log;
- **Everyone**: every name, with its count and one right-hand word (a
  member's name, *you*, *held*, *asks*, *left*, *bot*, *closed*, *in memory*,
  *offered*, or nothing), searchable, **Select** for **Hold back** and
  **Release** on several. Only the rows on screen are drawn, and portraits
  are fetched for them alone;
- a **name's sheet**: one sentence of state and the acts it allows (*Nobody
  has this. Members may ask.* · **Hold back**; *You are holding this back.* ·
  **Release**; ***Malik** asks. No word from the old account yet.* · **Link
  on my word** · **Decline**, or the pasted post, after which the button
  reads **Link: I saw that account post this**; ***Layla** and **Omar** both
  ask.*, each with **Link**; ***Malikovnikov's Rule** is **Malik** since 13
  December; …* · **Unlink**), then **History**.

Link requests and the links in force left **Migration**, which keeps the
export and the mirror's authors. **Give to…**, **Move**, roles and
**Retire…** are later slices.

**Let everyone check this link.** A member whose link rests on a consent
with no pid, while the name now has one, is offered this on their own card.
It is not offered, and not folded in, on a link that rests only on an
invite nobody has confirmed: there the owner decided nothing, and a
re-consent is an ordinary request. It signs consent v2 for the link. The
owner's device adds it to the entry in its next edition by itself, keeps it
out of his queue, and records it as his confirmation was: its date, its
basis and post, and in `of` the claim id that confirmation was made on,
whose code the post carries. It never drops a piece to make room; an entry
of four waits for one of its pieces to be withdrawn. Once the link rests on
the bound consent, the member's device withdraws, with the member's own
unlinks, which every build honours, every pid-less consent of that name and
portrait it ever signed: the pieces the table carries and the claims in its
own log that the table does not. One consequence is intended: a member
linked to two names with one name and picture (two "Deleted User" twins)
signed one kind of consent that fits both. Binding the first withdraws
that consent everywhere, so the second twin's link, still unbound, ends
with it; the member asks for the second name again and is bound to it by
its own pid. From then the owner cannot move that consent to a twin, on any
build: the unbound piece is dead everywhere, and the bound one names its
pid. Old builds draw the link from the new v1 signature, as for any v2
claim.

**Ids on a large history.** A table holds 384 KiB. An edition gives as many
new ids as fit with 96 KiB left for links, the register and the declines,
whenever they would take that room, not only when the edition would not fit
at all; bots, deleted accounts and twins get theirs first, then the rest in
author order, and the rest wait: about 2,300 authors get ids, and People
says how many names have none (they follow the mode and cannot be held one
by one). Before this, an archive with more than about 3,000 authors could
publish no edition at all once the author map was located.

**A device of the owner's on an older build** signs editions with no
register. His current device, taking such an edition of his own account
after one that had a register, publishes the register again (the stricter
of the two, if the older device's edition somehow had one) and People says
so. The pending restore is kept until it has run, so a restart in between
loses nothing. A merged register that would name more than 2,048 names
keeps the first 2,048 and switches to `handed`, so the rest read held.

**Bots.** Every owner act on the register and the links is closed to bots,
**Decline** and **Unlink** included.

**Older builds** (`scripts/compat-0.69.22.sh`). 0.69.22 takes a table with
a register, serves it by sync and the meta lane byte for byte, and draws its
links; so for a register of any shape. The audit lines are kept, verified,
folded to nothing and relayed with their signatures intact.

**Cost.** The log's lines for names are read through the service's
signature cache and kept per governance generation: 18 ms cold on a log of
5,000 lines (217 ms when every signature was checked again), under a
microsecond warm. People on 4,096 names with 64 links and 32 requests: 22 ms in the
core (`BenchmarkChroniclePeople4096`); in the browser, from the call to the
first rows drawn, about 95 ms, with 22 rows in the page whatever the count.
The link view an archive page reads is unchanged (84 µs for 200 links).

**Open.** On a new owner's device, opening People or Link requests runs
the id check, which publishes an edition, and a new owner's edition carries
the register and the ids but none of the former owner's links: those links
end until each is confirmed again. This predates the register. A later
slice fixes it: the new owner's first edition carries the former owner's
confirmed links.

#### The clean row and the two cards

Every rule of 2.10 to 2.17 and of the register stands: the row only says
what the core decided (`link.look`).

**The row.**

| Row | Face and name | Name ink | Time | Else |
|---|---|---|---|---|
| Live, signed by a member | the member's live face and name | role colour or normal | plain | as before |
| Live, signed by someone who has left | their name | quiet | plain | as before |
| Brought over, drawn as a member (2.10) | the member's live face and name | the member's ink | dotted | the name guard's mark when it applies (2.16) |
| Brought over, any other state | the old portrait and name | quiet | dotted | a bot tag where the author was a bot or webhook |

*Quiet ink* is the secondary text colour, with the portrait at full
strength: full ink is someone you can open, quiet ink is someone not here
now. The old role colour is no longer drawn on archived rows, nor the old
roles on any card: a colour would say "has a role here". The archive's body
text takes the live row's ink; the dotted time is the mark, not a dimmer
paragraph.

**The dotted time.** The time of every head line of a brought-over row is a
button underlined in dots (`.prov-time`, a global rule with `!important`, so
no theme pack, density or setting can take it off). Hover says one sentence;
a tap opens it as a quiet line under the head line; on a phone it is the
first line of the long-press sheet; a screen reader hears it, shortened, as
the time's label. The old name is in all of them, in every state.

| Row | Sentence |
|---|---|
| Archived, quiet | *Written as **Malikovnikov's Rule** on 12 March 2021 at 14:02, before the guild moved here. Brought over by **Avicenna**. Not signed by a member.* |
| Archived, drawn as a member | *… Brought over by **Avicenna**, who links that name to **Malik**. **Malik** accepted the link but did not sign this message.* |
| Mirrored, quiet | *Written in the old guild as **Malikovnikov's Rule**, today at 14:02. Copied here by the mirror. Not signed by a member.* |
| Mirrored, drawn as a member | *… Copied here by the mirror. **Avicenna** links that name to **Malik**, who did not sign this message.* |

"Brought over by" names the archive's signer; "links that name" names the
guild's owner. A link the rows do not draw (unconfirmed, conflicting, its
member gone) is not mentioned: the row reads as quiet. The sentence is
composed only when it is read (`lib/provenance.js`; the tooltip action takes
a function), so drawing a row costs one short label.

**Groups break on provenance.** `continuesGroup` refuses to join a mirrored
row and a signed one in either order, whoever they are drawn as, so the head
line and its time are drawn again; in a two-way channel, where a member's
signed and mirrored messages alternate, that is what makes the mark
dependable. Archived runs also break between two authors who share a name
(`archiveRunStarts` compares the author index).

**No reaction of its own.** A brought-over row offers the reader no
reaction (the design's 6.2 item 6, decided by the owner on 16 December
2026): the toolbar, the menu and the phone's long-press sheet leave out the
quick reactions and the picker, and the pills it carries (the old guild's
counts, and members' reactions an older build allowed) are read, not
pressed. Reply and quoting stay. This is the client's offer
(`offersReactions` in `lib/mirror.js`); the core still takes a reaction a
modified client sends, as it takes any member's.

**The seam** is one line, *Moved here on 12 December 2026* (the archive's
`created`), with the owner's archive label and its span in the tooltip.
**Inside the archive** the control that returns to the present reads *From
the archive · March 2021 · Jump to now*, the month of the archived row at the
top of the feed (one binary search per scroll event).

**Away from the channel** the byline is written in full: a search hit and an
archived pin read ***Malik** · from the archive*; a live search hit, a pin and
a notification of a mirrored row read ***Malik** · via the mirror* (`fullByline`
in `lib/mirror.js`).

**The line a link draws.** Every member's client draws one system line in
the guild's first channel, where join lines go, at the time the owner
confirmed a link: ***Malik** wrote here as **Malikovnikov's Rule**.* Lines
next to each other are one line (*Malik wrote here as …, Sara as …, and 3
more.*). It is read from the owner's signed table for every link the core
draws, so nothing is sent, nothing can be forged apart from the table, and a
link that stops drawing takes its line with it as its rows go quiet. It is
placed only inside what the feed holds (at or after its oldest loaded row,
or anywhere once the channel's start is loaded).

**The cards.** A name drawn as a member opens that member's ordinary profile
card, which carries one line in small type with no rule, icon or heading:
*Also wrote as **Malikovnikov's Rule***. Opened: *12,345 messages · 2021 to
2026*; *Linked by **Avicenna** on 13 December 2026*, then the line for how
(*Avicenna saw the code posted from the old account.* for `post` and `bot`;
*Given to **Malik** by **Avicenna** on their own word.* for `word` and an
invite the owner confirmed; *The old account confirmed this on …* for an
invite confirmed there; *Avicenna's own.* for `self`); **See the post** where
one was recorded. The member has **Use my old picture** and **Take me off
these messages**; the owner, **Unlink**. A bystander sees the line only for
links the rows draw; an unconfirmed link, or one whose member left, is shown
to its member and the owner alone.

Every other old name opens the three-line card:

> [portrait] **Malikovnikov's Rule**
> Wrote here before the move. Not a member.
> 12,345 messages · 2021 to 2026

with at most one action: **This was me** (a seated member, the name open),
the line to post with **Copy** and **Withdraw** (the asker, until the link
service exists), **This is me** · **Manage** (the owner), nothing for a bot.
A name only the mirror knows reads *Writes in the old guild. Not a member.*
(or *Wrote*, once it has left there). The count comes from a new core call,
`ChronicleAuthorStats`, which counts each author's messages and first and
last dates over the archive's pages this device holds, once per page; it
is shown only when every page is held, so it is never a number that is too
small. *Manage* (the owner) and *History*, the log's lines for that name in sentences, close the
card (slice 4).

**Use my old picture** opens the ordinary profile editor with the old
name's picture filled in, read and cleaned by the core as before
(`ChronicleLinkLookPreview`: the owner's full-size attachment, else the
archive's portrait). Save is the confirmation; the replaced picture goes to
past pictures as any replaced picture does. **Use this name and picture**,
its preview, its ticks and its second screen (2.9) are removed, and
with them the core's `ChronicleLinkUseLook`.

**Channels.** A moved channel is a channel: the mirror's chip leaves the
header. While the mirror is healthy nothing is said; otherwise one plain
sentence where the chip was: *The copy is 2 hours behind.*, *Paused by
Avicenna on 14 December.*, *Ended on 2 January 2027.*, *The copy is catching
up.* The channel list's mirror row is the owner's, shown only while
something needs him. A read-only copy's composer reads *The conversation is
still on Discord. This is a live copy.*; a two-way channel's placeholder
reads *Message #general · also sent to Discord, outside encryption*.

**Words.** The member-facing words follow D8: the guild menu's item is *My
old messages*; the claim sheet says *wrote in Benzene before the move* and
that the old name stays one tap away; *Leave this persona* is *Take me off
these messages*; the personal-invite sheet says the old messages keep their
old name until the link is confirmed (the guard's mark of 2.16 is what
marks a colliding name).

**Spike S5.** Asked: can the nickname path refuse a name with a reason, and
is a departed member's name already dimmed on live rows? The first was
answered by slice 1: the nickname field and a moderator's rename refuse a
colliding nickname with the reason, as typed and on save (2.16). The second
was no: a live row of someone who had left drew their name in full ink, the
same as a member's. This slice draws it in quiet ink, in a guild whose
roster is loaded, so there is one rule for every row.

**Spike S6: cost.** Measured with `scripts/e2e/specs/perf-scroll-archive.spec.mjs`
on a generated archive of 40,000 messages from 63 authors in one channel,
three of them linked, read by the owner on a phone-sized page with the CPU
throttled (Chrome's CPU throttling, a stand-in for a slow phone). The page
scrolls up from the seam 300 pixels a frame until it has passed 1,500
archived rows; each line is three runs, 0.69.22 against this slice, on the
same machine.

| CPU | Build | Time to 1,500 rows | Frame p50 | Frame p95 | Frames over 50 ms | Long tasks |
|---|---|---|---|---|---|---|
| 4× slower | 0.69.22 | 11.14–11.23 s | 16.7 ms | 22.8–23.2 ms | 12–13 | 590–670 ms (10–11) |
| 4× slower | slice 3 | 11.18–11.21 s | 16.7 ms | 20.4–21.1 ms | 11–13 | 220–390 ms (4–7) |
| 6× slower | 0.69.22 | 12.10–12.52 s | 16.9–17.2 ms | 32.6–35.5 ms | 14–16 | 1.01–1.19 s (12–14) |
| 6× slower | slice 3 | 11.94–12.23 s | 16.8 ms | 28.0–31.9 ms | 12–15 | 0.88–1.07 s (12–14) |

Scrolling the archive is no slower; it is a little faster, because a row
now draws one button with a short label where it drew a chip, a link mark
and two words, and composes its sentence only when it is read. The time to
1,500 rows is set by paging (a page of 100 rows per fetch), and the frames
over 50 ms are the frames a page lands in, in both builds. Breaking groups
on provenance costs one comparison per row. The folded name map behind the
guard was measured with slice 1 (2.16): one lookup per drawn name.

### 2.19 Slice 5: spike S2, and the plan for offers

Added 27 December 2026. Slice 5 of the design that replaces this document
(its 4.7 and 11.2) hands a persona to an account by a blind offer: the table
carries `to`, a commitment to the addressee, and `seal`, the 16-byte offer
id sealed to the addressee's account, which only that account can open.
Spike S2 asked whether a seal can be made from the owner's device with no
interaction.

**Spike S2, run 27 December 2026** (`internal/mbxseal/spike_s2_test.go`).
Yes, with the mailbox seal, not the sealed welcome. The sealed welcome
(`internal/pqwelcome`) seals to a one-use offer the joiner makes with each
key package, so it needs the addressee to have spoken first. The mailbox
seal (`internal/mbxseal`, version 2) uses the same hybrid construction
(ML-KEM-768 and X25519 through `internal/hybrid`) to a key pair derived from
the account seed: every device of the account holds the same pair, and every
device publishes its public half in an advert signed by the account key,
which travels in profile announces and so already reaches the owner for
every member he shares a guild with. The owner checks the advert against
the account key the offer names and seals to it; the member's other device,
which never sent an advert, opens it; another account does not. Measured: a
seal is 1,165 bytes, so the table's 64 offers take 72 KiB of its 384 KiB;
64 trial openings, the most one edition can ask of a member, take 21 ms on
this desktop.

What this changes in the design: `seal` names the mailbox seal, version 2.
A member whose advert the owner has not seen (no profile announce yet, or a
build from before the hybrid mailbox) gets no seal: the offer waits until
an advert arrives, and the owner's sheet says so. There is no version 1
seal for offers; a classical seal recorded in the table would stay open to
a recorder for as long as the table is kept.

**The build, in steps.** Each step is one commit with its tests; the slice
ships after the last and one security review pass, as the design's 11.2
requires. Estimates are working hours for one builder, already multiplied
by the measured ratio of actual to estimated time on this project's
recent slices (about 1.3).

| Step | What | Tests | Estimate |
|---|---|---|---|
| 1 | Offer record in the table: `offers`, at most 64, each `{to, seal, pid, at}`; the commitment and the seal; 90 days in force; relayed byte for byte by older builds (S3) | golden vector for `to`; a seal for one account does not open for another; an offer past 90 days is not in force; table size at 64 offers | 5 h |
| 2 | The member's device: trial-open the seals of each new edition, keep its own offer, show it; **Accept** signs consent v2 with `offer id = o`; **No thanks** gossips `{guild, to, mac}` | no key but the addressee's satisfies an offer; the table before acceptance does not let anyone with the member list find the addressee; a decline is unreadable and unforgeable without `o` | 6 h |
| 3 | The owner's device folds a satisfying consent into the next edition by itself | the link exists only once an edition carries it; a consent for another offer is not folded | 3 h |
| 4 | **Give to…** for a member (an offer) and for someone not here (a personal invite for the persona, confirmed by the four digits read back to the owner); **Move** as one edition; take back and restore | a move is one edition; take back then restore returns the earlier link; a forwarded invite does not carry a name without the digits | 8 h |
| 5 | Roles at confirmation, with the permission tick and take-back | an unconfirmed link grants no role; a role that gained a permission after the offer waits for the owner; the member's leaving takes no role back | 5 h |
| 6 | The member's sheet and its one quiet line; the owner's Give to… and Move sheets; before/after pairs | e2e on three peers: offer, accept, the link drawn everywhere; decline leaves nothing visible to others | 8 h |
| 7 | Security review (one pass), fixes, release | the review's findings | 4 h |

About 39 working hours in all: five working days for one builder, or two
to three calendar days with builders working in turn.

**As built, first version (27 December 2026).** Steps 1 to 4, 6 and 7.
Step 5, roles at confirmation with the permission tick and take-back, is
deferred to a follow-up. Until it lands, a link made through an offer or
through a name given by invite grants no role and no permission by
itself, confirmed or not, and the owner gives roles the ordinary way
afterwards; a Move takes no role back. Decisions taken in the build:

- The offer rides on the name's register entry (`custody.entries[].offer`,
  `{to, seal, at, via}`) rather than in a list of its own, so a build that
  knows the register and not offers reads it as closing the name to
  everyone, which is the safe direction. A malformed offer voids its
  entry, as any malformed entry does: the name reads as held.
- The seal holds a 16-byte secret `s`, not the offer id: the mailbox
  envelope, version 2, exactly 1,165 bytes; any other length or a version
  1 envelope is refused, and the member opens it with the version 2 path
  only. The offer id is `o = HMAC(s, "concord-persona-offer-id/v1")[0:16]`
  and the decline's tag is keyed by another key derived from `s`, so the
  acceptance, which publishes `o`, does not let anyone forge a decline
  (security review, finding 1). `s` is derived from the owner's persona
  key, the pid, the addressee's key and the offer's time, so every device
  of the owner can make it again to check a decline, to tell the owner
  whom an offer is for (the table never says), and to fold only offers his
  account made: an offer a former owner left in the register is never
  folded by the new owner's device.
- The table's reserve beside the ids grows from 96 to 160 KiB, since 64
  offers with their seals take about 106 KiB.
- A link folded from an accepted offer is hand evidence, basis `word`,
  read by every build, with the member's v2 signature over the offer id
  beside it (`offer`); a build that knows offers checks that signature.
- No thanks is gossiped as `link_offer_decline`, its commitment and tag
  sealed (mailbox seal, version 2) to the owner's account, so other members
  see only that the member sent a sealed record, not which offer it
  answers. Only the owner's device opens and checks it and nobody stores
  it. The member's device sends it again with each edition that still
  carries the offer. A decline that arrives after an acceptance the
  owner's device holds leaves the link standing. The member's other
  devices learn of the decline only when the offer leaves the register.
- A consent that cites an offer is kept only while that offer is in force:
  with the offer taken back it does not become an ordinary request.
- Give to... is refused while the name has an offer, a waiting offer or an
  invite out; a waiting offer and a moved link are kept 90 days at most,
  and a moved link is forgotten once the name is linked to its new holder.
- **Give to… someone not here** holds the name and mints a personal
  invite for it that confers no role (`noRoles` on the invite row, kept by
  a re-issue), confirmed by the four digits as every hand invite is. The
  design's `via: "invite"` offer is read (it closes the name and no
  consent satisfies it) but not made. Names with no export id, such as a
  mirror-only name, are given by inviting the person to the guild first
  and then giving them the name.
- A Move keeps the entry it took off on the owner's device, so Take back
  then Restore puts the earlier link back as it was, with its holder's own
  signatures for every client to check again.

## 3. Onboarding

Benzene's final export and import are done, and no claim window was run
before them. For Benzene, steps 2 to 4 below are history and every link is
made by step 5: the hand-confirmed claim of section 2 now, the personal invite
when it is built. The order below is for a server that has not exported yet.

1. **Announce.** The owner posts the migration in Discord with the pinned
   instructions below, and creates the Benzene guild in Concord.
2. **Claim window**, two to four weeks, once the signed claim line exists
   (2.12). Members install Concord, join with the invite, and post their claim
   in `#concord-link`.
3. **Final export.** The owner runs DiscordChatExporter with media over the whole
   server. Claims posted before this are in it.
4. **Import** from the guild menu, **Import a chat archive**. The report lists the links
   made, the claims refused and why, and any conflicts to decide.
5. **Everyone else** claims inside Concord and the owner confirms by hand
   (2.2 to 2.4).

### 3.1 The invite

A migration invite is an ordinary Concord invite with a landing channel and a
note: *"Benzene, moved from Discord. Your old messages are here."* A new member
lands in the channel where the archive is busiest for them if they are linked,
and in `#welcome` otherwise.

### 3.2 The first screen

Right after joining, a card at the top of the channel:

> **Were you in Benzene on Discord?** Link your account and your old messages
> show as yours. [Link my Discord history] [Not now]

Link opens the list of the archive's authors and, from the one they pick, the
claim sheet of 2.2. Until the owner confirms, the card says the claim is
waiting and offers the code again.

### 3.3 After the link

Once a link exists, the member is shown, once:

> **12,345 of your Discord messages are linked.** Your first was in #salon on
> 25 March 2021. [Take me there]
>
> Your current name and picture now show on them, with the archive's name
> beside it. [Use the archive's name and picture…]

The rows follow the member's profile from then on (2.10). Using the
archive's name and picture is the member's own choice (2.9), and stays
available on their card. Nothing about the member's profile changes without
a tap.

## 4. The Discord side (design only)

### 4.1 Pinned post

In a channel `#concord-link`, read-only except for posting claims:

> Benzene is moving to Concord. To keep your messages as yours:
> 1. Install Concord and join with this link: …
> 2. In Benzene, choose **Link my Discord history** and pick your old name.
> 3. Paste the line it gives you here, from this account.
>
> The line is a short code that names your request and nothing else. Posting
> it here from this account is how the owner knows the request is yours.
> Nothing happens to your Discord account.

### 4.2 Bot

Not in the first build (2.12). A bot, run by the owner, that only reads
`#concord-link`:

- On each message carrying a code, it records the message id and the author
  id Discord's gateway reports, and reacts to show it was seen.
- It appends these to a log the owner's Concord client reads. The client
  matches each code to a pending claim and the author id to the author map,
  which is check 2 of 2.4 made by the gateway instead of by eye. The owner
  still confirms; the basis is recorded as `bot`.
- It needs the message-content intent for one channel, no other permission, and
  holds no Concord key. It deletes nothing, so the post stays visible as the
  evidence the link rests on.

The bot is a convenience. The owner's own eyes are enough for a server of
Benzene's size (63 authors).

## 5. Privacy

- A member who does not opt in stays an archive author: a name, a portrait if
  the export had one, and their messages. Nothing about them is matched,
  inferred or published beyond what the old server's members could already read.
- Posting a code in Discord publishes that the account asked to be linked in
  Concord, and nothing about which Concord key asked. Inside the guild, a
  pending claim is carried to every member's client and shown only to the
  claimant and the owner (2.2).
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

1. Build section 2 in the three slices of 2.13. Slice 1 first: the owner links
   himself and confirms others by hand on the guild already imported.
2. Ship the onboarding card (3.2) and the post-link offer (3.3) with slices 2
   and 3. A link no member is asked to make is a link nobody makes.
3. Build the signed claim line and the bot only for a later server that can
   run a claim window before its export, or if hand-confirming turns out to
   be a burden. For Benzene it will not.
4. Add `anonymise.txt` support to the importer, so the answer to "can I be
   left out" is yes.
5. Ask the owner's exporter (or a small helper) to record channel positions and
   categories next to the DCE export; the importer already honours `position`.

## 7. Review record

Section 2 was reviewed on 13 December 2026. The findings are folded into the
text; the table at the head of section 2 lists what changed. For the code
review of slice 1, the parts that decide who is shown as whom:

- the claim string, and that the name and portrait hash it signs are compared
  with the author the entry points at, by every client (2.2, 2.4);
- that a pending claim changes nothing anyone but the claimant and the owner
  can see (2.2);
- the two things the owner checks by hand, and that the client compares the
  code itself and never by eye (2.4);
- that a hand link is refused while it would be a conflict (2.4);
- that an unlink kills its claim id for good and needs no owner (2.8);
- that linking never writes a profile, and adopting is a separate, ordinary
  profile change (2.5, 2.9);
- the three rules under which a row is drawn as the member, and that the
  archive's name is on the row in every state (2.10);
- that a link never makes archived mentions resolve or archived rows
  interactive (2.1).

Section 1a has not been reviewed. Section 8 is a design for the owner to read
and is not to be built yet.

## 8. Coming back without your keys (design only)

**Not to be built until the owner has read this section and taken the
decisions listed in 8.9.** Nothing in it is implemented and nothing in the
build order of section 2 depends on it.

The case, in the owner's words, condensed: a friend joins Benzene, leaves,
and comes back two weeks later having lost his passphrase, his recovery
phrase and his device. The owner wants to revive at least his Benzene
identity on a new key, and to shut the old passphrase, phrase and device out
of it. He also saw the problem: whatever lets him do that lets him present
anyone as anyone.

### 8.1 What is possible and what is not

An account **is** its key. The fingerprint, the safety numbers, every message
signature, every direct conversation and every guild seat are that key's.
There is no second copy of it anywhere by design (PERSONAL-INVITES 1.1: no key
is ever issued, copied or escrowed), so when the member has lost the device,
the passphrase and the phrase, the account is gone. FAQ: *there is no one to
ask*. That stays true.

Anyone who could give the account back would have to hold something that
opens it, and whoever holds that can be the member: read their direct
messages, sign as them in every guild. So:

| | |
|---|---|
| **Not possible, ever** | A guild owner, a guild, or "any node that stores the whole history" recovering someone's **account**: the key, the direct messages, the seats in other guilds, the verified marks other people gave it. |
| **Possible, and honest** | The owner **re-admitting a new key as the same member of this guild**, on his own word, visibly, with the old key retired in this guild only. |
| **Possible, and already there** | Getting the **history** back. A re-admitted key receives the guild's history from the members who hold it, as any member does. Nodes that store everything can give back what was said; they cannot give back who someone is. |

On "are guild identities ephemeral": in one sense they already are what the
owner hopes. A seat in a guild is a fact the guild keeps (the roster, the
roles in the governance log), not a secret the member keeps, and the guild
can re-bind it. What is not ephemeral is the key, and nothing here makes it
so. Separate keys per guild derived from the account would not help either:
they are lost with the same phrase.

What re-admission gives the new key that an ordinary fresh join does not is
exactly one thing: **the statement of continuity**. Roles the owner could
grant any newcomer by hand. The statement "this is the same person as that
earlier member" is new, it is the owner's, and it is labelled as his for as
long as it stands.

### 8.2 Re-admission

The friend installs Concord, makes a new account (new key **K′**) and joins
Benzene by an ordinary invite. He is now an ordinary new member. Then:

The owner opens the **old** member's card (the roster keeps members who left)
and chooses **Re-admit under a new key…**, picks K′ from the current members,
and reads a sheet that says what he is about to sign:

> You are telling every member of Benzene that **Malik** (new key `7Q4F …`)
> is the same person as the earlier member **Malik** (key `AB12 …`), on your
> word. The earlier key is retired here and cannot come back. This is shown on
> his card permanently and written to the log. It does not recover his
> account, his direct messages or his other guilds.

He types the member's name to confirm. His client issues one governance op of
a new type, `reseat`, with the old fingerprint in `Target` and the new one in
`Name` (existing fields; a new type is wire-safe). Only the **effective
owner** may sign it; it is not delegable to any role.

What every client does when it folds a valid `reseat`:

| | |
|---|---|
| **The seat** | K′ takes K's seat: the join date shown is the original one, with the re-admission date beside it. |
| **Roles** | K's roles at the time move to K′. K has none. |
| **Nickname** | K's guild nickname moves to K′ unless K′ has set one. |
| **The old key** | K is **retired** in this guild: removed from the group if it is still in it (an ordinary removal commit, so the group re-keys and K reads nothing new), refused at the door from now on, and its sync requests are refused. Retired is not banned and not kicked: `readmit` does not lift it. Only 8.4 does. |
| **His messages** | Rows signed by K stay signed by K and are drawn under K′'s card: one person in the roster, the search filter `from:` covers both keys, and each old row carries a small mark, *sent with an earlier key*. K′ cannot edit or delete them; they are not K′'s signatures. |
| **Links to the archive** (section 2) | Not moved. The consent in a link is K's signature and K′ never gave one. K′ claims the persona again and the owner confirms by hand, in the same sitting; the owner unlinks K's entry first. One mechanism, no exception to "no link without the member's own signature". |
| **Channel access** | Whatever K′'s roles now give, granted the ordinary way. |

What does not move, because it cannot: direct conversations, other guilds,
safety-number verifications (anyone who had verified K sees K′ as unverified,
and the card says why), and anything K sealed for itself.

For builds that do not know `reseat`, the owner's client also issues the
ordinary ops that carry the enforcing half: `remove_member` for K and
`role_assign` for K′. An older client then sees a member removed and a member
promoted, which is true, and misses only the label.

### 8.3 What every member sees

Re-admission cannot be done quietly, by construction:

- it is a governance op, replayed by every member's client from the log; there
  is no other way for the seat to move;
- every client posts a system line in the guild's first channel when it folds
  the op: *"**Avicenna** re-admitted **Malik** under a new key. Earlier key
  `AB12 …` is retired here."*;
- K′'s card carries, permanently and in this guild: *"Re-admitted by
  **Avicenna** on 13 December 2026. Previously `AB12 …`."* It does not age
  out and K′ cannot remove it;
- it is in the moderation log.

A label that says "the owner's word" on something only the owner can know is
the honest form of this feature. A version without the label would be the
impersonation tool the owner was worried about.

### 8.4 If the old key was never lost

The old key may still exist: the owner was fooled, or made a mistake, or the
"lost" device was stolen and is in someone's hands.

K's client learns of the re-admission when its next request to the guild is
refused with the reason and the op. It asks its holder:

> Benzene's owner re-admitted someone else as you on 13 December 2026.
> [That was me, on my new device] [I never lost this key]

**I never lost this key** signs a **contest**: `"concord-reseat-contest/v1"`,
guild id, the `reseat` op's hash, K's public key. K is outside the group, so
the contest travels in the one request a retired key may still make: the door
refuses admission and accepts a valid contest, and the member who took it
gossips it. It proves itself; anyone may relay it.

A contest does **not** undo anything on its own. If it did, a thief holding
the stolen device would undo the owner's remedy for exactly the theft. What
it does:

- every client marks K′'s card and the system line: *"Contested: the earlier
  key says it was never lost."*;
- the owner is notified and must answer with one of two ops:
  `reseat_undo`, which returns roles and seat to K, lifts the retirement, and
  leaves K′ an ordinary member with no claim to continuity; or
  `reseat_uphold`, after which the card reads *"Re-admitted by **Avicenna**;
  contested by the earlier key; upheld by **Avicenna** on …"*.

Either way the members can see that two keys said they were this person and
what the owner decided. One contest per `reseat`; the old key has no other
power in the guild.

### 8.5 Limits

- One `reseat` per seat in any 30 days, by the ops' own times; a second one
  inside that folds to nothing. A member who "loses everything" twice in a
  month is a conversation, not a button.
- A banned key cannot be the old side or the new side. Re-admission is not a
  way around a ban.
- The owner cannot re-seat himself. Ownership moves by transfer and by the
  heir, which already exist.
- K′ must be a seated member before the op. Re-admission binds; it does not
  admit.
- No chain is hidden: a seat re-admitted twice shows both earlier keys.

### 8.6 Proof a member can set up in advance

Everything above rests on the owner's word. A member can lower that, while
they still have their key, by leaving something behind that later speaks for
them. Then the label can say more than "the owner says so", and every member
can check it.

**A return key (build first).** The member chooses **Let me come back if I
lose everything** in the guild. Their client makes a random secret, shows it
as a short file or a line of words, and gossips a record signed by K:
*"whoever holds the secret behind this public key may take my seat in this
guild"*. Later the new key K′ presents a signature made with that secret over
(guild, K, K′). Every client verifies it against K's own record. The owner
still issues the `reseat`, and the card reads *"Returned with his own return
key, re-admitted by Avicenna"*. The old key authorised it in advance, so no
contest is possible.

Why this and not the recovery phrase: the return key opens **one seat in one
guild** and nothing else. It can be kept where the recovery phrase must never
be: mailed to oneself, in a notes app, with a friend. Someone who steals it
gets a labelled seat in Benzene and no account, no direct messages, no other
guild.

This is also the honest form of the **email** idea. The owner floated: a
member links an email address, and switching the account needs a recovery
sent to that address. For Concord to send that mail, something must send it
and something must decide the right person answered. There is no central
server, so it would be the owner's node (then it proves nothing to anyone but
the owner, who now also holds members' addresses) or a project-run service
(then Concord has a server that knows who is in which guild, against "what the
developer collects: nothing"). Either way the trust moves to the mail
provider, who can read the message. A member who **mails the return key to
himself** gets the same convenience with none of that: no sender to run, no
address disclosed to anyone, and the mail provider's reach limited to one
guild seat, by the member's own choice.

**Friends who vouch (build second).** The member names, in a record signed by
K, some members as guardians and a number: *"any 2 of Layla, Omar and Zayd may
say a new key is mine here."* Later those members each sign *"K′ is K"* from
their own clients, after talking to him. With enough valid vouches every
client can check the result itself: *"Returned on the word of Layla and Omar,
re-admitted by Avicenna"*. Nothing secret has to survive on the member's side
at all, which is the only option that fits someone who really has lost
everything, and it suits a guild of friends. The guardians must be named in
advance by K: "any two members" would let two throwaway accounts vouch.

**A sealed note held by the guild (never).** The account seed, or anything
that opens it, encrypted under a passphrase and stored by members or by
always-on nodes. Every holder can guess at the passphrase offline for ever,
and the person it is meant to help is the one who has forgotten the
passphrase. The account backup file (PERSONAL-INVITES 3.3) already covers the
member who kept the phrase.

**Never, in any form:** escrow of an account key with the owner, the guild or
the project; a mail-sending service run by the project; recovery that anyone
but the owner can trigger without a proof K set up itself; a re-admission that
carries no label.

### 8.7 Threats

| Threat | Outcome |
|---|---|
| The owner presents a stranger as an old member | Possible; it is his word and labelled as his, permanently. The old key, if it exists, contests. Nobody's account is touched. |
| Someone talks the owner into it ("it's me, I lost my phone") | Same label. The 30-day limit and the typed name slow it; a return key or guardians remove the need to trust a story. |
| The owner's key is stolen | The thief can do this and everything else an owner can. Not made worse. |
| A thief holds the lost device and its passphrase | The owner's `reseat` retires that key in the guild. The thief may contest; the owner upholds; all visible. |
| A return key is stolen | A labelled seat in one guild. K, if still held, sees it and contests; the owner undoes it. |
| Guardians collude | A labelled seat, named as their word. Choose guardians accordingly. |
| A re-admitted key reads old direct messages | No. Nothing outside the guild moves. |

### 8.8 Recommendation and build order

Build guild-scoped re-admission with its label and its contest, then the
return key, then guardians. Do not build email recovery or any escrow.

1. `reseat`, `reseat_undo`, `reseat_uphold` in the governance fold; retirement
   at the door and in sync; the seat's key chain; the system line, the card
   label, the *earlier key* mark on rows; the owner's sheet. The contest
   record and its one request at the door. Core: security code review, and a
   model beside the existing ones with the lemmas: no `reseat` without the
   effective owner's signature; a retired key is admitted by no honest
   committer; a fold that shows K′ in K's seat always shows the label; a
   contest never changes the seat.
2. The return key: record, proof, verification by every client, the wording.
3. Guardians: designation, vouches, threshold check.

### 8.9 For the owner to decide before any of it is built

| # | Question | Recommendation |
|---|---|---|
| G1 | Build re-admission at all? | Yes. It is the honest version of what was asked, and it adds no power over anyone's account. |
| G2 | A waiting period before a re-admission takes effect, so the old key can object first? | No. Same answer as for links: effective at once, labelled, contestable. A hold punishes the common honest case. |
| G3 | May the old key's contest undo the re-admission by itself? | No. It marks; the owner decides. Otherwise a stolen device undoes the remedy. |
| G4 | Who may re-admit? | The owner only, not a role. |
| G5 | Email recovery | Do not build. Offer the return key, which a member may mail to himself. |
| G6 | Return key and guardians: both, and in that order? | Yes. The return key is small; guardians are the one option for someone who kept nothing. |
| G7 | The 30-day limit per seat | Keep. |
