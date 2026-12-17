# Contact links: "add me" without a name table

Design, written against `origin/main` at `196d4daf` (17 December 2026) and
revised after the blind critique (its findings are folded in; the list is at
the end).

The owner's question: *"How can people add each other on Concord? On Discord
it's easy with unique names."*

## Problem

Concord has no username table (DESIGN §1), so there is nothing to type. Two
strangers meet today by one making a one-to-one DM with *New message → Invite
by link…* (`dm.go newDMInvite`) and sending its code. As an "add me" that is
wrong in four ways: it admits the first account that redeems it with nobody
asked, it carries the maker's IP addresses, it cannot be posted anywhere public,
and it is known only to the device that made it. Anyone who wants to be
reachable by people they share no guild with has this problem.

The same door has two holes, fixed first and on their own (a bug fix, not part
of the feature): every other device of the owner holds a link DM with no record
of it and admits whoever dials it directly with the code; and link DMs from
before `196d4daf` have no record anywhere.

## The design

**A contact link** is `concord://contact?c=CC1…`, also a QR code. It is a
standing offer to receive a *request*. Opening it joins nothing: it shows whose
link it is and a **Send request** button with an optional note. The request
waits in the owner's **Requests** tray. Only **Accept** makes a conversation.

Kinds: **one-time** (spent when the owner accepts a request from it; up to 5
requests may wait on it until then; unused, it lapses after 7 days) and
**reusable** (until revoked). Each link has a label the owner sets ("bio", "for
Sam") that never leaves the account. At most 16 live links. Revoking one stops
it and nothing else; contacts made through it stay.

**An alias** is a name the owner gives a contact. It is synced only to the
owner's own devices and shown only on their screens.

**The code.** `CC1` + base64url of: version; the account's Ed25519 key (32
bytes); a random link id (16); the link's mailbox tag (16) and X25519 sealing
key (32); at most 2 rendezvous addresses in DNS form; an optional name hint
(≤ 32 bytes); and an Ed25519 signature by the account key over all of it,
labelled `concord-contact-link-v1`. About 290 bytes, a QR of version 13 or 14
at level M. Both account keys in play are checked with `usableAccountKey`.

**Keys.** `HKDF-SHA256(account seed, "concord-contact-link-v1" ‖ link id)`
gives the link's Ed25519 identity, whose `MailboxID` is the tag, and under a
second label its X25519 sealing key. Every device holds the seed (linking hands
it over, DESIGN §3), so every device, including one linked later, can derive,
drain and open any of the account's links from the id alone.

