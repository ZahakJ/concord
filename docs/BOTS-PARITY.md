# Bots: parity with the app

What a person can do in the app, a bot can do. This table lists every method
the app's page calls on the core (`internal/bridge`, `Dispatch`) and how a
`concord --bot` does the same.

- A command name (`send`, `kick`, ...) is one of the bot's typed commands,
  which go through the same core call the app makes.
- **`call`** means the bot calls the method by name: `{"cmd":"call","method":
  "CreateChannel","args":{...}}` (docs/BOTS.md). It runs through the same
  `Dispatch` and the same permission checks as the app, so a bot can do it
  exactly when a person with the same roles could, and every other member's
  device checks it again when it arrives.
- **human only** means the method belongs to the person at the device, not to
  the account in its guilds, and a bot is refused it, with the reason given.

Which methods are open to bots is decided in one table,
`internal/bridge/botrpc.go`; a test fails on a method that is in neither of
its lists, and another fails when this page disagrees with it. On top of
that, the operator chooses what each bot may do when starting it (`--allow`).

An agent (`concord agent`, docs/BOTS.md) is a bot like these and a member
like any other: it answers @mentions of it, and of roles it holds, in every
channel it is in. A bot learns the same from the `message` event's
`mentionsMe` and `mentionReasons` (docs/BOTS.md), the app's own rule. Its
owner may turn a channel off or to their own @mentions, which only narrows
that. An existing bot can be adopted as an agent with its account kept
(`concord agent pair --adopt`). Its runtime may answer later, through
the agent's own socket and under the same rules as an answer at once. The agent calls in the table are human only
because they are the owner steering their agent, not because an agent is less
of a member.

A meeting's browser guest is drawn in the app as its own author, never as
the host whose key relays its words, and a bot sees it the same way: a guest
line comes with `kind: "guest"`, the guest's own name and a `guest:…`
sender of its own, never the host's fingerprint (docs/BOTS.md). A bot that
gives its owner authority by fingerprint is therefore never given a guest's
words as the owner's, whatever runner sits on top of it.

Claiming an archived persona, confirming a claim and writing the persona's
look onto a profile are human only as well. A confirmed claim draws the
member's live name and picture on every row the persona wrote, so the claim
is the person's own consent, and a bot holding the account's key must not be
able to give it.

Polls are not a call of their own: the app writes a poll as a message and a
vote as a reaction (`frontend/src/lib/polls.js`), and the bot's `poll` and
`vote` do the same.

