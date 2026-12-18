# Concord

Concord is group chat that runs on its members' own devices: guilds with
channels and forums, direct messages, voice, video and screen sharing.
Messages are end-to-end encrypted, so only the members of a conversation can
read them, and there is no account to sign up for.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/media/readme/guild-dark.webp">
  <img src="docs/media/readme/guild-light.webp" alt="Concord on the desktop: the Ridge Road guild open on #mixing, a conversation of five people with a reply, a mention and reactions, the channel list on the left and the member list on the right" width="100%">
</picture>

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

Each device runs a peer. Peers connect to each other directly over
Noise-encrypted libp2p connections, and each guild is an MLS group
([RFC 9420](https://www.rfc-editor.org/rfc/rfc9420)): only current members hold
its keys, and every message is encrypted for them before it leaves the sender.
Calls are WebRTC, encrypted with DTLS-SRTP and sent directly between
participants wherever the network allows.

To find each other across the internet, peers can use a *rendezvous*: a small
always-on node that anyone in the group can run. It introduces peers, relays
ciphertext when two of them cannot connect directly, and holds sealed messages
for members who are offline. It sees which identities connect and from which
addresses, but never the content.

```
   your devices  ◄══════ end-to-end encrypted ══════►  a friend's devices
         ╲                                                   ╱
          ╲          introduction, relayed ciphertext       ╱
           ╲         and sealed offline mail               ╱
            └──────────────►  rendezvous  ◄───────────────┘
               (optional; sees who connects, never what is said)
```

On the same Wi-Fi or the same Tailscale or WireGuard network, no rendezvous is
needed; if one person can forward a port, their invite code carries that
address instead. **Can people reach me?** in the Ctrl+K palette tells you which
case you are in. [DESIGN.md](docs/DESIGN.md) explains each mechanism in full.

## On the desktop and the phone

A voice room, with the person speaking outlined:

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/media/readme/call-dark.webp">
  <img src="docs/media/readme/call-light.webp" alt="A voice call in the Writers room channel: four people in tiles, the one speaking outlined in green, and the call controls below" width="100%">
</picture>

On a phone the same app runs in a single column:

<p align="center">
  <img src="docs/media/readme/phone-light.webp" alt="Concord on a phone in the light theme: the #location conversation" width="36%">
  &nbsp;&nbsp;
  <img src="docs/media/readme/phone-dark.webp" alt="Concord on a phone in the dark theme: the same conversation" width="36%">
</p>

## Get it

The current release is
[v0.69.25](https://github.com/ZahakJ/concord/releases/tag/v0.69.25).

- **Linux:** the [desktop app](https://github.com/ZahakJ/concord/releases/download/v0.69.25/concord-desktop-linux-v0.69.25)
  (needs WebKitGTK 4.1), or a single file that opens in your browser, for
  [x86-64](https://github.com/ZahakJ/concord/releases/download/v0.69.25/concord-linux-amd64-v0.69.25) or
  [ARM64](https://github.com/ZahakJ/concord/releases/download/v0.69.25/concord-linux-arm64-v0.69.25).
- **macOS:** a single file that opens in your browser, for
  [Apple silicon](https://github.com/ZahakJ/concord/releases/download/v0.69.25/concord-macos-arm64-v0.69.25) or
  [Intel](https://github.com/ZahakJ/concord/releases/download/v0.69.25/concord-macos-intel-v0.69.25).
- **Windows:** the [installer](https://github.com/ZahakJ/concord/releases/download/v0.69.25/Concord-Setup-v0.69.25.exe),
  which needs no administrator rights. It is not code-signed, and
  [WINDOWS.md](docs/WINDOWS.md) explains the warnings Windows shows.
- **Android** 8.0 or later: the [APK](https://github.com/ZahakJ/concord/releases/download/v0.69.25/concord-0.69.25-android.apk).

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
