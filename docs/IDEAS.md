# New ideas: the design gate

Every new feature or change of scope goes through this gate before any code
is written, whoever asks for it: the owner, a contributor, a bot or another
project. Bug fixes are exempt. The aim is to build only what survives
critique, and to build it the Concord way.

## 1. The one-page design

Write it under `docs/` or beside the work, and keep it to about a page. It
answers, in order:

1. **Problem.** What is wrong today, and who has the problem. If nobody does,
   stop here.
2. **Prior art.** How comparable systems and the literature solve it, what
   each teaches and where each breaks our constraints. Prior art is evidence,
   not authority: adopt what is proven good, and diverge where our
   constraints or our measurements say otherwise.
3. **Fit.** How it holds to the principles in `DESIGN.md`: self-contained,
   not minimal (section 1); a relay is a fallback, not the norm (5.4); the
   rendezvous is untrusted infrastructure that can die (6.5 to 6.7); and the
   threat model (13). No servers we must run, nothing that trusts the
   network, and rooms stay bounded. Logic lives in the core and the clients
   stay thin.
4. **Threat model.** Who could abuse it (a member, a former member, a relay,
   the rendezvous, an observer of the network) and what each of them gets.
   Name every leak the design cannot avoid.
5. **Numbers.** The cost at the target scale (time, bandwidth, storage and
   battery), measured or estimated with the arithmetic shown.
6. **Alternatives.** At least two, one of which is not to build it, each with
   the reason it lost.

## 2. The critique

An independent reviewer that has not seen the author's reasoning reads the
design cold and tries to break it. The work is built only if the design
survives, revised as needed. A design that skipped this step goes back to
step 1.

## 3. Saying no in the open

Every idea that is rejected or changed gets one line where it was asked:
what was decided, why, and what would change the answer. The decision is
also logged with the maintainers' tracker.

## 4. After the build

Security-relevant work still gets its review before release (see
`RELEASING.md`), and every UI change ships with before-and-after shots.

---

# Designs

## Off-grid links

*Proposed in #41 to #44, which were closed for skipping this gate, not on
merit. Revised after critique; see the note at the end.*

**Problem.** A guild whose members sit in one place with no internet (a
blackout, a field site, a ship, a hall whose uplink is down) cannot talk
today unless they share a LAN, and a member cut off for days loses the room
until they reconnect. The people with the problem are small groups who
already know each other and whose usual link has failed. Nobody else needs
this, so it must cost the rest nothing when switched off.

**Prior art.** Delay-tolerant networking (the bundle protocol, RFC 9171)
moves sealed bundles hop by hop with a lifetime: every bundle needs an
expiry and every relay a budget. Epidemic routing floods to a hop limit and
works in small groups, but its airtime grows with every relay, which is why
links that already flood must not be relayed on top of.

**Shape.** One transport layer in the core, each medium a link behind it,
and the radio drivers behind build tags so a build without them carries
none of their code. The layer moves a guild's messages as bundles:
fragmented to the link's frame size, reassembled within bounds, and
deduplicated against gossipsub so a message is delivered once. Every link
starts off; manual links queue to an outbox the user flushes. The seam is
`internal/net/pubsub.go`. It lives in the core rather than a separate
process because deduplication needs the topic handlers, and a second
process is a second thing to install (DESIGN.md §1). Version one carries
channel messages and commits for guilds; direct messages, attachments,
Welcomes and joins are out of scope, and there is no relaying by
non-members, so no hop count.

**The seal.** What gossipsub carries is not safe to broadcast. An MLS
message carries its group identifier and epoch in the clear, and every topic
name is a hash of the group identifier (`internal/domain/model.go`), so one
overheard line gives a listener the guild's control topic and with it the
roster over the internet, and links every channel across days. Commits are
MLS public messages (§7.6), and an Add carries the new member's identity
key. So every bundle, on every link including a file, is sealed again under
a key exported from the group's current epoch, with the bundle header as
associated data so the day cannot be re-stamped. The tag that lets a member
recognise its guild is derived from the same export and the day: an epoch
lasts until the next membership change, often months, so the day keeps the
tag rotating. What this seal does not give:
- *Forward secrecy inside an epoch.* The `mls/` directory is plaintext on
  disk, so a seized member device opens the outer layer of everything
  recorded on air in the current epoch. Inner MLS still holds for past
  epochs.
- *A member one commit behind* can neither recognise nor open anything, and
  no link carries catch-up (§11.2 is a direct stream). One lost commit
  strands a member for the whole partition, so commits are sent with
  repetition and the UI says when a member is stranded.