| Call | Bot |
|---|---|
| `AcceptContactRequest` | human only: makes, revokes or answers this account's contact links, or asks someone to be a contact; who may reach a person is that person's decision |
| `AcceptMessageRequest` | `call` |
| `AddCustomEmoji` | `call` |
| `AddGuildGif` | `call` |
| `AddMember` | `call` |
| `AdoptBridgeRoom` | `call` |
| `AgentInvite` | human only: pairs, steers or revokes this account's AI agents; only the person decides what an agent of theirs may do |
| `AgentPending` | human only: pairs, steers or revokes this account's AI agents; only the person decides what an agent of theirs may do |
| `ApproveAgent` | human only: pairs, steers or revokes this account's AI agents; only the person decides what an agent of theirs may do |
| `CancelAgentInvite` | human only: pairs, steers or revokes this account's AI agents; only the person decides what an agent of theirs may do |
| `Agents` | human only: pairs, steers or revokes this account's AI agents; only the person decides what an agent of theirs may do |
| `AgentJoin` | human only: pairs, steers or revokes this account's AI agents; only the person decides what an agent of theirs may do |
| `ContactAliases` | human only: makes, revokes or answers this account's contact links, or asks someone to be a contact; who may reach a person is that person's decision |
| `ContactLinks` | human only: makes, revokes or answers this account's contact links, or asks someone to be a contact; who may reach a person is that person's decision |
| `ContactRequests` | human only: makes, revokes or answers this account's contact links, or asks someone to be a contact; who may reach a person is that person's decision |
| `DeclineContactRequest` | human only: makes, revokes or answers this account's contact links, or asks someone to be a contact; who may reach a person is that person's decision |
| `ForgetPastPicture` | human only: this device's past profile pictures, which stay with the person at it and are never sent anywhere |
| `MintContactLink` | human only: makes, revokes or answers this account's contact links, or asks someone to be a contact; who may reach a person is that person's decision |
| `PastPictures` | human only: this device's past profile pictures, which stay with the person at it and are never sent anywhere |
| `PreviewContactLink` | human only: makes, revokes or answers this account's contact links, or asks someone to be a contact; who may reach a person is that person's decision |
| `RenameContactLink` | human only: makes, revokes or answers this account's contact links, or asks someone to be a contact; who may reach a person is that person's decision |
| `RevokeContactLink` | human only: makes, revokes or answers this account's contact links, or asks someone to be a contact; who may reach a person is that person's decision |
| `SendContactRequest` | human only: makes, revokes or answers this account's contact links, or asks someone to be a contact; who may reach a person is that person's decision |
| `SetAgentChannel` | human only: pairs, steers or revokes this account's AI agents; only the person decides what an agent of theirs may do |
| `RevokeAgent` | human only: pairs, steers or revokes this account's AI agents; only the person decides what an agent of theirs may do |
| `AppLock` | human only: unlocking, the passphrase and App Lock; a bot unlocks with CONCORD_PASSPHRASE |
| `ApplyPeerUpdate` | human only: checking for, replacing and restarting the binary; the operator updates a bot |
| `ApplyUpdate` | human only: checking for, replacing and restarting the binary; the operator updates a bot |
| `CancelUpdate` | human only: checking for, replacing and restarting the binary; the operator updates a bot |
| `AppVersion` | `call` |
| `ArchiveCursors` | `call` |
| `AssignRole` | `call` |
| `AttachChronicle` | `call` |
| `BanMember` | `ban` |
| `Bans` | `call` |
| `BeginFileIngest` | `attach` |
| `BeginSharedFileIngest` | human only: reads or writes local files outside the bot's files directory; `attach` and `fetch` handle files |
| `BeginStartOver` | human only: identity setup, export, recovery and wiping; the operator does these on the data directory |
| `BeginWipe` | human only: identity setup, export, recovery and wiping; the operator does these on the data directory |
| `BlockedUsers` | `call` |
| `BlockUser` | `block` |
| `BookingSettings` | `call` |
| `BookmarkMessage` | `call` |
| `BootID` | `call` |
| `BridgePolicy` | `call` |
| `BridgeStatus` | `call` |
| `MoveRecord` | `call` |
| `BrowseDir` | human only: reads or writes local files outside the bot's files directory; `attach` and `fetch` handle files |
| `CallIceServers` | human only: issues a token or ticket for the local shell |
| `CallRelayFor` | human only: issues a token or ticket for the local shell |
| `CancelBooking` | `call` |
| `CancelLinkOffer` | human only: linking and unlinking this account's devices; one bot is one device |
| `CancelPendingMember` | `call` |
| `CancelScheduledSend` | `call` |
| `CanChooseFolder` | human only: reads or writes local files outside the bot's files directory; `attach` and `fetch` handle files |
| `CanSaveLargeFile` | human only: reads or writes local files outside the bot's files directory; `attach` and `fetch` handle files |
| `ResumeLargeFile` | human only: reads or writes local files outside the bot's files directory; `attach` and `fetch` handle files |
| `SharedIngestRoom` | human only: reads or writes local files outside the bot's files directory; `attach` and `fetch` handle files |
| `CanSelfUpdate` | human only: checking for, replacing and restarting the binary; the operator updates a bot |
| `SetContactAlias` | human only: makes, revokes or answers this account's contact links, or asks someone to be a contact; who may reach a person is that person's decision |
| `SocialAddStore` | human only: the person's own page, contacts and feed; what is posted there and who is connected is that person's decision |
| `SocialCard` | human only: the person's own page, contacts and feed; what is posted there and who is connected is that person's decision |
| `SocialCodeMake` | human only: the person's own page, contacts and feed; what is posted there and who is connected is that person's decision |
| `SocialCodeRedeem` | human only: the person's own page, contacts and feed; what is posted there and who is connected is that person's decision |
| `SocialContacts` | human only: the person's own page, contacts and feed; what is posted there and who is connected is that person's decision |
| `SocialEdit` | human only: the person's own page, contacts and feed; what is posted there and who is connected is that person's decision |
| `SocialErase` | human only: the person's own page, contacts and feed; what is posted there and who is connected is that person's decision |
| `SocialFeed` | human only: the person's own page, contacts and feed; what is posted there and who is connected is that person's decision |
| `SocialFeedRefresh` | human only: the person's own page, contacts and feed; what is posted there and who is connected is that person's decision |
| `SocialKeepAsItIs` | human only: the person's own page, contacts and feed; what is posted there and who is connected is that person's decision |
| `SocialLetBack` | human only: the person's own page, contacts and feed; what is posted there and who is connected is that person's decision |
| `SocialPicture` | human only: the person's own page, contacts and feed; what is posted there and who is connected is that person's decision |
| `SocialPost` | human only: the person's own page, contacts and feed; what is posted there and who is connected is that person's decision |
| `SocialPosts` | human only: the person's own page, contacts and feed; what is posted there and who is connected is that person's decision |
| `SocialScreenClose` | human only: the person's own page, contacts and feed; what is posted there and who is connected is that person's decision |
| `SocialSetCard` | human only: the person's own page, contacts and feed; what is posted there and who is connected is that person's decision |
| `SocialShut` | human only: the person's own page, contacts and feed; what is posted there and who is connected is that person's decision |
| `SocialShutOut` | human only: the person's own page, contacts and feed; what is posted there and who is connected is that person's decision |
| `SocialStatus` | human only: the person's own page, contacts and feed; what is posted there and who is connected is that person's decision |
| `SocialStores` | human only: the person's own page, contacts and feed; what is posted there and who is connected is that person's decision |
| `SocialTokenCancel` | human only: the person's own page, contacts and feed; what is posted there and who is connected is that person's decision |
| `SocialTokenGo` | human only: the person's own page, contacts and feed; what is posted there and who is connected is that person's decision |
| `SocialWarnings` | human only: the person's own page, contacts and feed; what is posted there and who is connected is that person's decision |
| `TakeContactCode` | human only: a join link the operating system opened on this device; a bot joins with the code itself |
| `UpdateChannel` | human only: checking for, replacing and restarting the binary; the operator updates a bot |
| `SetUpdateChannel` | human only: checking for, replacing and restarting the binary; the operator updates a bot |
| `CheckBackToStable` | human only: checking for, replacing and restarting the binary; the operator updates a bot |
| `BackToStable` | human only: checking for, replacing and restarting the binary; the operator updates a bot |
| `ChangePassphrase` | human only: unlocking, the passphrase and App Lock; a bot unlocks with CONCORD_PASSPHRASE |
| `ChannelAccess` | `call` |
| `ChannelMembers` | `call` |
| `ChannelPanels` | `call` |
| `DashboardPanels` | `call` |
| `ChatPrefs` | `call` |
| `CheckFile` | `attach` (asks the same question when it sends; `mode` answers it) |
| `CheckForUpdate` | human only: checking for, replacing and restarting the binary; the operator updates a bot |
| `CheckPeerUpdate` | human only: checking for, replacing and restarting the binary; the operator updates a bot |
| `CheckRecoveryPhrase` | human only: identity setup, export, recovery and wiping; the operator does these on the data directory |
| `ChooseFolder` | human only: reads or writes local files outside the bot's files directory; `attach` and `fetch` handle files |
| `ChooseImportPath` | human only: reads or writes local files outside the bot's files directory; `attach` and `fetch` handle files |
| `ChronicleAuthors` | `call` |
| `ChronicleAuthorStats` | `call` |
| `ChronicleImportStatus` | `call` |
| `ChronicleClosedNames` | `call` |
| `ChronicleInfo` | `call` |
| `ChronicleCustodyHold` | human only: decides who the guild's history may show as whom; the owner makes that decision in person, never a bot on his account |
| `ChronicleOfferGive` | human only: decides who the guild's history may show as whom; the owner makes that decision in person, never a bot on his account |
| `ChronicleOfferInvite` | human only: decides who the guild's history may show as whom; the owner makes that decision in person, never a bot on his account |
| `ChronicleOfferMove` | human only: decides who the guild's history may show as whom; the owner makes that decision in person, never a bot on his account |
| `ChronicleOfferRestore` | human only: decides who the guild's history may show as whom; the owner makes that decision in person, never a bot on his account |
| `ChronicleOfferTakeBack` | human only: decides who the guild's history may show as whom; the owner makes that decision in person, never a bot on his account |
| `ChronicleCustodyMode` | human only: decides who the guild's history may show as whom; the owner makes that decision in person, never a bot on his account |
| `ChronicleCustodyRelease` | human only: decides who the guild's history may show as whom; the owner makes that decision in person, never a bot on his account |
| `ChronicleLinkAttachPictures` | `call` |
| `ChronicleLinkCheckedBatch` | human only: decides who the guild's history may show as whom; the owner makes that decision in person, never a bot on his account |
| `ChronicleLinkClaim` | human only: signs, with the account key, that this account is a person from the guild's Discord archive; a person gives that consent on the consent sheet |
| `ChronicleOfferAccept` | human only: signs, with the account key, that this account is a person from the guild's Discord archive; a person gives that consent on the consent sheet |
| `ChronicleOfferDecline` | human only: signs, with the account key, that this account is a person from the guild's Discord archive; a person gives that consent on the consent sheet |
| `ChronicleLinkConfirm` | human only: signs, with the account key, that this account is a person from the guild's Discord archive; a person gives that consent on the consent sheet |
| `ChronicleLinkDecline` | human only: decides who the guild's history may show as whom; the owner makes that decision in person, never a bot on his account |
| `ChronicleLinkLookPreview` | `call` |
| `ChronicleLinkMine` | `call` |
| `ChronicleLinkPick` | human only: decides who the guild's history may show as whom; the owner makes that decision in person, never a bot on his account |
| `ChronicleLinkReconsent` | human only: signs, with the account key, that this account is a person from the guild's Discord archive; a person gives that consent on the consent sheet |
| `ChronicleLinkQueue` | `call` |
| `ChronicleLinkRemove` | human only: decides who the guild's history may show as whom; the owner makes that decision in person, never a bot on his account |
| `ChronicleLinkSettle` | human only: decides who the guild's history may show as whom; the owner makes that decision in person, never a bot on his account |
| `ChronicleLinks` | `call` |
| `ChronicleExportAdopt` | human only: decides who the guild's history may show as whom; the owner makes that decision in person, never a bot on his account |
| `MirrorAuthors` | `call` |
| `MirrorAuthorsApply` | `call` |
| `MirrorRehome` | `call` |
| `NameClash` | `call` |
| `ProfileNameClash` | `call` |
| `ChronicleLinkWithdraw` | `call` |
| `ChronicleLocatedExport` | human only: reads or writes local files outside the bot's files directory; `attach` and `fetch` handle files |
| `ChronicleLocateExport` | human only: reads or writes local files outside the bot's files directory; `attach` and `fetch` handle files |
| `ChronicleMessages` | `call` |
| `ChronicleMessagesAfter` | `call` |
| `ChronicleNameHistory` | `call` |
| `ChroniclePeople` | `call` |
| `ChronicleMyOffers` | `call` |
| `ChronicleOwnerOffers` | `call` |
| `ChroniclePins` | `call` |
| `ChroniclePortraits` | `call` |
| `ChronicleRegisterCheck` | `call` |
| `ClaimOwnership` | `call` |
| `ClaimSends` | human only: the app page's own storage and keys |
| `ClearCallLog` | human only: erases data stored on this device; the operator's housekeeping |
| `ClearHeir` | `call` |
| `ConfirmHeld` | `call` |
| `ConfirmLink` | human only: linking and unlinking this account's devices; one bot is one device |
| `ConfirmWipe` | human only: identity setup, export, recovery and wiping; the operator does these on the data directory |
| `ConnectionMetered` | `call` |
| `ContactDevices` | `call` |
| `Contacts` | `call` |
| `CreateCategory` | `call` |
| `CreateChannel` | `call` |
| `CreateEvent` | `call` |
| `CreateGroupDM` | `group` |
| `CreateGuestLink` | `call` |
| `CreateGuild` | `call` |
| `CreateThread` | `thread` |
| `DeclineMessageRequest` | `call` |
| `DeleteCategory` | `call` |
| `DeleteChannel` | `call` |
| `DeleteEvent` | `call` |
| `DeleteMessage` | `delete`; for now refused on a panel anchor another account made (CHANNEL-PANELS.md §10) |
| `DeleteRole` | `call` |
| `DeleteStory` | `call` |
| `DiscardHeld` | `call` |
| `DiscardMailboxRecord` | `call` |
| `DiscardPreparedAttachment` | `attach` |
| `DiscardStagedFile` | `attach` |
| `DiscordConnectLine` | human only: a Discord bot token, and the bridge process this computer runs; the owner pastes the token in the wizard |
| `DiscordConnectRemote` | human only: a Discord bot token, and the bridge process this computer runs; the owner pastes the token in the wizard |
| `DiscordHostBegin` | human only: a Discord bot token, and the bridge process this computer runs; the owner pastes the token in the wizard |
| `DiscordHostCheck` | human only: a Discord bot token, and the bridge process this computer runs; the owner pastes the token in the wizard |
| `DiscordHostConnect` | human only: a Discord bot token, and the bridge process this computer runs; the owner pastes the token in the wizard |
| `DiscordHostKeep` | human only: a Discord bot token, and the bridge process this computer runs; the owner pastes the token in the wizard |
| `DiscordHostRooms` | human only: a Discord bot token, and the bridge process this computer runs; the owner pastes the token in the wizard |
| `DiscordHostServers` | human only: a Discord bot token, and the bridge process this computer runs; the owner pastes the token in the wizard |
| `DiscordHostStatus` | human only: a Discord bot token, and the bridge process this computer runs; the owner pastes the token in the wizard |
| `DismissSeatNotices` | human only: linking and unlinking this account's devices; one bot is one device |
| `DoorOriginalGone` | `call` |
| `DoorTakeAdmitFromRoles` | `call` |
| `DownloadLargeFile` | `call` |
| `EditAttachment` | `call` |
| `EditMessage` | `edit` |
| `EmptyTrash` | human only: erases data stored on this device; the operator's housekeeping |
| `EndBridgeMirror` | human only: ends the guild's Discord mirror for good and has its bridge erase the bot token; the owner decides that in person |
| `EnsureMedia` | `call` |
| `EstimateChatImport` | human only: reads or writes local files outside the bot's files directory; `attach` and `fetch` handle files |
| `EventICS` | `call` |
| `Events` | `call` |
| `EventsICS` | `call` |
| `ExpireMessage` | `call` |
| `ExportArchive` | human only: identity setup, export, recovery and wiping; the operator does these on the data directory |
| `ExportMarkdown` | `call` |
| `FetchAttachment` | `fetch` |
| `FetchFile` | `fetch` |
| `FileGoesAsIs` | `attach` (asks the same question when it sends; `mode` answers it) |
| `FileReadTicket` | human only: issues a token or ticket for the local shell |
| `ForumBoard` | `threads` |
| `GameSearchEnabled` | `call` |
| `GetBootstrap` | `call` |
| `GetCallLog` | human only: a setting of this device the operator chooses |
| `GetListenPort` | `call` |
| `GetMediaRelay` | `call` |
| `GetPublicDHT` | `call` |
| `GetUnlisted` | `call` |
| `GuildPostQuantum` | `call` |
| `GetRendezvousSource` | human only: identity setup, export, recovery and wiping; the operator does these on the data directory |
| `GetRestoreRendezvous` | human only: identity setup, export, recovery and wiping; the operator does these on the data directory |
| `GifSearchEnabled` | `call` |
| `GifSearchMedia` | `call` |
| `GifSearchStatus` | `call` |
| `GovernanceLog` | `call` |
| `GuestLinkHistory` | `call` |
| `GuildDoor` | `call` |
| `GuildEmoji` | `call` |
| `GuildGifs` | `call` |
| `GuildInsights` | `call` |
| `GuildRetention` | `call` |
| `Guilds` | `list` |
| `GuildsLean` | `list` |
| `GuildStats` | `call` |
| `GuildStories` | `call` |
| `HasIdentity` | human only: identity setup, export, recovery and wiping; the operator does these on the data directory |
| `HiddenMessages` | `call` |
| `HideMessage` | `call` |
| `HoldLinkCode` | human only: linking and unlinking this account's devices; one bot is one device |
| `Identity` | `ready` (fingerprint, peerId, name) |
| `ImportArchive` | human only: identity setup, export, recovery and wiping; the operator does these on the data directory |
| `ImportChatExport` | human only: reads or writes local files outside the bot's files directory; `attach` and `fetch` handle files |
| `ImportMemes` | `call` |
| `ImportPicker` | human only: reads or writes local files outside the bot's files directory; `attach` and `fetch` handle files |
| `Inbox` | `call` |
| `InviteCode` | `invite` |
| `InviteLink` | `invite` |
| `InvitesConfirmCode` | human only: decides who the guild's history may show as whom; the owner makes that decision in person, never a bot on his account |
| `InvitesMintAll` | human only: decides who the guild's history may show as whom; the owner makes that decision in person, never a bot on his account |
| `InvitesMintFor` | human only: decides who the guild's history may show as whom; the owner makes that decision in person, never a bot on his account |
| `InvitesNewLink` | human only: decides who the guild's history may show as whom; the owner makes that decision in person, never a bot on his account |
| `InvitesWhyNot` | human only: decides who the guild's history may show as whom; the owner makes that decision in person, never a bot on his account |
| `InvitesRevoke` | human only: decides who the guild's history may show as whom; the owner makes that decision in person, never a bot on his account |
| `JoinEventRoom` | `call` |
| `JoinViaInvite` | `join` |
| `JoinVoice` | human only: calls and voice need a media stack the headless binary does not have |
| `LargeFileCeiling` | `call` |
| `LargeFileLimit` | `call` |
| `LargeFileLimits` | `call` |
| `LargeFileStatus` | `call` |
| `LargeTransfers` | `call` |
| `LeaveGuild` | `leave` |
| `LeaveVoice` | human only: calls and voice need a media stack the headless binary does not have |
| `LinkCard` | `call` |
| `LinkedDevices` | human only: linking and unlinking this account's devices; one bot is one device |
| `LinkOffer` | human only: linking and unlinking this account's devices; one bot is one device |
| `LinkStatus` | human only: linking and unlinking this account's devices; one bot is one device |
| `LinkWaiting` | human only: linking and unlinking this account's devices; one bot is one device |
| `LockedAccount` | human only: unlocking, the passphrase and App Lock; a bot unlocks with CONCORD_PASSPHRASE |
| `LogCallEvent` | human only: calls and voice need a media stack the headless binary does not have |
| `Login` | human only: unlocking, the passphrase and App Lock; a bot unlocks with CONCORD_PASSPHRASE |
| `Logout` | human only: unlocking, the passphrase and App Lock; a bot unlocks with CONCORD_PASSPHRASE |
| `MailboxRecords` | `call` |
| `MailboxRequirePQ` | `call` |
| `MarkBot` | `call` |
| `BotAccess` | `call` |
| `SetBotAccess` | human only: decides which channels bots read, or lets a bot in; that is a person's decision, and a bot on the owner's own account must not be talked into it by a message |
| `BotInviteCode` | human only: decides which channels bots read, or lets a bot in; that is a person's decision, and a bot on the owner's own account must not be talked into it by a message |
| `MarkInboxRead` | `call` |
| `MarkRead` | `read` |
| `MarkReadLatest` | `read` |
| `MarkStorySeen` | `call` |
| `MediaCounts` | `call` |
| `MediaPage` | `call` |
| `MediaSupport` | `call` |
| `MeetingExpiry` | `call` |
| `Members` | `members` |
| `MessageRequests` | `call` |
| `Messages` | `history`, `replies` |
| `MessagesBefore` | `history`, `replies` |
| `MessageVersions` | `call` |
| `MuteMember` | `mute` |
| `NetworkStats` | `call` |
| `NetworkStatus` | `call` |
| `NewDMInvite` | `call` |
| `NoteCall` | human only: calls and voice need a media stack the headless binary does not have |
| `NotesDM` | `call` |
| `Nudge` | `call` |
| `OpenEventGuests` | `call` |
| `PageKey` | human only: the app page's own storage and keys |
| `PageValues` | human only: the app page's own storage and keys |
| `PauseLargeFile` | `call` |
| `PeekVoice` | human only: calls and voice need a media stack the headless binary does not have |
| `PersonalInviteAccept` | human only: signs, with the account key, that this account is a person from the guild's Discord archive; a person gives that consent on the consent sheet |
| `PersonalInviteDecline` | `call` |
| `PersonalInviteDismiss` | `call` |
| `PersonalInvites` | `call` |
| `Panel` | `call` |
| `PanelAddItem` | `call` |
| `PanelConfigure` | `call`; the panel's owner only, a bot that owns one included |
| `PanelCreate` | `call`; needs what posting in the channel needs |
| `PanelItemVersions` | `call` |
| `PanelPush` | `call`; the caller's own registers on a panel whose config admits it, as for items (CHANNEL-PANELS.md §11) |
| `PanelRemoveItem` | `call`; the panel's owner, or Manage Messages |
| `PanelUpdateItem` | `call` |
| `PinMessage` | `pin`, `unpin`; for now refused on a panel anchor another account made (CHANNEL-PANELS.md §10) |
| `PostStory` | `call` |
| `PrepareAttachment` | `attach` (several files with `text` go as one message, the way the composer sends them) |
| `PropsTally` | `call` |
| `PurgeMessages` | `call`; leaves panel anchors |
| `ReachabilityStatus` | `call` |
| `ReadmitMember` | `call` |
| `ReadReceiptsEnabled` | `call` |
| `ReadState` | `call` |
| `RecheckBridgeRoom` | `call` |
| `Receipts` | `call` |
| `RecentMedia` | `call` |
| `RedeemLinkCode` | human only: linking and unlinking this account's devices; one bot is one device |
| `RegisterPush` | human only: issues a token or ticket for the local shell |
| `RelaySignal` | human only: calls and voice need a media stack the headless binary does not have |
| `ReleaseMailboxRecord` | `call` |
| `RemoveCustomEmoji` | `call` |
| `RemovedMembers` | `call` |
| `RemoveGuildGif` | `call` |
| `RemoveLargeFile` | `call` |
| `RemoveMember` | `kick` |
| `RemoveSeatDevice` | human only: linking and unlinking this account's devices; one bot is one device |
| `RemoveUserMemes` | `call` |
| `RenameCategory` | `call` |
| `RenameChannel` | `call` |
| `RenameDM` | `group` (its `text`) |
| `RenameGuild` | `call` |
| `ResetIdentity` | human only: identity setup, export, recovery and wiping; the operator does these on the data directory |
| `ResolveOwnerConflict` | `call` |
| `ResolveSync` | `call` |
| `RestartApp` | human only: checking for, replacing and restarting the binary; the operator updates a bot |
| `RestoreFromMnemonic` | human only: identity setup, export, recovery and wiping; the operator does these on the data directory |
| `RestoreOverExisting` | human only: identity setup, export, recovery and wiping; the operator does these on the data directory |
| `RevealDeleted` | `call` |
| `RevealMnemonic` | human only: identity setup, export, recovery and wiping; the operator does these on the data directory |
| `RevokeEventGuestLink` | `call` |
| `RevokeEventGuests` | `call` |
| `RevokeGuestLink` | `call` |
| `RichPresenceEnabled` | `call` |
| `Roles` | `call` |
| `RSVPEvent` | `call` |
| `SavedMessageIDs` | `call` |
| `SavedMessages` | `call` |
| `SaveLargeFile` | human only: reads or writes local files outside the bot's files directory; `attach` and `fetch` handle files |
| `SaveSearchedGif` | `call` |
| `ScanChatExport` | human only: reads or writes local files outside the bot's files directory; `attach` and `fetch` handle files |
| `ScheduledSends` | `call` |
| `ScheduleSend` | `call` |
| `SearchChronicle` | `call` |
| `SearchChronicleFrom` | `call` |
| `SearchGames` | `call` |
| `SearchGifs` | `call` |
| `SearchMessages` | `search` |
| `SendAlbum` | `attach` (several files with `text` go as one message, the way the composer sends them) |
| `SendAttachment` | `attach` |
| `SendCallNotice` | human only: calls and voice need a media stack the headless binary does not have |
| `SendFile` | `attach` |
| `SendFileAsIs` | `attach` |
| `SendFileWithoutText` | `attach` |
| `SendGuildGif` | `call` |
| `SendMessage` | `send`; refused when the text ends in a panel's marker, as is any call: a bot makes a panel with `PanelCreate` |
| `SendOriginalAttachment` | `call` |
| `SendSearchedGif` | `call` |
| `SendStagedFile` | `attach` |
| `SendTyping` | `typing` |
| `SendVideo` | `call` |
| `SendVoiceClip` | `call` |
| `Session` | human only: unlocking, the passphrase and App Lock; a bot unlocks with CONCORD_PASSPHRASE |
| `SessionState` | human only: unlocking, the passphrase and App Lock; a bot unlocks with CONCORD_PASSPHRASE |
| `SetAppLock` | human only: unlocking, the passphrase and App Lock; a bot unlocks with CONCORD_PASSPHRASE |
| `SetBookingConfig` | `call` |
| `SetBootstrap` | human only: network settings; the operator sets CONCORD_BOOTSTRAP and the config files |
| `SetBootstrapLive` | human only: network settings; the operator sets CONCORD_BOOTSTRAP and the config files |
| `SetBridgeAuto` | `call` |
| `SetBridgePolicy` | `call` |
| `SetBridgeState` | `call` |
| `SetCallLog` | human only: a setting of this device the operator chooses |
| `SetChannelAccess` | `call` |
| `SetChannelLinks` | `call` |
| `SetChannelMeta` | `call` |
| `SetChannelView` | `call` |
| `SetChatArchived` | `call` |
| `SetChatPinned` | `call` |
| `SetChatPinOrder` | `call` |
| `SetChatTimer` | `timer` |
| `SetChroniclePinned` | `call` |
| `SetClientVisible` | human only: the app page's own storage and keys |
| `SetDMIcon` | `icon` |
| `SetForeground` | human only: the app page's own storage and keys |
| `SetForumBanner` | `call` |
| `SetForumTags` | `call` |
| `SetGames` | `call` |
| `SetGameSearchEnabled` | human only: a setting of this device the operator chooses |
| `SetGifSearchEnabled` | human only: a setting of this device the operator chooses |
| `SetGuestLinkHistory` | `call` |
| `SetGuildArchived` | `call` |
| `SetGuildDoor` | `call` |
| `SetGuildProfile` | `call` |
| `SetHeir` | `call` |
| `SetLargeFileCeiling` | human only: a setting of this device the operator chooses |
| `SetListenPort` | human only: network settings; the operator sets CONCORD_BOOTSTRAP and the config files |
| `SetMailboxRequirePQ` | human only: network settings; the operator sets CONCORD_BOOTSTRAP and the config files |
| `SetMediaRelay` | human only: network settings; the operator sets CONCORD_BOOTSTRAP and the config files |
| `SetMemberNickname` | `call` |
| `SetMetered` | human only: network settings; the operator sets CONCORD_BOOTSTRAP and the config files |
| `OffGrid` | human only: network settings; the operator sets CONCORD_BOOTSTRAP and the config files |
| `SetLinkEnabled` | human only: network settings; the operator sets CONCORD_BOOTSTRAP and the config files |
| `ExportLink` | human only: network settings; the operator sets CONCORD_BOOTSTRAP and the config files |
| `ImportLinkPack` | human only: network settings; the operator sets CONCORD_BOOTSTRAP and the config files |
| `SetNickname` | `nick` |
| `SetPostLocked` | `call` |
| `SetPostPinned` | `call` |
| `SetPostSolved` | `call` |
| `SetPostTags` | `call` |
| `SetProfile` | `name`, `bio`, `status`, `avatar`, `presence` |
| `SetProvisionalName` | human only: identity setup, export, recovery and wiping; the operator does these on the data directory |
| `SetPublicDHT` | human only: network settings; the operator sets CONCORD_BOOTSTRAP and the config files |
| `SetReadReceiptsEnabled` | `call` |
| `SetUnlisted` | human only: network settings; the operator sets CONCORD_UNLISTED |
| `SetRendezvousInput` | human only: identity setup, export, recovery and wiping; the operator does these on the data directory |
| `SetRetention` | `call` |
| `SetRichPresence` | `call` |
| `SetSlowMode` | `call` |
| `SetTypingEnabled` | `call` |
| `SetVoicePeekState` | human only: calls and voice need a media stack the headless binary does not have |
| `SignalCall` | human only: calls and voice need a media stack the headless binary does not have |
| `StartDM` | `dm` |
| `StartDMAfterLeave` | human only: makes, revokes or answers this account's contact links, or asks someone to be a contact; who may reach a person is that person's decision |
| `StartMeeting` | `call` |
| `StopTyping` | `typing` |
| `StrandedData` | human only: identity setup, export, recovery and wiping; the operator does these on the data directory |
| `SweepUnstampedAttachments` | human only: erases data stored on this device; the operator's housekeeping |
| `TakeCall` | human only: calls and voice need a media stack the headless binary does not have |
| `TakeJoinCode` | human only: a join link the operating system opened on this device; a bot joins with the code itself |
| `TakeLinkCode` | human only: linking and unlinking this account's devices; one bot is one device |
| `ToggleReaction` | `react`; polls: `vote` |
| `TransferOwnership` | `call` |
| `TypingEnabled` | `call` |
| `UnbanMember` | `unban` |
| `UnblockUser` | `unblock` |
| `UnbookmarkMessage` | `call` |
| `UnhideMessage` | `call` |
| `UnlinkDevice` | human only: linking and unlinking this account's devices; one bot is one device |
| `UnmuteMember` | `unmute` |
| `UnpeekVoice` | human only: calls and voice need a media stack the headless binary does not have |
| `UnreadCounts` | `call` |
| `UnreadMessages` | `call` |
| `UpdateEvent` | `call` |
| `UpdateState` | human only: checking for, replacing and restarting the binary; the operator updates a bot |
| `UpsertRole` | `call` |
| `UsePastPicture` | human only: this device's past profile pictures, which stay with the person at it and are never sent anywhere |
| `UserMemeImage` | `call` |
| `UserMemes` | `call` |
| `VerifyFingerprint` | `verify` |
| `VoiceBeat` | human only: calls and voice need a media stack the headless binary does not have |
| `VoiceHeldElsewhere` | `call` |
| `VoiceRosters` | `call` |
| `VoiceSeats` | `call` |
| `WritePageValues` | human only: the app page's own storage and keys |
