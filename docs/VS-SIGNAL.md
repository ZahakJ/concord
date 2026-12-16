# A Concord direct message against a Signal one

The question this document answers is narrow: for a conversation between two
people, is Concord at least as safe as Signal, property by property? The answer
today is no. Concord is ahead on three properties, level on one, and behind on
five, and the ones it is behind on are the ones a cryptographer would ask about
first. The last section is the list of work that changes that, in order.

Each row gives Concord's status, Signal's, and what the claim about Concord
rests on: a test in this repository, a measurement, or a section of
[DESIGN.md](DESIGN.md). The statements about Signal are from its published
specifications (X3DH, PQXDH, Double Ratchet, the Sparse Post-Quantum Ratchet,
Sealed Sender) and its public documentation; nothing here was measured against
a Signal client.

A Concord direct message is a two-account MLS group (RFC 9420, suite
`MLS_128_DHKEMX25519_AES128GCM_SHA256_Ed25519`) whose messages travel peer to
peer over libp2p, and wait in a sealed mailbox at a rendezvous node when the
other device is offline (DESIGN §6.2, §7).

## The table

| Property | Concord | Signal | Verdict |
|---|---|---|---|
| Content confidentiality | MLS, AES-128-GCM, sender authenticated by leaf key and by an account signature. The MLS library is a vendored fork of a single-maintainer project and has had no outside audit | Double Ratchet, AES-256-CBC with HMAC-SHA256; libsignal has had repeated outside audits and published formal analyses | **Behind**, on assurance, not on construction |
| Forward secrecy | Per-message keys from a per-sender hash ratchet, deleted on use. The keys for messages not yet delivered are kept (up to 2048 a sender) until they arrive | Per-message keys from the symmetric ratchet, plus a new Diffie-Hellman key with every change of direction | **Level** for messages already read, since this release |
| Post-compromise security | None in a conversation whose members do not change: the group's keys move only when someone is added or removed. Keys taken from a device read everything sent afterwards | Heals at the next change of direction: the Diffie-Hellman ratchet replaces the keys an attacker took | **Behind** |
| Post-quantum | The join that begins a conversation is sealed with ML-KEM-768 and X25519 together between updated devices, so a recording of a conversation they start now stays closed; so is the mailbox envelope, and the QUIC transport. Conversations begun before that, TCP and relayed transport, and calls are not, and nothing yet rekeys with post-quantum entropy ([POST-QUANTUM.md](POST-QUANTUM.md)) | PQXDH for the first key exchange (2023) and a post-quantum ratchet for the rest of the conversation (2025) | **Behind**, by the ratchet and by every existing conversation |
| Deniability | None. Every message carries the author's account signature, kept with the message, so that history relayed by a third member can be verified years later | Messages are authenticated with keys both sides hold; a transcript does not prove who wrote it | **Behind**, by a choice Concord made for group history |
| Metadata: your IP to the other person | The two devices connect to each other, directly when they can. Each learns the other's address | Messages go through Signal's servers; a call can be forced through a relay, and is by default for people not in your contacts | **Behind** |
| Metadata: who talks to whom, when | No operator holds it. The rendezvous sees both addresses and the timing only for a pair it relays or holds mail for. Since this release a third party connected to both ends is no longer sent the conversation's traffic; it can still see that the two hold a topic in common | The servers see the recipient of every message and the sender's address; Sealed Sender hides the sender's account from them | **Ahead** against the operator, **behind** against a peer |
| Metadata: size | A message on the wire is the typed length plus 145 bytes. No padding | Padded to a block size before encryption | **Behind** |
| Account seizure | The account is a key made on the device. No phone number, no operator who can re-register it, lock it or be ordered to hand over a contact list. The other side of the same fact: the key cannot be rotated, so a copied recovery phrase is the account for good | The account is a phone number. Whoever controls the number can re-register it (registration lock delays this); past messages stay closed and contacts are told the safety number changed | **Ahead** |
| Supply chain | One offline Ed25519 key signs each release's manifest; the client checks the signature before any hash. Builds are not reproducible and nobody outside can check a binary against the source | Reproducible builds on Android; signed store releases | **Behind** |
| Key verification | A safety number per account, compared by reading or QR; a notice when a contact's key is off its chain. One number per person, not per pair, and it never changes while the account lives | A safety number per pair, QR and reading; a notice when it changes | **Level** |
| Server and data at rest elsewhere | No server stores anything but sealed, expiring mailbox envelopes in memory | Servers hold sealed queued messages, profile data under a key they lack, and registration records | **Ahead** |