**Sending.** The requester's app verifies the code, shows the safety number,
the name hint marked as their own name for themselves, any alias or shared
guild already known for that account, and the rendezvous hosts, with a warning
when none of them is one the requester already uses (a host chosen by the link's
author learns the requester's IP when the request is sent). Hosts that resolve
to loopback or private ranges are refused, and nothing from a link is ever
adopted as a bootstrap. **Send request** signs, with the requester's account
key under `concord-contact-request-v1`: link id, owner key, requester key,
display name (≤ 64 bytes), note (≤ 280, plain text), nonce, time, and a reply
hint (the requester's rendezvous, and a reply tag and key derived from its
seed and the nonce the same way). It is sealed (mailbox envelope v1) to the
link key and deposited at each listed node from a throwaway libp2p host (bare
`libp2p.New`: no listener, DHT or relay; one at a time; closed after). The
requester re-deposits the same signed request every 6 hours while it is
outstanding, up to 14 days, and treats "rejected" (node restarted, tag not yet
registered) as retry. At most one outstanding request per owner account, 20 in
all.

**Receiving.** Each own device drains each live link's tag at each of the
link's nodes, one throwaway connection at a time: at start, then every 10
minutes on a desktop, falling back to hourly for a link quiet for a day; on a
phone at start and foreground. No push registration for link tags. A new link
is registered on its nodes before it is shown. Drained envelopes go only to the
contact path, never to `receiveMailboxEnvelope`. A pending request is **not
acked**, so every device sees it from the node; it is acked once accepted,
declined, expired or dropped, and devices dedupe by nonce.

**Accepting.** Accept runs `StartDM` for the requester and seals a signed reply
(nonce, DM id, invite code) to the reply key, deposited at the requester's
nodes and re-deposited every 6 hours until the requester's account is seated.
An outstanding request to X counts as having reached out to X
(`weReachedOutTo`) for a one-to-one whose other account is X, so the owner's
pushed invite is redeemed, not filed as a request. The requester redeems the
reply's code, checks that the DM is one-to-one with X, and keeps one DM per
nonce. If two own devices accept within one sync delay, the accepted state
names the winning DM (lower id), the loser deletes its still-empty DM, and the
requester ignores the other reply. Redemption needs the accepting device and
the requester online together, so an accepted request is also a door reason on
every own device holding that DM, and each re-deposited reply carries a fresh
code from the device that sends it.

**Across the owner's devices.** Contact state travels only to and from proven
own devices, like Hides (`hello.go`): live pushes on change plus a paged
catch-up with a resume stamp, inside a byte budget, and shed first when a hello
is too large (`marshalHello`). Merges are monotone: `revoked` and `spent` are
sticky; a request's state only moves pending → declined → accepted, and
accepted carries the DM id; label, expiry and alias are separate newest-wins
registers capped like read marks. A link record carries its rendezvous list,
so a device with another bootstrap still knows where to drain.

**Limits.** Per link: 30 new requests an hour, 50 pending (5 for one-time);
beyond that, requests are acked and dropped, counted on the link's row with
Revoke beside it. Per requester: one pending row; after a decline, ignored on
every link for 30 days; blocked accounts and accounts already seated in a DM
with us are dropped. A request older than 14 days plus skew is dropped, and
nonces are kept that long. Contact requests have their own tray cap (200), so a
flood cannot evict message requests. A tray row shows the safety number and any
shared guild, marks the name as self-asserted, and flags a name equal to an
existing contact's or alias. The note is plain text, collapsed, no previews.

**The DM door (the bug fix).** At every device, a DM (kind `dm`, not Notes)
admits an account that is neither ours nor seated only if this device holds a
reason: a pending invite it queued, the DM being for that account (`dmPeers`),
an unclaimed link-DM record or the claimant's own, an accepted contact request
for that DM, or the DM being shared on purpose (an explicit `Open` set in
`dmState`; `openLinkDM` marks it instead of deleting the record). Honest codes
name the device that minted them, which holds the reason. At upgrade each
device marks `Open` every group DM that already seats two or more other
accounts, so codes shared before the upgrade keep working. A link DM from
before `196d4daf` is recorded as unclaimed only where this device's leaf
created the group and the DM has never seated another account or carried
another account's message; every other DM with no reason is closed.

**Desktop.** Linux (`install_linux.go`, `x-scheme-handler/concord`) and Windows
(`install_windows.go`, `HKCU\Software\Classes\concord`) already register the
scheme for personal invites; a second launch hands its link to the running copy
through the Wails single-instance lock or the UID-checked launch socket. Contact
links ride that path in their own held slot (a CC1 does not overwrite a waiting
CP1), with a strict pattern and length bound. No new listener; loopback, Host
and Origin checks are untouched, since a link never arrives over HTTP. The
preview makes no network call and never sends by itself. macOS has no `.app`
yet (`install_other.go`); receiving a URL there needs the bundle's
`CFBundleURLTypes` and an Apple-event handler in a native shell. Until then
macOS opens a link by paste or scan, which every platform also has.

## Fit

Self-contained: no new service; the node's mailbox is used as it is. The
rendezvous stays untrusted and optional: it carries sealed envelopes it cannot
read or forge, and if it dies the link dies and the owner makes another, the
price of a link that hides the owner's IP. No relay. Logic lives in the core;
clients render a list, a QR and a tray over core calls. No room grows.

## Threat model

- **A link holder** learns the account key (the safety number every guild-mate
  sees, so it ties the owner to every guild they share), the rendezvous hosts
  and the name hint; no IP, device count or guild. They can send requests
  within the limits. They can also compute the mailbox tag of a device whose
  credential is the bare account key and flood it: the node's eviction protects
  honest mail only from a flooder that reuses a peer id. Revoking stops
  requests, not their knowledge of the key.
- **The link's author** chooses the nodes, so sending a request tells that
  host the requester's IP and timing; the preview warns. The reply hint does
  the same in reverse after an accept.
- **The rendezvous** ties a link's tag to the IP that drains it and sees
  depositors' IPs and timing. It can drop or replay envelopes; replay is bounded
  by the 14-day age and nonce memory. Its store is in memory: a restart loses
  waiting requests until they are re-deposited.
- **Forged links, requests and replies** fail their signatures; a substituted
  account key is a different person, caught only by the safety number.
- **Harvest now, decrypt later**: envelopes are classical (X25519), as libp2p
  Noise is; a hybrid key would not fit in the QR.
- **A former device** holds the seed and so every link; revoke links after an
  unlink.

## Numbers

A drain is a Noise handshake and identify, about 5 KB. Typical owner: 3 links,
1 node, desktop every 10 minutes: ≈ 2.2 MB a day. Worst case before back-off:
16 links × 2 nodes × 144 × 5 KB ≈ 23 MB a day; with hourly back-off on quiet
links, under 4 MB. A requester with 20 outstanding reply tags on the same
cadence: ≈ 14 MB a day, ≈ 2.4 MB hourly; a tag stops when answered.
Re-deposits: one envelope (< 1 KB) every 6 hours per outstanding request.
Opening a request is one X25519 and one Ed25519 verification, under a
millisecond. Synced state is paged: a full tray (200 rows of ≈ 900 B) is four
pages of about 45 KB.

## Prior art

- **Signal username links**: a resettable link or QR resolving to a username in
  a server directory; strangers land in message requests. Taken: a link
  separate from the identity, resettable; the request tray. Not taken: the
  directory.
- **SimpleX contact addresses**: one-time invitations and long-term addresses
  naming relay queues; requests need acceptance; deleting an address keeps its
  contacts; pairwise queues keep contacts uncorrelatable. Taken: one-time and
  reusable, per-link queues, delete without collateral. Not taken: pairwise
  identity, since in Concord the account key is the member in every guild.
- **Session IDs**: the public key is the address, with swarm storage for
  offline delivery and message requests. Taken: a key in a QR works. Not
  taken: an address that cannot be revoked, and ONS global names.
- **Briar**: QR in person, or both people enter each other's link. No inbox,
  no spam. Not taken for the bio case, where a link cannot be mutual; it is
  what an in-person QR plus Verify already gives.

## Alternatives

1. **Don't build.** Lost: Invite by link auto-admits, carries IPs, cannot be
   posted and lives on one device.
2. **A global name record on the DHT.** Lost: squatting with no arbiter, a
   world-readable enumerable table, and DESIGN §1.
3. **Peer ids and addresses in the link, request over a live stream.** Lost: a
   posted link publishes a home IP, and the owner must be online.
4. **One mailbox per account.** Lost: a flood on one link would hit them all
   and revoking could not stop deposits.
5. **A node op that drains many tags on one connection.** Would cut the drain
   cost most, but needs new node software and tells the node which tags go
   together. Deferred.

## Critique findings folded in

Paged, budgeted own-device sync; monotone merges; group DMs shared before the
upgrade stay open; migration limited to the creating leaf; spend on accept; no
ack while pending; no push for link tags; the requester's IP leak to the link's
hosts, warned and stated; the eviction and bare-key flood stated; re-deposit
and register-before-show; a replay window; key checks; a plain-text note; a
separate tray cap; a separate held slot on the desktop; 2 hosts in the code;
drain back-off and costs; the door fix shipped first.

## Build slices

0. The DM door, with tests (a pre-upgrade group-DM code, an old link DM on the
   creating and on a sibling device, a used one-to-one).
1. Core: code, keys, requests, replies, drains, tray, limits, own-device sync,
   aliases. Go tests: two owner devices, offline owner, offline requester,
   revoke, flood, one-time spent on accept.
2. Front end: *Your contact link* in the account page and New message; the
   request preview; contact requests in the Requests tray.
3. Desktop: the CC1 slot and the deep-link route.
4. End to end, before-and-after shots, the security review.
