# Off-grid links

Concord normally moves messages over the internet: libp2p gossipsub, with a
rendezvous and relays, and over a LAN by mDNS with no internet at all. This
page covers the links that carry a guild's messages when neither is there.
The design, its threat model and the critique it passed are the "Off-grid
links" entry in [IDEAS.md](IDEAS.md).

There is one such link today: **File / USB**. You switch it on in
**Settings → Off-grid links**; it starts off, and while every link is off the
layer does nothing at all. With it on, what you send in a guild also waits in
an outbox; **Save as a file** writes the outbox to a `.bundles` file, and
**Read a file** on another member's device takes in what it holds.

## What is carried

Guild channel messages and membership commits. Direct messages, attachments,
Welcomes and joins are not carried and wait for the internet. A device carries
only what it sent itself: nothing it heard over the internet goes into a file,
and nothing of a guild it is not in is ever carried, so there is no relaying
and no hop count.

## What a file holds

Each message is the MLS ciphertext gossipsub would have carried, sealed again
(`internal/transport/seal.go`):

| bytes | field | why |
|---|---|---|
| 1 | format | `0xC3` |
| 2 | day | days since 1970 UTC; a bundle is taken for 7 days |
| 8 | tag | HMAC of the day under a key from the guild's current MLS epoch |
| 12 | nonce | |
| rest | AES-256-GCM | kind, topic reference and the MLS ciphertext, with the 23 bytes above as associated data |

The key comes from the MLS exporter, so only members at the guild's current
epoch can recognise a bundle as their guild's, open it, or make one. The
header is bound to the seal, so a bundle cannot be re-stamped with a later
day. The tag changes every day and every epoch. A member one commit behind
cannot open anything newer, so a commit rides in the next three files, and
when a stranded member's message arrives the commit is queued once more and
the settings page names the guild.

A bundle larger than a link's frame is cut into fragments, each carrying a
MAC under the same epoch's keys, so a fragment from outside the guild never
enters reassembly. A file's frames are 64 KiB, so in practice only a future
radio link fragments.

On the receiving side a bundle is handed to MLS, and only if MLS accepts it is
it marked as seen and republished to gossipsub, so a member who reads a file
and is online passes it on to the rest of the guild. The seen set is kept on
disk for ten days, three more than a bundle's window; while a link is on it
also takes what MLS accepted from gossip, so a message that arrives both ways
is shown once and is not mistaken for news from a member left behind. A
bundle MLS refused is not tried again for ten minutes, and a guild's commits
go out again at most once every two minutes however many stranded bundles
arrive.

## What it costs

A 23-byte chat line is about 660 bytes sealed: 146 bytes of MLS framing, the
signed message, and 48 bytes of seal. A commit with an update path is a few
kilobytes.

## What it exposes

Whoever holds a file sees how many bundles it carries, their sizes, their
days and tags, and so can count one guild's messages per day. A seized member
device opens the outer seal of everything written in the current epoch. The
full list is in [DESIGN.md §13](DESIGN.md) and [PRIVACY.md](PRIVACY.md).

## Adding a link

A link is a `transport.Transport` registered from its own
`internal/app/offgrid_<name>.go`. A radio link goes behind a build tag so a
build without it carries none of its code, and ships only after a test on two
real devices.
