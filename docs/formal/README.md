# Formal models

Machine-checked models of Concord's protocols. Each model follows the Go code,
rule by rule, and each rule names the function it follows. Where the code and
the documents differ, the model takes the code and the difference is listed
under [Findings](#findings).

The proofs are checked by the prover, not by whoever wrote the model: a lemma
is in the suite only if the tool verifies it.

| File | Tool | What it covers |
|---|---|---|
| `dm-handshake.spthy` | Tamarin | A 1:1 direct message from the pushed invite to application messages: invite, key package, Welcome, the first epoch, messages both ways |
| `dm-envelope.spthy` | Tamarin | The mailbox envelope, version 2 (X25519 + ML-KEM-768) |
| `pages.spthy` | Tamarin | Social slice 1 (`internal/pages`): ring secrets per epoch, doors and rooms, re-pair, the epoch a device publishes at |

Two more are planned and not started; see [Later models](#later-models).

## Running them

```
make formal
```

runs `scripts/formal.sh`, which proves every lemma of every model and fails if
one is not verified. The tools are pinned by version and by hash:

- tamarin-prover **1.12.0** (release binary, Linux x86-64)
- Maude **3.5.1**

If those versions are not on `PATH`, the script fetches the release binaries
into `.formal-tools/` in the checkout, checks their SHA-256, and uses them from
there. Nothing is installed system-wide. On another platform, install the two
versions yourself and the script uses them.

A full run takes about a quarter of an hour and stays under 4 GiB with four threads
(`FORMAL_THREADS`). CI runs the same script in the `formal` job of
`.github/workflows/ci.yml` on every push and pull request.

The lists `*.lemmas` name the lemmas each run must verify. A lemma that is in a
theory and not in its list, or in the list and not verified, fails the run, so
a lemma cannot be dropped or weakened to "analysis incomplete" without the
change showing in a diff.

To look at one lemma, or at an attack trace, in the browser:

```
tamarin-prover interactive docs/formal/ --derivcheck-timeout=0 -c=60
```

`-c=60` raises the prover's limit on open chains during precomputation; the
default of 10 is too low for `dm-handshake.spthy` and the run does not finish
without it. The sources lemma `origins` (proved, like the rest) is what lets
the prover resolve the values a joiner receives from the network.

## The adversary

- **The network.** The adversary carries every message and may drop, replay,
  reorder, alter or invent any of them (Dolev-Yao).
- **Long-term keys.** `Reveal_Seed` gives it an account's 32-byte seed. In the
  code every long-term key derives from the seed (the account signing key,
  which for an original install is also the libp2p PeerID key; the MLS leaf
  signing key; both mailbox keys), so one reveal gives all of them, and the
  adversary then speaks on the network as that account.
- **Ephemeral keys.** `Reveal_Eph_Join` gives the joiner's one-time HPKE init
  key, `Reveal_Eph_Admit` the committer's HPKE ephemeral and the secrets of its
  commit, `Reveal_Eph_Seal` the X25519 ephemeral and the encapsulated secret of
  one envelope.
- **Session state.** `Reveal_State` reads one device's MLS state for the
  conversation, as it is stored: the key of every (sender, generation) that
  device had not yet used at that moment, its own sending ratchet included,
  and of none it had used.
- **A quantum computer.** `Quantum_DH` (`Break_X25519` in the envelope theory) is an oracle that
  returns the private half of any X25519 key an honest party ever made, and
  `Quantum_Noise` reads what libp2p Noise kept secret. ML-KEM is not affected.
  The oracle does not forge signatures: the adversary records now and breaks
  later, so the authentication that happened during the run stands.
- **ML-KEM broken**, the converse, for the other half of the hybrid claim.

## Lemmas and results

`verified` on an *attack* lemma means the prover found the attack: those
lemmas are `exists-trace`, they state that a bad run exists, and they are kept
in the suite so that a change to the model which hides the weakness fails the
run. Each one is a finding.

### `dm-handshake.spthy`

| Lemma | Kind | Result | What it says |
|---|---|---|---|
| `origins` | sources | verified | Tool lemma: the salt and channel id a joiner receives came from a founder or from the adversary |
| `executable_join` | exists | verified | A and B complete a join and hold the same epoch secret |
| `executable` | exists | verified | Each then receives a message from the other |
| `welcome_secrecy` | all | verified | The epoch secret a join sets up is known only to the two ends, unless the peer's seed was taken before the join, an ephemeral of the join was read, or X25519 is broken. The Welcome itself is public in the model, and a read of either device's stored state does not give the secret |
| `message_secrecy` | all | verified | A message is secret unless a seed was taken, a device's state for the conversation was read, an ephemeral of the join was read, or X25519 is broken |
| `message_forward_secrecy` | all | verified | Forward secrecy, against long-term keys and against the stored state: a seed taken after the session exists opens nothing sent in it, and a device read *after* it sent or took a message does not yield that message. What still opens a message: the sender's state read before it was sent, or the receiver's state read before it was taken |
| `attack_post_compromise_recovery` | exists | **attack found** | After one read of a device, a later message is open to a listener (finding 3) |
| `attack_pq_welcome_secrecy` | exists | **attack found** | With X25519 broken and nothing else, the adversary derives the epoch secret from the recorded join (finding 1) |
| `join_agreement` | all | verified | B is in a DM with A only if A admitted B to that group with that secret; holds with B's own seed taken, with X25519 broken, and with A's seed taken after the join |
| `join_agreement_injective` | all | verified | And one admission gives one join, while A's seed is never taken |
| `admit_agreement` | all | verified | A admits X only if X asked to join that guild at A with that key package |
| `admit_agreement_injective` | all | verified | And an account's key package is admitted once, while X's seed is never taken |
| `message_agreement_injective` | all | verified | P takes m as Q's in this DM only if Q sent m to P in this DM under that generation, and takes it once, in any order. Only Q's seed breaks it: not P's seed, not either device's state, not broken X25519 |
| `no_reflection` | all | verified | Nobody takes a message it sent as its peer's |
| `no_unknown_key_share` | all | verified | Two ends holding one epoch secret name each other, the same guild and the same group. No condition |
| `dm_admits_only_invitee` | all | verified | The owner admits only the account the DM was started for, as long as the guild id stayed between the two (finding 5) |

Injective agreement on the message is the replay and reordering result: the
adversary may deliver ciphertexts as often as it likes and in any order, and
each is taken at most once.

### `dm-handshake.spthy -DPQFIX`

The same theory with one change that is **not in the code**: the joiner puts a
one-time ML-KEM-768 key in its key package, the committer encapsulates to it,
and the shared secret is mixed into the epoch secret beside the joiner secret
(in MLS terms, an external PSK). Every lemma above is proved again, and the
attack `attack_pq_welcome_secrecy` is replaced by proofs:

| Lemma | Kind | Result | What it says |
|---|---|---|---|
| `pq_encapsulated_secrecy`, `pq_encapsulated_secrecy_joiner` | all | verified | The encapsulated secret stays between the two ends with X25519 broken |
| `pq_welcome_secrecy` | all | verified | `welcome_secrecy` with "X25519 is broken" removed from the exceptions and "ML-KEM is broken" in its place |
| `pq_message_forward_secrecy` | all | verified | `message_forward_secrecy`, likewise: messages stay secret from the quantum adversary |

This is the repair proposed for finding 1. It is run in CI so the proposal
stays checked against the model as the model changes.

### `dm-envelope.spthy`

| Lemma | Kind | Result | What it says |
|---|---|---|---|
| `executable_mailbox` | exists | verified | An envelope sealed for Q opens at Q |
| `envelope_hybrid_secrecy` | all | verified | What is inside is secret unless the recipient's seed is taken, or the sender's ephemerals for that envelope are read, or **both** X25519 and ML-KEM are broken. The sender's seed does not open it |
| `attack_envelope_forward_secrecy` | exists | **attack found** | A recipient seed taken later opens an envelope recorded earlier (finding 4) |
| `envelope_integrity` | all | verified | What an account opens was sealed for it with that payload, or built by the adversary from a payload it knew, or sealed for an account whose seed the adversary held |

### `pages.spthy`

Two runs: the theory as written (`pages.lemmas`) and `-DDEVICE`
(`pages.device.lemmas`), which drops the restriction `grant_only_members` and
nothing else. DEVICE has every trace of the theory and more, so lemma 4 proven
there holds in the theory. One lemma per process; each fits in a 2 GiB heap.

| Lemma | Kind | Result | What it says |
|---|---|---|---|
| `executable_read` | exists | verified | A contact reads a post the owner made |
| `executable_repair` | exists | verified | An owner accepts a re-pair a contact's device sent, nothing leaked |
| `executable_grant_after_letback` | exists | verified | Shut out at 2, let back at 3, granted a row at 3 |
| `executable_publish_after_receive` | exists | verified | A device hears epoch 2, then publishes at 2 |
| `removed_cannot_derive_later_secret` | all | verified | A ring secret leaks only if the owner secret leaked or a contact granted a row at that epoch leaked its pair key |
| `shut_out_contact_learns_no_later_secret` | all | verified | A contact shut out and not let back learns no later ring secret, even holding its pair key |
| `reader_accepts_only_owner_signed_heads` | all | verified | Every door or room head a reader accepts was signed by the owner, unless the owner secret leaked |
| `repair_accepted_only_as_sent` | all | verified | An accepted re-pair was sent by the device it names, to this owner, with that pair key, unless the device or account key leaked |
| `repair_key_secret` | all | verified | The new pair key is secret unless the old one leaked |
| `revocation_authentic` | all | verified | A revocation the owner acts on was signed by the contact's account |
| `device_epoch_monotone` | all (DEVICE) | verified | What a device believes never goes down (helper for lemma 4) |
| `no_publish_below_received_epoch` | all (DEVICE) | verified | A device never publishes below an epoch it has received |

## Findings

Findings 2 and 2a were defects and are fixed. The rest are limits of the design
as it stands, most of them stated in `DESIGN.md` §7.3 and §13; they are listed
because the goal is a 1:1 conversation that is safer than Signal's, and against
that goal each is a gap. `docs/VS-SIGNAL.md` carries the comparison.

1. **Direct-message content is not post-quantum.** Only the mailbox envelope
   is hybrid. The MLS group is suite 1 (X25519 HPKE, `internal/crypto/mls`,
   `cipherSuite`), and the stream that carries the Welcome is libp2p Noise
   (X25519). An adversary who records the join and the ciphertexts, and later
   has a quantum computer, reads every message of the conversation: the
   Welcome gives the joiner secret, and every message key of the epoch follows
   from it. No key is compromised and nothing is detected.
   `attack_pq_welcome_secrecy` is the trace. The hybrid envelope protects what
   it wraps against a party that sees only the mailbox; the same MLS
   ciphertext also travels on gossipsub and in history sync, under Noise.
   *Repair:* the `PQFIX` variant, proved by `pq_message_forward_secrecy`. It needs a
   protocol version on the join request and is a change to make deliberately,
   not as a side effect of this model.

2. **Fixed: no forward secrecy inside an epoch.** When this model was first
   written the stored group state held the epoch's `encryption_secret`, from
   which every message key of the epoch derives, and a 1:1 whose devices do
   not change never leaves the epoch its join made: a device read once opened
   every recorded message of the conversation. The first version of this
   model carried that as the attack trace `attack_message_forward_secrecy`.
   The secret tree now deletes each secret once what derives from it exists
   (0.69.15, `third_party/mls-go/secrettree`), the model's `Reveal_State` was
   narrowed to what the stored state now holds, and the attack lemma became
   the proof `message_forward_secrecy`.

   **2a. Fixed here: the last message stayed open.** With that change in, the
   conformance test for `Reveal_State` still failed: a copy of the stored
   state opened the last message its device had read from each sender, and
   the last one it had sent. The ratchet stopped *at* a generation it was
   asked for, so that generation's secret stayed current until the sender's
   next message; and since the record of used generations is kept in memory
   only, a device that restarted took a replay of that message. The lemma
   `message_forward_secrecy` (a state read after a message was taken does not
   yield it) and the restriction `generation_once` were therefore both false
   of the code. `ConsumeApplication` now deletes a generation's secret when
   its message is sealed or opened. Tests:
   `TestAConsumedGenerationIsDeletedAtOnce`,
   `TestModelStoredStateOpensWhatComesAfter`,
   `TestModelReplayRefusedAfterRestart`.

3. **No post-compromise security in a stable 1:1.** Concord's only commits
   are adds and removes, so a conversation between two people whose devices do
   not change never leaves the epoch its join made, and a ratchet only moves
   forward: an adversary who read a device's state once reads every later
   message by listening. `attack_post_compromise_recovery` is the trace.
   `DESIGN.md` §7.3 claims recovery at the next membership change only; that
   claim is about commits and belongs to model 2.
   *Repair:* a periodic self-update commit in 1:1 groups.

4. **The envelope has no forward secrecy of its own**
   (`attack_envelope_forward_secrecy`). Its recipient keys are fixed by the
   account seed. This is by design, the payload being an MLS ciphertext whose
   forward secrecy is MLS's.

5. **The guild id is the only thing that admits to a 1:1.** The owner's device
   checks that a join request's credential is the Noise peer's and that the
   account is not banned; it does not check that the requester is the account
   the conversation was started for (`handleInviteRequest`, `doorAdmits`: an
   open door admits anyone). The invite code holds no secret beyond the 16
   random bytes of the guild id. `dm_admits_only_invitee` proves the property
   for as long as the guild id stays between the two parties, and shows where
   it stops: the peer's seed, or the quantum oracle on the recorded invite
   stream. A third account that learns the id and dials the owner is seated
   as a visible third member and is then served history. The third account
   need not be the adversary's: an honest account that is pushed the id by
   anyone it knows as a contact redeems it automatically (`handleDMInvite`),
   so either party of a 1:1 can bring a third in without the owner's say.
   *Repair:* the owner admits to a `dm` group only an account in its pending
   invitees for that group.

6. **A bare account-key credential does not bind its leaf signing key.** An
   original install presents its 32-byte account key as its MLS credential and
   signs its leaf with a key derived from the seed; nothing public ties the
   two (`seatcheck.go` says so, and flags a changed key without refusing it).
   The model's joiner accordingly takes whatever leaf key the Welcome names.
   Authentication in the model does not rest on the leaf key: it rests on the
   Noise identity at the join and on the author signature on every message,
   which is the account key's (`recordsig.go`). One path in the code is
   outside the model: an *unsigned* message from an account this device has
   never seen sign is delivered, marked unverified.

7. **The joiner does not compare the pusher with the owner the code names**,
   nor the owner key in the answer with the pusher. The model leaves both
   free, and the agreement lemmas hold regardless, because the joiner does
   check that the roster's other account is the pusher (`isLegitDMWith`).

8. **`DESIGN.md` §3 cites a Tamarin model of the device-linking handshake**
   ("proves eight lemmas"). No such model is in this repository. Model 3 below
   is where it belongs.

9. **`envelope_no_silent_downgrade` is not modelled, and as worded it does not
   hold in the code.** `admitMailbox` records a classical envelope from a
   pinned device only when the envelope does not carry that device's own
   advert. The advert is public and the envelope names no sender, so anyone
   who holds a genuine MLS ciphertext from gossip can wrap it in a classical
   envelope with the sender's advert attached, and it is delivered with no
   record (with `require_pq` on it is held, as intended). Nothing is disclosed
   by this, the ciphertext being public already; what is lost is the record.
   This is by reading the code, not by proof.

## What is modelled

`dm-handshake.spthy`, with the code each rule follows:

| Rule | Code |
|---|---|
| `Register`, `Reveal_Seed` | `identity`, `mbxseal.DeriveKeys`, `deriveMLSSigningKey`, `mbxseal.SignAdvert` |
| `I_StartDM` | `app/dm.go` `StartDM`, `founderpin.go` `foundGroup`, `pushDMInvite`; `domain/founder.go` |
| `R_Redeem` | `app/dm.go` `handleDMInvite`, `app/guild.go` `redeemInviteBody`, `mls.KeyPackage` |
| `I_Admit` | `app/guild.go` `handleInviteRequest` (`bindKeyPackageCredential`, `credentialBoundToPeer`), `admission.go` `admit`, `mls.AddMembers` |
| `R_Join` | `app/guild.go` `redeemInviteBody`, `founderpin.go` `joinWant`, `mls.JoinAs`, `app/dm.go` `isLegitDMWith` |
| `Send` | `domain.NewMessage`, `app/recordsig.go` `signMessage`, `mls.Encrypt` |
| `Recv` | `app/guild.go` `receiveCiphertext`, `mls.Decrypt`, `deliverMessageAs` |
| `Reveal_State`, `Reveal_State_Key` | `third_party/mls-go/group/state.go`, `secrettree.MarshalFull`, `ConsumeApplication` |

`dm-envelope.spthy`: `Seal` is `mbxseal.Seal` with the payload of
`mbxPayloadFor` (the MLS ciphertext is an opaque fresh value; the group id and
the carried advert are public values); `Open` is `mbxseal.Open` (`openV2`); `Pin_Advert` is
`learnMailboxAdverts` with `mbxseal.ParseAdvert`.

## What is abstracted away

- **Cryptography is symbolic.** Hashes, HKDF, AEAD, signatures and both key
  agreements are perfect; the adversary can only apply the operations the
  equations give it. No statement here is about key sizes, nonces repeating,
  side channels or the correctness of an implementation of a primitive.
- **X25519 is one-sided.** Every use of X25519 in these protocols is between a
  one-time key and a published key (HPKE to an init key, the envelope
  ephemeral to a mailbox key). The model has exactly that (`dhss`, `xdec`) and
  not the full group: it cannot express an attack that needs the same key
  used on both sides, or small-order points. `identity/keyorder.go` and the
  libraries handle the latter.
- **MLS is one join and one epoch.** The key package, the Welcome (HPKE to the
  init key, the GroupInfo signed by the committer's leaf), the epoch secret
  and the per-(leaf, generation) message keys are modelled; the ratchet tree,
  the key schedule's other outputs, proposals, commits after the first, and
  the sender-data encryption are not. Epochs, commits and the H-1 class are
  model 2.
- **Noise is two properties.** A frame arrives as from the PeerID that sent
  it, once, on its stream; and the guild id is secret from a classical
  adversary that holds neither end's seed. Everything else on those streams,
  the Welcome included, is given to the adversary, which is more than Noise
  gives away: the lemmas show the Welcome does not need a confidential
  channel. Noise's own handshake is not modelled.
- **One device per account, an original install.** Its credential is the bare
  account key and its PeerID key is the account key. A join request from
  the owner's own account (another of its devices) is excluded. Device certificates,
  linking and revocation are model 3.
- **Every MLS ciphertext is public** in the handshake model, which covers both
  delivery lanes. The envelope is modelled around an opaque payload. The two
  are not composed in one theory: with both in one, the prover's search does
  not finish in bounded memory.
- **The ratchet is two restrictions.** Message keys are modelled as a
  function of the epoch secret, the sender's leaf and a generation, not as a
  hash chain. `generation_once` says a device uses a (leaf, generation) once;
  `state_holds_unused_keys` says a read of its stored state yields exactly
  the keys of generations it had not used by then. They stand for the
  ratchet moving forward and deleting behind itself. The tests
  `TestModelReplayRefusedReorderTaken`, `TestModelReplayRefusedAfterRestart`,
  `TestModelStoredStateHoldsNoEpochRoot` and
  `TestModelStoredStateOpensWhatComesAfter` check the code does that.
  Generations skipped and held in memory for late arrivals count as unused,
  which is what a memory read gives and a little more than a disk read.
- **Not modelled:** envelope version 1 and the downgrade gate (finding 9);
  `require_pq`; message requests from strangers; group DMs (a third member);
  re-invites, heals and probes; unsigned messages; history sync; the
  rendezvous node's mailbox protocol (registration, deposit, drain, ack);
  metadata (`docs/DM-METADATA.md`); time.

## Conformance tests

The tests named `TestModel*` tie the code to the models. Each rebuilds the
term a model writes for a value from primitives and compares it with the
bytes the code produces, or checks a fact the model takes as given. They run
with the ordinary test suite.

| Test | Binds |
|---|---|
| `internal/mbxseal` `TestModelEnvelopeTerm` | the envelope's header, transcript salt, key derivation and AEAD inputs, byte for byte, to rule `Seal` |
| `internal/mbxseal` `TestModelAdvertTerm` | the advert's five signed fields and its signer to rules `Register` and `Pin_Advert` |
| `internal/mbxseal` `TestModelMailboxKeysAreTheSeeds` | mailbox keys are a function of the seed alone (`Reveal_Seed`) |
| `internal/crypto/mls` `TestModelReplayRefusedReorderTaken`, `TestModelReplayRefusedAfterRestart` | restriction `generation_once`, in one run and across a restart; reordering |
| `internal/crypto/mls` `TestModelKeyPackageIsOneTime` | a fresh init key per request (`R_Redeem`) |
| `internal/crypto/mls` `TestModelStableConversationIsOneEpoch` | messages do not change the epoch (finding 3) |
| `internal/crypto/mls` `TestModelStoredStateHoldsNoEpochRoot` | the stored state holds no `encryption_secret` (`Reveal_State`) |
| `internal/crypto/mls` `TestModelStoredStateOpensWhatComesAfter` | restriction `state_holds_unused_keys`: a copied state opens no message already read, the last included, and does open one sent after the copy (finding 3) |
| `internal/app` `TestModelInviteCodeFields` | the invite carries the guild id and no other secret (`I_StartDM`) |
| `internal/app` `TestModelMailboxPayloadFields` | the envelope payload's three fields (`Seal`) |
| `internal/app` `TestModelAuthorSignatureTerm` | the author signature binds id, channel, sender key and body hash, under the account key (`Send`) |
| `internal/app` `TestModelFounderGroupIDTerm` | the group id is version, salt, hash of guild id, founder key and salt (`I_StartDM`, `R_Join`) |

Two of them pin a *weakness*, finding 3. When conversations rekey on their
own, those tests fail; the change then rewrites them and turns
`attack_post_compromise_recovery` into a proof. This has happened once
already: a test of this kind failed when 0.69.15 changed what the stored state
holds, which is how finding 2a was found.

## Names in `docs/DM-METADATA.md` §6.1

That plan names the lemmas of this model. Where a planned lemma is about
something the code has today, the name is used as planned. The rest:

| Planned | Here |
|---|---|
| `executable` | `executable_join`, `executable`; `executable_mailbox` in the envelope theory |
| `welcome_secrecy` | as planned |
| `join_agreement_injective` | as planned, with `join_agreement` beside it (the non-injective form holds against more) |
| `no_unknown_key_share` | as planned |
| `envelope_hybrid_secrecy` | as planned, in `dm-envelope.spthy` |
| `message_forward_secrecy` | as planned. With one epoch, "after both have deleted the epoch's state" reads: after the device sent or took the message |
| `post_compromise_recovery` | false of the code today, there being no update commit: `attack_post_compromise_recovery` |
| `envelope_no_silent_downgrade` | not modelled; finding 9 |
| `request_discloses_nothing` | not modelled: it is about the request cell, the delivery record and the deposit token, none of which exist yet |
| `delivery_record_authentic`, `token_rotation_excludes` | for the drop lane, when it is built |

## Later models

Not started.

2. **`dm-mls.spthy` (Tamarin): the use of MLS.** Epochs and commits: who may
   commit, a commit applied once and in order, forks and the losing branch,
   forward secrecy across an epoch change and recovery after a commit (the
   claims of `DESIGN.md` §7.3), a removed member's exclusion, and the H-1
   class, a forged generation that freezes a guild. The lemma names for the
   1:1 case are in `docs/DM-METADATA.md` §6.2.
3. **Device linking and revocation (Tamarin), with `bot_mark` and agent
   pairing.** The `/concord/link/2.0.0` handshake with its SAS, device
   certificates as credentials (finding 6 goes away for them), revocation and
   what a revoked device can still do, and how a bot or an agent is paired and
   marked.

`docs/DM-METADATA.md` §6.3 plans a fourth, **`dm-routing.pv` (ProVerif)**, for
the routing design described there: its claims are indistinguishability
claims, which ProVerif states directly as equivalences and Tamarin does not.
