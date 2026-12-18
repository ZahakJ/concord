# Critique: Social (SOCIAL.md), read cold against origin/main dd767cea

**Verdict: SURVIVES WITH CHANGES.** The core is sound: seal once, readers pull, symmetric rows, no account signature. Findings 1 to 5 block the build. Not verified: the `social-1215` branch, which is not in local refs.

## Findings, most severe first

**1. The shelf is a server we depend on (§3.2, §3.9, Q1; DESIGN §1, §6.1, §6.4, §6.5, §13).**
Main says "no message store", "stores none of your data", "no central store to breach, subpoena, or leak". The shelf reverses each. The Fly config has 256 MB and no volume.
- *If it vanishes:* cached pages still show. Posts, rotation, re-pair, `gone` and second-device sync stop. The relocation notice travels in the `down` slot on the dead shelf, and a page contact has no DM. That is an outage, not §6.5's degradation.
- *Seizure:* the disk holds current pages, kept posts indefinitely, and 180 days of move tables. `S` changes only on removal, so one reader's device opens the lot.
- *Fix:* two operators' shelves and the direct rung in v1; relocation off the shelf; a fixed retention ceiling; time-based epochs. GUILD-NODES already designs an owner-named blind store: build one, not two.

**2. Rotation does not always precede publish (§3.5, §3.7).**
Device B is offline during a removal. A flood, or 30 idle days, evicts the slots. B "puts the page back" from stale state under the old `S`, and the removed contact reads new posts. A node rolling back the owner slot does the same. The head check is per node, so two devices can each win a rotation on different shelves: a fork, and two plaintexts under one nonce-less row key.
*Fix:* carry the ring epoch through Notes and refuse to publish below it; derive `S'` from `O`, ring and epoch.

**3. Quotas are unenforceable; the shelf is an anonymous public file host (§3.2).**
Slots are free to mint, so "16 MiB per slot" bounds no page; per-address limits fall to IPv6 and VPNs. `get` is public, so a link carrying slot, name and key makes a CDN. A notice carrying the key gives the operator knowledge of content, and there is no takedown verb. That is a hosting provider's exposure (not legal advice), which the mailbox (authenticated drain, 64 KiB, memory) never had.
Evicting "longest without a put" favours an attacker who puts constantly, and owners restore only on opening Social (slice 3).
*Fix:* operator-issued blind admission tokens for writes; operator delete and a hash blocklist; refresh on any connect.

**4. Egress has no node-wide cap (§3.2, §7).**
Honest use is cheap: 1,000 users at 10 MiB a day is about 300 GB a month, roughly $6 at $0.02/GB (confirm Fly's price). Abuse is not: 100 minted slots read in a loop at 16 GiB each is about $30 a day. TURN has a daily cap; the shelf needs one, and it then becomes a free kill switch. Only finding 3's tokens close it.

**5. Metadata: larger than stated, and not all unavoidable (§3.4, §5).**
The roster rule is DESIGN §6.4, not §6.5; the contact graph is the same class.
- The feed fetches 20 followed pages' first chunks by slot, so "opened, not merely followed" is false.
- The bucket set is a stable fingerprint linking throwaway sessions across networks.
- A malicious node mints 31 slots into a bucket and isolates the target; §5 claims what §8 concedes.

| Option | Cost | Result |
|---|---|---|
| Contacts re-serve | no bytes | Loses: contacts learn each other |
| PIR for content | linear scan of 50 GiB per query | Loses on a shared CPU |
| Whole head table | at most 290 KiB a day at 10,000 pages | Wins for heads; delete buckets |
| Fixed decoy reads | k × 16 KiB | Interim only |
| Reads and writes via a second operator's circuit relay | double bytes, one round trip | **Wins** |

With one operator nothing affordable removes the join: "unavoidable" holds only for today's deployment. Make Q10 a precondition.

**6. `del` and `drop` are replayable (§3.2).** No version, node id or expiry is signed, so one listed shelf operator replays them at the others. Sign all three in every verb.

**7. The formats do not fit (§3.2, §3.4, Q12).** A 256-byte head cannot list 256 piece hashes (8 KiB). The 96-byte entry leaves 32 bytes of plaintext. Chunk 0 is named by a hash inside the head, so "one round trip" is two. The rest checks: 1.125 MiB per rotation, 46 MiB of egress, 0.4 and about 5 GiB a picture. The 290 KiB assumes one head per page; pair slots, old slots and refreshes raise it.

**8. No problem statement; wrong scale (IDEAS §1.1; DESIGN "The trade").** Nobody redeems 10,000 one-time codes. Forums and stories fail on roster privacy and offline pictures, so some store is justified. Capped at 512, the table is 37 KiB, and lists and 180-day chains can wait.

Checked and sound: the handshake, tag collisions, publisher equivocation (rings do it by design).

## Questions before build

1. Who has this problem, at what audience size?
2. Does the reference rendezvous host a shelf, and who answers a takedown?
3. Shelf or guild-node store: which is built?
4. What works when every listed shelf dies?
5. How does a device learn the current epoch without trusting the shelf?
6. What admits a write and caps egress without identity?
7. Is a second operator a precondition for release?
8. What are the real head formats and their round trips?
