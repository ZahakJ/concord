# Security review: personal invites design

Reviewed: `/mnt/data/build/concord-personal-invite-design.md` (1,709 lines, revised 13 December 2026), against `origin/main` at `54671126`.
Scope: sections 1, 2 (2.7, 2.9, 2.12 closely), 3.3, 5.4, 8.3 and 12, with the wire formats (9.1), threat tables (9.2, 3.3, 12.10) and the stage-0 lemmas (9.3).
This is a design review. Nothing was built or run. Code facts cited below were read from `origin/main`; anything marked "to verify" was not checked.

## Verdict per section

| Section | Verdict | Blocking items |
|---|---|---|
| 1. Identity and binding | OK with changes | R1, R3, R6 |
| 2. Proof of the right person (2.1–2.6, 2.8, 2.10, 2.11) | OK with changes | R2, R4, R5 |
| 2.7 The unconfirmed mark | OK with changes | R7 |
| 2.9 The door | OK with changes | R8 |
| 2.12 Unlinking | Redesign the member-unlink mechanism; the three acts themselves are right | R1, R2 |
| 3.3 Account backup file | OK with changes | R10, R11 |
| 5.4 Search index | OK with changes (small) | R12 |
| 8.3 Conflict rules | OK with changes | R1, R13 |
| 12. Multiple accounts | OK with changes | R9, R14, R15, R16 |
| 12.5 / O4 shared origin | One origin is acceptable now, on the conditions in R9 | R9 |

The cryptographic core is sound: the host keeps `ipk` and not `s`; the proof binds guild, invite id, host peer id, account key and mode; the invite is spent under a lock before admission; consent is the account key's own signature over the Discord id. I found no way for a party without `s` to redeem, no cross-guild or cross-host replay of a proof or an acceptance, and no way for one member to unlink another.

The problems are in what happens after the first link: withdrawal of consent, the reach of "Not me", and a few places where the design contradicts itself or an existing guarantee.

## Required changes, by severity

### High

**R1. A withdrawn consent can be replayed. T9 does not hold after an unlink.** (1.5, 2.12, 8.2, 8.3 rule 6)
- The acceptance signs guild, Discord server, Discord user, name, `iid` and account key. It carries no time. The unlink signs guild, Discord user and account key. It carries no time and no `iid`.
- 8.2 says an unlink holds "until a later-dated acceptance or claim by the same key appears". The only date on an acceptance is the entry's `at`, which the owner writes. So after a member leaves a persona, the owner can publish a new edition with the same old `accept` and a later `at`, and every client accepts the link again. The member consented once and cannot take it back.
- The unlink is also replayable in the other direction: anyone who saw it can re-present it after the member has legitimately re-linked, and the rule gives clients nothing signed to order the two by.
- 8.2 does not say how an unlink is stored or carried. If it travels only in the owner's table, the owner can drop it, and a member who joins later never sees it.
- Required:
  - The unlink names what it withdraws: add the `iid` (for invite evidence) or the claim's post id (for claim evidence) to the signed string. A client that holds an unlink never honours that piece of evidence again. A new link then needs a new invite and a new acceptance, which is what 2.12 already promises ("can be claimed again only through a new invite").
  - Drop "later-dated" from 8.2. No rule may depend on an unsigned date.
  - Unlinks are kept and served by every member as their own small set (in sync and on the meta topic, capped per guild), verified under the account key they name, independent of the table. State this in 8.2 and 9.1.
  - Add the lemma: after a member unlink naming `iid`, no entry resting on that `iid`'s acceptance is accepted by any honest client, whatever the owner signs.

