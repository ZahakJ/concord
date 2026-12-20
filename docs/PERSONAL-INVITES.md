# Personal invites: joining Concord as your archived self

Design only. Nothing here is built. Written against `origin/main` at `3d3da704`
(12 December 2026); revised 13 December with the owner's decisions and again after the security
review, whose required changes R1 to R16 are folded in (section 10). Sections marked **[security review]** decide who may speak
as whom and are to be reviewed before any of them is built.

The owner's idea, in his words: *"invite links for a specific user, and they
simply get cloned into that user on that server and inherit all of its history,
and just fetch things gracefully."*

The short version of the answer:

- A personal invite is a one-time capability, minted by the guild owner for one
  archived Discord author and delivered to that Discord account by the owner's
  bot. Nothing is cloned. The new device makes its own key, proves it holds the
  capability, and signs its consent; the owner then publishes a link-table
  entry binding that key to the archived author.
- The link is **owner-vouched**. It is shown as *"linked by a personal invite
  from Avicenna"*, never as verified. That is the same root of trust the
  archive itself has (the owner signed it), so it adds no new trusted party.
- The link is shown at once, with a visible **unconfirmed** mark until the
  member presses **That's me** in the bot's Discord message. The owner can
  unlink anyone at any time, and a member can leave a persona themselves.
- First run keeps the one rule every account has: a passphrase and a recovery
  phrase. The invite removes the rest: no code to paste, no name to type, no
  claim to post.
- Every member's device gets the whole text history (30 to 40 MB for Benzene
  with its search index), searchable offline. Media is lazy.
- A new account backup file, encrypted under the recovery phrase, rebuilds the
  account on a new machine.
- Several accounts can live on one device, so someone who already has an
  account can take a persona into it or keep it as a separate account.

A word used throughout: a **persona** is one archived Discord author, with its
name, portrait, messages and Discord display roles. It is unclaimed until
someone is linked to it.

## 0. What exists today, and what this design has to change

Facts read from the code, because several of them constrain the design.

| Fact | Where | Consequence |
|---|---|---|
| An invite code (`CI1…`) carries guild id, guild name, owner peer id, addresses and bootstrap list. It carries **no secret**. Anyone who holds it may join. | `internal/app/invitecode.go`, `guild.go:46`, `handleInviteRequest` at `guild.go:1314` | A personal link necessarily contains a working ordinary invite. Revoking the personal part does not close the door. See 2.9. |
| A join is served by a committer who is online: the joiner dials the peer named in the code. | `internal/net/invite.go` | Redemption needs the owner's node up. See 4.6. |
| The chronicle manifest's author table holds a name and a portrait. No Discord id. Messages refer to authors by index. | `chronicle.go:156`, `:383` | The Discord id to author index mapping exists only inside the import run (`Author.Key()` in `chronimport.go:158`). The importer must write it down for the owner. See 6.1. |
| The claim path of `docs/MIGRATION-DISCORD.md` (claim line, link table) is not implemented. | no `CONCORD-LINK` anywhere in Go code | The link table can be specified once, for both paths, with no compatibility debt. See 8. |
| First run demands a name, a passphrase typed twice, and a recovery phrase confirmed by two words, on every platform. | `docs/manual/getting-started.md` | Kept, by the owner's decision: one rule for every account. The invite removes the other steps. See 3.1. |
| Only Android has a second way into the keystore: the biometric device slot. Desktop has no OS keystore integration. | `internal/identity/deviceslot.go`, `BioUnlock.java` | Unchanged by this design. See Appendix A. |
| `concord://` is registered on Android only (`link`, `open`, `channel`). No desktop scheme handler. | `AndroidManifest.xml:63`, `frontend/src/lib/deeplink.js` | Desktop needs a handler or a paste. See 4. |
| The guest link already keeps its secret in the URL fragment, served by a page with a hard CSP. | `docs/DESIGN.md` §10.1, `cmd/rendezvous/guest.go` | Same pattern for the landing page. |
| Chronicle chunks are content-addressed, at most 1 MiB, fetched lazily on scroll, refused on a metered connection unless asked. Media rides ordinary attachment tokens. | `chronicle.go` header, `ChronicleMessages` | Fetching everything is mostly scheduling. See 5. |
| There is no iOS release, and the repository has no Pocket code. | manual, "iOS" | See 3.4. |
| Search is decrypt-and-scan on purpose: the database file is not encrypted as a whole, so an FTS index would be recoverable plaintext. Archive search scans every held page. | `internal/store/store.go:2521`, `SearchChronicle` | The index must be sealed at rest. See 5.4. |
| A history backup file exists (`.archive`): passphrase-sealed, no identity, no membership, restored only into guilds already rejoined. | `docs/manual/backups.md`, `identity/sealedbox.go` | The account backup builds on it. See 3.3. |
| The Benzene archive under `go_binary/archives/benzene-full-2026-09-27` has 652,257 messages by **63 authors**; 31 wrote ten or more, 16 wrote a hundred or more. Its records carry `author_id`, `author`, `author_display`. Message text is 23 MB; 17,412 attachments total 16.5 GB by their recorded sizes. | counted | The scale is tens of links, not thousands. Per-member care is affordable. No claim window was run before this export, so the claim path cannot link anyone in it without the bot. |
| Binary already has a `DM(userID, content)` helper on discordgo. | `go_binary/internal/deletes/deletes.go:60` | The delivery side is small. |

## 1. Identity: what the link carries and how it binds **[security review]**

### 1.1 Principles

1. **No key is ever issued, copied or escrowed.** The redeeming device
   generates its own account seed, exactly as first run does today.
2. **A link is consent by the key plus a statement by the owner.** The member's
   account key signs "I accept being linked to this Discord account in this
   guild". The owner signs the table that says which archive author that is.
   Every member's client checks the first signature itself and takes the
   owner's word only for what nobody else can check: that the capability was
   delivered to that Discord account.
3. **The owner already has this power.** The archive is "the guild's owner put
   this here" (`chronicle.go`). An owner who wanted to misattribute history
   could do it in the import. A personal invite therefore adds no new trusted
   party; it adds a new honest label.
4. **A link confers attribution and nothing else.** No permission, no role
   with a permission, no ability to edit or delete archived rows. Archived
   mentions still do not resolve (MIGRATION-DISCORD 2.6 stands).

### 1.2 The capability

For each author to be invited the owner's client mints a 32-byte seed `s` from
the system random source (minting fails if that fails, as guest links do).
From it:

```
isk, ipk = Ed25519 keypair from HKDF-SHA256(s, info = "concord/personal-invite/v1/key")
iid      = SHA-256("concord/personal-invite/v1/id" || ipk)[0:16]
```

The owner keeps **`ipk` and `iid`, not `s`**. This is the one departure from
guest links, which store their secret in settings in the clear: a stolen or
imaged owner machine yields no redeemable invite. `s` exists in the outbox
file handed to Binary (6.2) until it is sent, and in the member's DM.

The owner's registry row, kept in the encrypted store:

```
{ iid, ipk, guild, discordServer, discordUser, discordName, authorKey,
  mintedAt, expiresAt, state: issued | redeemed | revoked | expired,
  redeemedBy: <account pubkey>, redeemedAt, mode: join | bind,
  seatedBefore: <was the account already a member>, accepted: <signature or none>,
  confirm: unconfirmed | confirmed | disputed, confirmedBy: discord | owner,
  unlinked: <when, by whom>, supersedes: <iid> }
```

Rows that are `redeemed`, `revoked` or unlinked are kept for the life of the
guild: they are what keeps a dead invite dead. Only `expired` rows that were
never redeemed are purged.

`authorKey` is the importer's stable key for the author (`id:<snowflake>`),
resolved to a manifest index at publish time, so a re-import that reorders the
author table does not orphan anything.

### 1.3 The code and the link

```
CP1<base64url( compact encoding )>

  u8      version = 1
  bytes   guild id            (as CI1)
  string  guild name
  peerid  invite host         (the owner device that holds the registry)
  addrs   host addresses      (as CI1, circuits elided)
  addrs   bootstrap
  uvarint circuit mask
  bytes   s                   (32)
  uvarint expires             (unix seconds; advisory, see 2.5)
```

The first six fields are a `CI1` invite verbatim, so the existing decoder and
`compactcode` are reused. The code carries **no name, no Discord id and no
author index**: a link that leaks says which guild, not which person. The
person's name and portrait come back from the owner only after the proof
verifies.

About 250 to 300 characters. Two spellings:

```
https://<landing host>/j#c=CP1…          the one that is sent
concord://join?c=CP1…                    what the page and the OS hand the app
```

The join box, the QR scanner and the first-run invite field accept either
spelling or the bare code.

### 1.4 Redeeming

The joiner dials the invite host named in the code over the existing
`/concord/invite/1.0.0` stream. Noise authenticates the host's peer id, so the
request reaches that node and nobody else. The existing `inviteRequest` gains
one optional field:

```json
"personal": {
  "iid":    "<16 bytes, base64url>",
  "mode":   "join" | "bind",
  "proof":  "<Ed25519 signature by isk>",
  "device": "android" | "desktop" | "web"
}
```

`proof` signs, length-prefixed and domain-separated:

```
"concord-personal-invite-redeem/v1"
guild id (full) | iid | invite host peer id | joiner account pubkey | mode
```

`mode` says only whether the account asks to be admitted (`join`) or is
already a member (`bind`). Whether the persona is taken is not a mode: it is
decided afterwards, by sending an acceptance or not (1.5), because the joiner
does not know which Discord account it is accepting until the host has said
so.

Binding the proof to the joiner's account key and to the host's peer id means a
captured proof is useless to any other key and against any other node. No
timestamp or challenge is needed: replaying it can only ask the same host to
admit the same key again, which is what a retry does.

The host, under one lock per `iid`:

1. Looks up `iid`. Unknown: refuse with the generic *"this invite is not
   valid"*. Nothing else is disclosed to a caller who has not proved possession.
2. Verifies `proof` under `ipk`. A bad proof leaves the invite untouched, and
   counts against a small per-peer and per-invite failure budget (8 a minute).
   The budget throttles failures only. A valid proof is always processed, so
   knowing an `iid` cannot be used to lock its holder out.
3. Checks state by its own clock:
   - `issued`: continue.
   - `redeemed` by **this same account key**: continue (idempotent; a join that
     lost its Welcome, a heal, a second attempt after a crash).
   - `redeemed` by another key: refuse, *"this invite was already used"*.
   - `revoked`, `expired`: refuse, saying which.
4. Runs every existing gate of `handleInviteRequest` unchanged (credential
   bound to caller, key usable, banned, removed, door shut).
5. Marks the invite `redeemed`, `redeemedBy = K`. **The invite is spent here**,
   before admission, so two racing redeemers cannot both pass. If admission
   then fails, the same key may retry (step 3) and nobody else can.
6. Admits through `admit` as today and returns the Welcome with a new block:

```json
"personal": {
  "discordUser": "<discord user id>", "discordName": "example_member",
  "name": "Example Member", "avatar": "<data URI, 8 KiB cap>",
  "messages": 12345, "first": 1616689559, "firstChannel": "<mapped channel id>",
  "landing": "<channel id>", "chronicle": "<archive id>", "author": 12,
  "roles": [ { "name": "Chem TA", "color": "#3fa77a" } ],
  "sas": "4827"
}
```

The block is returned on a valid proof, before consent. That is right for a
bearer link, and it means whoever holds a link can learn whose it is (7.1).
The joiner caps what it decodes: the portrait at 8 KiB and validated as a
profile avatar is, 16 roles of 64 bytes, names at the chronicle's caps.

For `mode: "bind"` (a member who already holds an account and is already in
the guild; see 8.1) steps 4 and 6 skip admission and return only the block.

### 1.5 Consent and the link entry

The app shows the consent screen (4.4) from the block. On **Join as …** it
signs with the account key:

```
"concord-archive-link-accept/v1"
guild id (full) | discord server id | discord user id | discord name (lower-cased)
| author name as the manifest has it | SHA-256 of the author's portrait (or of nothing)
| iid | account pubkey
```

The two author fields are what the consent screen showed. Members cannot
check the owner's mapping from a Discord id to an author, since the manifest
holds no Discord ids; without these fields the owner could attach a valid
acceptance for one Discord account to another author's messages, with the
member's own signature beside them. With them, every client checks that the
author the entry points at has that name and that portrait, and drops the
entry otherwise. The chronicle id is deliberately not signed: it changes on
every re-import, and a re-import that keeps the author's name and portrait
should keep the link. One that renames the author, as anonymisation does,
voids it, which is right. Two authors with the same name and the same
portrait cannot be told apart by this; `concord invites plan` flags such
pairs so the owner separates them at import.

The app sends the acceptance to the host on a second, tiny request (`iid`
and `accept`). The host verifies it under `redeemedBy` and stores it. The
fresh install holds its account seed, so the account key is always there to
sign; there is no device-key variant.

Putting consent after admission is deliberate. The member is in the guild as
soon as the proof verifies, and the consent screen is shown with real names on
it. A member who chooses **Join without my history** never sends an acceptance;
the invite is spent, the person is a member, nothing is linked, and nothing
can be linked later from that invite without their signature.

The owner's client then adds an entry to the guild's **link table** (format in
8.2 and 9), signs the table and gossips it at once. The entry is marked unconfirmed until
the Discord confirmation (2.7).

### 1.6 What is and is not proved

| Statement | Who can check it |
|---|---|
| This account key consented to be linked to Discord account D, shown as the author with this name and portrait, in this guild, and has not withdrawn it. | Every member, from `accept` and the unlink set. |
| The owner says archive author #12 is Discord account D. | Every member, from the table signature. Same trust as the archive. |
| The owner says the capability for D was delivered to D's Discord DMs and redeemed by this key. | Nobody but the owner. This is the vouching, and the label says so. |
| The person at the device is the person who wrote the messages. | Nobody. Not claimed, by either path. |

## 2. Proof that the right person redeems it **[security review]**

### 2.1 The proposal, evaluated

*Binary DMs each Discord member their own link, so possession of the link is
about as good as control of that Discord account.*

It holds, with three qualifications.

1. **A link is a bearer secret, and a Discord post is not.** The self-claim is
   checked against the account that posted it, so copying it is useless
   (MIGRATION-DISCORD 2.4). A personal link works for whoever opens it first.
   Everything in this section is about closing that gap without adding a step
   for the honest member.
2. **Discord can read DMs.** Discord the company, or anyone who compromises
   the account or a logged-in device, can redeem. This is the same party both
   paths already rest on, so it is accepted and stated.
3. **Binary is the owner's word.** Other members cannot see a DM. Hence
   "owner-vouched".

### 2.2 The second channel: a confirmation in Discord

One addition closes most of the gap and costs the honest member at most one
tap.

When an invite is redeemed, the host derives a four-digit code

```
sas = decimal( HMAC-SHA256( ipk, "concord-personal-invite-sas/v1" || account pubkey )[0:4] mod 10^4 )
```

returns it in the join response, and hands Binary an event. The app shows the
code on the welcome card. Binary DMs the Discord account:

> Press **That's me** only if Concord is showing you the code **4827** right
> now. If Concord says your invite was already used, or shows no code, press
> **Not me**.
>
> Someone has just joined Benzene on Concord with your invite, from an Android
> phone.

The instruction comes first on purpose. Redemption runs in the background
while an honest member is still writing down their recovery phrase (4.4), so
"someone joined from an Android phone" can arrive while they are themselves
joining from one, before their own app has shown a code or a refusal. The
sentence they must not be able to skip is the one about the code.

The two buttons are Discord message components. A press is an interaction
that Discord's gateway delivers with the pressing user's id. Each button's
component id carries the `iid` and the first 8 bytes of SHA-256 of
`redeemedBy`. Binary acts on a press only if the pressing user is the
invite's Discord user **and** both values match the registry row as it stands;
a press on an old message after a re-issue therefore does nothing.