- *A removed member* still reads the commit that removes them.

Separately, MLS allows commits as private messages, and §7.6's reason for
public ones does not hold between members. That would close the roster gap
in §13 on every path; it is its own idea for this gate, not part of this one.

**What a link exposes that the internet path does not.** Transmitting
reveals that a device is there, when it speaks and how much, and a radio
can be located. The day and tag are in the clear, so a listener can count a
guild's messages per day. A link has no Noise layer, so DESIGN.md §8's "two
independent encryption layers" and §13's "ciphertext twice over" become
false there; both documents, and PRIVACY.md's list of what is not
protected, change with the first link that ships.

**Robustness.** Replays die on the deduplication set and the day field, but
the set must outlive the seven-day window rather than cap at 8,192 entries
in memory, and must mark a message only after MLS accepts it. A gateway
republishes to gossipsub only what MLS accepted, or anyone who copies a tag
off the air can push junk into the guild through it. Fragment sets are
keyed under the seal so one forged fragment cannot kill a bundle. A gateway
does not push internet traffic onto a link; off-grid members get what
off-grid members send, and the rest on reconnection.

**Numbers.** A 23-byte chat line is about 600 bytes sealed (146 bytes of MLS
framing plus the signed message): 4 frames at LoRa's 200 bytes, 4 QR codes
of 192 bytes (one dense code would hold it but scans poorly off a phone
screen). At 10 % frame loss a 4-frame bundle arrives 66 % of the time,
before repetition. A commit with an update path is kilobytes: tens of LoRa
frames. The framing dominates short messages, so a compact encoding of the
signed record is the cheapest improvement on every link.

**Per medium.**