**R2. "Not me" removes the account from the guild in cases where that is wrong.** (2.2, 2.12, 7.4, T13)
- 2.2 justifies the removal with "it was admitted by this invite and by nothing else". That is false for `bind` mode (8.1, 12.6): the account is an existing member, possibly with roles. A press of "Not me" then throws a long-standing member out of the guild.
- 7.4 keeps "Not me" working for 14 days after "That's me". Someone who takes over the Discord account in that window (T13) removes a confirmed member, who may by then hold Concord roles.
- Required:
  - "Not me" removes the account from the guild only when the registry row shows the account was first seated by this invite (`link` or `join-only`, not seated before) and the link is still unconfirmed.
  - For `bind`, and for any press after "That's me", "Not me" unlinks and notifies the owner. Removal is the owner's act.
  - The Discord buttons carry the `iid` and a hash of `redeemedBy` in their component id, and Binary rejects a press whose values do not match the row. Otherwise a press on an old message can act on a later redemption after a re-issue.
  - Add the lemma: "Not me" never removes an account that was seated before the invite was redeemed.

**R3. A stolen link under `door: invited` yields the whole archive within minutes, and T1 does not say so.** (2.4, 2.9, 5.1–5.3, T1)
- Section 5 makes every member's device download all archive text by default, "minutes, not hours". A thief who redeems first is a member from that moment. "Not me" and the owner's unlink come after the text is on the thief's disk.
- With the door set to `invited`, a personal link in a Discord DM is the only thing between a stranger and the archive, and it is a bearer secret (2.1).
- Required:
  - State this outcome in T1 and in 2.4: removal does not recall what was fetched.
  - Decide whether an unconfirmed account is served the bulk download (priority 5 in 5.2). My recommendation: committers serve priorities 0–4 to an unconfirmed account and start the bulk download on "That's me" or after the owner marks it. This does not conflict with D1, which is about when the link is shown. It costs the honest member nothing visible, since the pages they look at still arrive.
  - If the owner decides against that, the decision should be recorded in section 10 with the consequence stated.

**R9. Shared loopback origin (12.5, M13, O4): acceptable for now, but M1 is false as written.**
- The design frames the residue as script injection only. There is a simpler case. Drafts and failed sends are plaintext in page storage. In the single-file build the page runs in the user's own browser. Anyone who can open that origin, including the holder of account A or nobody's account at all (the picker is served before unlock), can read account B's drafts with the browser's developer tools. That contradicts M1 ("B is sealed under its own passphrase") for exactly the shared-computer case multi-account is for.
- A listener port per account does not fix this: the other port's page is also served before unlock, and its storage is equally readable. So a port per account is neither necessary nor sufficient today.
- One origin is acceptable now if all of these hold:
  1. No account's plaintext lives in page storage. Drafts, failed sends and per-account settings move into the account's sealed store behind the bridge, or are encrypted in page storage under a key the core releases only to that account's unlocked session.
  2. Global page-storage keys are a fixed allowlist of values the page never interprets as markup, style or code (zoom, window state). This stops a session in A from planting something that runs in B.
  3. No service worker is ever registered on the origin (none exists on main today), and the CSP forbids it. A service worker would survive a switch and sit in front of B's page and token.
  4. The invite secret `s` is held in the core's memory across the switch in 12.6, never in `sessionStorage`. (`deeplink.js` keeps a pending link code there today.)
- A separate origin per account becomes required when "Keep online" is designed: two live tokens in one origin would let a script in A's session drive B's.
- Add to 12.10: M15, a person at the picker can remove any account without its passphrase. That is today's erase behaviour, but on a shared device it is one user destroying another's local copy, and the table should say so.

### Medium

**R4. `/concord` and the reminder contradict T4.** (1.2, 6.1, 6.2, 6.4, T4)
- T4 and 1.2 rest on `s` existing on the owner's machine only until the DM is sent. But `/concord` "returns the caller's own invite from the outbox", and the reminder says `/concord` "shows it again". Either the URL stays in the outbox for up to 30 days, or `/concord` cannot answer after the scrub.
- Required: `/concord` for an invite whose URL has been scrubbed is a re-issue (revoke the unredeemed one, mint a new one, send, scrub). Say so in 6.2. Then T4 is true as written. Links not yet sent remain in the outbox, as T5 already admits.
- The events files between Binary and Concord are unauthenticated local files that can confirm, dispute and (through R2) remove members. State their mode (0600), and have `concord invites events` refuse any transition the registry row does not allow.

