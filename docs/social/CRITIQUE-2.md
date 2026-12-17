# Critique 2: Social, revision 2, read cold against origin/main dd767cea

**Verdict: SURVIVES WITH CHANGES.** Findings 1, 2, 3, 6, 7 and 8 are closed in the body, not only in the table. Nothing below is architectural. Item 1 is due before slice 1; items 2 to 6 before slices 2, 3 and 7.

## Remaining, most severe first

**1. The removed set has no re-admission rule (§3.1, §3.6).** `T` only grows and a fork heals to the union, so a contact who is shut out and let back in is either barred for good or resurrected by a heal. `T` is in every derivation. *Flips it:* define an element as (contact, counter), highest counter wins, before slice 1's vectors.

**2. The store alone sees the contact graph (§5, §3.3).** One throwaway session both refreshes the owner's allocation and reads the feed, so the store links "the device owning page X reads Y1…Yn" with no relay logs. The token is requested under the ordinary identity directly from the same operator, so "learns no address of a user" is false for writers, and issue-then-`open` timing links account to allocation on a small store. *Fix:* separate throwaway identities for writing and reading; request tokens through the relay; spend after a random delay.

**3. `moved` hands the contact list to our rendezvous (§3.8, §5).** Up to 1,024 deposits to distinct tags from one address in nine minutes; a throwaway key hides nothing when the address matches. That is the DESIGN §6.4 class. *Fix:* carry relocation in the doors on surviving stores, use the mailbox only when all are dead, trickle it, and state it in §5.

**4. The kill switch moved to the relay (§3.3, §3.5).** `heads` needs no token and returns the whole table, so a stranger looping it spends the store's shared half and the relay's own daily budget, which has no floors. Sessions open on every app foreground, against 64 circuits shared with NAT traffic. A per-circuit cap marks connections limited (DESIGN §5.4). The 10 GB default equals the stated honest load. *Fix:* a separate circuit pool and per-address budget for store circuits, sessions only when Social opens, and a cap with headroom.

**5. The direct path (§3.10).** It holds §6.5: a dead store degrades to "both online", as a DM without the mailbox. But it does not say which identity dials (the ordinary one names the pair to the relay), and a removed contact who knows the door can probe the owner's device forever. *Fix:* dial as throwaway; require an HMAC under the current `S`.

**6. The second operator is not named (§9.1).** "The owner's to arrange" fails DESIGN §1: it invites a new party that sees metadata. The design must say: the relay is the rendezvous that already exists; the store is a member-run `concord --node` (the owner's, a friend's or a guild's); there is no reference store. And §5 must count that a member-operator knows its admitted accounts personally, so on a store of N pages the blind token hides one among N.

**Minor.** Rows have no nonce although §3.4 says all sealing does. Eight slots is exactly a double rotation; a fork exceeds it. `heads` omits weekly refreshes: about 40 KiB, not 16. DESIGN §1's "no message store" needs §13's amendment.

`rm`, `block` and admission are refusal, the failure Concord allows, and no more.

## The four unresolved points

| Point | Blocks build | Blocks public release |
|---|---|---|
| Second operator | No, but item 6's text is due now | Yes |
| RFC 9474 (nothing in `go.mod`, circl included) | Only the token in slice 2; private builds can admit by code | Yes, with its review |
| Stale device | No. Accept, and warn before publishing when Notes is older than the mailbox's 14 days and no door was verified | No |
| Fly egress price | No | No. Still unconfirmed; item 4's headroom matters more |