| Medium | Verdict | Why |
|---|---|---|
| File / USB (#41) | build first, sealed | No radio, no dependency, no third party. A lost stick is a durable capture, hence the seal. |
| QR sequence (#42) | build, sealed | The two QR libraries already shipped. Manual and line of sight. |
| BLE (#44) | cut as built | Right privacy instincts (identical advertisement, refuses a public address, no encounter log), but Linux desktop only, needs root to set `Privacy = device` in BlueZ, and the case it serves is a room of phones. Reopen as a phone implementation, once it is measured against a phone hotspot with mDNS, which works today with no code. |
| LoRa via Meshtastic (#43) | park | Long range and free, but run only against a simulator. It makes `google.golang.org/protobuf` a direct dependency, the node ID is in every packet, and a private channel with internet uplink off cannot be enforced on other people's radios. Duty-cycle limits in Europe allow a few messages an hour. Reopen with two-radio results. |
| Reticulum (#43) | cut | A Python sidecar: the separately installed helper §1 forbids. Revisit only with a native implementation. |
| Iridium SBD (#43) | cut | The operator sees device, destination, time and size, bills a card that names the user, and knows roughly where the modem is: the company in the middle PRIVACY.md says there is not. About $9 for one line to a five-member guild. |
| Audio modem (#42) | cut | 29 B/s, shells out to PipeWire or ALSA tools, holds the microphone open, and QR serves the same room. Reopen only for a voice-radio or phone-line case. |

**Maintenance.** The four PRs are about 16,000 lines, most of it radio
drivers CI cannot exercise. A link ships only after a two-device test on
real hardware, and one nobody can test is removed.

**Alternatives.** *Do nothing:* LAN by mDNS already works with no internet,
including on a phone's hotspot; it covers the room, not range or a member
cut off for days. *File and QR alone as the whole of it:* this is version
one. *Wi-Fi Direct or Aware* for a room of phones: more bandwidth than BLE,
not yet weighed. *A separate bridge process* on the bot API: no core change,
but no deduplication against gossipsub and a second install. *The
rendezvous mailbox:* needs the internet, which is what failed.

**Critique (December 2026).** A blind review changed the design in these
ways. The leak is every message, not only commits, because group identifier
and epoch travel in the clear; the seal now covers every link, binds the
header, and the tag keeps the day. The seal's limits (no forward secrecy
within an epoch, stranding, the removing commit) are stated. Relaying by
non-members is dropped with BLE, so no hop byte; the as-built faults
(relaying on by default, a gateway that republishes before MLS accepts, an
undersized deduplication set marked before validation, forgeable fragments)
are requirements now. BLE moved from build to cut as built, Meshtastic from
build to park, audio from park to cut, and the false "adds no module" claim
was corrected. Loss, commit size, gateway direction, traffic counting,
scope, build tags, compact encoding and Wi-Fi Direct were missing and are
added. Commits as MLS private messages became a separate idea.

## Extending an instant meeting

*Proposed 2026-12-20 with the expiry fixes (the sweep on a timer, "closes in"
on the room, no deletion during a call). Not built; waiting for critique.*

**Problem.** An instant meeting closes a day after it starts unless its guest
link was minted with a longer lifetime, and nothing lets anyone move that
date once it is set. A meeting that becomes a working room for a few days
(the owner's case on 2026-12-19, where the room vanished on one device and
stayed on another) has to be recreated, which throws away its history and
sends everyone a new link. The host is the person with the problem; members
and guests only see the room go.

**Prior art.** Hosted meeting products give rooms either no expiry or one the
organiser can push out from the room's settings; expiring rooms with a
"keep" action are the common middle. Disappearing-message timers in
end-to-end messengers show the constraint that matters here: a lifetime is
agreed by every device, set by someone with authority, and announced in the
room so nobody is surprised. Nothing to learn from systems with a server that
deletes for everyone; here each device deletes its own copy.

**Shape.** "Keep for another day / week" in Meeting details, for whoever
holds Manage Guild (in a meeting, its creator). It calls the existing
`setMeetingExpiry` with a later time, which already persists the expiry and
announces it as the `meeting_life` guild-meta frame; receivers already accept
it only from Manage Guild and only within `maxMeetingLifetime` (31 days) of
the room's creation. The room gets a system line, "kept until <date>", and
the guest link's expiry moves with it, as it already follows the meeting's.
"Keep for good" is turning the meeting into a guild: out of scope here.

**Fit.** Core logic, thin client: one bridge method and a menu item. No new
frame type, no new authority. The rendezvous learns nothing new (it never saw
the expiry).

**Threat model.** A host can keep a room on members' disks for at most 31
days from creation, as today. A member without Manage Guild cannot extend.
A device that misses the frame keeps the old date and sweeps early: the
cost is a room gone on one device, the bug being fixed now, so the frame
should be re-announced on each member's next join of the room's call. A
guest link that lives longer is a longer window for a leaked link; the
host's choice, shown in the dialog.

**Numbers.** One guild-meta frame per extension, about 200 bytes to each
member. Storage is the room's history for the extra days.

**Alternatives.** (1) Do not build: hosts recreate rooms. Loses history and
links; the owner has already hit it. (2) Raise the default lifetime to a
week. Cheaper, but keeps every throwaway room on every disk seven times
longer. (3) Extend automatically while the room is used. Surprising, and
makes "temporary" mean nothing; rejected.

## Pulling the video behind an Instagram link

*Asked by the owner on 2026-12-26: for an Instagram link he would rather
"just pull the video" than watch a cropped embed, fetched and cleaned by
the sender's own app with no proxy service between. Not built. Revised
after critique; see the note at the end. The click-to-play embed ships in
0.69.32 and stays as the fallback whatever is decided here.*

**Problem.** A reel linked in a channel plays today inside Instagram's own
frame, cropped to the picture, and only after each reader taps and so tells
Meta their address and the reel they watched. The owner wants the video
itself in the message. The people with the problem are a few friends who
pass reels around, mostly from phones; nobody else needs it, so it must
cost nothing and contact nobody while unused.

**Prior art.** Link cards here already set the pattern: the sender's
device fetches once at send, the result rides in the message as a sealed
attachment, and readers contact nobody (`internal/app/linkcard.go`).
Open-source extractors such as yt-dlp show how the fetch is done and how
it ages: they imitate the site's web client, and their Instagram code is
patched many times a year. Scraping proxies that hand back a plain video
file when the link's domain is swapped show the other route, and its
weakness: one of them has already gone dark. Repost bots on hosted chat
platforms do the same work on a server, which we do not have.

**How a fetch can work at all.** Instagram publishes no address for the
raw video, and its official embed interface needs a registered app token
and returns only the frame we already use. What remains is unofficial, and
it means imitating Instagram's signed-out web client: (a) read the public
embed page, which for some posts carries the video's address in its inline
data and for many reels does not; (b) ask that client's query endpoint
with the identifiers and the tokens a first page load hands out. Either
yields a signed, expiring address on Meta's CDN. Both break whenever Meta
changes a field, are rate-limited by address, are often refused from VPN
and datacentre addresses, and may be refused to a Go TLS stack whatever it
sends. Reels are often served as separate picture and sound streams, and
not always as H.264; version one takes only a single H.264 and AAC file,
so the share of reels that qualify is unknown. Private, age-gated and
sign-in-only posts cannot be fetched at all. I expect it to work for many
public reels from a home or mobile address and to stop entirely a few
times a year until a release repairs it, but none of this is measured,
and step 0 decides whether there is a feature here.

**Shape.** In the composer, an Instagram link gets an action, "Attach the
video", which shows what it will contact and, once known, the size.
Tapping it is the consent for that one send. The fetch runs in the
composer before the message goes, with a progress line, a cancel and
"send without"; nothing is attached after the fact, and the text is never
held against the person's will. The sender's core fetches the reel once,
passes it through the metadata strip every sent video already gets, and
attaches it as an ordinary sealed video, with a flag bit marking it as the
media of the link in the same message, as `attachCardThumb` marks a card's
picture. The link stays in the text in canonical form, rebuilt from the
post id, so the sharer-identifying parameters of a share link (`igsh` and
its kin) never reach readers. Short `/share/` links carry no post id and
are not supported in version one. A reader's client draws the video in
place of the embed; an older client draws a link and a video. Nothing is
ever fetched because a message arrived, a link was pasted, a bot asked or
another device asked, nothing retries by itself, and after a refusal the
core backs off for an hour. There is no standing "always pull" switch.

**Fit.** The logic is in the core, next to the link card code, on the same
SSRF-guarded client. The core's surface is generic: one command,
`LinkMedia(url)`, which returns an attachment or a typed reason (not
supported, not public, too large, split streams, blocked, changed). Which
sites it knows is a table inside the core; the client knows no site names
beyond what the command reports. No server of ours, no sign-in, no stored
credential. It holds DESIGN section 1 only as link cards do: off until
asked for, and the reach is the sender's alone.

**Threat model.** *Meta* learns the sender's address, the time and the
reel, and can tell an imitation from its own client. The same address
carries the sender's and the household's signed-in Instagram use, so Meta
can tie the fetch to real accounts and could challenge or flag them; the
consent text says so. It learns nothing about any reader, which is better
than the embed, where every reader who taps is seen. The file might carry
a per-request mark in the picture that ties a forwarded copy to the
sender; the strip removes container metadata only. *An observer of the
network* sees the sender talk to Instagram, as for a tap on the embed.
*A member* cannot make anyone fetch; a member can attach any video beside
any link, as today, so the reader's label says who attached it and never
"from Instagram". *A hostile or confused response* meets: https and port
443 only; the page from `www.instagram.com` alone with no redirect
followed, a redirect to sign-in being "not public"; the file only from
Meta's two CDN domains, matched on a label boundary and on every hop, with
the dialled address checked after DNS as today; a cookie jar that lives in
memory for the one fetch and is then dropped, and never any credential;
the user's own proxy or Tor setting honoured, the environment's ignored;
1 MiB and a decompression limit on page and query answers; 10 s to first
byte and 60 s in all; the declared length checked before the body and the
cap enforced while streaming; and a bounded, fuzzed reading of the MP4's
boxes that admits H.264 with AAC and nothing else. The command takes a
link, never a media address, and rebuilds the page address from the
checked post id (`lib/embeds.js`), so it cannot be aimed elsewhere.

**Terms and copyright, plainly.** The fetch imitates a client and collects
by automation, which Instagram's terms forbid; whether those terms bind
someone who never signed in is arguable, and I do not lean on it. The
realistic consequences are a blocked address and trouble for accounts used
from it. It also copies someone's work and hands the copy to a group.
Among a few friends in a private guild that is close to showing a friend
your phone, and the practical risk is small, but it is not licensed and I
will not call it legal; and the project, which is public, would be
distributing the tool. The store exposure is the largest: Apple's review
guideline 5.2.3 bars downloading media from third-party sources without
their authorisation, in terms, and Play's rules are to be read in step 0.
Receiving works everywhere, since it is an ordinary video; sending is
likely to exist only on desktop and sideloaded Android, behind a build tag
that store builds leave out. If the owner's friends send from store builds
on phones, that alone may make this not worth building. The posture I
recommend: off by default, one deliberate tap per send, public posts only,
link and author kept with the video, nothing stored beyond the ordinary
attachment cache. What I would refuse: signing in or carrying anyone's
cookies between fetches, private or age-gated posts, any decryption,
stripping the source, automatic or bulk fetching, a bot command for it,
public or large guilds as a target, and growing the table into a general
downloader.

**Numbers.** A reel is portrait 720p at roughly 1 to 2.5 Mbit/s: 30 s is 4
to 9 MB and 90 s is 11 to 28 MB. The cap is the existing file cap of 25
MiB (`maxFilePlain`), which bites between about 80 and 200 seconds, so
there is no separate duration cap and long reels at the high rate fall
back; where a lower rendition is listed the core takes the largest that
fits. There is no transcoding: a software encode on a phone costs about
the clip's own duration and a visible slice of battery, so an oversized
reel is refused, not shrunk. The sender pays the download once, then an
upload to each member who opens it, possibly on a mobile plan, and must be
reachable to serve it until another member holds a copy. The 1 GiB
attachment cache bounds storage.

**Failure.** Every failure, and a cancel, ends in the message going with
the embed exactly as in 0.69.32, with one quiet line to the sender giving
the reason. When the extractor is broken everywhere, the feature degrades
to the stopgap without anyone doing anything.

**Alternatives.** (1) *Do not build; polish the embed's crop.* Lawful, no
upkeep, allowed in every store, and what happens anyway on failure. It
leaves the frame's furniture and every reader seen by Meta. This is the
outcome if step 0 fails. (2) *Attach the video from the share sheet.*
Works today and is the lawful route where the creator allows saving, but
it is several steps, carries a watermark, and many reels cannot be saved.
(3) *A link card with a still picture.* Instagram has no picture host a
signed-out sender can rely on: the same fragility for less. (4) *A
domain-swap scraping proxy.* On the reader's side it is out: every member
would show a new third party their address (DESIGN sections 1 and 13). On
the sender's side it would spare us the extractor, and the owner does not
want it, for the reason that decides it: a stranger's server sees the
sender and the link, chooses the bytes we then seal and send to friends,
scrapes with accounts of its own, and disappears without notice. The
embed is already the fallback, so a proxy is not needed as one. (5) *Use
yt-dlp if the desktop has it.* The sharing happens on phones, and it
breaks "self-contained".

**Recommendation.** Do step 0 and decide on its numbers. If it passes,
build it small, on the sender's device, without a proxy; if it fails on
success rate, split streams or the stores, polish the embed and stop. It
is worth trying because it is the only form in which readers contact
nobody and failure is already designed. The upkeep is real and each repair
is a release on every platform, so it gets a rule: a break is a canary
failure on a home line that lasts a day, each one is logged in
`docs/GAPS.md` with the hours it took, and at the third break in 90 days
or four hours in any month the sending side is removed.

**Plan.**
0. Measure, nothing shipped, with a throwaway Go client on the real TLS
   stack: 50 public reels over five days from a home line, a mobile
   carrier and a VPN. Success means a single H.264 and AAC file under 25
   MiB; losses to split streams, codec and size counted apart. Read both
   stores' rules and write down which builds may send. Go at 70% on home
   and carrier with a platform the owner's friends send from. Four hours
   of work across the five days.
1. Core: `LinkMedia`, the site table, the guards, the bounded MP4 reader
   with a fuzz target, a refusing test for each guard, fixtures. Two days.
2. Client: the composer action with consent text, size, progress, cancel,
   the reader's label, fallback; before-and-after shots. One day.
3. One security review of the fetcher and the MP4 reader, and its fixes.
   Half a day.
4. Phone check, the build tag, release notes that say what it contacts.
   Half a day.
5. A live canary (`make link-media-canary`, never in CI) weekly and before
   each release; fixtures only prove the parser reads yesterday's page.
   Ten minutes each.

**Critique (December 2026).** A blind review changed the design in these
ways. The fetch is now described as what it is, an imitation of the web
client, with a cookie jar that lives for one fetch where the first draft
said "no cookies" and could not have worked. Split streams and codecs,
which may sink the feature alone, moved from a footnote to the gate. Step
0 grew from 20 reels in an afternoon to 50 over five days on the real
client, with success defined, and now reads the stores' rules first;
Apple's guideline and the fact that sharing happens on phones are stated,
with the consequence that sending may exist only outside the stores. Added:
the risk to accounts used from the same address, the stripping of share
parameters from the link, short links, the fetch running before send with
a cancel, label-boundary matching, limits on page answers, no redirect on
the page, a fuzzed MP4 reader, the user's proxy setting, and the sender's
upload cost. The three-minute cap was decorative and is gone. The upkeep
rule now defines a break and where it is logged. Polishing the embed
became the stated outcome of a failed step 0, and the core estimate
doubled. The review agreed with rejecting the proxy.