**R5. The confirmation DM can be pressed reflexively by a member who is mid-install.** (2.2, T14)
- Redemption runs in the background while the member writes down the recovery phrase (4.4), and the code is shown only on the welcome card after consent. If a thief redeems seconds earlier, the real member receives "someone just joined from an Android phone" while they are themselves joining from an Android phone, before their own app has shown any code or the "already used" refusal.
- Required: the DM's first sentence tells the member to press "That's me" only if Concord is showing that code on their screen at that moment, and to press "Not me" if Concord says the invite was already used. The "already used" screen in 2.10 says the same thing prominently, ahead of "Ask for a new invite".

**R6. Consent covers the Discord id, not the archive author it is attached to.** (1.5, 8.2, T10)
- Members cannot check the owner's mapping from Discord id to author index: the manifest has no Discord ids. So the owner can attach a member's valid acceptance for account D to any author's messages, and the entry shows the member's own signature beside them. T10 covers the owner misattributing history to a key he controls; this is misattribution to a key that consented to something else.
- Required: the acceptance also signs what the consent screen showed about the author: the chronicle id and the author's manifest name (or a stable per-author identifier if the manifest gains one). Clients check that `author` in the entry matches. A re-import that keeps names keeps signatures valid; one that renames (anonymisation) rightly voids the link.

**R7. The unconfirmed mark must appear on live messages.** (2.7, 2.11, 4.4)
- On consent the profile takes the persona's name and portrait. 2.7 puts the mark "on the member's card and beside their archived rows". A thief then speaks in live channels under the persona's name and face with no mark on those rows.
- Required: while a link is unconfirmed, the mark is shown wherever that account's name is drawn in that guild, live rows included.
- Also carry how a link was confirmed (`discord` or `owner by hand`) in the entry and show the difference. 2.7 lets the owner mark a link confirmed himself; members should be able to tell.

**R8. The door's version guard is a one-time check; make the setting fail closed instead.** (2.9, T20)
- The guard checks announced versions when the setting is turned on. A ManageMembers holder can add an older device, downgrade, or be granted the permission later, and that committer then admits strangers.
- The existing gate `doorShut` (`guild.go:1336`) is already honoured by current builds. Required: encode `invited` so that a build which does not know it sees a shut door (the existing setting plus a new field that newer builds read as "personal proofs and seated accounts only"). Older committers then refuse every newcomer, which is the safe failure, and the version guard becomes a courtesy warning. To verify: that `doorShut` still serves heals from seated accounts on current builds, or members on old committers lose heal for the duration.
- State that under `invited` a new device of a seated account is admitted by the existing account-seat rule (the heal check at `guild.go:1414` is by account fingerprint), so device linking keeps working.

**R10. Restore applies sections before the file is known to be complete.** (3.3 "Restore", threat row "truncation")
- Chunks are authenticated one at a time and truncation is detected only at the missing final flag. A file cut at a chunk boundary (a cloud drive can do this) is applied as a prefix: profile, rendezvous configuration and contacts may be applied without the rest.
- Required: on a fresh install, verify every chunk and the final flag before applying anything other than history. History may stream, since it only adds.

**R11. Restoring the owner's invite registry must not revive invites.** (3.3 "What is in it", 4.6)
- A backup taken before an invite was redeemed holds that row as `issued`. Today this is harmless only by accident: restore applies the registry on a fresh install, the new device has a new peer id, and proofs bind the host peer id.
- Required: state the rule. On restore, every `issued` row is marked dead and listed for re-issue; `redeemed`, `revoked` and unlinked rows are kept so a dead invite stays dead. Say in 4.6 that moving the host (which the design calls "an export and import of the registry") likewise kills outstanding links, because the codes name the old peer id.