- **That's me**: the row becomes `confirmed`, and the next table edition
  drops the unconfirmed mark.
- **Not me**, while the link is unconfirmed and the registry row shows the
  account was **first seated by this invite** (`seatedBefore` false): the
  entry is removed, the persona returns to unclaimed, the account is removed
  from the guild, and the owner is told to re-issue.
- **Not me** in every other case, that is a `bind` onto an account that was
  already a member, or any press after **That's me**: the link is removed and
  the owner is notified. The account stays in the guild. Removing a member who
  was there before the invite, or who has since been confirmed and perhaps
  given roles, is the owner's act and nobody else's.
- **No press**: the persona stays marked unconfirmed for as long as that
  lasts (2.7).

Why the code and not a bare "was this you?": a thief who redeems first leaves
the real member with an invite that says "already used" and no code on any
screen. Four digits are enough because the code is not a secret and nobody
guesses it; it only has to make the two screens visibly the same or
different.

The residue is social: a thief who also talks the member into pressing
**That's me**. That needs the thief to be in conversation with the victim, and
is the same residue device linking's SAS has.

### 2.3 Forwarding

Alice forwards her link to Bob. Bob opens it first and is offered "Join as
Alice". If he accepts, Alice's Discord account gets the confirmation DM, and
Alice presses **Not me** (or presses nothing, and Bob stays visibly
unconfirmed until she or the owner acts). The invite's wording (6.4) says plainly that whoever opens it first
joins as you. Deliberate lending of an identity cannot be prevented by any
scheme; here it is at least visible to the owner.

### 2.4 Leaks, shoulder-surfing, a link posted publicly

All the same case: someone other than the member redeems first.

- **One use.** The first valid proof spends the invite (1.4 step 5). A link
  pasted in a public channel is worth one join, not many.
- **Unconfirmed mark.** Until the real account presses **That's me**, every
  member sees the persona as unconfirmed. The thief cannot remove the mark
  (2.7).
- **Not me.** The real account holder can cancel from Discord with one press,
  without installing anything.
- **Notice to the owner.** Every redemption shows in the owner's panel with
  the fingerprint and device class, and a redemption whose member then fails
  with "already used" from a second key is flagged as contested.
- **Re-issue** (2.8) gives the member a fresh link and removes the thief.
- **What none of this recalls.** While seated the thief reads the live
  channels, and keeps whatever archive pages they opened. Under
  `door: invited` the link is the only gate on the archive, so an unconfirmed
  account is served pages at a limited rate and never the bulk download
  (5.3.1). What was fetched before removal stays fetched.

Shoulder-surfing specifically: the URL is some 300 characters of base64, not
something read off a screen; a photograph of the screen is the real risk, and
it is covered by the above. The landing page never displays the code.

### 2.5 Expiry

Default 30 days, chosen at mint from the short menu guest links use (a day, a
week, a month), with a hard ceiling of 90 days. The authoritative check is the
host's registry by the host's clock. The `expires` field inside the code is
only so the page and the app can say "this invite expired on 14 January; ask
Avicenna for a new one" without a network round trip. An expired, never redeemed row is purged
30 days later; redeemed, revoked and unlinked rows are kept (1.2). Expiry concerns the link only: the archive, and any
link already made, are unaffected by it.

### 2.6 Revocation

`revoke` on an `issued` invite marks it `revoked`; any later proof is refused
with "this invite was cancelled". Because the host re-checks state under the
same lock that redemption takes, a revoke racing a redemption has a definite
winner.

Revoking a `redeemed` invite is an **unlink** (2.12).

### 2.7 The unconfirmed mark **[security review]**

*Since 16 December 2026 the unconfirmed state is drawn by the name guard
(MIGRATION-DISCORD 2.16), not by a chip of its own: an account whose link
rests on an invite nobody has confirmed is not the persona's confirmed
link, so while it goes by the persona's name, as a new account does from
the consent on, it is drawn with four characters of its fingerprint after
that name wherever the name is drawn, and its card says it is not the
person who wrote under that name before the move. The card's link line
still says the link is not yet confirmed. What follows is the rule as first
built.*

There is no waiting period. The link entry is published as soon as the member
consents, and until the Discord account presses **That's me** the persona
carries a visible **unconfirmed** mark for every member to see, **wherever
that account's name is drawn in that guild**: beside the persona's archived
rows, on the member's card, in the roster, and on every live message the
account sends. On consent a new account's profile takes the persona's name
and portrait, so without the mark on live rows a thief would speak in the channels under
that name and face unmarked. **That's me** removes it in the next
table edition. It never times out into confirmed: silence is not assent.

A thief who redeems a stolen link therefore holds the persona only in a state
everybody can see is unconfirmed, cannot remove the mark, and loses the persona
and the seat the moment the real account presses **Not me** or the owner
unlinks (2.12).

The confirmed state is the owner's word, since only his bot saw the press. It
travels in the entry under his signature like everything else he vouches for.
Where Binary cannot DM the member, `/concord` shows the same prompt
ephemerally; for a link delivered by hand the owner may mark it confirmed
himself. The entry records which it was (`confirmedBy`), and the card says
*"confirmed by Avicenna by hand"* in that case, so members can tell.

### 2.8 Re-issuing

The owner mints a new invite for the same Discord account with
`supersedes: <old iid>`. If the old one was unredeemed it is revoked. If it was
redeemed, then when the new one is redeemed the same table edition removes the
old key's entry and adds the new key's, unconfirmed until its own
confirmation.
Until the new invite is redeemed and accepted, the old link stands. Against
a thief that is the wrong order, so the panel's action for that case is
**Unlink and re-issue**, one step: the old entry goes now, the persona is
unclaimed until the right person arrives.

The old key's live messages stay signed by the old key; the owner decides
whether that account is also removed (a thief: yes; the member's own lost
phone: it is gone anyway).

This is also the last resort for a member who lost both their devices and
their recovery phrase: a new account, and the persona again. It recovers
nothing else. With the phrase, the account itself comes back and the link was
never broken (3.3).

### 2.9 The door **[security review]**

Today an invite code is "anyone holding the code can join". A `CP1` code
contains the guild id and the host's address, which is all an ordinary join
needs. So without further change, a leaked personal link that has been
*revoked* still lets a stranger join Benzene as a nobody and read the archive.

The review asked for the setting to fail closed on builds that do not know
it, and suggested riding the existing `doorShut` gate. That cannot work:
`doorShut` (`service.go:2895`) is not a setting. It is a device's knowledge
that its own group state is stale, it is not carried in governance, and it
refuses everyone, heals included (`guild.go:1336` runs before the heal check).
The fail-closed property has to come from something every build already
enforces, and that is the permission check two lines earlier:
`handleInviteRequest` refuses unless the device's account holds
`PermManageMembers` (`guild.go:1329`), and other members drop a commit from an
account without it.

So `door: invited` is two things:

1. **A precondition every build enforces.** While the door is `invited`, the
   owner is the only account holding `PermManageMembers`. The owner's client
   refuses to turn the door on otherwise, and offers to move that bit out of
   the roles that carry it. A committer on any build, old or new, that is not
   the owner then refuses every join request with "inviter is not authorized
   to admit members". That is the safe failure, and it does not depend on
   anybody's announced version.
2. **A rule the owner's own devices apply.** A governance setting
   `door: "invited"`. On a build that knows it, a request is admitted only if
   it is (a) from an account the tree already seats, whether marked as a join
   or as a heal, or (b) a verified personal redemption. Anything else is
   refused. Only the invite host holds the registry, so only it serves (b);
   the owner's other devices answer "ask the guild's host".

What is left is the owner's own devices on an older build, which would admit
anyone holding the guild id. The client refuses to turn the door on while any
of the owner's linked devices announces an older build, and warns loudly if
one appears later. That is one person's devices, not every moderator's.

The costs, stated:

- `PermManageMembers` is one bit for invite, kick and ban (`govstate.go:32`).
  For the duration, kicking and banning are the owner's alone. Splitting that
  bit into "admit" and "remove" would give moderators theirs back and is a
  governance change of its own, not part of this design.
- Heals are served by committers. With one committing account, a stranded
  member heals when one of the owner's devices is reachable.
- If a role with `PermManageMembers` is granted while the door is `invited`,
  through an older client or by hand, every new-build client shows the guild
  as "door open in effect" and the owner is told. Nothing can stop an older
  build honouring a valid grant; this makes it loud.

A new device of an account that is already seated is admitted under (a): the
seat check is by account fingerprint (`guildHasMember`, `guild.go:1414`), so
device linking and restore from a recovery phrase keep working while the door
is `invited`.

Decided for Benzene for the duration of the migration. Token invites for an
`invited` door (a multi-use link with a secret) are an obvious follow-up and
out of scope here.

### 2.10 Racing redemptions

- Two devices, same invite, different keys, at once: one lock, first verified
  proof wins, the other is told "already used". The loser's screen says
  first, and largest: *"This invite was already used by someone else. If
  Discord asks whether that was you, press **Not me**."* Below it the app,
  which keeps the account it just created, offers **Ask Avicenna for a new
  invite** (which copies a one-line request to send him) and, under an open
  door only, **Join as a new member**.
- Same key twice (a double tap, a retry): idempotent.
- The member opens the link on a phone and later on a laptop: the laptop is
  told "already used on another device" and offered **Add this device to my
  account**, the existing device-linking flow. A personal invite never becomes
  a second way to link devices.

### 2.11 What others see

On an archived row and on the member's card, a small link mark. Its text:

| Evidence | Text |
|---|---|
| Personal invite, not yet confirmed | *Linked by a personal invite from **Avicenna** · unconfirmed*, with a visible mark on the card and the rows |
| Personal invite, confirmed in Discord | *Linked by a personal invite from **Avicenna*** |
| Personal invite, confirmed by the owner by hand | *Linked by a personal invite from **Avicenna**, confirmed by him by hand* |
| Self-claim found in the export or by the bot | *Linked by their own Discord post* (with the post date) |
| Both, same key | *Linked by their own Discord post and by a personal invite from **Avicenna*** |
| Claim made in Concord, confirmed by the owner by hand (`hand`) | The three lines of MIGRATION-DISCORD 2.6, by basis: from a Discord post, on his own word, or the owner's own persona |

Never "verified". Confirmed means the owner's bot saw the Discord account
press the button; members take that on the owner's signature, as they take the
rest of the entry.

### 2.12 Unlinking: the owner, and the member **[security review]**

A persona is in one of three states: **unclaimed** (an archive name),
**claimed, unconfirmed**, or **claimed**. Three acts return it to unclaimed.

- **The owner unlinks, at any time, for any reason.** One action in the
  Migration panel or `concord invites revoke`. The next table edition has no
  entry for that persona; its name, portrait and Discord display roles go back
  to being unfilled archive decoration; the registry row is kept, marked
  unlinked, for the life of the guild, so the invite cannot be redeemed again.
  The owner chooses whether the account also leaves the guild, then re-issues
  to the right person (2.8). He needs nobody's signature for any of this.
- **The member leaves the persona.** Settings, **Leave this persona**. The
  client signs an unlink that names the exact piece of evidence it withdraws
  (8.2) and gossips it. Every client verifies it under the account key it
  names and from then on never honours that piece of evidence again,
  **whatever any later table says**. It does not pass through the owner, and
  the owner cannot undo it: the acceptance it names is dead for good. The
  member stays in the guild under whatever name they choose. Their archived
  messages stay, as an unclaimed persona's; removing or renaming those is
  anonymisation (7.3).
- **Not me**, from the Discord account (2.2): the link is removed; whether the
  account also leaves the guild follows the rule in 2.2.

After any of them the persona can be claimed again only through a **new
invite and a new acceptance**. An owner's own unlink is not a withdrawal of
the member's consent, so he could in principle publish the same acceptance
again; the member's answer to that is the second act, which is final.

Nobody can unlink someone else. An unlink verifies only under the account key
it names, and clients check that before storing it.

## 3. First run, and the account backup file

### 3.1 One rule for every account

By the owner's decision the first run is the same for a personal-invite
arrival as for anyone: a passphrase typed twice, then the recovery phrase,
shown and checked by two words. The seed is sealed under the passphrase as
today. Nothing about the keystore changes in this design. A keystore the OS
unlocks without a passphrase is a separate, later project (Appendix A).

What the invite removes is everything else: no invite code to find and paste,
no name or picture to enter, no claim to make and post, no waiting for an
import. The join runs in the background while the member writes down their
phrase (4.4).

### 3.2 What stays mandatory

1. The seed is generated on the device and never leaves it except through
   device linking or the recovery phrase.
2. The passphrase, and the recovery-phrase step.
3. The keystore lock, the small-order key check, the device certificate and
   every admission gate.
4. The consent screen: the only moment the member agrees to the link.

### 3.3 The account backup file **[security review]**

Today there are three partial ways back (`docs/manual/backups.md`): the
recovery phrase restores the key and nothing else; a `.archive` file restores
history, under its own passphrase, into guilds the device has already
rejoined by hand; a linked device restores everything but has to exist. The
new file closes the gap: **the phrase plus one file rebuilds the account on a
new machine.**

**What it is.** `concord-account-<date>.cab`, written from **Settings →
Account → Backup & restore → Export account backup**, encrypted under a key
derived from the account seed. It needs no passphrase to write, because the
running app holds the seed, and nothing but the 24 words to read. It can
therefore also be written on a schedule to a folder the member picks.

**What is in it.**

| In | Not in |
|---|---|
| Profile (the signed record), interface-independent settings, rendezvous and bootstrap configuration | The account seed, the device seed, device certificates |
| Contacts, the list of verified fingerprints, blocks | The passphrase or anything derived from it |
| Every guild: id, name, layout snapshot, and the addresses of its committers as rejoin hints | MLS group state and leaf keys |
| History of every guild, DM, Notes and saved messages, as the `.archive` file carries it | Guest-link secrets |
| Chronicle manifests, link tables and archive text pages held locally | Media, unless **Include images and files** is ticked |
| For an owner: the author map and the invite registry (public keys only), restored under the rule below | |

The identity stays out for the reason it stays out of `.archive`: the file is
then never a way to become someone. MLS state stays out because a restored
copy of group state is a stale epoch with reused leaf keys, which is how a
group forks.

**Format.**

```
header (clear, 64 bytes)
  magic    "CAB1"
  u16      version = 1
  u32      chunk size (plaintext bytes; 1 MiB)
  bytes    salt (32, random per file)
  bytes    check (16)
  reserved (zero)

bk    = HKDF-SHA256(ikm = account seed, salt = SHA-256(header with check zeroed),
                    info = "concord-account-backup-v1")
check = HMAC-SHA256(bk, "concord-account-backup-v1/check")[0:16]

body: chunk 0, chunk 1, …  each = secretbox(bk, nonce_i, plaintext chunk)
  nonce_i = 23-byte big-endian counter i, then one byte: 1 on the last chunk, else 0
```

The plaintext is one gzip stream of length-prefixed records. The first record
is a manifest (format version, app version, creation time, the account
fingerprint, record counts per section, whether media is included); sections
follow in the order of the table, history last and media after it, so a
restore can show progress and stop cleanly.

The key is unique per file through the salt, so a counter nonce never repeats
under one key. Deriving the key from the header's hash binds every header
field: change one and no chunk opens. The counter fixes the order, and the
final-chunk flag makes truncation detectable. The label is distinct from those the seed already feeds
(`concord-store-v1`, `concord-mls-sig-v1`, `concord-mbx-enc-v1`,
`concord-profile-seal-v1`). `check` lets the restore screen say "these words do not
open this file" before reading a megabyte, and, being keyed, tells nobody whose
file it is.

**Restore.** On the first-run screen, **restore from my recovery phrase**
gains one step after the words and the new device passphrase: *"Have an
account backup file?"* With one:

1. `check` is verified, then the manifest's fingerprint against the account
   the words derive.