## The evidence, row by row

**Content confidentiality.** `internal/crypto/mls` (`TestTwoPartyGroupRoundTrip`
and the rest of that package); the upstream interoperability vectors, which
this tree runs (`third_party/mls-go/interop`,
`secrettree/secret_tree_interop_test.go`); account signatures in DESIGN §11.2
and §13. The library and what Concord changed in it:
[THIRD-PARTY-NOTICES.md](../THIRD-PARTY-NOTICES.md). There is no audit report
to cite, and that is the finding.

**Forward secrecy.** Until this release the claim was false for exactly the
conversations this document is about. The secret tree kept the epoch's
`encryption_secret` for the life of the epoch, in memory and in the group
state on disk, and that state is not encrypted (DESIGN §13, "A stolen device,
in full"). The state alone re-derived every sender's keys from the first
message. An epoch ends only when the membership changes, so for a direct
conversation it never ends. `TestStoredStateDoesNotOpenAMessageAlreadyRead`
(`internal/crypto/mls/forwardsecrecy_test.go`) takes the stored state after
three messages have been read and tries to read them again; before the fix it
read all three, now it reads none. The tree now deletes each secret as RFC 9420
§9.2 requires (`third_party/mls-go/secrettree/deletion_test.go`). The limit
that remains is the one Signal shares: keys for messages still in flight are
kept until they arrive, here in memory only.

**Post-compromise security.**
`TestAConversationWithTheSameMembersStaysInOneEpoch`: two hundred messages,
one epoch. DESIGN §7.3 states the limit in words. Someone who copies a device's
group state today holds each sender's current ratchet and reads that
conversation until its membership changes, which for two people is never.

**Post-quantum.** The envelope: `internal/mbxseal` (`TestV2Vector`,
`TestBothHalvesMatter`, `TestV2NegativeTwins`), `internal/hybrid`
(`TestDeriveDependsOnEverything`), and `TestMailboxPQ` and
`TestMailboxClassicalPeer` in `internal/app`; DESIGN §6.2. The join:
[POST-QUANTUM.md](POST-QUANTUM.md) §3 and the tests its last section lists
(`internal/pqwelcome`, `internal/crypto/mls/pq_test.go`,
`TestDirectMessageIsPostQuantumSealed`). What is not covered is that
document's §3.3: a conversation that began before both devices updated stays
open until it is rekeyed with new post-quantum entropy, which is not built,
and a copied device state plus a quantum computer follows the conversation.

**Deniability.** `domain.Message.Sig`, DESIGN §11.2. A signed message can be
shown to a third party and checked against the author's account key.

**IP exposure.** DESIGN §5, §9.2 and the "does not defend against" table in
§13. [DM-METADATA.md](DM-METADATA.md) is the design that removes it; none of
it is built.

**Who talks to whom.** No operator: DESIGN §6. Against a peer:
`TestAGuildMemberIsSentNothingOfSomeoneElsesDM` (`internal/app`). Before this
release that test's third party, a member of a guild both people are in, was
sent nineteen frames of their conversation in a few seconds: the sealed
messages with their time, size and publisher, and the typing notices in the
clear. `TestAPeerOutsideATopicsGateIsSentNothing` (`internal/net`) shows the
mechanism and the gate. What is left is stated in `internal/app/dmgate.go`:
topic names are still announced to every connected peer, and guild topics are
not gated.

**Size.** Measured for DM-METADATA.md §1 on tree `70ca4e98`: an n-byte message
is n + 145 bytes of MLS ciphertext (n + 146 from 100 bytes), and n + 1149 in a
version 2 mailbox envelope.

**Account seizure.** DESIGN §4 (identity, recovery phrase, keystore under
Argon2id). The missing rotation is stated in `internal/app/peerrevoke.go` and
`internal/app/devicewatch.go`.

**Supply chain.** [RELEASING.md](RELEASING.md), "Signing, and why the host
stops mattering"; `TestGitHubReplayOfAnOldSignedRelease` and
`TestDevBuildSignatureIsCheckedLikeARelease` in `internal/bridge`. Builds use
`-trimpath`, and no release has been rebuilt by a second party and compared.

**Key verification.** DESIGN §4 ("Fingerprints, and what verification
proves"); `TestAKeyOffTheChainInADMIsSaidOnce` and
`TestContactDeviceLinkIsSilentAndChained` in `internal/app`.

## Where Concord loses, plainly

1. Its core cryptography has not been examined by anyone outside the project,
   and rests on a library that has not either. Signal's has, for a decade.
2. A direct conversation never rekeys. One copy of a device's state, once, is
   a tap on the rest of the conversation.
3. A recording of a live conversation is open to a future quantum computer.
4. The person you talk to learns your IP address.
5. Messages are signed, unpadded, and their lengths are exact.
6. Nobody can check that a release binary is the source.

## What closes each gap, in order

The order is by how much of the distance to Signal each step covers for a
conversation between two people, against what it costs.

1. **Rekey direct conversations on their own.** An MLS update commit by each
   side every so many messages or hours, and after every restart. This is
   post-compromise security, and it shortens what forward secrecy has to
   cover. It needs the one thing Concord's commit handling does not have yet,
   two commits at once resolving without a re-admission (DESIGN §7.5), which
   for two members is a tie-break rule and not a research problem. Done when
   `TestAConversationWithTheSameMembersStaysInOneEpoch` fails and is rewritten
   to bound the epoch's age.
2. **Encrypt the MLS state at rest** under the keystore key, like message
   bodies. It turns "a copy of the disk" into "a copy of the disk and the
   passphrase" for gaps 2 and 3 alike. No protocol change.
3. **A post-quantum key exchange for the conversation itself.** The first
   half is built: an ML-KEM secret enters the epoch of every join as an MLS
   pre-shared key ([POST-QUANTUM.md](POST-QUANTUM.md) §3). The second half
   rides on step 1: a rekey that carries new ML-KEM entropy to the other
   side (§5.3 there), which heals conversations that began before this and
   is a post-quantum ratchet in effect.
4. **Build DM-METADATA.md.** Fixed-size cells through nodes each side chose:
   that is the IP address, the pair, the timing and the size in one design.
   Before it lands: pad message plaintext to a small set of sizes, which is a
   day's work and removes the exact-length leak now; gate guild topics the
   way direct ones now are; and stop announcing topic names to peers that
   have no business with them.
5. **An outside audit** of `internal/crypto/mls`, the vendored library as
   Concord uses it, `internal/mbxseal`, `internal/hybrid`, the keystore and
   the updater; and the formal models DM-METADATA.md §6 already calls for,
   extended to the key schedule after step 1. Until then every row above that
   says "level" or "ahead" is the project's own word.
6. **Reproducible builds.** Pin the toolchain, strip what varies, publish the
   recipe, and have the release script refuse to sign what a second machine
   did not reproduce.
7. **Deniability for direct conversations.** Drop the account signature inside
   a two-person conversation, where MLS's own sender authentication is enough
   and no third member ever relays history. This one is cheap, and is last
   only because fewer people need it.
8. **Account key rotation**, so that a leaked recovery phrase is an incident
   and not the end of the account.

With 1 to 4 done, a Concord direct message is ahead of Signal on metadata and
account seizure and level on the rest, on paper. It is not ahead in any sense
a careful person should rely on until 5 is done.