**R14. The multi-account layout breaks the bot `attach` identity check unless it is updated with it.** (12.2, existing guarantee from `20d5e5bc`)
- `cmd/concord/botattach.go` refuses files "at the top of home and under `mls/`", by path and by file identity. After 12.3 the keystore, database and MLS state live under `accounts/<id>/`, which that check treats as an ordinary subdirectory. A bot would then send its own keystore.
- Required: 12.2 states that every consumer of the data directory takes the account directory, names `openBotFile` explicitly, and A1's tests include the attach refusals on a migrated home. The same applies to explicit `CONCORD_HOME` homes (bots, tests): say whether they migrate.

**R15. Migration: an older build run on a half-migrated directory can mix two accounts.** (12.3, M5, M6)
- The keystore moves first so an older build sees "no identity". If the migration is interrupted and an older build is then started, it runs first run at the root, where the old account's `mls/`, `files/` and database may still be. It creates a new keystore beside another account's state. The new build's resume then finds a keystore at both root and destination and stops for good.
- Required:
  - Checkpoint and close the database before step 2 so no `-wal` or `-shm` needs moving.
  - Finish any pending erase first: `data-erase-pending` exists at the root on main (`paths.go:223`) and is not in the journal's list.
  - Add to A1's tests: an older build started at every interrupted position. If the result can mix state, change the order so the directory is unusable to an older build throughout (for example, move the database and `mls/` before the keystore and have the journal's presence block the new build only), or accept and document manual recovery.
  - Write the journal's account id into the "stops and reports" message so the user can be told what to do.

**R16. Path confinement needs more than a 16-hex id.** (12.2, 12.7, M7, M8)
- An entry `accounts/<16 hex>` that is a symlink satisfies the id rule and points anywhere. Removal "empties and removes" it.
- Required: every operation checks that `accounts/<id>` is a real directory (no symlink, same filesystem), and removal does not follow symlinks inside it.

### Low

**R12. Page summaries: state three invariants.** (5.4)
- The summary is never compressed before sealing, and the author field and counts are padded to a fixed size, so every sealed summary has the same length whatever the page holds. The filter size never adapts to the page.
- The trigram hash key is derived from the store key under its own label, distinct from the sealing key.
- A summary is deleted with its page: on eviction, on unpinning, and when a re-import replaces the chronicle (anonymisation). Otherwise a device keeps a testable filter of text that was meant to be gone.

**R13. Conflict rules: two additions.** (8.3)
- A table with two entries for one Discord id shows that account as unlinked. Rule 2 says this of evidence; say it of the table as clients see it.
- Rule 6 inherits R1: "beats everything" must mean the named evidence is dead for good.

## Answers to the specific questions

**Invite secret handling.** Fragment handling, one-time spend, the per-invite lock, same-key idempotence and revoke-versus-redeem ordering are right. The proof needs no nonce: it names the key and the host. Two gaps: R4 (the outbox and `/concord`), and the per-invite failure budget in 1.4 step 2, which must only throttle failures. A valid proof is always processed, or anyone who learns an `iid` can lock out its owner.

**Signature bindings and replay.** A proof cannot be replayed to another guild, host or key. An acceptance cannot be replayed to another guild or Discord account. It can be replayed in time (R1) and onto another author (R6).

**Abuse of "Not me", owner unlink, member unlink.**
- A member cannot unlink another member: the unlink verifies under the account key it names. Say explicitly that clients verify it.
- The owner cannot forge consent. He can forge "confirmed" (stated in the design) and, until R1 is fixed, can restore a withdrawn link.
- "Not me" can be abused through a stolen Discord account to remove a member (R2).