2. **On a fresh install the whole file is verified first**: every chunk
   opened and the final-chunk flag found, before anything is applied. Chunks
   authenticate one at a time, so a file cut at a chunk boundary (a cloud
   drive can do that) would otherwise be applied as a prefix: a profile and a
   rendezvous without the rest. Only then are profile, settings, rendezvous,
   contacts and the verified list applied. On a device already in use the
   file only adds history, as `.archive` does, and applies nothing else.
3. History is added. It may stream without the first pass, since it only
   adds. Restore never overwrites or deletes.
4. For each guild the device asks the listed committers for a **heal**. The
   account is still seated in each guild's tree, so the existing rule serves
   it, and it holds under `door: invited`. Membership returns guild by guild
   as committers are reachable; history is readable locally before that.
5. The screen offers to unlink the lost device. The existing warning about
   restoring beside a device that is still running stands.

How the restored device's key package meets the lost device's leaf, read from
the code. A device restored from the phrase is an account-key device: its
credential is the bare account key and its MLS signing key is derived from
the account seed (`mlsIdentity`, `device.go:177`). If the lost device was the
account's first, it had the same signing key, the tree refuses the add
because it holds each signing key once, and `commitAdmissions` repairs
exactly that case by evicting the leaf with that key and adding again
(`evictStaleLeaf`, `admission.go:276`). The lost device's leaf is replaced in
two epochs with nobody doing anything. If the lost device was a linked one,
its leaf has its own device key, the restored device is added beside it, and
the stale leaf stays until the member unlinks that device, which is why the
screen offers it. Both cases are tests in S11.

**The owner's invite registry on restore.** A backup taken before an invite
was redeemed holds that row as `issued`. Restore never revives it: every
`issued` row is marked dead and listed for re-issue, and `redeemed`,
`revoked` and unlinked rows are kept as they are, so a dead invite stays
dead. This would hold by accident anyway, since a restored device has a new
peer id and proofs bind the host's peer id; it is stated so that it holds on
purpose.

A persona link survives restore untouched: the entry names the account key,
and the key is the same.

**Threat model.**

| Threat | Outcome |
|---|---|
| File stolen, phrase unknown | Nothing readable. The key has the seed's 256 bits; unlike a passphrase-sealed file there is nothing to guess offline. The thief learns the size and that it is a Concord backup. |
| Phrase stolen, no file | Account takeover, as today. The file adds nothing. |
| Phrase and file both stolen | Everything in the file is readable, DMs included, in addition to the takeover. A backup is a snapshot the phrase opens forever: it has no forward secrecy and cannot have. The export screen says so and advises deleting old files. |
| File held by a cloud drive | The drive sees size and timing. |
| Bit flips, truncation, chunks reordered, chunks spliced from another backup of the same account | Detected: per-file key, counter nonces, final flag. Restore stops and reports the last good section; what was already added stays. |
| A crafted file aimed at the parser | Only a holder of the phrase can make a file whose first chunk opens. Decompression and record sizes are capped regardless, as chronicle pages are. |
| An old backup restored over newer state | Cannot lose anything: history only adds; settings are applied only on a fresh install. |
| A backup used to return to a guild after a kick or ban | Refused at the door by the existing tombstone and ban checks. The file carries no group state to resurrect. |
| A backup used to plant messages | Restored messages keep their authors' signatures and are checked as catch-up checks them; unsigned ones are marked unverified. A file cannot make anyone else have said anything. |
| Someone at an unlocked app exports a file | They get a file only the phrase opens. Export is no easier a way to read history than the app in front of them. |
| The member loses the phrase | The file is unreadable, by construction. Device linking, or the owner's re-issue for the persona alone, are what remain. |

The passphrase-sealed `.archive` keeps working and keeps restoring. In the
interface the account backup takes its place as the default; `.archive`
remains for handing history to a device without the words.

### 3.4 Per platform

| Platform | First run from a personal invite |
|---|---|
| Android | As every first run. Biometric unlock is offered after the first unlock, as today. |
| Desktop app, single-file build | As every first run. The seed is held by the local Go process, never the browser. No change to the loopback listener, its Host and Origin checks, or the access token. |
| iOS | No release ships. The landing page says so and the invite stays valid (4.1). |
| Pocket, or any web client | Out of scope for Concord. The `CP1` format and the redeem exchange are public surface; whether Pocket implements them is Pocket's decision and Pocket's code. No web-shell workaround is proposed. |

## 4. Install or open

### 4.1 The landing page

`https://<landing host>/j#c=CP1…`. One self-contained static file, no external
requests, `Content-Security-Policy: default-src 'none'` with hashed inline
script and style, `Referrer-Policy: no-referrer`. It makes no network request
after it loads. The fragment is never sent to the server by any browser, and
Discord's link preview fetches the URL without it.

What it does:

1. Parses the fragment locally. Shows the guild name from the code and "You
   have a personal invite", and the expiry. It does not show the code and does
   not know the member's name.
2. Detects the platform and shows two steps:

   > **1. Get Concord** [Download for Android] (others listed below)
   > **2. Open your invite** [Open Concord]

   Step 2 is `concord://join?c=…` and is always enabled. A member who already
   has Concord presses it straight away.
3. A third control, **Copy invite**, for the paste path.
4. On iOS: *"Concord is not on iPhone yet. Open this invite on a computer or an
   Android phone. It stays valid until 14 January."*

What the server of the page learns: an IP address fetched `/j`. Not which
invite, not which guild, not whether it was redeemed.

The page's host can serve a modified page that steals the fragment. This is
the guest page's caveat exactly. It is bounded by one use, the unconfirmed mark and
the **Not me** button, and it is the reason to prefer a host the project controls
and a page built reproducibly from the repository. On Android, verified App
Links remove the page from the path entirely for anyone who has the app.

Which host is an open decision (10, D4).

### 4.2 Carrying the invite through an install

The invite must survive "not installed yet" without passing through anybody's
server. That rules out the Play install referrer (the secret would go through
Google) and any redirect service.

The mechanism is the page itself: **it stays open**. After installing, the
member goes back to the browser tab, or taps the link in the DM again, and
presses **Open Concord**. Nothing was stored anywhere. First run also shows a
single field, *"Have an invite? Paste it"*, with a **Paste** button, for a
member who closed the tab; it takes the URL or the code. The app does not read
the clipboard on its own.

### 4.3 Opening it

- **Android**: the existing `concord` scheme filter gains the `join` host.
  `MainActivity`'s gate, which drops `open` and `channel` links not sent by
  Concord itself, lets `join` through the way it lets `link` through: opening a
  join link does nothing irreversible until the consent tap. With App Links on
  the landing host, the https link opens the app directly.
- **Windows and Linux desktop**: register `concord://` at self-install
  (`HKCU\Software\Classes\concord`; `MimeType=x-scheme-handler/concord` in the
  launcher entry the app already writes). The OS passes the URL as an argument
  to a second process, which hands it to the running instance over the existing
  per-user launch socket and exits. The URL is briefly visible in that
  process's argument list to the same user's other processes; accepted, and
  bounded by one use. It does not cross operating-system users on a shared
  machine.
- **Single-file build and macOS**: the same registration where the OS allows
  it from a bare binary; otherwise paste.
- **An account already exists on this device**: the link opens a chooser,
  use the current account or make a new one for this persona (12.6).

### 4.4 First run from a personal invite

1. The link opens the ordinary first-run screen with a line above it: *"You
   have a personal invite to Benzene."* The name field is absent; the name
   comes from the persona. The member types a passphrase twice and selects
   **Create identity**.
2. The recovery-phrase step runs as for everyone. Behind it the node starts
   with the code's bootstrap list and redeems the invite, so the host's answer
   is normally in hand before the two words are checked.
3. The consent screen:

   > **Join Benzene as Example Member?**
   > Avicenna sent you a personal invite. Joining links your new Concord
   > account to the 12,345 messages that Discord account wrote in Benzene since
   > March 2021. Members will see the link, marked "by a personal invite from
   > Avicenna".
   >
   > [Join as Example Member]
   > [Join without my history]
   >
   > You can leave this persona later in Settings. Leaving it does not remove
   > the old messages; ask Avicenna if you want those anonymised.

4. On the tap a **new** account's profile takes the persona's name and
   portrait (both changeable); an account that already had a profile keeps
   it unchanged and may adopt them later (MIGRATION-DISCORD 2.9). `accept`
   is sent, and the app opens the landing channel with
   the member's history already marked as theirs. A welcome card:

   > **Welcome back.** 12,345 of your messages are here. Your first was in
   > #fake-news on 25 March 2021. [Take me there]
   > Binary has sent your Discord account a message with the code **4827**.
   > Until you press **That's me** there, members see your link as
   > unconfirmed.

For someone who already has Concord the link is two taps: the link, the
consent. For a new member it is the first run everyone has, with nothing
added and the join already done by the time they finish it.

### 4.5 Roles as display

Binary reads each member's Discord roles when the invite is minted and the
owner's registry keeps their names and colours. They ride the join response
and the link entry, and the member's card shows them under a heading *"On
Discord"*. They are text. They carry no Concord permission and are not Concord
roles. The owner's panel lists, per redeemed member, the Concord roles he may
want to grant, and granting stays a deliberate act of his, after confirmation.

### 4.6 When the host is not reachable

Redemption needs the invite host online. If the dial fails, the app keeps the
account it made, stores the code inside the sealed store (not in plain
settings), shows *"Benzene's host is not reachable right now. Concord will
finish joining as soon as it is."* and retries with backoff, and on every
network change. The owner's tooling reminds him to keep the host up during a
wave (6.3). The host is one named device, as a guest link's is, because the
registry lives there; moving it to another of the owner's devices is an export
and import of the registry, not a sync, and it kills every outstanding link:
the codes name the old device's peer id and the proofs bind it. Rows that
were `issued` arrive dead and are listed for re-issue, as on restore (3.3).

## 5. The whole history, on every device

### 5.1 What every member ends up with

Every member's device holds the **entire text history**, not the slice they
happened to scroll through. For Benzene that is 652,257 messages since March
2021, and it is small: the message text is 23 MB before compression (5.6). So
the archive's text is downloaded in full by default, pinned so the cache never
evicts it (`SetChroniclePinned`, on by default for members), and indexed for
search as it arrives. Media is the heavy part and stays lazy (5.7).

Chunks are content-addressed and served by any member who holds them, so the
second member fetches from two sources and the tenth from nine.

### 5.2 Order

| Priority | What | How |
|---|---|---|
| 0 | Welcome, guild snapshot, the personal block (name, portrait, counts) | The join response. The first screen needs nothing else. |
| 1 | Live history of the landing channel, then the other channels newest-first | Existing catch-up; the requester asks for the open channel first. |
| 2 | The chronicle manifest and the link table | Already in sync. The join response names the archive id, so the client asks its first sync peer for it at once instead of waiting for anti-entropy. |
| 3 | The newest archive page of the open channel | Started as soon as the manifest lands. |
| 4 | The page holding the member's first message | Only on **Take me there**. Any page the member scrolls or jumps to goes to the front of the queue. |
| 5 | Every other text page | Newest-first, the open channel first, then round-robin across the rest. |
| 6 | Media | Lazily (5.7). |

### 5.3 Scheduler

One worker per guild, one page at a time, lowest I/O priority, each page
verified against its content address before it is stored and summarised (5.4).

| Condition | Behaviour |
|---|---|
| Unmetered, desktop or phone | Runs to completion. About 660 pages for Benzene: minutes, not hours. |
| Metered | Priorities 0 to 4 only, then one question: *"Download the whole history for offline reading and search? About 20 MB."* |
| Phone in battery saver, or below 20% and not charging | Paused after priority 4. |
| A peer answers slowly or refuses twice | Skipped for a minute; a page nobody holds is retried on the next peer connect. |
| **The member's link is unconfirmed** | Priorities 0 to 4 only (5.3.1). |

Progress is one quiet line in the channel list, *"History: 2023 and later is
here. Fetching the rest."*, and it disappears when done.

#### 5.3.1 An unconfirmed account gets the pages it reads, not the archive **[security review]**

Under `door: invited` a personal link is the only thing between a stranger
and the archive, and the link is a bearer secret. If the whole text history
went to every new member in minutes, a thief who redeemed a stolen link would
have all of it on disk before **Not me** could be pressed, and removal does
not recall what was fetched. So, by decision (R3):

- An account whose link is unconfirmed is served the pages it views
  (priorities 0 to 4). The bulk download (priority 5) starts when the link is
  confirmed, by **That's me** or by the owner's hand. The honest member sees
  no difference: every page they open arrives. The progress line reads
  *"Confirm in Discord to keep the whole history on this device."*
- **This is enforced by the peers that serve pages, not only by the
  requester.** Today a page is served to anyone who asks for it by id
  (`handleChronicleRequest` ignores the caller), on the argument that the
  ciphertext is worthless without the manifest's keys. An unconfirmed member
  has the manifest. So on builds that know the door:
  - a page is served only to a connection whose authenticated identity is a
    seated account of the guild, as catch-up already requires;
  - to an account whose link entry is unconfirmed, or which joined by a
    personal invite and has no entry yet, at most 60 pages in any hour and
    150 in total until confirmed, counted per account by each serving peer.
    150 pages is about 150,000 messages, more than a person reads by hand
    before pressing a button, and under a quarter of Benzene.
- A member on a build from before this change who holds pages still serves
  them to anyone. The Migration panel lists such devices. In a guild begun for
  the migration, as Benzene's is, the members who hold pages arrived by
  personal invite on a current build.
- Each serving peer counts on its own, so the total is bounded by 150 times
  the number of distinct page holders the account can reach. At the start that
  is the owner's machine alone. It is a brake, not a seal.
- Accounts with no personal invite behind them (the owner's, anyone seated
  before the door closed) are not limited.

What a thief gets before removal is therefore: the live channels while
seated, and the archive pages they opened, up to the budget. T1 says so.

### 5.4 The search index **[security review]**

The constraint comes first. DESIGN.md §11.1: *"Search is local-only and has no
index."* The reason is in `internal/store/store.go:2521`: the database file is
not encrypted as a whole, so an FTS table beside the sealed bodies would be
most of every message in recoverable plaintext, and "a stolen database file
yields no readable messages" would stop being true. Archive search
(`SearchChronicle`) opens and scans every held page, about a second for all of
Benzene on the importing desktop by the code's own note. Whatever is built
must keep the guarantee.

The corpus, for the numbers below: 652,257 messages, 23 MB of text, so roughly
4 million words and 20 million trigram occurrences, in about 660 pages.
Figures not marked measured are estimates to be replaced by measurements in
S10.

| Option | Speed and size | What a stolen disk learns | Verdict |
|---|---|---|---|
| **1. Keyed-token FTS.** Each token stored as HMAC under a store-derived key; posting lists sealed. | Word tokens: about 4 M postings, 25 to 40 MB, millisecond queries, but whole words only. Substring needs keyed trigrams: about 20 M postings, 80 to 120 MB. | The number of distinct tokens and **the length of every posting list**, which is the term-frequency table of the member's history. Word frequencies follow a known curve, so the common tokens are named by rank alone; anyone who holds the same archive (every member, every former member) can name nearly all of them by matching counts. For live messages the clear metadata then ties named tokens to senders and times. Padding lists to hide lengths roughly doubles the size and still leaks growth. | Rejected. The leak is exactly the content the sealed bodies protect. |
| **2. A separate index database encrypted page by page.** FTS5 inside a file whose every 4 KiB page is sealed under a store key. | Trigram FTS5: 70 to 100 MB, millisecond substring queries. | The file's size (total volume of text) and which pages change on a write. Nothing about terms. | The right shape if the whole database is ever sealed, and then it should be one project for everything. Here it means writing an encrypting storage layer under the pure-Go SQLite, covering its journal and WAL too, and whether that build admits one must be confirmed first. Too much new durability and crypto code for a search box. Rejected for now. |
| **3. An in-memory index rebuilt at unlock.** | Every unlock opens every page (about 1 s on a desktop, 3 to 6 s on a phone) and builds postings: 100 to 200 MB of RAM and 10 to 20 s of phone CPU for trigrams, 30 to 50 MB and 5 to 10 s for words. Repeated whenever Android reclaims the process. | Nothing. | Rejected for phones: the cost recurs, in battery and in memory the OS will take back. |
| **Chosen: sealed page summaries.** A coarse form of option 1, sealed whole. | About 16 KiB a page, 10 MB for Benzene, loaded on first search in well under a second. Selective queries open a handful of pages at 1 to 2 ms each. | The number of summaries, which equals the number of archive pages held and is already visible from the page store. Every summary is the same size, so no term frequency and no lengths. | Chosen. |

