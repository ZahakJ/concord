# Bots: parity with the app

What a person can do in the app, a bot should be able to do. This table lists
every call the app's page makes to the core (`frontend/src/lib/api.js`) and
the `concord --bot` command that does the same, or why a bot has none.

- A command name means the bot does it through the same core call the app makes.
- **N/A** means the call is about this device's own view, settings or plumbing
  (unlocking, updates, the media tab, unread badges, folders, push), which a bot
  either does not have or sets outside the protocol.
- **not yet** means a person can do it and a bot cannot. Calls are designed
  separately; the rest are open to add.

Polls are not a call of their own: the app writes a poll as a message and a
vote as a reaction (`frontend/src/lib/polls.js`), and the bot's `poll` and
`vote` do the same.

| Call | Bot |
|---|---|
| `AcceptMessageRequest` | not yet: message requests from strangers |
| `AddCustomEmoji` | not yet: custom emoji and the meme shelf |
| `AddGuildGif` | not yet: GIF search and the guild GIF shelf; `attach` sends a GIF file |
| `AddMember` | not yet: roles, ownership and the rest of moderation beyond kick, ban and mute |
| `AppLock` | N/A: unlocking and the app lock; a bot unlocks with CONCORD_PASSPHRASE |
| `ApplyPeerUpdate` | N/A: app updates and restarts; a bot binary is updated by its operator |
| `ApplyUpdate` | N/A: app updates and restarts; a bot binary is updated by its operator |
| `AppVersion` | N/A: app updates and restarts; a bot binary is updated by its operator |
| `AssignRole` | not yet: roles, ownership and the rest of moderation beyond kick, ban and mute |
| `AttachChronicle` | N/A: backup, export and import of other apps' chats; done on the data directory, not over the protocol |
| `BanMember` | `ban` |
| `Bans` | not yet: roles, ownership and the rest of moderation beyond kick, ban and mute |
| `BeginFileIngest` | `attach` |
| `BeginStartOver` | N/A: identity setup, recovery and wiping; done with the CLI on the bot's data directory |
| `BeginWipe` | N/A: identity setup, recovery and wiping; done with the CLI on the bot's data directory |
| `BlockedUsers` | not yet: listing the block list |
| `BlockUser` | `block` |
| `BookingSettings` | not yet: events and bookings |
| `BookmarkMessage` | N/A: this device's own view of the feed (unread badges, inbox, saved, hidden, the media tab); a bot reads events and `history` |
| `BootID` | N/A: app updates and restarts; a bot binary is updated by its operator |
| `CallIceServers` | not yet: calls and voice; designed separately |
| `CallRelayFor` | not yet: calls and voice; designed separately |
| `CancelBooking` | not yet: events and bookings |
| `CancelLinkOffer` | N/A: linking devices and seats; one bot is one device |
| `CancelPendingMember` | not yet: roles, ownership and the rest of moderation beyond kick, ban and mute |
| `CancelScheduledSend` | not yet: scheduled sends; a bot can wait and `send` |
| `CanChooseFolder` | N/A: desktop and phone shell plumbing (folders, push, playback tickets) |
| `CanSaveLargeFile` | N/A: desktop and phone shell plumbing (folders, push, playback tickets) |
| `CanSelfUpdate` | N/A: app updates and restarts; a bot binary is updated by its operator |
| `ChangePassphrase` | N/A: unlocking and the app lock; a bot unlocks with CONCORD_PASSPHRASE |
| `ChannelAccess` | not yet: guild and channel administration |
| `ChatPrefs` | N/A: local view preferences and per-device settings |
| `CheckFile` | `attach` (asks the same question when it sends; `mode` answers it) |
| `CheckForUpdate` | N/A: app updates and restarts; a bot binary is updated by its operator |
| `CheckPeerUpdate` | N/A: app updates and restarts; a bot binary is updated by its operator |
| `CheckRecoveryPhrase` | N/A: identity setup, recovery and wiping; done with the CLI on the bot's data directory |
| `ChooseFolder` | N/A: desktop and phone shell plumbing (folders, push, playback tickets) |
| `ChronicleImportStatus` | N/A: backup, export and import of other apps' chats; done on the data directory, not over the protocol |
| `ChronicleInfo` | N/A: backup, export and import of other apps' chats; done on the data directory, not over the protocol |
| `ChronicleMessages` | N/A: backup, export and import of other apps' chats; done on the data directory, not over the protocol |
| `ClaimOwnership` | not yet: roles, ownership and the rest of moderation beyond kick, ban and mute |
| `ClearHeir` | not yet: roles, ownership and the rest of moderation beyond kick, ban and mute |
| `ConfirmHeld` | not yet: roles, ownership and the rest of moderation beyond kick, ban and mute |
| `ConfirmLink` | N/A: linking devices and seats; one bot is one device |
| `ConfirmWipe` | N/A: identity setup, recovery and wiping; done with the CLI on the bot's data directory |
| `ConnectionMetered` | N/A: network settings and diagnostics; a bot takes CONCORD_BOOTSTRAP and the same config files |
| `ContactDevices` | N/A: linking devices and seats; one bot is one device |
| `Contacts` | not yet: the contact list |
| `CreateCategory` | not yet: guild and channel administration |
| `CreateChannel` | not yet: guild and channel administration |
| `CreateEvent` | not yet: events and bookings |
| `CreateGroupDM` | `group` |
| `CreateGuestLink` | not yet: guest links and DM invites |
| `CreateGuild` | not yet: guild and channel administration |
| `CreateThread` | `thread` |
| `DeclineMessageRequest` | not yet: message requests from strangers |
| `DeleteCategory` | not yet: guild and channel administration |
| `DeleteChannel` | not yet: guild and channel administration |
| `DeleteEvent` | not yet: events and bookings |
| `DeleteMessage` | `delete` |
| `DeleteRole` | not yet: roles, ownership and the rest of moderation beyond kick, ban and mute |
| `DeleteStory` | not yet: stories |
| `DiscardHeld` | not yet: roles, ownership and the rest of moderation beyond kick, ban and mute |
| `DiscardMailboxRecord` | N/A: storage housekeeping of this device |
| `DiscardStagedFile` | `attach` |
| `DismissSeatNotices` | N/A: linking devices and seats; one bot is one device |
| `DownloadLargeFile` | not yet: receiving large files; `fetch` takes files up to 25 MB |
| `EditAttachment` | not yet: replacing the picture in a sent message (the meme editor's re-render) |
| `EditMessage` | `edit` |
| `EmptyTrash` | N/A: storage housekeeping of this device |
| `EnsureMedia` | N/A: desktop and phone shell plumbing (folders, push, playback tickets) |
| `EstimateChatImport` | N/A: backup, export and import of other apps' chats; done on the data directory, not over the protocol |
| `EventICS` | not yet: events and bookings |
| `Events` | not yet: events and bookings |
| `EventsICS` | not yet: events and bookings |
| `ExpireMessage` | not yet: edit history, revealing deleted bodies and early expiry |
| `ExportArchive` | N/A: backup, export and import of other apps' chats; done on the data directory, not over the protocol |
| `ExportMarkdown` | N/A: backup, export and import of other apps' chats; done on the data directory, not over the protocol |
| `FetchAttachment` | `fetch` |
| `FetchFile` | `fetch` |
| `FileGoesAsIs` | `attach` (asks the same question when it sends; `mode` answers it) |
| `FileReadTicket` | N/A: desktop and phone shell plumbing (folders, push, playback tickets) |
| `ForumBoard` | `threads` |
| `GameSearchEnabled` | N/A: local view preferences and per-device settings |
| `GetBootstrap` | N/A: network settings and diagnostics; a bot takes CONCORD_BOOTSTRAP and the same config files |
| `GetListenPort` | N/A: network settings and diagnostics; a bot takes CONCORD_BOOTSTRAP and the same config files |
| `GetMediaRelay` | N/A: network settings and diagnostics; a bot takes CONCORD_BOOTSTRAP and the same config files |
| `GetPublicDHT` | N/A: network settings and diagnostics; a bot takes CONCORD_BOOTSTRAP and the same config files |
| `GetRendezvousSource` | N/A: network settings and diagnostics; a bot takes CONCORD_BOOTSTRAP and the same config files |
| `GetRestoreRendezvous` | N/A: network settings and diagnostics; a bot takes CONCORD_BOOTSTRAP and the same config files |
| `GifSearchEnabled` | N/A: local view preferences and per-device settings |
| `GifSearchMedia` | not yet: GIF search and the guild GIF shelf; `attach` sends a GIF file |
| `GifSearchStatus` | not yet: GIF search and the guild GIF shelf; `attach` sends a GIF file |
| `GovernanceLog` | not yet: roles, ownership and the rest of moderation beyond kick, ban and mute |
| `GuestLinkHistory` | not yet: guest links and DM invites |
| `GuildGifs` | not yet: GIF search and the guild GIF shelf; `attach` sends a GIF file |
| `GuildInsights` | not yet: guild statistics |
| `GuildRetention` | not yet: guild and channel administration |
| `Guilds` | `list` |
| `GuildStats` | not yet: guild statistics |
| `GuildStories` | N/A: this device's own view of the feed (unread badges, inbox, saved, hidden, the media tab); a bot reads events and `history` |
| `HasIdentity` | N/A: unlocking and the app lock; a bot unlocks with CONCORD_PASSPHRASE |
| `HiddenMessages` | N/A: this device's own view of the feed (unread badges, inbox, saved, hidden, the media tab); a bot reads events and `history` |
| `HideMessage` | N/A: this device's own view of the feed (unread badges, inbox, saved, hidden, the media tab); a bot reads events and `history` |
| `Identity` | `ready` (fingerprint, peerId, name) |
| `ImportArchive` | N/A: backup, export and import of other apps' chats; done on the data directory, not over the protocol |
| `ImportChatExport` | N/A: backup, export and import of other apps' chats; done on the data directory, not over the protocol |
| `ImportMemes` | not yet: custom emoji and the meme shelf |
| `Inbox` | N/A: this device's own view of the feed (unread badges, inbox, saved, hidden, the media tab); a bot reads events and `history` |
| `InviteCode` | `invite` |
| `JoinEventRoom` | not yet: calls and voice; designed separately |
| `JoinViaInvite` | `join` |
| `JoinVoice` | not yet: calls and voice; designed separately |
| `LargeFileStatus` | not yet: receiving large files; `fetch` takes files up to 25 MB |
| `LargeTransfers` | not yet: receiving large files; `fetch` takes files up to 25 MB |
| `LeaveGuild` | `leave` |
| `LeaveVoice` | not yet: calls and voice; designed separately |
| `LinkCard` | N/A: link previews are fetched by the sender's client when it chooses; a bot sends text |
| `LinkedDevices` | N/A: linking devices and seats; one bot is one device |
| `LinkOffer` | N/A: linking devices and seats; one bot is one device |
| `LinkStatus` | N/A: linking devices and seats; one bot is one device |
| `LinkWaiting` | N/A: linking devices and seats; one bot is one device |
| `LockedAccount` | N/A: unlocking and the app lock; a bot unlocks with CONCORD_PASSPHRASE |
| `Login` | N/A: unlocking and the app lock; a bot unlocks with CONCORD_PASSPHRASE |
| `Logout` | N/A: unlocking and the app lock; a bot unlocks with CONCORD_PASSPHRASE |
| `MailboxRecords` | N/A: storage housekeeping of this device |
| `MailboxRequirePQ` | N/A: network settings and diagnostics; a bot takes CONCORD_BOOTSTRAP and the same config files |
| `MarkBot` | not yet: roles, ownership and the rest of moderation beyond kick, ban and mute |
| `MarkInboxRead` | N/A: this device's own view of the feed (unread badges, inbox, saved, hidden, the media tab); a bot reads events and `history` |
| `MarkRead` | `read` |
| `MarkReadLatest` | `read` |
| `MarkStorySeen` | N/A: this device's own view of the feed (unread badges, inbox, saved, hidden, the media tab); a bot reads events and `history` |
| `MediaCounts` | N/A: this device's own view of the feed (unread badges, inbox, saved, hidden, the media tab); a bot reads events and `history` |
| `MediaPage` | N/A: this device's own view of the feed (unread badges, inbox, saved, hidden, the media tab); a bot reads events and `history` |
| `MediaSupport` | N/A: desktop and phone shell plumbing (folders, push, playback tickets) |
| `MeetingExpiry` | not yet: calls and voice; designed separately |
| `Members` | `members` |
| `MessageRequests` | not yet: message requests from strangers |
| `Messages` | `history`, `replies` |
| `MessagesBefore` | `history`, `replies` |
| `MessageVersions` | not yet: edit history, revealing deleted bodies and early expiry |
| `MuteMember` | `mute` |
| `NetworkStats` | N/A: network settings and diagnostics; a bot takes CONCORD_BOOTSTRAP and the same config files |
| `NetworkStatus` | N/A: network settings and diagnostics; a bot takes CONCORD_BOOTSTRAP and the same config files |
| `NewDMInvite` | not yet: guest links and DM invites |
| `NoteCall` | not yet: calls and voice; designed separately |
| `NotesDM` | N/A: this device's own view of the feed (unread badges, inbox, saved, hidden, the media tab); a bot reads events and `history` |
| `Nudge` | N/A: network settings and diagnostics; a bot takes CONCORD_BOOTSTRAP and the same config files |
| `OpenEventGuests` | not yet: events and bookings |
| `PauseLargeFile` | not yet: receiving large files; `fetch` takes files up to 25 MB |
| `PeekVoice` | not yet: calls and voice; designed separately |
| `PinMessage` | `pin`, `unpin` |
| `PostStory` | not yet: stories |
| `PropsTally` | not yet: guild statistics |
| `PurgeMessages` | not yet: roles, ownership and the rest of moderation beyond kick, ban and mute |
| `ReachabilityStatus` | N/A: network settings and diagnostics; a bot takes CONCORD_BOOTSTRAP and the same config files |
| `ReadmitMember` | not yet: roles, ownership and the rest of moderation beyond kick, ban and mute |
| `ReadReceiptsEnabled` | N/A: local view preferences and per-device settings |
| `ReadState` | N/A: this device's own view of the feed (unread badges, inbox, saved, hidden, the media tab); a bot reads events and `history` |
| `Receipts` | not yet: read receipts |
| `RecentMedia` | N/A: this device's own view of the feed (unread badges, inbox, saved, hidden, the media tab); a bot reads events and `history` |
| `RedeemLinkCode` | N/A: linking devices and seats; one bot is one device |
| `RegisterPush` | N/A: desktop and phone shell plumbing (folders, push, playback tickets) |
| `RelaySignal` | not yet: calls and voice; designed separately |
| `ReleaseMailboxRecord` | N/A: storage housekeeping of this device |
| `RemoveCustomEmoji` | not yet: custom emoji and the meme shelf |
| `RemovedMembers` | not yet: roles, ownership and the rest of moderation beyond kick, ban and mute |
| `RemoveGuildGif` | not yet: GIF search and the guild GIF shelf; `attach` sends a GIF file |
| `RemoveLargeFile` | not yet: receiving large files; `fetch` takes files up to 25 MB |
| `RemoveMember` | `kick` |
| `RemoveSeatDevice` | N/A: linking devices and seats; one bot is one device |
| `RemoveUserMemes` | not yet: custom emoji and the meme shelf |
| `RenameCategory` | not yet: guild and channel administration |
| `RenameChannel` | not yet: guild and channel administration |
| `RenameDM` | `group` (its `text`) |
| `RenameGuild` | not yet: guild and channel administration |
| `ResetIdentity` | N/A: identity setup, recovery and wiping; done with the CLI on the bot's data directory |
| `ResolveOwnerConflict` | not yet: roles, ownership and the rest of moderation beyond kick, ban and mute |
| `ResolveSync` | N/A: storage housekeeping of this device |
| `RestartApp` | N/A: app updates and restarts; a bot binary is updated by its operator |
| `RestoreFromMnemonic` | N/A: identity setup, recovery and wiping; done with the CLI on the bot's data directory |
| `RestoreOverExisting` | N/A: identity setup, recovery and wiping; done with the CLI on the bot's data directory |
| `RevealDeleted` | not yet: edit history, revealing deleted bodies and early expiry |
| `RevealMnemonic` | N/A: identity setup, recovery and wiping; done with the CLI on the bot's data directory |
| `RevokeEventGuestLink` | not yet: events and bookings |
| `RevokeEventGuests` | not yet: events and bookings |
| `RevokeGuestLink` | not yet: guest links and DM invites |
| `RichPresenceEnabled` | N/A: local view preferences and per-device settings |
| `Roles` | not yet: roles, ownership and the rest of moderation beyond kick, ban and mute |
| `RSVPEvent` | not yet: events and bookings |
| `SavedMessageIDs` | N/A: this device's own view of the feed (unread badges, inbox, saved, hidden, the media tab); a bot reads events and `history` |
| `SavedMessages` | N/A: this device's own view of the feed (unread badges, inbox, saved, hidden, the media tab); a bot reads events and `history` |
| `SaveLargeFile` | N/A: desktop and phone shell plumbing (folders, push, playback tickets) |
| `SaveSearchedGif` | not yet: GIF search and the guild GIF shelf; `attach` sends a GIF file |
| `ScanChatExport` | N/A: backup, export and import of other apps' chats; done on the data directory, not over the protocol |
| `ScheduledSends` | not yet: scheduled sends; a bot can wait and `send` |
| `ScheduleSend` | not yet: scheduled sends; a bot can wait and `send` |
| `SearchChronicle` | N/A: backup, export and import of other apps' chats; done on the data directory, not over the protocol |
| `SearchGames` | not yet: game shelf on the profile |
| `SearchGifs` | not yet: GIF search and the guild GIF shelf; `attach` sends a GIF file |
| `SearchMessages` | `search` |
| `SendAttachment` | `attach` |
| `SendCallNotice` | not yet: calls and voice; designed separately |
| `SendFile` | `attach` |
| `SendFileAsIs` | `attach` |
| `SendFileWithoutText` | `attach` |
| `SendGuildGif` | not yet: GIF search and the guild GIF shelf; `attach` sends a GIF file |
| `SendMessage` | `send` |
| `SendSearchedGif` | not yet: GIF search and the guild GIF shelf; `attach` sends a GIF file |
| `SendStagedFile` | `attach` |
| `SendTyping` | `typing` |
| `SendVoiceClip` | not yet: voice clips need a recorder's clip; `attach` sends an audio file as a file |
| `Session` | N/A: unlocking and the app lock; a bot unlocks with CONCORD_PASSPHRASE |
| `SessionState` | N/A: unlocking and the app lock; a bot unlocks with CONCORD_PASSPHRASE |
| `SetAppLock` | N/A: unlocking and the app lock; a bot unlocks with CONCORD_PASSPHRASE |
| `SetBookingConfig` | not yet: events and bookings |
| `SetBootstrap` | N/A: network settings and diagnostics; a bot takes CONCORD_BOOTSTRAP and the same config files |
| `SetBootstrapLive` | N/A: network settings and diagnostics; a bot takes CONCORD_BOOTSTRAP and the same config files |
| `SetChannelAccess` | not yet: guild and channel administration |
| `SetChannelLinks` | not yet: guild and channel administration |
| `SetChannelMeta` | not yet: guild and channel administration |
| `SetChatArchived` | N/A: local view preferences and per-device settings |
| `SetChatPinned` | N/A: local view preferences and per-device settings |
| `SetChatPinOrder` | N/A: local view preferences and per-device settings |
| `SetChatTimer` | `timer` |
| `SetChroniclePinned` | N/A: local view preferences and per-device settings |
| `SetClientVisible` | N/A: linking devices and seats; one bot is one device |
| `SetDMIcon` | `icon` |
| `SetForumBanner` | not yet: guild and channel administration |
| `SetForumTags` | not yet: guild and channel administration |
| `SetGames` | not yet: game shelf on the profile |
| `SetGameSearchEnabled` | N/A: local view preferences and per-device settings |
| `SetGifSearchEnabled` | N/A: local view preferences and per-device settings |
| `SetGuestLinkHistory` | not yet: guest links and DM invites |
| `SetGuildProfile` | not yet: guild and channel administration |
| `SetHeir` | not yet: roles, ownership and the rest of moderation beyond kick, ban and mute |
| `SetListenPort` | N/A: network settings and diagnostics; a bot takes CONCORD_BOOTSTRAP and the same config files |
| `SetMailboxRequirePQ` | N/A: network settings and diagnostics; a bot takes CONCORD_BOOTSTRAP and the same config files |
| `SetMediaRelay` | N/A: network settings and diagnostics; a bot takes CONCORD_BOOTSTRAP and the same config files |
| `SetMemberNickname` | not yet: roles, ownership and the rest of moderation beyond kick, ban and mute |
| `SetNickname` | `nick` |
| `SetPostLocked` | not yet: forum post moderation |
| `SetPostPinned` | not yet: forum post moderation |
| `SetPostSolved` | not yet: forum post moderation |
| `SetPostTags` | not yet: forum post moderation |
| `SetProfile` | `name`, `bio`, `status`, `avatar`, `presence` |
| `SetProvisionalName` | N/A: local view preferences and per-device settings |
| `SetPublicDHT` | N/A: network settings and diagnostics; a bot takes CONCORD_BOOTSTRAP and the same config files |
| `SetReadReceiptsEnabled` | N/A: local view preferences and per-device settings |
| `SetRendezvousInput` | N/A: network settings and diagnostics; a bot takes CONCORD_BOOTSTRAP and the same config files |
| `SetRetention` | not yet: guild and channel administration |
| `SetRichPresence` | N/A: local view preferences and per-device settings |
| `SetSlowMode` | not yet: guild and channel administration |
| `SetTypingEnabled` | N/A: local view preferences and per-device settings |
| `SetVoicePeekState` | N/A: local view preferences and per-device settings |
| `SignalCall` | not yet: calls and voice; designed separately |
| `StartDM` | `dm` |
| `StartMeeting` | not yet: calls and voice; designed separately |
| `StopTyping` | `typing` |
| `StrandedData` | N/A: identity setup, recovery and wiping; done with the CLI on the bot's data directory |
| `ToggleReaction` | `react`; polls: `vote` |
| `TransferOwnership` | not yet: roles, ownership and the rest of moderation beyond kick, ban and mute |
| `TypingEnabled` | N/A: local view preferences and per-device settings |
| `UnbanMember` | `unban` |
| `UnblockUser` | `unblock` |
| `UnbookmarkMessage` | N/A: this device's own view of the feed (unread badges, inbox, saved, hidden, the media tab); a bot reads events and `history` |
| `UnhideMessage` | N/A: this device's own view of the feed (unread badges, inbox, saved, hidden, the media tab); a bot reads events and `history` |
| `UnlinkDevice` | N/A: linking devices and seats; one bot is one device |
| `UnmuteMember` | `unmute` |
| `UnpeekVoice` | not yet: calls and voice; designed separately |
| `UnreadCounts` | N/A: this device's own view of the feed (unread badges, inbox, saved, hidden, the media tab); a bot reads events and `history` |
| `UnreadMessages` | N/A: this device's own view of the feed (unread badges, inbox, saved, hidden, the media tab); a bot reads events and `history` |
| `UpdateEvent` | not yet: events and bookings |
| `UpdateState` | N/A: app updates and restarts; a bot binary is updated by its operator |
| `UpsertRole` | not yet: roles, ownership and the rest of moderation beyond kick, ban and mute |
| `UserMemeImage` | not yet: custom emoji and the meme shelf |
| `UserMemes` | not yet: custom emoji and the meme shelf |
| `VerifyFingerprint` | `verify` |
| `VoiceBeat` | not yet: calls and voice; designed separately |
| `VoiceHeldElsewhere` | not yet: calls and voice; designed separately |
| `VoiceRosters` | not yet: calls and voice; designed separately |
| `VoiceSeats` | not yet: calls and voice; designed separately |
