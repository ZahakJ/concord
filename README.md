<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/media/banner.png">
    <source media="(prefers-color-scheme: light)" srcset="docs/media/banner-light.png">
    <img src="docs/media/banner.png" alt="Concord" width="820">
  </picture>
</p>

<p align="center">
  <a href="https://github.com/ZahakJ/concord/actions/workflows/ci.yml"><img src="https://github.com/ZahakJ/concord/actions/workflows/ci.yml/badge.svg" alt="CI"></a>
  <a href="https://github.com/ZahakJ/concord/releases/latest"><img src="https://img.shields.io/github/v/release/ZahakJ/concord?color=14a394&label=release" alt="Latest release"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/licence-AGPL--3.0--or--later-14a394" alt="AGPL-3.0-or-later"></a>
</p>

<p>
<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/media/readme/tour-dark.webp">
  <img src="docs/media/readme/tour-light.webp" alt="A short tour of Concord on the desktop: in the Ridge Road guild Maya sends a message to #mixing and three people react to it, Ctrl+K jumps to #location, she joins the Writers room call where Jonas Berg is sharing his screen, and going back to the conversation shrinks the call into a small floating window" width="100%">
</picture>
</p>

Concord is group chat that runs on its members' own devices: guilds with
channels and forums, direct messages, voice, video and screen sharing.
Messages are end-to-end encrypted, so only the members of a conversation can
read them, and there is no account to sign up for. It runs on Linux, macOS,
Windows and Android: [download the latest release](https://github.com/ZahakJ/concord/releases/latest),
or see [Get it](#get-it) for every option.

## What it does

### Calls that come with you

Voice, video and screen sharing with the people in your guild. Go back to the chat and the call shrinks into a small window that stays on screen, shared screen and all.

<p align="center"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/media/readme/float-dark.webp"><img src="docs/media/readme/float-light.webp" alt="A small floating call window over a channel conversation, showing Jonas Berg's shared screen and the three people in the call" width="100%"></picture></p>

### Guests join from a link

Start a meeting and send the link. Your guest opens it in a browser and joins the call and the chat, with nothing to install and no account to make.

<p align="center"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/media/readme/meeting-dark.webp"><img src="docs/media/readme/meeting-light.webp" alt="The Your meeting is live dialog, with a guest link to copy and a choice of how long it works" width="80%"></picture></p>

### Bring your community with you

Import the history of a community you already run. Its channels, messages, replies, reactions and pictures arrive in your new guild, under the names of the people who wrote them.

<p align="center"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/media/readme/import-dark.webp"><img src="docs/media/readme/import-light.webp" alt="An imported conversation in the Night Owls guild, with replies, reactions, a pinned message and a bot's card" width="100%"></picture></p>

### Forums for the long conversations

A forum channel gives every topic its own post, laid out as a list, as covers, or as a gallery of pictures.

<p align="center"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/media/readme/forum-dark.webp"><img src="docs/media/readme/forum-light.webp" alt="A forum channel in the Gallery layout: posts shown as picture cards with titles and authors" width="100%"></picture></p>

### Jump anywhere with Ctrl+K

Press Ctrl+K and type a few letters to open any channel, post, person or guild, or to run an action by name.

<p align="center"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/media/readme/palette-dark.webp"><img src="docs/media/readme/palette-light.webp" alt="The Ctrl+K palette with the query ri, matching a guild, a person, a voice channel and a layout action" width="100%"></picture></p>

### Make it yours

Light and dark, and a dozen more themes with their own colours and type.

<p align="center"><img src="docs/media/readme/themes.webp" alt="The same #mixing conversation in four themes: Linen, Ink, Rosé and Nord" width="100%"></p>

### On your phone

The Android app is the same Concord, laid out for one hand, with your guilds, messages and calls.

<p align="center"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/media/readme/phone-dark.webp"><img src="docs/media/readme/phone-light.webp" alt="Concord on a phone: the Ridge Road channel list, and the #location conversation" width="72%"></picture></p>

### Add a device with a QR code

Scan the code from a device you already use, check that both screens show the same six digits, and the new device joins all your guilds.

<p align="center"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/media/readme/link-dark.webp"><img src="docs/media/readme/link-light.webp" alt="Link a new device: a QR code to scan from the other device" width="80%"></picture></p>

## Why it exists

When chat runs through a company's machines, the company sits between every
message you send and every person who reads it. It stores your history and
relays your calls, so it can read them, and it can lose them or be made to hand
them over, whatever its policy says. Encrypting the connection to it does not
change that, because the plaintext still arrives on its side.

In Concord the people in a conversation do that work themselves. Your
identity is a keypair on your device, history is stored on the members'
devices, and the one piece of optional infrastructure only ever handles
ciphertext. The app
fetches nothing from third parties unless you turn on a feature that says it
will; [PRIVACY.md](docs/PRIVACY.md) lists every request it can make.

The cost is scale: Concord is made for friend groups and communities, not for
rooms of a million, and because a call connects every participant to every
other, it suits a handful of people at a time.

## How it works

Each device runs a peer, and peers connect to each other directly, encrypted
end to end. Each guild is an MLS group
([RFC 9420](https://www.rfc-editor.org/rfc/rfc9420)), so only its current
members hold its keys. To find each other across the internet, peers can use a
*rendezvous*: a small always-on node that anyone in the group can run. It
introduces peers, relays ciphertext when two of them cannot connect directly,
and holds sealed messages for members who are offline; it sees which
identities connect, never what they say. On the same Wi-Fi, or the same
Tailscale or WireGuard network, none is needed. **Can people reach me?** in
the Ctrl+K palette tells you which case you are in, and
[DESIGN.md](docs/DESIGN.md) explains each mechanism in full.

## Get it

The current release is
[v0.69.31](https://github.com/ZahakJ/concord/releases/tag/v0.69.31).

- **Linux:** the [desktop app](https://github.com/ZahakJ/concord/releases/download/v0.69.31/concord-desktop-linux-v0.69.31)
  (needs WebKitGTK 4.1), or a single file that opens in your browser, for
  [x86-64](https://github.com/ZahakJ/concord/releases/download/v0.69.31/concord-linux-amd64-v0.69.31) or
  [ARM64](https://github.com/ZahakJ/concord/releases/download/v0.69.31/concord-linux-arm64-v0.69.31).
- **macOS:** a single file that opens in your browser, for
  [Apple silicon](https://github.com/ZahakJ/concord/releases/download/v0.69.31/concord-macos-arm64-v0.69.31) or
  [Intel](https://github.com/ZahakJ/concord/releases/download/v0.69.31/concord-macos-intel-v0.69.31).
- **Windows:** the [installer](https://github.com/ZahakJ/concord/releases/download/v0.69.31/Concord-Setup-v0.69.31.exe),
  which needs no administrator rights. It is not code-signed, and
  [WINDOWS.md](docs/WINDOWS.md) explains the warnings Windows shows.
- **Android** 8.0 or later: the [APK](https://github.com/ZahakJ/concord/releases/download/v0.69.31/concord-0.69.31-android.apk).

On Linux or macOS, this installs the single-file build into `~/.local/bin`
after checking it against the release's `SHA256SUMS`:

```sh
curl -fsSL https://zahakj.github.io/concord/install.sh | sh
```

[Getting started](docs/manual/getting-started.md) covers every file on the
[releases page](https://github.com/ZahakJ/concord/releases/latest) and the
first run. To build from source you need Go and Node 22 or later: `make web`
builds the single-file app, `make help` lists the rest, and
[docs/dev/building.md](docs/dev/building.md) has the details.

## Documentation

The manual is online at
[zahakj.github.io/concord/manual](https://zahakj.github.io/concord/manual/),
built from the Markdown in [docs/manual](docs/manual) and [docs/dev](docs/dev).

- **Using it:** [getting started](docs/manual/getting-started.md),
  [guilds](docs/manual/guilds.md),
  [voice and video](docs/manual/voice-and-video.md),
  [devices](docs/manual/devices.md),
  [backups](docs/manual/backups.md),
  [troubleshooting](docs/manual/troubleshooting.md),
  and the [FAQ](docs/FAQ.md).
- **Running a rendezvous:** [RENDEZVOUS.md](docs/RENDEZVOUS.md), whether
  locally, with Docker, or on a rented machine.
- **Privacy and security:** [PRIVACY.md](docs/PRIVACY.md) for what data exists
  and who can read it, the
  [threat model](docs/DESIGN.md#13-threat-model-what-concord-defends-against),
  and [SECURITY.md](.github/SECURITY.md) for reporting a vulnerability.
- **Design:** [DESIGN.md](docs/DESIGN.md), the design paper, written to be
  read straight through; [architecture](docs/dev/architecture.md) and
  [protocol](docs/dev/protocol.md) for the code.
- **Bots:** [BOTS.md](docs/BOTS.md). A bot is a script with its own identity
  that speaks JSON lines.
- **Contributing:** [CONTRIBUTING.md](.github/CONTRIBUTING.md) for the
  development loop, tests and code style, and [testing](docs/dev/testing.md)
  for the test suites.

## Licence

GNU Affero General Public License, version 3 or later. See [LICENSE](LICENSE).