The archive suits this because its pages are immutable. When a page is stored,
the device computes its **summary** and stores it sealed under the store key
(`concord-store-v1`), as a message body is:

- a Bloom filter of **fixed size** (16 KiB) over the trigrams of the page's
  text, case-folded and NFKC-normalised, hashed with a key derived from the
  store key, so a filter means nothing off this device;
- the set of author indices on the page, with counts, in a fixed-size field;
- counts of messages with an image, with a file, with a link.

Three invariants, each a test:

- **Every sealed summary has the same length**, whatever its page holds. The
  filter never adapts its size to the page, the author field and the counts
  are padded to a fixed size, and the summary is never compressed before it
  is sealed.
- **The trigram hash key is its own key**, derived from the store key under
  its own label (`concord-search-trigram-v1`), distinct from the key that
  seals.
- **A summary dies with its page**: on eviction, on unpinning, and when a
  re-import replaces the chronicle, as anonymisation does. Otherwise a device
  would keep a testable filter of text that was meant to be gone.

The channel and time range of each page are already in the manifest.

A query is planned from the outside in:

1. `in:` and the date filters select pages from the manifest. No I/O.
2. `from:` and `has:` drop pages by their summaries.
3. The words drop pages whose filter lacks any of their trigrams. A filter
   holding a typical page's ten to fifteen thousand distinct trigrams gives a
   false-positive rate near 1.5% per trigram, and a five-letter word is three
   tests. A false positive costs one wasted page open.
4. The surviving pages are opened newest-first and scanned exactly, by the
   matcher that exists. The first screen of results returns as soon as it is
   full; the exact total is counted behind it.

Properties:

- **A summary can only rule a page out.** It never decides a hit, so matching
  is unchanged: case-insensitive substring, in any script. Benzene has Greek
  and mathematical-script channel names and much non-Latin text; a word
  tokenizer would serve it worse.
- **Nothing searchable is in the clear at rest.** After unlock the summaries
  are in memory, as the store key is.
- **Built locally, from verified pages.** A summary is never accepted from a
  peer: one that lied could hide results.
- **Built as pages arrive**, a few milliseconds each, so the open channel is
  searchable first and the index is complete when the download is.
- **Works offline**, entirely.
- A query of two characters has no trigram and falls back to the full scan,
  newest-first, which still fills the first screen at once.
- The worst case, a word on every page, is today's full scan and no slower.

Targets, measured on the Benzene archive and kept as regression tests: first
results within 100 ms on a desktop and 300 ms on a mid-range phone for any
query of three characters or more; exact total within two seconds on a desktop
for the commonest word.

Live history (messages since the guild began) keeps its present bounded scan,
and the two result sets are merged into one list. Sealing aged live history
into summarised pages the same way is the natural follow-up and not part of
this design.

**Wording for DESIGN.md §11.1**, replacing "Search is local-only and has no
index" when S10 ships:

> **Search is local-only, and nothing searchable is stored in the clear.**
> Your live messages are searched by walking them newest-first and opening
> each sealed body, as before. An imported archive never changes, so each of
> its pages also gets a small sealed summary, made on your own device: a
> fixed-size keyed filter of the three-letter sequences on the page, which
> authors wrote on it, and whether it has pictures, files or links. A summary
> can only say that a page cannot contain what you typed; every result is
> still found by opening the page and reading it. Summaries are sealed like
> message bodies and are all the same size, so a stolen database learns how
> many archive pages you hold, which it already could, and nothing about
> their words.

The manual's `search.md` and PRIVACY.md's "Local-first storage" take the same
sentence in their own registers.

### 5.5 Search, as the member meets it

Same box, same shortcuts, same filters as `docs/manual/search.md`, now over
everything:

| Filter | Matches |
|---|---|
| `from:name` | A persona or member whose name contains *name*. `from:me` covers the member's live messages and their persona's archived ones. |
| `in:#channel` | That channel, archive and live together. |
| `before:` `after:` `during:2023` `during:2023-03` | Date range. |
| `has:image` `has:link` `has:file` | As today. |

What makes it better than Discord's, concretely: results as you type instead
of after a round trip to a server; substring matching, so `deploy` finds
"redeployed" and a fragment of an Arabic or Greek word finds the word; it
works on a plane; a result opens in place with its surroundings already on
the device; and above the list a strip shows the count per channel and per
year, each a tap that becomes a filter. While the download is still running
the panel says what it covered, *"Searched 2023 to 2026. Older history is
still arriving."*, as it reports coverage today.

### 5.6 Storage

Measured on the Benzene export: 652,257 messages; 23 MB of message text;
17,412 attachments whose recorded sizes total 16.5 GB. The rest are estimates,
and the import report should print the real figures so the invite and the
metered-connection prompt quote them.

| What | Desktop | Phone |
|---|---|---|
| Text archive (about 660 pages, compressed and sealed) | 15 to 25 MB | the same |
| Page summaries for search | about 10 MB | the same |
| Manifest, portraits, link table | under 0.5 MB | the same |
| **Whole history, searchable, without media** | **about 30 to 40 MB** | **about 30 to 40 MB** |
| Media, lazy (default) | whatever was viewed, inside the existing attachment cache limit | the same, under the phone's smaller limit |
| Media, everything | up to 16.5 GB as exported | not offered |

### 5.7 Media

- A picture is a box of its recorded dimensions, fetched when it comes within
  two screens of the viewport on an unmetered connection, on tap otherwise.
  Video and files always on tap. One importer fix is needed for this to be
  calm: `chronimport.go:1179` writes archive pictures as `0x0`, so each one
  shifts the page when it loads; the import should record real dimensions.
- Lazily fetched media lives in the attachment cache and is evicted under its
  limit like any other.