**Bloom summaries.** Fixed size and sealed, so a stolen disk learns the count of pages held, which the page store already shows. The key is per device, not per page; that is enough because the filter is never stored unsealed. A thief who also holds the archive learns nothing more: they already have the text. With the store key, everything is readable anyway. The comparison that rejected keyed-token FTS is correct. It does not weaken DESIGN §11.1 or PRIVACY's "a stolen database file yields no readable messages", given R12.

**Backup file.**
- KDF and domain separation: sound. The seed has 256 bits, so no stretching is needed; the per-file salt gives a per-file key; hashing the header into the salt binds every header field. The label is distinct from the existing ones. The doc lists three seed labels; main has at least a fourth (`concord-profile-seal-v1`, `profilerecord.go:109`). Correct the list.
- Truncation and reorder: detected, but late (R10). Splicing from another backup fails on the per-file key.
- Wrong-phrase oracle: `check` lets someone test a candidate seed offline. Against a 256-bit seed that is no attack. It identifies the account only to someone who already has the phrase.
- Rejoin by heal works with the code as it is: the heal check is by account fingerprint. To verify in stage 4: that a restored device's fresh key package is accepted while the lost device's leaf is still seated.

**Multi-account migration and isolation.** Rename-only with a journal is the right shape. See R15, R16 and R14. On a switch, the design zeroises the seed and closes the database. Go cannot promise that no copy remains, and process-wide state (caches, the libp2p host, logs) outlives a Service. I recommend that a switch on desktop re-executes the process. It is the simplest way to make "nothing of A survives" true, and A2's memory test then has something firm to assert.

**Existing guarantees.** Three places touch them: R14 (bot attach), R9 (M1 versus plaintext drafts), and R3 (the door now guards the archive with a bearer link). PRIVACY's "what the developer collects: nothing" is kept: the landing page makes no request and "opened" is not tracked.

## Lemmas to add to stage 0

- After a member unlink naming an `iid`, no honest client accepts an entry resting on that `iid` (R1).
- "Not me" removes an account from the guild only if that account was first seated by the same invite and the link is unconfirmed (R2).
- A published entry implies the key signed an acceptance naming that Discord id and that archive author (R6).
- Under `door: invited`, a committer that does not know the setting admits no newcomer (R8).
- A restored registry admits no redemption of an invite issued before the restore (R11).

## Minor notes

- 1.4: `join-only` is a mode in the proof, but 1.5 says a member who declines simply never sends `accept`. Say which it is. If the mode is chosen before the host has named the persona, it serves no purpose.
- 1.4: the personal block (Discord id, name, message count, roles) is returned on a valid proof, before consent. That is right for a bearer link; say so in 7.1 under what a link holder learns.
- 2.5: keep `redeemed`, `revoked` and unlinked rows for the life of the guild. Only `expired` unredeemed rows are purged. 7.1's "purged after 30 days" should not cover a row that keeps an invite dead.
- 2.8: on supersede, the old key's entry is removed in the edition that adds the new one. Until the new invite is redeemed and accepted, the old (possibly thief's) link stands. The owner should unlink first when re-issuing against a thief; the panel should offer that as one action.
- 4.3: the `concord://join` URL is visible in a process argument list to the same user. Accepted in the design; on a shared machine with several OS users this does not cross users, which is worth one sentence.
- 8.2: `confirmed` is a bare timestamp set by the owner. Fine, as it is his word, but see R7 on recording how.
- 9.1: caps are given for names, roles and the table. Add caps for the `avatar` data URI on decode (8 KiB is stated only for the host's side) and for the number of evidence items per entry.
- 12.2: the registry adds `lastOnline` for every account in the clear in one file. Small, but new metadata; M12 should mention it.
- 12.4: deep links carry an account id. Ids are not secret, so a crafted link can preselect an account on the picker. Harmless as designed, since it unlocks nothing; keep it that way when "Keep online" arrives.
- 12.9: a notification channel group per account puts account names in Android's system settings. Worth a line in M12.
- Appendix A is out of scope and I did not review it.