- **Desktop only: Guild settings → Data → Keep all media on this computer.**
  It states the size and the free space first (*"16.5 GB; you have 212 GB
  free"*), runs only on an unmetered connection at low priority, can be paused,
  resumes where it stopped because blobs are content-addressed, and pins what
  it fetched so the cache does not evict it. A desktop that has done this is a
  second source for everyone else's lazy fetches, which takes load off the
  owner's machine.

### 5.8 Placeholders

A text page not yet here is drawn from its manifest entry, which has the count
and the time range: skeleton rows of the right height, *"1,000 messages, 3 to
9 March 2023"*, and on a metered connection a **Load** button with its size.
On an unmetered connection these are on screen only briefly, and only for
whoever scrolls into the past faster than the download.

The member's own message count on the welcome card comes from the owner in
the join response, so it is right before a single page has arrived.

## 6. The owner's tooling

Two halves on two sides of a file. The Concord half lives in Concord and
knows nothing about Discord's API. The Discord half lives in `go_binary` and
uses only Concord's CLI and the files below. Neither repository imports the
other.

### 6.1 Concord side

One importer change: at import, write an owner-local **author map** next to the
archive's working files and into the owner's encrypted store, never into the
manifest and never gossiped:

```
{ "chronicle": "<id>", "discordServer": "<discord server id>",
  "authors": [ { "index": 12, "key": "id:<discord user id>",
                 "name": "example_member", "display": "Example Member",
                 "messages": 12345, "first": 1616689559, "bot": false } ] }
```

CLI, under the existing `concord` command:

```
concord invites plan    --guild Benzene [--min-messages 10] [--exclude exclude.txt] > plan.tsv
concord invites mint    --plan plan.tsv --expires 30d --out outbox.jsonl
concord invites status  --guild Benzene [--json]
concord invites revoke  <discord user | iid>
concord invites reissue <discord user> --out outbox.jsonl
concord invites events  --in events.jsonl        (from Binary: sent, failed, confirm, dispute, decline)
concord invites watch   --out events-out.jsonl   (to Binary: redeemed with sas and device class)
```

`plan` lists every archive author with message count, first and last date, and
skips bots, the anonymise list and `exclude.txt` (people the owner banned or
does not want back). The owner edits the plan; it is a text file on purpose.
`mint` writes `outbox.jsonl` with mode 0600, one line per invite:

```json
{ "iid": "…", "discordUser": "<discord user id>", "display": "Example Member",
  "messages": 12345, "since": "March 2021", "expires": "2027-01-14",
  "url": "https://…/j#c=CP1…" }
```

That file is the only place `s` exists on the owner's machine. Binary deletes
each line's `url` from it once Discord has accepted the DM.

The outbox and both event files are created with mode 0600 in a directory of
mode 0700. They are unauthenticated local files that can confirm and dispute,
so `concord invites events` treats them as requests, not facts: it applies an
event only if the registry row allows that transition (`sent` only from
minted; `confirm` and `dispute` only on a redeemed row whose `iid` and
`redeemedBy` hash match the event; removal from the guild only under the rule
of 2.2, which the registry decides from `seatedBefore` and `confirm`, never
from the event), and logs every refusal.

The same status is a panel in the guild's settings, **Migration**, one row per
author:

| Status | Meaning | How it is known |
|---|---|---|
| planned | In the plan, nothing minted | local |
| minted | Invite exists, not yet sent | local |
| sent | Discord accepted the DM, or the member fetched it with `/concord` | Binary event |
| not deliverable | DMs closed, or no longer in the server | Binary event (Discord error 50007 and similar) |
| declined | Member pressed **No thanks** | Binary event |
| joined | Proof verified, admitted | the host itself |
| linked | Consent signed; persona claimed, shown unconfirmed | the host itself |
| confirmed / disputed | Button pressed in Discord | Binary event |
| unlinked | By the owner, or the member left the persona | local, or the member's signed unlink |
| expired / revoked | | local |

**"Opened" is deliberately absent.** Knowing that a link was opened in a
browser but not redeemed needs a server that sees the open, which means a
tracking request from the landing page. That contradicts "what the developer
collects: nothing" and would tell that server which invite was opened from
which IP. Opening the link in the app *is* the redemption, so "joined" is the
honest signal. Decided: not tracked.

### 6.2 Binary side

A `migrate` package in `go_binary`:

- `!migrate send [--wave 10] [--every 1h]`: reads the outbox, checks each
  target is a current member of the Discord server (members intent), is not a
  bot and has not declined, sends the DM (6.4) with its buttons, writes an
  event, scrubs the URL. A failure is recorded and never retried silently.
- `/concord`: a slash command answered **ephemerally**, so only the caller
  sees it. If the caller's invite is still in the outbox, unsent, it is
  shown and scrubbed like a DM. If it was already sent and scrubbed, the
  link no longer exists on the owner's machine, so `/concord` is a
  **re-issue**: Binary runs `concord invites reissue`, the unredeemed invite
  is revoked, a new one minted, shown and scrubbed. An invite already
  redeemed is not re-issued this way; the caller is told to ask the owner.
  Discord authenticates the caller, so this is the same delivery guarantee as
  a DM, it works for members with DMs closed, and it is something the member
  asked for.
- Component handlers for **No thanks**, **Anonymise my old messages**,
  **That's me**, **Not me**. Each checks that the pressing user id is the
  invite's Discord user and writes an event.
- A watcher on `events-out.jsonl` that sends the confirmation DM (2.2).
- It holds no Concord key and never sees `isk` in use; it holds unsent links,
  which is why it runs on the owner's machine and scrubs as it goes.

### 6.3 Rollout

1. The owner announces the move in the server and says a DM from Binary is
   coming and what `/concord` does. An unannounced DM with a link from a bot is
   what phishing looks like; the announcement is what makes it credible.
2. Pilot: three members who will report honestly.
3. Waves of ten an hour, most active first. The host stays up.
4. One reminder at day 10 to those who have neither joined nor declined. No
   more after that.
5. Authors who left the Discord server cannot be reached by Binary. The owner
   may hand such a person a link by any channel he trusts; the registry records
   `delivery: by hand`, and the label is the same, since it was always his
   word.

### 6.4 The messages, exactly

The invite DM. The URL is wrapped in angle brackets so Discord draws no embed.

> **Benzene is moving to Concord.**
>
> This is your personal invite, Example Member. It opens Concord and puts
> you in Benzene under your own name, with the 12,345 messages you have written
> here since March 2021 already yours.
>
> <https://…/j#c=CP1…>
>
> It works once and only until 14 January. Whoever opens it first joins as
> you, so don't pass it on. If it goes astray, tell Avicenna and he will cancel
> it and send another.
>
> Opening it tells Benzene's members on Concord that this Discord account is
> you there. If you would rather join under a new name, or not at all, press
> **No thanks** and nothing is linked.
>
> There is no account to make and no password. Concord is end-to-end encrypted
> and runs between members' own devices.
>
> [No thanks] [Anonymise my old messages]

The `/concord` reply is the same text without the first line.

The confirmation DM is in 2.2. The reminder:

> Your invite to Benzene on Concord is still open until 14 January. This is the
> only reminder. `/concord` in the server gives you a fresh link; **No thanks**
> stops it.

After **No thanks**:

> Done. Nothing is linked and you will not be asked again. Your old messages
> stay in the archive under the name they were written with; press
> **Anonymise my old messages** if you want that changed.

## 7. Abuse and privacy

### 7.1 Who learns what

| Party | Learns | Does not learn |
|---|---|---|
| **The owner** | Which Discord account redeemed with which Concord account key, when, from what class of device; the network addresses the joiner dialled from (as for any join; a relay hides the IP); whether Discord confirmed or disputed. | Anything about the member's other guilds, contacts or messages elsewhere. |
| **Guild members** | The link-table entry: Discord name and id, Concord account key, the member's consent signature, and whether it is confirmed. | Anything about members who did not redeem. |
| **Discord** | That the account was sent an invite, the link text, button presses, the four-digit code and device class. | The member's Concord key or fingerprint. Unlike the self-claim, this path publishes nothing about the Concord identity on Discord. |
| **Whoever holds a link**, rightful or not | On redeeming it, before any consent: whose it is (Discord id and name, display name, portrait, message count, Discord roles). Then, as a member, the live channels and the archive pages they open, within the budget of 5.3.1. | Anything, without spending the link, which the owner sees. |
| **The landing host** | That some IP fetched a static page. | Which invite, which guild, the outcome. |
| **Rendezvous and relays** | What they learn of any join: peer ids and timing. | That the join was a personal redemption; the stream is Noise-encrypted to the host. |

The registry itself (Discord id, Concord key, times) is personal data on the
owner's machine. It stays in the encrypted store. Rows for invites that expired unredeemed
or were declined are purged after 30 days. Rows that were redeemed, revoked
or unlinked are kept for the life of the guild, because they are what stops a
dead invite from working again; **Forget** in the owner's panel reduces such
a row to its `iid`, state and public key.

### 7.2 Members who never redeem

They remain archive authors: a name, a portrait if the export had one, their
messages. No link is inferred, the invite expires, its public key is deleted,
and after the single reminder they are not contacted again.

### 7.3 Members who want to be anonymised

**Anonymise my old messages** records the request; the owner's panel shows it
as a task, since anonymising is a re-import (MIGRATION-DISCORD 5). Minting
refuses anyone on the anonymise list. A member who is already linked and asks
later is unlinked first, then anonymised. The existing caveat holds and is
repeated in the bot's reply: pages other members already fetched stay on their
devices until evicted.

### 7.4 Abuse

- **The owner as attacker.** He can already attribute anything to any name in
  an archive he signs. What he cannot do is link an archive author to a key
  that did not consent: there is no entry without the key's own `accept`. He
  can link an author to a key he controls himself; the label says the link is
  his invite, which is the truth.
- **Griefing with disputes.** Only the invite's own Discord account can press
  **Not me**. Whoever controls that account controls the link; that is the
  definition, not a hole. A press can remove an account from the guild
  only when that account was first seated by the invite and the link is still
  unconfirmed. A stolen Discord account pressing **Not me** on a confirmed
  member, or on someone who bound an existing account, ends the link and
  alerts the owner, and can do no more (2.2).
- **Mass DM as spam.** Tens of messages, in waves, announced in advance, to
  current members only, each with a one-press refusal that is honoured
  permanently.
- **Phishing that imitates the invite.** A look-alike DM pointing at a
  look-alike page can at worst get someone to install something. The
  announcement names the bot and the landing host; `/concord` gives a member a
  way to get the real link from inside the server without trusting any DM.
- **Privilege by theft.** A link grants membership and attribution only.
  Permissioned roles are granted by hand after confirmation (4.5).

### 7.5 Consent wording

The consent screen is in 4.4 and the DM in 6.4. The three things they must
always say, in whatever words: opening this joins **as you** and is visible to
members; it rests on **the owner's** invite; and it can be **undone**, with
what undoing does not do.

PRIVACY.md gains: a short section on personal invites covering 7.1; a line
that the landing page is static and makes no request; the page summaries of
5.4 under "Local-first storage" (sealed, like message bodies); and the account
backup file with what it does and does not contain (3.3).

## 8. Interop with the self-claim path

### 8.1 When each applies

| Situation | Path |
|---|---|
| Member is still in the Discord server and the owner runs Binary | Personal invite. It needs no claim window and no new export, which matters for Benzene: the September export exists and nobody claimed before it. |
| Member already uses Concord and is already in the guild | Either. The personal link opens in `bind` mode on their existing account: no new key, one consent tap. |
| Member wants a link other people can check without trusting the owner's bot | Self-claim. The post is public in the Discord server and carries the member's own signature. |
| A server with no bot, or an owner who will not send DMs | Self-claim, as MIGRATION-DISCORD describes. |
| Member left the Discord server | Neither automatic path. Personal invite delivered by hand (6.3), or the claim made in Concord and confirmed by the owner by hand (MIGRATION-DISCORD 2.2 to 2.4). |

The first-run card of MIGRATION-DISCORD 3.2 ("Were you in Benzene on
Discord?") is not shown to someone who arrived by personal invite, whatever
they chose on the consent screen.

### 8.2 One link table

An earlier draft of MIGRATION-DISCORD specified a table whose entries each
carried a claim. Since none of it is built, specify it once with a kind per piece of evidence:

```json
{ "v": 1, "guild": "<full guild id>", "chronicle": "<archive id>",
  "discordServer": "<discord server id>", "seq": 14,
  "links": [
    { "author": 12, "discord": "example_member", "discordId": "<discord user id>",
      "key": "<account pubkey>",
      "evidence": [
        { "kind": "invite", "iid": "<16 bytes>", "accept": "<member signature>", "at": 1797120400,
          "confirmed": 1797124000, "confirmedBy": "discord" },
        { "kind": "claim",  "claim": "<the claim line>", "post": "<message id>", "postedAt": 1797120400 }
      ],
      "roles": [ { "name": "Chem TA", "color": "#3fa77a" } ] } ],
  "signer": "…", "signerKey": "…", "sig": "…" }
```

Stored, served and verified as raw bytes, as manifests are. `seq` increases
with every edition; a client keeps the highest validly signed one. Every
client checks, per entry: the table signature roots at the effective owner; at
least one piece of evidence verifies under `key` (an `accept` per 1.5, or a
claim line per MIGRATION-DISCORD 2.12, or a `hand` claim per MIGRATION-DISCORD 2.4); `author` is within the named
chronicle. An entry that fails is dropped alone; the rest of the table stands.

`author` is an index into one chronicle, so a re-import means a new edition
with indexes resolved again from the author map. The members' signatures
cover the Discord id and the author's name and portrait, not the index or the
chronicle id, and stay valid for as long as the author keeps both (1.5).
Each client checks that the author at that index has the signed name and
portrait. An entry carries at most 4 pieces of evidence.

A third kind, `hand`, is the claim a member makes inside Concord and the
owner confirms by hand; its fields, its signed string and its checks are in
MIGRATION-DISCORD 2.2 to 2.4. It is the first kind built. A `hand` entry may
lack `discord` and `discordId` when the owner has no author map; its unit for
8.3 is then the author index. The table may also carry two optional top-level
fields defined there: `declined` (member, claim id and claim time) and `look` (MIGRATION-DISCORD
2.10). An unlink for `hand` evidence carries an empty Discord user id and the
claim id as its evidence id.

`confirmed` is absent until confirmation; an invite entry without it is drawn
with the unconfirmed mark. `confirmedBy` is `"discord"` (the bot saw the
press) or `"owner"` (marked by hand), and the card shows which (2.11). Both
are the owner's word and carry no signature but the table's.

**Unlinks are their own records, not part of the table.**

```json
{ "v": 1, "guild": "<full guild id>", "discordId": "<discord user id>",
  "key": "<account pubkey>", "kind": "invite", "evidence": "<iid>",
  "sig": "<Ed25519 by the account key>" }
```

signed over `"concord-discord-unlink/v2"`, guild id, Discord user id, account
pubkey, kind, evidence id, each length-prefixed. For invite evidence the id is
the `iid`; for claim evidence it is the claim's Discord post id.

- Every member stores valid unlinks and serves them: gossiped on the guild's
  meta topic and exchanged in sync as a set of their own, so the owner cannot
  drop one and a member who joins later still receives them.
- A client verifies an unlink under the key it names before storing it, and
  stores it only if that key belongs to an account the guild seats or has
  seated. At most 16 per account and 8,192 per guild. The set is never
  evicted; a guild that somehow filled it would stop accepting new link
  entries, not start forgetting withdrawals.
- **A piece of evidence named by a stored unlink is dead for good.** An entry
  is valid only if it has at least one piece of evidence that verifies and is
  not named by an unlink. No rule depends on any date: the only dates in an
  entry are written by the owner, and nothing signed by a member carries one.
- An unlink is itself replayable, harmlessly: it names one `iid` or one post,
  and a later link rests on a different one.

### 8.3 Conflict rules **[security review]**

The unit is the Discord account. It has at most one linked key at a time.

1. **Same key by both paths.** One entry, both pieces of evidence. Shown with
   the claim's wording first (2.11).
2. **Different keys, by any combination of paths.** No automatic winner and no
   "latest wins". The account shows **unlinked** until the owner decides, as
   MIGRATION-DISCORD 2.4 already rules for two claims. The owner's panel shows
   both pieces of evidence side by side: the claim with a link to its Discord
   post, the invite with its confirmation state. A conflict can only arise
   when a Discord account or a link was in the wrong hands, so stopping is
   right.
3. **Clients apply rule 2 to the table as they see it.** A table edition with
   two entries for one Discord id, or two entries for one author index, shows
   that persona as unlinked, whatever the entries say. The owner resolves it
   by publishing an edition with one.
4. **Re-issue is not a conflict.** An invite minted with `supersedes` replaces
   the entry when it is redeemed (2.8). If the superseded key also holds a
   valid *claim*, rule 2 applies instead, and the owner decides.
5. **One key, several Discord accounts.** Allowed, by either path. Alts are
   common and harm nobody.
6. **A dispute beats an invite and does not touch a claim.** **Not me**
   withdraws invite evidence. An entry that also rests on a claim keeps the
   claim.
7. **A member's unlink kills the evidence it names, permanently** (8.2). An
   entry left with no living evidence is no entry. A new link needs a new
   invite or a new claim post, and a new signature by the member.
8. **The owner's unlink needs no evidence and no reason.** An edition without
   the entry is the unlink. It cannot create a link, only end one.

## 9. Wire formats, threats, build plan

### 9.1 Wire formats in one place

| Object | Format | Defined in |
|---|---|---|
| Personal invite code | `CP1` + base64url of the compact encoding | 1.3 |
| Link | `https://<host>/j#c=<code>`, `concord://join?c=<code>` | 1.3 |
| Invite keys | `isk, ipk` from `HKDF-SHA256(s, "concord/personal-invite/v1/key")`; `iid = SHA-256("concord/personal-invite/v1/id" ‖ ipk)[0:16]` | 1.2 |
| Redeem proof | Ed25519 by `isk` over `"concord-personal-invite-redeem/v1"`, guild id, `iid`, host peer id, account pubkey, mode; each field length-prefixed | 1.4 |
| Acceptance | Ed25519 by the account key over `"concord-archive-link-accept/v1"`, guild id, Discord server id, Discord user id, lower-cased Discord name, author name, portrait hash, `iid`, account pubkey; length-prefixed | 1.5 |
| Confirmation code | `HMAC-SHA256(ipk, "concord-personal-invite-sas/v1" ‖ account pubkey)`, first 4 bytes mod 10⁴ | 2.2 |
| Request and response | optional `personal` object in `inviteRequest` and `inviteResponse`; older peers ignore it | 1.4 |
| Door | governance setting `door: open \| invited`, with the precondition that the owner alone holds `PermManageMembers` | 2.9 |
| Link table | signed JSON, raw bytes, `seq`-ordered, on the meta topic and in sync | 8.2 |
| Unlink | its own record: Ed25519 by the account key over `"concord-discord-unlink/v2"`, guild id, Discord user id, account pubkey, evidence kind, evidence id (`iid` or claim post id). Kept and served by every member as a set, on the meta topic and in sync; 16 per account, 8,192 per guild, never evicted | 8.2 |
| Button component id | `iid` and SHA-256(`redeemedBy`)[0:8], checked against the registry row on every press | 2.2 |
| Page request | served only to a seated account; budget for unconfirmed accounts | 5.3.1 |
| Author map, outbox, events | owner-local JSON lines | 6.1 |
| Account backup | `CAB1` header; key `HKDF-SHA256(account seed, SHA-256(header), "concord-account-backup-v1")`; 1 MiB secretbox chunks, counter nonces, final flag | 3.3 |
| Page summary | sealed under the store key: fixed-size keyed trigram Bloom filter, author set, has-counts; local only, never served | 5.4 |
| Account layout | `accounts/<16 hex>/` per account; `accounts.json` registry of ids; migration by renaming the whole data directory, sibling `D.new` with a `MIGRATING` marker | 12.2, 12.3 |

All signed strings are length-prefixed and start with a distinct domain label,
following `DeviceCert`. Lengths are capped on decode, by the receiver, wherever the
value comes from: names at the chronicle's caps, `avatar` at 8 KiB and
validated as a profile avatar, `roles` at 16 entries of 64 bytes, 4 pieces of
evidence per entry, the table at the manifest's 384 KiB.

### 9.2 Threat model

| # | Threat | Outcome | Why |
|---|---|---|---|
| T1 | Link forwarded, leaked, photographed or posted; a stranger redeems first | Stranger holds the persona, visibly unconfirmed on every row, until the real account presses Not me or the owner unlinks; then is out of the guild; owner re-issues. **Not recalled:** what they read in live channels meanwhile, and the archive pages they opened, at most 150 per serving peer | one use, unconfirmed mark, Not me, notice to owner, the serving budget of 5.3.1 |
| T2 | Real member and thief redeem at the same moment | Exactly one succeeds | per-invite lock; spent before admission |
| T3 | Captured redeem request replayed by another key or to another node | Refused | proof binds account key and host peer id; stream is Noise to the host |
| T4 | Owner's machine stolen or imaged | No outstanding invite is redeemable from it | registry holds `ipk`, not `s`; outbox scrubbed after send |
| T5 | Binary's host compromised before sending | Unsent links exposed | same machine as the owner; scrubbed per send; residual, bounded by T1's controls |
| T6 | Discord (company, or a compromised Discord account or session) reads the DM | Can redeem as that account | accepted: Discord account control is what a link means, in both paths |
| T7 | Landing host serves a page that exfiltrates the fragment | As T1 | static reproducible page, App Links bypass it, T1's controls |
| T8 | Tampered link pointing at an attacker's node | Member joins a fake guild; the real invite is not spent unless the attacker also redeems it, which is T1 | whoever can tamper already holds the link |
| T9 | Owner links an archive author to an unwilling key | Impossible, and it stays impossible after the member leaves: the acceptance is dead once its unlink is held | entry needs the key's own acceptance, not named by any unlink in the member-served set |
| T9a | Owner attaches a member's acceptance to a different author's messages | Dropped by every client | acceptance signs the author's name and portrait (1.5); residue: two authors identical in both |
| T9b | Owner withholds or drops a member's unlink | No effect | unlinks travel member to member, outside the table |
| T9c | An old unlink replayed after the member links again | No effect | it names one `iid` or post; the new link rests on another |
| T10 | Owner misattributes history to a key he controls | Possible, and already possible via the archive | labelled as his invite; not claimed otherwise |
| T11 | Revoked or expired link used to enter the guild as a stranger | Refused under `door: invited` by every committer on every build; admitted under `open`, as any invite code is today | 2.9 |
| T12 | Link theft used to gain a role | No | links carry no permission; roles are manual and gated |
| T13 | Stolen Discord account presses Not me on a genuine link | Link withdrawn, owner notified. The member is removed only if they were first seated by that invite and are still unconfirmed; a confirmed member or a bound existing account is never removed by a button | 2.2; component ids bound to `iid` and key |
| T13a | A press on an old confirmation message after a re-issue | Ignored | component id does not match the row |
| T14 | Thief talks the victim into pressing That's me | Thief's link loses its unconfirmed mark | residual; owner can unlink; same class as SAS social engineering |
| T15 | Flood of bad proofs at the host | Rate-limited; invites untouched | bad proof never spends; per-peer and per-invite budgets |
| T16 | Probing which invite ids exist | Nothing learned | unknown id and bad proof answer identically |
| T17 | Account backup file stolen, or tampered with | Unreadable without the recovery phrase; tampering detected | 3.3, which has its own table |
| T18 | A member sits unconfirmed indefinitely | Stays visibly unconfirmed; never becomes confirmed by silence | 2.7 |
| T19 | Member loses the only device | With the phrase: account back, history from the backup file, link intact. Without it: new account and the persona by re-issue | 3.3, 2.8 |
| T20 | Older committer ignores the door | Refuses everyone, because it does not hold the permission. The owner's own older device is the one exception, guarded at enable time and warned about after | 2.9 |
| T23 | Forged or replayed lines in the event files | Refused unless the registry row allows the transition; files are 0600 | 6.1 |
| T24 | `s` lingering on the owner's machine for `/concord` | It does not: after the scrub `/concord` re-issues | 6.2 |
| T25 | A backup or a host move revives an outstanding invite | `issued` rows arrive dead | 3.3, 4.6 |
| T21 | Malformed table, entry or personal block from a peer | Dropped; entry-level failure does not void the table | raw-bytes rule, caps, per-entry verification |
| T22 | Conflicting evidence for one Discord account | Shown unlinked until the owner decides | 8.3 rule 2 |

### 9.3 Build plan

Each stage ships on its own, with its tests, and leaves the product working
if the next one never lands. **Core** stages decide who may speak as whom,
what leaves the device, or what is readable at rest; each gets a Fable code
review before release. The others get the ordinary gate.

Stage 0 is not code: the review of this document (done; its findings are
folded in) and a Tamarin model of redemption beside the existing
link-handshake model, with these lemmas:

- an invite is redeemed by at most one account key;
- no redemption after revoke or expiry;
- an adversary who sees the redeem transcript but not `s` cannot redeem;
- an adversary holding the owner's registry but not `s` cannot redeem;
- an entry marked confirmed implies a **That's me** press by the invite's
  Discord account and no **Not me** after it;
- after an owner unlink, a member unlink or **Not me**, no redemption of that
  invite is accepted;
- **(R1)** after a member unlink naming an `iid`, no honest client accepts an
  entry resting on that `iid`, whatever the owner signs;
- **(R2)** **Not me** removes an account from the guild only if that account
  was first seated by the same invite and the link is unconfirmed;
- **(R6)** a published entry implies the key signed an acceptance naming that
  Discord id and that archive author;
- **(R8)** under `door: invited`, a committer that does not know the setting
  admits no newcomer (given the precondition of 2.9: it does not hold the
  permission, or it is the owner's own device);
- **(R11)** a restored registry admits no redemption of an invite issued
  before the restore.

| Stage | What ships | Core | Needs |
|---|---|---|---|
| S1 | Drafts, failed sends and per-account settings out of plaintext page storage | yes | |
| S2 | Importer: author map, picture dimensions, sizes in the report | no | |
| S3 | Link table, unlink set, marks. Built as slice 1 of MIGRATION-DISCORD 2.13, together with `hand` evidence: the owner links himself and confirms others by hand | yes | |
| S4 | Personal invite: mint, registry, redeem, consent, CLI | yes | S2, S3 |
| S5 | The door | yes | S4 |
| S6 | Page serving: members only, and the unconfirmed budget | yes | S3 |
| S7 | Link, landing page, scheme handlers, first run from an invite | yes | S4 |
| S8 | Binary's `migrate` package, the Migration panel | yes | S4 |
| S9 | Whole history: scheduler, pin, placeholders, keep-all-media | no | S6 |
| S10 | Search: page summaries, planner, filters | yes | S9 |
| S11 | Account backup file | yes | |
| S12 | Account directories and migration | yes | |
| S13 | Picker, add, switch, remove (desktop, single-file build) | yes | S1, S12 |
| S14 | Multiple accounts on Android | yes | S12 |
| S15 | The invite chooser | yes | S7, S13 |
| S16 | Self-claim path and the conflict panel | yes | S3 |

Benzene's pilot needs S2 to S8. The wider waves wait for S9 and S10, since
the whole searchable history is the point. S1, S11 and S12 depend on nothing
and can start at once. All tests that touch a profile run in isolated test
homes, and phone tests on the emulator, never the owner's session or phone.

**S1. Page storage.** Drafts, failed sends and per-account interface settings
move behind the bridge into the sealed store; what stays in page storage is
the allowlist of 12.5; CSP gains `worker-src 'none'`.
*As built:* the CSP is `worker-src 'self' blob:`, not `'none'`. The page runs
one dedicated worker of its own (the call seat's beat, built as a Blob worker,
which a hidden page's throttled timers cannot keep), and `'none'` would stop
it. A service worker cannot be registered from a `blob:` URL, so that source
admits none. Service workers are also shut out by the listener: it refuses any request
carrying `Service-Worker: script`, which is how a browser fetches a service
worker's script (`main_web.go` `noServiceWorker`), and a frontend test fails
on any registration call. IndexedDB keeps only the meme recipes, sealed with
AES-GCM under a key the core derives from the account's data key and releases
to its unlocked session (`PageKey`).
The one value of an account's left in page storage is the web build's
per-start API key, which the page needs to reach the core at all (sections 4
and 8 of the review).
Old values are carried at the first unlock on a device: a key that is not
on the allowlist is merged into the sealed store (field by field for JSON
objects, a newer stamped entry winning; by id for lists of entries) and
deleted from page storage only after the core has accepted the write; until
then, and before any unlock, it is never deleted. Once the device is marked,
page storage is whatever anyone who could open the page before unlock wrote
there, so only a draft (`concord.draft.*`, `concord.compose.*`) is carried, as
plain text and only where the core has none, and every other key is deleted
unread: a draft only fills a composer the person can see. Settings changed
while running an older build therefore do not come back (release notes). A
value over the core's bound is neither carried nor deleted.
The core names a value past its bound, and the page sets that one aside
(with a toast for a draft) and saves the rest; the page counts bytes as the
core does. A batch refused for the table's totals is said once in a toast
and not retried until the next change. A hidden page saves with an ordinary request; only a page going
away uses keepalive, for batches under 60 KiB, and puts the batch back if the
request is refused. Each accepted write is announced on the event stream to
the account's other open pages, which take it into their copy (merged field
by field with anything they have not yet saved); the outbox's send claims
are kept in the core and taken atomically (`ClaimSends`). A held device-link
code expires after ten minutes. `/rpc` bodies are capped at 48 MiB. The
`page-values` announcement goes to every page connected to the core, which is
one account today; at S12 it must be scoped to the account.
*Tests:* headless browser: after typing a draft and reloading, the draft is
restored and no page-storage value contains its text; a build containing a
service-worker registration fails; existing drafts are carried over and then
removed from page storage. Node: a refused first write leaves page storage
as it was; one oversize value does not stop the rest saving; a hide flush
keeps what it could not send; another page's change is merged.

**S2. Importer.** The owner-local author map (6.1); real picture dimensions;
the import report prints text, page and media sizes; `plan` flags authors who
share a name and portrait (1.5).
*Tests:* the map never appears in the manifest or any gossiped record; a
re-import yields the same author keys; no `0x0` picture tokens.

**S3. Link table, unlink set, marks.** The table of 8.2 with both evidence
kinds parsed and neither yet produced; unlink records, stored and served by
every member; the link mark, the unconfirmed mark on archived rows, live rows,
the roster and the card; `from:me`.
*Tests:* golden vectors for every signed string; raw-bytes round trip through
an older-build stub; one bad entry does not void the rest; a lower `seq`
never replaces a higher; an unlink kills its evidence across a later edition
that re-adds it, and for a member who joins after the owner dropped the
entry; an unlink signed by another key is not stored; per-account and
per-guild caps; two entries for one Discord id show unlinked; entry whose
signed author name differs from the manifest's is dropped; decode caps
(avatar, roles, evidence count); fuzz the decoders.

**S4. Personal invite.** `CP1`; the `personal` request and response fields;
the registry with `seatedBefore`; acceptance; `concord invites …` including
the events state machine; the join box accepting `CP1`; restore and host-move
rules for the registry (3.3, 4.6).
*Tests:* two redeemers racing under `-race`, a thousand rounds, exactly one
winner; same-key retry after a dropped Welcome; revoke racing redeem; expiry
by the host's clock with the joiner's wrong; a bad proof does not spend, and
a flood of bad proofs does not delay a valid one; unknown id and bad proof
indistinguishable; the registry on disk contains no `s`; `bind` on an
existing member sets `seatedBefore`; no acceptance leaves no entry; an
acceptance naming another author's name is refused; every disallowed event
transition is refused; `redeemed`, `revoked` and unlinked rows survive every
purge; a restored registry redeems nothing issued before it.

**S5. The door.** The governance setting; the newcomer rule on the owner's
devices; the precondition and its guard; the "open in effect" warning.
*Tests:* a plain `CI1` join by an unseated account is refused by the host and
by an older-build non-owner committer; heal and probe of a seated account are
served; a second device of a seated account is admitted; the door cannot be
turned on while another account holds the permission or an owner device is on
an older build; granting the permission while `invited` raises the warning
everywhere; a revoked personal link cannot enter.
*As built:* the setting is the governance op `door` (`Name` "" or
`invited`), the owner's alone and bound to its guild like the membership ops
(`internal/app/door.go`). The rule runs in `handleInviteRequest` after the ban
and kick checks. Each build says `door: 1` in its hello; the owner's client
keeps what each of his devices last said, by peer id, and counts a device it
has never heard say so, the original device included, as one that would let
anyone in. "Open in effect" rides the guild list (`door`, `doorOpen`), so
every member's client shows a banner in the channel and the guild settings
page **Who can come in** explains it; on the owner's client a device of his on
an older build turns it on too.
After review 30: a change of owner (a transfer or an heir's claim) opens the
door in the fold, since its precondition was checked against the old owner's
devices; the new owner shuts it again from his own client. An owner's device
that knows of other devices of its account holds joins from unseated
accounts after a start until it has applied one sync of the guild, so a door
shut from another of his devices while it was off is not missed. The owner
may say the original device, which cannot be unlinked, is gone; the
statement is withdrawn if that device greets on a build without the door.

**S6. Page serving.** Pages only to seated accounts; the hourly and total
budget for unconfirmed accounts, lifted on confirmation.
*Tests:* an unseated peer gets nothing; an unconfirmed account gets the 150th
page and not the 151st, across reconnects and device changes; confirmation
lifts the budget within one table edition; an account with no personal invite
is unlimited; the requester's own scheduler stops at priority 4 while
unconfirmed.

**S7. Link, page, first run.** `concord://join`; desktop scheme registration;
the landing page, served for the pilot from the project's GitHub Pages path
with no App Links, the host being a configuration value everywhere; the
consent screen and welcome card; the "already used" screen; host-unreachable
retry.
*Tests:* headless browser: the page makes zero requests after load and its
CSP blocks an injected fetch; the fragment never reaches a server log; cold
start from a link on the emulator lands in the channel; the code is never in
page storage; "already used" shows the Discord instruction first; an
end-to-end script from link to first rendered archive row with a time budget.
As built: the landing page is `docs/j/index.html`, one file whose meta CSP
allows only its own hashed script and style and data: images, with
no-referrer; it decodes the code in the page and sends nothing. The desktop
install registers `concord://` for the user (the launcher entry on Linux, the
per-user Classes key on Windows). The OS starts a second process with the
link; with Concord running it hands the link over the launch socket and
exits, and the running core keeps the code in memory and gives it to the page
once. A link must be the process's only argument: anything beside it is
refused with status 2 before any other flag is read, and the core holds only
`CP1` followed by 40 to 2045 base64url characters. The desktop (webview)
build does the same through its single-instance lock, one per profile
(named from a hash of the data directory): the second process passes its
arguments to the first and exits, and a cold start holds the link itself;
`desktop_e2e_test.go` drives that path with the built binary under Xvfb and
a private D-Bus (`CONCORD_DESKTOP_E2E=1`). A link that arrives while a
dialog is open waits behind it and opens when nothing else is. On Windows
the launch socket is a unix socket under `%LOCALAPPDATA%\Concord`, whose
inherited access list admits only the user, SYSTEM and the administrators;
Windows has no unix mode bits, so the check there is that the directory
lies inside the profile and is not a link elsewhere. It needs Windows 10
1803 or later and has not yet been run on a Windows machine (Wine has no
unix sockets). Where it cannot
be served, a link opened while Concord runs is not handed over and pasting it
still works. Opening a link only fills in the Join dialog; joining takes the
press. Before an account exists the first-run screen names the invite and
asks no name, and at the consent a new account takes the persona's name and
portrait. If no name arrives that way (the invite failed, the person
answered No or closed the Join dialog, or the profile refused the persona's
name), the app asks for one in a sheet with no way out but a name. A
redemption that never reached the host is kept as a waiting record in the
sealed store, retried with backoff from 20 seconds to 5 minutes and on
every return to the foreground, and shown as a nudge that does not need a
guild; a refusal ends it with a one-word reason. Only the person's press
writes a waiting record. The wait ends at the code's own expiry, or two
weeks after the press for a code without one (reason `unreachable`), since
every attempt tells the link's author that this person is online and from
where. An attempt finds the record again before writing: if the person put
the invite away meanwhile, nothing is written back, and a guild the host
let them into is left. The reason reaches the page as a field (error code
`personal-invite`, `detail.reason`), never by its wording. "Join as a
new member" on the "already used" sheet is not built: a personal code
carries no open-door invite to fall back on. The emulator test drives a
debug build of the tree through `adb reverse`; from the link to the first
archived row took 12.6 s.

**S8. Binary and the panel.** In `go_binary`: send in waves, `/concord` with
re-issue, the four buttons with bound component ids, the confirmation DM,
events both ways with files at mode 0600. In Concord: the Migration panel.
*Tests:* against a throwaway Discord server with three test accounts: DMs
closed gives "not deliverable"; a press by the wrong user, or with a stale
`iid` or key hash, is ignored; the outbox holds no URL after send;
`/concord` after the scrub revokes and mints; **Not me** on a `bind`, and
after **That's me**, unlinks and does not remove; **Not me** on a fresh
unconfirmed join removes. Then the pilot of 6.3.
As built so far: `concord invites` beside a running app no longer refuses.
When the app holds the profile, the command sends each step over the app's
launch socket (`internal/invitesrpc`) and the app runs it on its own state;
every file the command reads or writes stays on the command's side. The
command still asks for the passphrase, but it never crosses the socket: the
command opens the keystore with it, and answers a nonce from the app with a
MAC under a key derived from the account seed, which the unlocked app holds
too. The first request names only the profile, and an app holding another
one answers nothing more. The app checks one proof at a time, refusing a
second meanwhile, and pauses longer after each wrong one. A session lapses
after two minutes unused, ends when the command does or the app locks, and
past sixteen the one used longest ago gives way. The launch socket admits
only this user's processes. The desktop (webview) build serves no
launch socket, and beside it the command still refuses.

**S9. Whole history.** Priority order, scheduler, default pin, placeholders,
"Keep all media on this computer".
*Tests:* a simulated metered connection fetches nothing past priority 4
unasked; battery conditions on the emulator; a refusing peer is skipped;
keep-all-media pauses, resumes and survives a restart; no layout shift when
pictures arrive.

**S10. Search.** Page summaries with the invariants of 5.4, the planner,
filters, the per-channel and per-year strip, and the new DESIGN.md §11.1
wording.
*Tests:* on the real Benzene archive: every result of the old full scan is
returned by the planner for a corpus of queries; the latency targets as
regression tests; every sealed summary has the same length for pages of
every shape; the store on disk contains no plaintext trigram of a known
message; a summary is gone after its page is evicted, unpinned or replaced
by a re-import; search with the network off.

**S11. Account backup.** Export; the restore step on the recovery-phrase
path, verifying the whole file before applying anything but history;
rejoin by heal; optional scheduled export, off by default; the account backup
as the default in the interface, `.archive` under "more".
*Tests:* export, wipe, restore from phrase and file on a clean home; every
guild returns by heal, including the case where the lost device was the
account's first (its leaf is evicted and replaced) and the case where it was
a linked device (the new leaf sits beside it until it is unlinked); wrong
phrase reported before any chunk is read; a file cut at every chunk boundary
applies no profile, settings or contacts; flip, reorder and splice are
detected; restore on an in-use device adds history and nothing else; a
kicked account's restore is refused at the door; an owner's restored
registry has no `issued` rows; fuzz the record parser behind a valid key;
golden vectors for key, check and nonces.

**S12. Account directories.** The layout and the two-rename migration of
12.3, with no change to the interface: one account, now in a subdirectory.
`openBotFile` and every other consumer take the account directory.
*Tests:* on a copy of a real profile: kill the process at every point of the
migration and restart, and the account is complete, byte for byte; **an older
build started at every one of those points** never ends with two accounts'
files in one directory, and whatever it creates is adopted whole; a pending
erase is finished first; a directory that cannot be renamed runs as a single
account with nothing changed; `accounts/<id>` as a symlink, or on another
filesystem, is refused; the bot attach refusals hold on a migrated home; an
explicit `CONCORD_HOME` is left in the old layout; a damaged registry is
rebuilt.

**S13. Picker, add, switch, remove.** Desktop and the single-file build;
switch by re-executing the process.
*Tests:* after a session in A and a switch to B, the process that held A's
seed no longer exists; nothing under B's directory contains any of A's keys,
ids or text, and the reverse; a tab from before the switch is refused and
says so; removal with crash injection at each step; removing any one of N
accounts leaves the other N−1 directories byte-identical and follows no
symlink; the same account twice is refused; eight accounts work, a ninth is
refused.

**S14. Android.** `NodeHolder` by account; labelled notifications; the tap
path; switch by restarting the app process.
*Tests:* two accounts on the emulator; a notification carries the account's
label; a tap for the inactive account lands on the picker and opens nothing;
tray reply after a switch is refused; fingerprint unlock of A does not open
B; a `START_STICKY` restart brings back the last active account or nothing.

**S15. The invite chooser** (12.6).
*Tests:* each of the three choices end to end; backing out spends nothing;
the code crosses the re-exec only on the inherited pipe (not in the argument
list, the environment or any file); the app killed between "make a new
account" and redeem leaves an unspent invite and a usable new account.

**S16. Self-claim.** The signed claim line of MIGRATION-DISCORD 2.12 producing `claim` evidence
in the same table, claim unlinks by post id, and the conflict panel.
*Tests:* each rule of 8.3.

## 10. Decisions

Taken by the owner on 13 December 2026, and, where marked *, on his behalf
while he was away, following the security review:

| # | Decision | Taken |
|---|---|---|
| D1 | Hold before a link is shown | **No hold.** The link is shown at once with a visible unconfirmed mark until **That's me** (2.7). |
| D2 | What **Not me** does | Unlinks and returns the persona to unclaimed. It removes the account from the guild only if that account was first seated by the invite and the link is still unconfirmed; otherwise removal is the owner's act (2.2, R2*). The owner can unlink anyone at any time; a member can leave a persona themselves, finally (2.12). |
| D3 | The door | `door: invited` for the migration. While it is on, the owner alone holds the admit, kick and ban permission (2.9). |
| D4 | Landing page | One static file built from the repository, on a project-controlled host. The pilot runs from the project's GitHub Pages path without App Links; a domain adds App Links later with no change to links already sent (4.1). |
| D5 | Passphrase | **Required for every account**, invite arrivals included. The passphrase-less keystore is out of this design (Appendix A). |
| D8 | Delivery | Both: announced, DMs in waves, `/concord` for everyone else (6.2, 6.3). |
| D9 | Tracking "opened" | No. Sent, joined, linked, confirmed (6.1). |
| D10 | Roles | Discord roles as display text; Concord roles by hand (4.5). |
| D11 | Link lifetime | 30 days, one reminder on day 10. Link validity only; history is unaffected (2.5). |
| D12 | Who gets a link | Everyone still in the server who is not a bot. |
| D13 | MIGRATION-DISCORD | Merged: one link table; the personal invite is the main road and the claim the checkable alternative (8). |
| D14 | iPhone | Said plainly on the landing page; the invite stays valid; Pocket is Pocket's. |
| R3* | Archive for an unconfirmed account | Only the pages it views, enforced by the peers that serve them, up to a budget. The bulk download starts on **That's me** (5.3.1). Consequence accepted: a member who never confirms keeps reading but never holds the whole archive. |
| R9* | Loopback origin | One origin for all accounts, on the four conditions of 12.5. Moving drafts out of plaintext page storage is done for single accounts too, as its own early stage (S1). A separate origin per account when **Keep online** is designed. |
| Switch* | Desktop account switch | Re-executes the process (12.5). |
| O2* | Scheduled account backups | Offered, off by default. |
| O3* | Account backup versus `.archive` | The account backup is the default in the interface; `.archive` stays restorable, under "more". |

Added by the owner: the whole history on every device with offline search
(5), the account backup file (3.3), and multiple accounts on one device (12).

Still open:

| # | Question | Note |
|---|---|---|
| O1 | Which domain serves the landing page. | Not blocking: the pilot uses GitHub Pages. A domain must be able to serve `/.well-known/assetlinks.json` at its root. |
| O5 | During the migration only the owner can kick, ban and serve heals (2.9). Acceptable for Benzene? | Yes for a guild of this size. Splitting the permission into "admit" and "remove" is the fix if it chafes. |

## 11. For the reviewer

The first review's findings are folded in; this list is for the code reviews
of the core stages.

The parts that decide who speaks as whom:

- that the registry keeps `ipk` and never `s`, and that the proof binds the
  account key and the host's peer id (1.2, 1.4);
- that the invite is spent before admission and is idempotent only for the
  same key (1.4 steps 3 and 5);
- that consent is the account key's own signature over the Discord id, taken
  after the host has named it (1.5);
- the unconfirmed mark and the two Discord buttons: that a link is public at
  once, that confirmation is the owner's word, and that silence never confirms
  (2.2, 2.7, 2.11);
- the three ways a persona returns to unclaimed, and that a dead invite stays
  dead (2.12);
- the door, and the guard against older committers (2.9);
- the account backup file: key derivation from the seed, header binding,
  chunk nonces, what is deliberately left out, and rejoin by heal (3.3);
- that page summaries are sealed, fixed-size, local, and can only exclude, and
  the leakage comparison that chose them (5.4);
- multiple accounts: the migration's crash safety, path confinement by id,
  token rotation and the shared page origin, and what a link or notification
  tap may do to a locked account (12);
- the conflict rules, especially that two keys for one Discord account never
  resolve automatically (8.3);
- that a link confers no permission, and never makes archived mentions resolve
  or archived rows interactive (1.1).

## 12. Multiple accounts on one device **[security review]**

Needed by personal invites (someone who already has an account may want the
persona as a separate one) and wanted on its own. Today there is one account
per data directory, and `CONCORD_HOME` is a development override
(`internal/app/paths.go`).

### 12.1 What the member gets

- Several accounts on one computer or phone, up to eight.
- The unlock screen becomes an **account picker**: each account's name and
  picture, when it was last online, and **Add account**. Choosing one asks for
  that account's own passphrase (on Android, its own fingerprint unlock if
  that account turned it on).
- **Quick switching** inside the app: the profile menu lists the other
  accounts (`Ctrl+Shift+A` on desktop). Choosing one locks the current account
  and opens the target's unlock with the field focused. One passphrase, or one
  touch on Android, and the switch is done.
- **Add account** offers the three first-run doors that exist: create, add
  this device to an account, restore from a recovery phrase. An account
  already on the device is refused by fingerprint.
- **Remove from this device** (12.7).

One account is active at a time. That is the security model as well as the
first implementation (12.4).

### 12.2 On disk

```
<data dir>/
  accounts.json            the registry
  accounts/<id>/           one account, complete
      keystore.json  keystore.json.lock
      concord.db  (-wal, -shm)
      files/  mls/  memes/
      netconfig.json  netconfig.json.bak  peers.json
      concord.log
  release.json  release.key     the updater's state; belongs to the install
```

`<id>` is 16 random hex characters chosen when the account is added. It is not
the fingerprint: it has to exist before the key does, and it never needs to
change. Every per-account path is derived from the data directory and the id.
The registry stores **ids, never paths**, and an id that is not exactly 16 hex
characters is refused, so no registry content can point an operation outside
`accounts/`.

```json
{ "v": 1, "last": "<id>",
  "accounts": [ { "id": "…", "name": "Avicenna", "avatar": "<small data URI>",
                  "added": 1797000000, "lastOnline": 1797120000 } ] }
```

The name and picture are copies for the picker, refreshed at each unlock. They
are already in the clear in each account's database, so the registry tells a
stolen disk nothing new, but it does put the list in one place, with each
account's `lastOnline`, which is new metadata; M12 says so. A 16-hex name is not enough to confine anything: an entry `accounts/<id>`
that is a symlink satisfies it and points anywhere. So every operation first
checks, without following links, that `accounts/<id>` is a real directory on
the same filesystem as the data root, and opens what it needs beneath it
(the `openbeneath` helpers the importer already has). An entry that fails is
not an account: it is not listed, opened or removed.

The registry is a cache: if it is missing or damaged it is rebuilt by
listing `accounts/*/keystore.json` under the same check. It is written by temp file, fsync, rename,
fsync of the directory.

### 12.3 Migrating the existing account

The first version of this section moved the account's files into
`accounts/<id>/` one rename at a time under a journal. The review found the
hole in that (R15): an older build started against a half-moved directory
finds a root with some of an account's state and no keystore, or the reverse,
and can create a second account beside the first one's files. The fix is to
never have a half-moved directory. **The whole data directory is moved by one
rename**, so at every instant each account's directory is complete.

With `D` the data directory (for example `~/.config/concord`) and `D.new` a
sibling of it:

0. Preconditions. Take a migration lock in `D`'s parent, outside `D`. Finish
   any pending erase first (the keystore tombstone of `erase.go`, the erase
   record a restore or link leaves, and the stray `data-erase-pending` file of
   `paths.go:223`). If the root holds account data with no keystore, the
   existing first-screen choice (`DataWithoutKeystore`) is resolved in place
   before any migration. Checkpoint and close the database, so there is no
   `-wal` or `-shm`, and hold no file inside `D` open.
1. Create `D.new/accounts/`. Copy the install-level files (`release.json`,
   `release.key`) into `D.new/` and fsync. Write `D.new/MIGRATING` naming the
   new account id.
2. Rename `D` to `D.new/accounts/<id>`. Fsync both parents. **This is the
   migration.** Before it, `D` is the old layout, untouched. After it, the
   account is whole inside `D.new`.
3. Rename `D.new` to `D`. Fsync. Write the registry, remove the copied
   install-level files from inside the account directory, remove `MIGRATING`.

A start that finds `D.new` resumes: if step 2 has not happened, it discards
`D.new` and begins again; if it has, it performs step 3.

An older build started at any point sees one of three things, none of them a
mixture: the old layout, complete (before step 2); no data directory at all
(between steps 2 and 3, for an instant), where it creates a fresh one and
offers first run; or the new layout (after step 3), whose root has no keystore
and no account data, so it offers first run too. If someone does create an
account with an older build in the second or third case, that account is a
complete old-layout root, and the next start of the new build adopts it by
the same two renames: `D/accounts` is first moved to `D.new/accounts`, then
`D` becomes `D.new/accounts/<id2>`, then `D.new` becomes `D`. No file of one
account is ever in a directory with a file of another.

If a rename cannot be done (the data directory is a mount point, its parent
is not writable, a scanner on Windows holds a file open after retries), the
migration does nothing, the build runs that directory as a single account
exactly as today, and the picker says why another account cannot be added,
naming the directory and the account id it would have used. There is no
fallback to copying.

**Explicit homes do not migrate.** A directory named by `CONCORD_HOME` (bots,
tests, the multi-peer development setup) is one account's directory and stays
that way, in the old layout, with no registry.

**Every consumer of the data directory takes the account directory.** The
keystore, database, blob store, MLS state, peer cache, network configuration
and log are opened through one function of (data root, account id). In
particular `openBotFile` in `cmd/concord/botattach.go`, which refuses to send
files "at the top of home and under `mls/`" by path and by file identity, is
given the account directory as its home and additionally refuses the whole of
`<root>/accounts/` and the registry. Without that change a bot on a migrated
home would treat its own keystore as an ordinary file in a subdirectory.

Downgrading is not supported, and it destroys nothing.

### 12.4 Isolation

| Thing | Rule |
|---|---|
| Keys | Each account has its own keystore and its own passphrase. Unlocking one derives nothing about another. A lock or a switch ends the process that held the outgoing account's keys and starts a new one on the picker (12.5). |
| Database, blobs, MLS state, peer cache, rendezvous configuration, log | Per account, inside its directory. A rendezvous adopted from an invite becomes that account's only. |
| Network identity | Different account and device keys, so different peer ids, and never online at the same moment. **Not unlinkable**: both use the same IP address, and anyone who shares a guild with both, or runs a rendezvous both use, can notice. Concord is not an anonymity tool, and the add-account screen says so in a sentence. |
| Updater, release key | Shared. They belong to the install. |
| Fingerprint unlock (Android) | Per account. The device slot already names the account and device keys it opens and has its own Keystore alias per enrolment. |
| Deep links and notification taps | Carry an account id. Ids are not secret, so a crafted link can preselect an account on the picker, and that is all it can do: links never unlock an account and never act inside one that is locked. This must stay true when **Keep online** arrives. |
| Share target, clipboard, drag and drop | Reach the active account only. |

### 12.5 The local web page and its token **[security review]**

The single-file build and the desktop app serve one page from one loopback
listener. Nothing about the listener, its Host and Origin checks or its
address changes. All accounts share that one browser origin. The review
accepted this for now on four conditions, and all four are adopted. A
separate port per account was considered and does not help today: the other
port's page is also served before unlock, and its storage is as readable.

1. **No account's plaintext lives in page storage.** Today unsent drafts and
   failed sends sit in the browser's storage in the clear. On a shared
   computer anyone who can open the origin, at the picker and with no
   account's passphrase, can read them with the browser's own tools. Drafts,
   failed sends and per-account interface settings move into the account's
   sealed store, reached through the bridge, so they exist only behind that
   account's unlock. This is worth doing for a single account too and is its
   own early stage (S1).
2. **What remains in page storage is a fixed allowlist** of device-level
   values (zoom, window state, the picker's last choice), each parsed as a
   number or one of a fixed set of words and never used as markup, style, a
   URL or code. A session in account A therefore cannot plant something that
   runs in B's. Anything else found there is deleted at load. (As built in
   S1: anything else waits for the next unlock, which deletes it, carrying
   it into the sealed store only on the device's first migration, or if it
   is a draft the account has none of; nothing reads it from page storage
   before. The web build's per-start API key is on the allowlist.)
3. **No service worker, ever, on this origin.** None is registered today; the
   page's CSP gains `worker-src 'none'`, and a test fails the build if a
   registration call appears. A service worker would outlive a switch and sit
   in front of the next account's page and token.
4. **The invite secret never touches page storage.** `deeplink.js` keeps a
   pending device-link code in `sessionStorage` today; a `CP1` code is handed
   straight to the core and held in its memory, and the pending device-link
   code moves with it.

**A switch re-executes the process.** Zeroising a seed and closing a database
is not a promise Go can keep about every copy, and process-wide state (caches,
the libp2p host, the log) outlives a Service. So lock, switch and remove end
the process and start a new one on the picker. "Nothing of A survives" is then
a statement about a process that no longer exists. The new process has a new
access token; a tab left open on account A holds a dead one and, by the
mechanism already on main, says its key stopped working or picks up the new
launch. The invite code of 12.6 crosses the re-exec on an inherited pipe: not
in the argument list, not in the environment, not on disk.

A separate origin per account becomes **required** when **Keep online** is
designed: two live tokens in one origin would let a script in one session
drive the other.

### 12.6 Opening a personal invite when an account exists

The link opens a chooser before anything is sent:

> **You have a personal invite to Benzene.**
>
> [Use my current account: Avicenna]
> [Use another account…]            (only if there are others)
> [Make a new account for this persona]

- **Use my current account** redeems with that account: `bind` if it is
  already a member, an ordinary join otherwise, then the consent screen of
  4.4, with one added line: *"Benzene's members will see this persona linked
  to the same account you use everywhere else."* The account's profile is
  not changed (MIGRATION-DISCORD 2.9).
- **Make a new account for this persona** runs the ordinary first run (a
  passphrase, the recovery phrase) into a new account directory, redeems as
  that account, shows consent, and leaves the member in the new account. The
  previous account is locked, exactly as in a switch.
- The invite is spent only when the chosen account redeems. Backing out of
  the chooser costs nothing. The code is held by the core, never in page
  storage, crosses the process re-exec on an inherited pipe (12.5; on Android
  as an extra on the restart intent, read once and never persisted), and moves
  into the new account's sealed store once that exists. If the app dies in
  between, the member taps the link again.

A persona redeemed into the wrong account is undone by leaving the persona
(2.12) and asking the owner for a new link.

### 12.7 Removing an account

**Remove from this device**, from the picker or from Settings. It names the
account and its fingerprint, says whether another device or a recovery phrase
is known to exist, and asks for the same confirmation the existing erase asks
for; the forgotten-passphrase path reaches it too.

It reuses the erase machinery (`internal/identity/erase.go`). The keystore is
condemned first, by tombstone, so the account reads as gone from that instant
and a stalled writer cannot bring it back. Then the account's directory is
emptied and removed, its registry entry dropped and its page-storage keys
cleared. An interrupted removal completes at the next start. The tombstone
condemns exactly one keystore file, by hash and file identity, as today, and
removal first checks that `accounts/<id>` is a real directory (12.2), opens
paths only beneath it and **follows no symlink inside it**: a link found
there is unlinked, never traversed. No other account's file, and nothing
outside the data root, can be reached by it. Removing the active account returns to the picker;
removing the last one returns to first run.

Removal does not ask for the account's passphrase. That is today's erase
behaviour, and it cannot honestly be otherwise for someone who can delete the
files, but on a shared device it means one person at the picker can destroy
another's local copy (M15). The confirmation says what will be lost and
whether a phrase or another device is known to exist.

Removal erases this device's copy. The account lives on wherever else it is,
and other members see a device go quiet, not an account deleted.

### 12.8 What runs for the accounts that are not active

**At first: nothing.** Only the active account has a node, a database handle
or keys in memory. An inactive account receives nothing, notifies nothing,
and catches up when it is next unlocked, by the catch-up and mailbox that
exist. The picker shows *"last online 3 hours ago"* so nobody takes silence
for an empty inbox.

Later, as its own piece of work: **Keep online**, per account. It means a
second unlocked account in the process, with its own node and its own
listener, and it changes the model above (two seeds in memory, notifications
from an account that is not on screen), so it is not designed here.

### 12.9 Android

- The data directory is `files/concord/` as now, with the same layout inside.
  `NodeHolder` remains the one owner of the core and holds the active
  account's node: `Concord.start(dataDir)` gains the account id. A
  `START_STICKY` restart boots the account that was last active, and only if
  it can open without a person (it cannot, without fingerprint unlock, which
  is today's behaviour).
- One foreground service. Its tray line names the active account when there
  is more than one.
- **Notifications are labelled by account** whenever more than one exists: the
  account's name as the notification's sub-text, and a notification channel
  group per account so each can be silenced on its own. With only the active
  account online, every notification is the active account's; the label is
  there so that stays obvious, and so **Keep online** needs no redesign.
- A notification tap carries the account id through `OpenGate`, beside the
  secret it already carries. A tap for an account that is not the active one
  opens the picker on that account and stops.
- Tray reply and mark-read act through the node that raised the notification
  and are refused if that account is no longer active.
- `BioUnlock` needs no change beyond being asked per account.
- A switch stops the service and restarts the app process, for the reason
  given in 12.5.
- A notification channel group per account puts account names in Android's
  system settings, readable by whoever holds the unlocked phone (M12).

### 12.10 Threats

| # | Threat | Outcome |
|---|---|---|
| M1 | Someone using account A's unlocked session, or sitting at the picker with no account at all, tries to reach B | B is sealed under its own passphrase, and after S1 nothing of B's (drafts, failed sends, settings) is in page storage to be read with the browser's tools. A switch requires B's passphrase or B's fingerprint enrolment. |
| M2 | A browser tab or page left open from A after a switch | Its token is dead and its streams closed; it reloads to the picker. |
| M3 | A notification from B appears while A is in use | Cannot happen while only the active account is online. Labelled per account regardless. |
| M4 | A deep link or notification tap names an account | It selects that account on the picker. It unlocks nothing and does nothing inside a locked account. |
| M5 | Crash or power loss during migration | One rename moves the whole account; the next start resumes or restarts. No account file is copied or deleted. |
| M6 | An older build run during or after migration | Sees the old layout whole, or no account. It can never see part of one, so it cannot create an account beside another's files. What it creates is adopted whole. |
| M7 | Removal interrupted, or aimed at the wrong account | Completes at next start. The confirmation names the account and fingerprint; the tombstone condemns one file; paths are confined beneath that account's real directory and no symlink is followed. |
| M8 | A tampered registry, or a symlink planted as `accounts/<id>` | The registry holds ids, not paths; an id must name a real directory on the data root's filesystem; a missing or damaged registry is rebuilt from the directories. Tampering can hide or mislabel an account on the picker, not open one or aim a removal elsewhere. |
| M9 | The same account added twice, or two processes on one account | Refused by fingerprint; the per-account keystore lock stands. |
| M10 | A's fingerprint enrolment used to open B | Each slot names the keys it opens and has its own Keystore alias. |
| M11 | A network observer, rendezvous or shared-guild peer links two accounts | Not prevented: same address, alternating presence. Stated to the member. |
| M12 | A stolen disk, or the unlocked phone's system settings | Learns that these accounts share a device, when each was last online (new, in the registry), their names (also in Android's notification settings), and for each what a single account's clear metadata already gives. Sealed content stays sealed per account. |
| M13 | Script injection in one account's session reaches another account | Nothing of the other account is in page storage (S1); global keys are an allowlist of inert values; no service worker can exist; the process and token do not outlive the switch. One origin stays acceptable only while one account is live at a time. |
| M14 | A personal invite redeemed into the wrong account | The chooser names the account. Undone by leaving the persona and a re-issue. |
| M15 | A person at the picker removes an account that is not theirs | Possible, as erase is today: no passphrase is asked. One user of a shared device can destroy another's local copy, not read it. The account survives on its other devices and by its recovery phrase and backup file. Stated on the add-account screen. |
| M16 | A bot's `attach` sends its own keystore after migration | Refused: `openBotFile` takes the account directory and refuses `accounts/` whole (12.3). |

### 12.11 Build stages and tests

In 9.3: S1 (page storage), S12 (directories and migration), S13 (picker and
switch), S14 (Android), S15 (the invite chooser). S12 ships on its own and
should soak before S13. Personal invites do not wait for any of it: until
S15, a member who already has an account is offered **Use my current
account** only.

## Appendix A. Later, separate project: a keystore with no passphrase

Not part of this design. Recorded so the idea is not lost.

The keystore could hold a device slot alone, with its secret released by the
operating system while the user's session is unlocked: Android Keystore with
an unlocked-device requirement, DPAPI on Windows, the login keychain on macOS,
a Secret Service on Linux, and the passphrase wherever none of those exists.
First run would then ask for nothing, with the recovery phrase deferred,
nudged, and required before sensitive acts.

What it would have to settle before it is built: a new keystore format that
older builds refuse without offering erasure; the honest statement that a
passphrase protects a closed Concord from someone inside an unlocked session
and an OS-held key does not; that losing the device becomes the way to lose
the account, so backup nudges and gates carry real weight; Android backup and
device transfer, where the Keystore key does not travel; and one new
dependency for Linux. It would need its own security review and its own
decision.

## 13. Addendum, 20 December 2026: links the owner hands out, and roles on confirmation **[security review]**

Sections 1 to 12 assume Binary delivers each link and carries the
confirmation (2.2). The first wave goes out by hand instead: the owner copies
each person's link from People and sends it himself, over whatever chat he
already has with that person. This section is the delta. Everything not named
here stands as written.

### 13.1 Minting from People

Each name in People that an invite could go to (an archived author with a
Discord id in the author map, not a bot, not retired or offered by the
register, and with no link) gets an **Invite** action. It mints one invite
through the same `mintOne` the CLI uses, with `delivery: hand`, the default
30 days, and the Discord roles of 13.4 as display text. The link comes back
once, shown with a Copy button; it is not stored anywhere on the owner's
machine afterwards, exactly as an outbox line once scrubbed. A person whose
invite is out shows its state instead (sent by hand, joined, waiting for the
code, confirmed), and **New link**, which is `InvitesReissue`: the old link
dies, so a lost or mistyped message is fixed by sending the new one.

**Invite all** mints for every such name that has no invite yet, and shows
the result as one list, a line per person, each with its own Copy. What a
line copies is a message ready to send that names the person ("Ada, this is
your personal invite to Benzene..."), so a link pasted into the wrong chat
says whose it is. There is no copy-all: a whole list of bearer links in one
clipboard entry would reach clipboard history. Names that already have a
link out are counted and left alone: re-minting them would kill links that
may already have been sent. The list exists only on screen, never in page
storage or a log.

Mint, re-issue, confirm and the role grants are core commands with generic
RPCs, owner only (`requireOwner`, as the CLI). The page holds no logic of its
own beyond drawing what the core returns.

### 13.2 The confirmation, by hand

Without Binary nobody presses **That's me**, and the welcome card's sentence
about a Discord message (4.4) would be false. For an invite whose delivery
is `hand` the host says so in the join answer (`personal.confirm: "owner"`),
and the joiner's card says instead (a joiner on a build before this one
shows the Discord sentence; the first hand wave assumes the current
release):

> **Check code 4827.** Tell Avicenna these four digits, in the chat where he
> sent you the link. Until he confirms them, members see your link as not yet
> confirmed.

The owner's side of the check:

1. People shows the redeemed name as **waiting for the code**, with the
   device class and when it joined. It does **not** show the code.
2. The owner asks the person, in the chat he sent the link to, what their
   Concord shows. He types the four digits they answer into **that name's
   sheet**; there is no box elsewhere and no lookup by code, so a code typed
   is always checked against the person the owner is looking at.
3. The core compares them with `pinvSAS(ipk, redeemedBy)` in constant time,
   inside the same locked row update that confirms, and only for the
   redeeming key the sheet showed (its fingerprint travels with the code):
   a sheet drawn before an **Unlink and re-issue** cannot confirm the
   redemption that came after it. Spaces and dashes are dropped first.
   A match confirms the row (`confirm: confirmed, confirmedBy: owner`), and
   the next table edition drops the unconfirmed mark; the card says
   *"confirmed by Avicenna by hand"* (2.7). A mismatch confirms nothing and
   says the code is not the one this account was given; after three
   mismatches on one invite the code box is closed for it and only
   **Unlink** and **Unlink and re-issue** remain.

Why the owner types rather than reads out: if the page showed the code, the
owner could read it to whoever asks, and a person who forwarded or lost the
link could be talked past by the holder ("yes, 4827"). The holder of a
forwarded link sees a code on their own screen, but has no way to say it in
the chat the owner sent the link to unless they control that chat account,
which is the delivery channel the whole scheme already rests on (2.1). The
rightful person, if someone else redeemed first, sees "already used" and no
code, and tells the owner that instead.

The check therefore proves what the Discord press proves, over a channel
the owner chose: the account the link was sent to sees the code the
redeeming key was given. It is the owner's word, as a Discord press is, and
labelled so.

What it does not stop: the rightful person reading their code to a thief
who then relays it (the residue of 2.2); and an owner who sends a link over
a chat the person does not control. The page says, beside the code box,
to ask in the same chat the link went to.

`concord invites confirm` (the CLI's unchecked confirm) stays for the owner
who confirmed by other means, and records `confirmedBy: owner` the same way.
The panel never offers an unchecked confirm.

The Discord path's files cannot touch a hand link. Every event for it is
refused, `sent`, `failed`, `decline`, `confirm` and `dispute` alike: the
iid, Discord id and key hash an event carries are public once the link is
in the table, so a file could otherwise confirm without the code, or
disown and remove a person; `delivery: hand` never changes; and `invites watch` never exports a hand
link's redemption, so its code goes to no file and no bot. A re-issue, from
People or the CLI, keeps `delivery: hand`.

The "already used" sheet adds: if the owner asks you for a code, tell him you
have none; never pass on a code for someone else.

### 13.3 Not them

A mismatch is evidence, not a verdict: people mistype. The sheet offers
**Unlink** (the owner's unlink of 2.12) and **Unlink and re-issue** (2.8)
after any mismatch. Removal from the guild follows 2.2's rule: offered only
for an account this invite first seated (`seatedBefore` false) and never
confirmed.

### 13.4 Roles on confirmation

The roles a person held in the old guild are on each of their archived
messages (`chronicleMessage.Roles`, written by the importer from the
export's member list, as this guild's role ids). The roles of an author are
those on the author's newest archived message that carries any.

When a link from a personal invite becomes **confirmed**, by either path,
and the member accepted it (a "Join without my history" is never given
roles), the owner's device grants the member, by ordinary `role_assign` ops
signed by the owner, each of those roles that is **cosmetic**:

- the role exists in the guild now;
- it carries no permission bit (`perms == 0`);
- no channel's access rule names it, in `AllowRoles` or `DenyRoles`, for
  view or send, in the live records or the held ones: a role that opens a
  private room is a power, and one that shuts a member out is not a label;
- it ranks below every role that has a permission bit or a place in an
  access rule. Rank alone decides who may kick, ban, mute or re-role whom,
  and the importer makes roles at positions 1..n, so a powerless label
  placed above a moderator's role would put its holder beyond that
  moderator.

Every other role of the author is listed on the sheet as **waiting for
you**, each with a **Give** button that is the ordinary role assignment. Nothing with a
power is ever granted without that tap.

The grant runs once per invite, from `reconcileInvites`. The intent is
written to the row first (`rolesGranted`), under the row's lock and only if
the row still stands confirmed; then the ops are issued; then the row is
marked done. An unlink between the confirmation and the pass grants
nothing, and a crash mid-grant leaves the list the take-back works from. A
role the owner later takes away is not handed back. A link stands, for this, while
the row is confirmed and accepted, its evidence is in the held table (the
owner's plain Unlink drops the entry and leaves the row), and the archive
still has the author by the name the consent signed. The role pass is
serialised, and a link that went while its grants were out has them taken
back at the end of the same pass.

If the link is later unlinked by anyone (Not me, the owner, the member's own
withdrawal), the roles in `rolesGranted` that the member still holds, and
that are still cosmetic by the test above, are taken away in the same pass:
they were given for the identity, and go with it. A role that has since
gained a power or a place in an access rule is the owner's now and stays;
so do roles he gave by hand.

**A label that gains a power later.** The importer makes every role without
permissions, so on the first wave a role called Admin is a label and passes
the test. If the owner later gives it a permission or a place in an access
rule, every member it was given to automatically holds that power. The sheet
therefore marks each auto-given role that is no longer cosmetic ("has a
power now") beside a **Take back** button, and owners are told in the release
notes to give old roles their powers before the first wave, not after. A
per-role approval list, ticked once by the owner before any grant, is the
stronger form and is left for the next round.

The grant needs the owner's device, since only it holds the registry. It
happens on confirmation if the device is on, and otherwise on the next
reconcile pass (startup, People opened, any invite command).

Role names shown on the consent screen and the card ("On Discord", 4.5)
come from the same roles at mint, so what the person is shown is what they
will hold, less any role with a power.

### 13.5 Threats added

| # | Threat | Holds? | By |
|---|---|---|---|
| T21 | Forwarded link, holder claims the identity | Yes | the code is asked for in the chat the link went to; owner types, never reads it out (13.2) |
| T22 | Owner confirms without checking | Partly | the panel has no unchecked confirm; the CLI's stays, labelled the same |
| T23 | Owner typos | n/a | not a threat: the redeemer knows their own code, and the protection is the channel; three wrong codes close the box only so a mismatch is acted on |
| T24 | A stolen link gains a role | Yes | roles only after confirmation; only roles with no power and no room access |
| T25 | Roles outlive an unlink | Yes | auto-granted roles are taken back on unlink (13.4) |
| T26 | The list of links leaks from the owner's machine | Partly | links exist only on screen and in the clipboard; one use each; unconfirmed until the code |
| T27 | Replay or a stale confirm | Yes | confirm binds the row's iid and the redeeming key the sheet showed, in one locked update; a re-issued invite has a new ipk, so a new code |
| T28 | The events file confirms a hand link | Yes | confirm and sent events are refused on hand rows; watch never exports them |
| T29 | An auto-given label gains a power (from the owner, or anyone with ManageRoles editing a role below their rank) | Partly | flagged on the sheet with Take back; per-role approval next round |
