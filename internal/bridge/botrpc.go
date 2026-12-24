package bridge

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"sort"

	appsvc "github.com/ZahakJ/concord/internal/app"
)

// The bot RPC surface. "concord --bot" can call any method the app's page
// calls, by name, through Dispatch: the same code path and the same
// permission checks as a person's client. A bot gets no power a person with
// the same roles lacks, because nothing here decides anything about a guild:
// the Service refuses what the account may not do, and every receiving
// device refuses it again at ingest.
//
// What this file adds is the line between the methods that act in guilds
// and chats, which a bot may call, and the ones that belong to the person at
// the device: the passphrase and App Lock, the identity and its recovery
// phrase, device linking, network settings, updates, tokens for the shell,
// and files outside the bot's own directory. Every method Dispatch knows is
// in exactly one of the two lists below. TestBotRPCClassification fails on a
// method in neither, so a new one cannot reach bots by being forgotten, and
// a safe one is opened by adding its name to botAllowed.

// Attach wraps a Service another front end started (the headless bot's) so
// it can answer Dispatch. Nothing is wired: no event sinks, no pickers. The
// caller keeps the Service and closes it; the Bridge is not to be closed.
func Attach(ctx context.Context, svc *appsvc.Service) *Bridge {
	return &Bridge{ctx: ctx, svc: svc}
}

// Why a method is closed to bots.
const (
	whyLock     = "unlocking, the passphrase and App Lock; a bot unlocks with CONCORD_PASSPHRASE"
	whyIdentity = "identity setup, export, recovery and wiping; the operator does these on the data directory"
	whyPage     = "the app page's own storage and keys"
	whyPanels   = "a bot makes a panel with PanelCreate, so that text it relays never makes one"
	whyLink     = "linking and unlinking this account's devices; one bot is one device"
	whyJoinLink = "a join link the operating system opened on this device; a bot joins with the code itself"
	whyNet      = "network settings; the operator sets CONCORD_BOOTSTRAP and the config files"
	whyUpdate   = "checking for, replacing and restarting the binary; the operator updates a bot"
	whyToken    = "issues a token or ticket for the local shell"
	whyFiles    = "reads or writes local files outside the bot's files directory; the bot's attach and fetch handle files"
	whyCall     = "calls and voice need a media stack the headless binary does not have"
	whyHouse    = "erases data stored on this device; the operator's housekeeping"
	whySetting  = "a setting of this device the operator chooses"
	whyDiscord  = "a Discord bot token, and the bridge process this computer runs; the owner pastes the token in the wizard"
	whyAgent    = "pairs, steers or revokes this account's AI agents; only the person decides what an agent of theirs may do"
	whyConsent  = "signs, with the account key, that this account is a person from the guild's Discord archive; a person gives that consent on the consent sheet"
	whyPictures = "this device's past profile pictures, which stay with the person at it and are never sent anywhere"
	whyBots     = "decides which channels bots read, or lets a bot in; that is a person's decision, and a bot on the owner's own account must not be talked into it by a message"
	whyCustody  = "decides who the guild's history may show as whom; the owner makes that decision in person, never a bot on his account"
	whyContact  = "makes, revokes or answers this account's contact links, or asks someone to be a contact; who may reach a person is that person's decision"
	whyEnd      = "ends the guild's Discord mirror for good and has its bridge erase the bot token; the owner decides that in person"
	whySocial   = "the person's own page, contacts and feed; what is posted there and who is connected is that person's decision"
)

// humanOnly are the methods a bot may not call, with the reason.
var humanOnly = map[string]string{
	"SetBotAccess":         whyBots,
	"StartDMAfterLeave":    whyContact,
	"BotInviteCode":        whyBots,
	"DiscordHostStatus":    whyDiscord,
	"DiscordHostBegin":     whyDiscord,
	"DiscordHostCheck":     whyDiscord,
	"DiscordHostServers":   whyDiscord,
	"DiscordHostRooms":     whyDiscord,
	"DiscordHostKeep":      whyDiscord,
	"DiscordHostConnect":   whyDiscord,
	"DiscordConnectLine":   whyDiscord,
	"DiscordConnectRemote": whyDiscord,
	"EndBridgeMirror":      whyEnd,
	"AgentInvite":          whyAgent,
	"AgentPending":         whyAgent,
	"ApproveAgent":         whyAgent,
	"CancelAgentInvite":    whyAgent,
	"Agents":               whyAgent,
	"AgentJoin":            whyAgent,
	"SetAgentChannel":      whyAgent,
	"RevokeAgent":          whyAgent,
	"EmptyTrash":           whyHouse,
	"PersonalInviteAccept": whyConsent,
	"InvitesMintFor":       whyCustody,
	"InvitesMintAll":       whyCustody,
	"InvitesWhyNot":        whyCustody,
	"InvitesNewLink":       whyCustody,
	"InvitesConfirmCode":   whyCustody,
	"InvitesRevoke":        whyCustody,
	// A confirmed claim draws the member's live name and picture on every
	// archived row: the claim, its confirmation and the profile write are
	// the person's consent, never a bot's.
	"ChronicleLinkClaim":     whyConsent,
	"ChronicleLinkConfirm":   whyConsent,
	"ChronicleLinkReconsent": whyConsent,
	// The register and the owner's links in People: who may ask for which
	// name, and who is linked to it (MIGRATION-DISCORD 2.18).
	"ChronicleCustodyHold":      whyCustody,
	"ChronicleCustodyRelease":   whyCustody,
	"ChronicleCustodyMode":      whyCustody,
	"ChronicleLinkPick":         whyCustody,
	"ChronicleLinkCheckedBatch": whyCustody,
	"ChronicleLinkSettle":       whyCustody,
	"ChronicleExportAdopt":      whyCustody,
	"ChronicleLinkDecline":      whyCustody,
	"ChronicleLinkRemove":       whyCustody,
	// Blind offers: giving a name, and the member's answer to one.
	"ChronicleOfferGive":        whyCustody,
	"ChronicleOfferInvite":      whyCustody,
	"ChronicleOfferTakeBack":    whyCustody,
	"ChronicleOfferMove":        whyCustody,
	"ChronicleOfferRestore":     whyCustody,
	"ChronicleOfferAccept":      whyConsent,
	"ChronicleOfferDecline":     whyConsent,
	"SweepUnstampedAttachments": whyHouse,
	"SetGifSearchEnabled":       whySetting,
	"SetGameSearchEnabled":      whySetting,
	"SetLargeFileCeiling":       whySetting,
	"AppLock":                   whyLock,
	"SetAppLock":                whyLock,
	"Session":                   whyLock,
	"SessionState":              whyLock,
	"LockedAccount":             whyLock,
	"Login":                     whyLock,
	"Logout":                    whyLock,
	"ChangePassphrase":          whyLock,
	"HasIdentity":               whyIdentity,
	"StrandedData":              whyIdentity,
	"ResetIdentity":             whyIdentity,
	"BeginStartOver":            whyIdentity,
	"BeginWipe":                 whyIdentity,
	"ConfirmWipe":               whyIdentity,
	"RevealMnemonic":            whyIdentity,
	"CheckRecoveryPhrase":       whyIdentity,
	"RestoreFromMnemonic":       whyIdentity,
	"RestoreOverExisting":       whyIdentity,
	"SetProvisionalName":        whyIdentity,
	"GetRendezvousSource":       whyIdentity,
	"GetRestoreRendezvous":      whyIdentity,
	"SetRendezvousInput":        whyIdentity,
	"ExportArchive":             whyIdentity,
	"ImportArchive":             whyIdentity,
	"SocialStatus":              whySocial,
	"SocialCard":                whySocial,
	"SocialSetCard":             whySocial,
	"SocialPosts":               whySocial,
	"SocialPost":                whySocial,
	"SocialEdit":                whySocial,
	"SocialErase":               whySocial,
	"SocialStores":              whySocial,
	"SocialAddStore":            whySocial,
	"SocialTokenGo":             whySocial,
	"SocialTokenCancel":         whySocial,
	"SocialCodeMake":            whySocial,
	"SocialCodeRedeem":          whySocial,
	"SocialContacts":            whySocial,
	"SocialFeed":                whySocial,
	"SocialFeedRefresh":         whySocial,
	"SocialPicture":             whySocial,
	"SocialWarnings":            whySocial,
	"SocialScreenClose":         whySocial,
	"SocialShutOut":             whySocial,
	"SocialLetBack":             whySocial,
	"SocialKeepAsItIs":          whySocial,
	"SocialShut":                whySocial,
	"PageValues":                whyPage,
	"WritePageValues":           whyPage,
	"ClaimSends":                whyPage,
	"PageKey":                   whyPage,
	"SetForeground":             whyPage,
	"SetClientVisible":          whyPage,
	"HoldLinkCode":              whyLink,
	"TakeLinkCode":              whyLink,
	"TakeJoinCode":              whyJoinLink,
	"TakeContactCode":           whyJoinLink,
	"ContactLinks":              whyContact,
	"MintContactLink":           whyContact,
	"RevokeContactLink":         whyContact,
	"RenameContactLink":         whyContact,
	"ContactRequests":           whyContact,
	"AcceptContactRequest":      whyContact,
	"DeclineContactRequest":     whyContact,
	"PreviewContactLink":        whyContact,
	"SendContactRequest":        whyContact,
	"ContactAliases":            whyContact,
	"SetContactAlias":           whyContact,
	"LinkOffer":                 whyLink,
	"CancelLinkOffer":           whyLink,
	"LinkStatus":                whyLink,
	"ConfirmLink":               whyLink,
	"LinkWaiting":               whyLink,
	"RedeemLinkCode":            whyLink,
	"UnlinkDevice":              whyLink,
	"RemoveSeatDevice":          whyLink,
	"DismissSeatNotices":        whyLink,
	"LinkedDevices":             whyLink,
	"SetBootstrap":              whyNet,
	"SetBootstrapLive":          whyNet,
	"SetPublicDHT":              whyNet,
	"SetUnlisted":               whyNet,
	"SetMediaRelay":             whyNet,
	"SetListenPort":             whyNet,
	"SetMailboxRequirePQ":       whyNet,
	"SetMetered":                whyNet,
	"OffGrid":                   whyNet,
	"SetLinkEnabled":            whyNet,
	"ExportLink":                whyNet,
	"ImportLinkPack":            whyNet,
	"UpdateState":               whyUpdate,
	"ApplyUpdate":               whyUpdate,
	"CancelUpdate":              whyUpdate,
	"ApplyPeerUpdate":           whyUpdate,
	"RestartApp":                whyUpdate,
	"CheckForUpdate":            whyUpdate,
	"CheckPeerUpdate":           whyUpdate,
	"CanSelfUpdate":             whyUpdate,
	"UpdateChannel":             whyUpdate,
	"SetUpdateChannel":          whyUpdate,
	"CheckBackToStable":         whyUpdate,
	"BackToStable":              whyUpdate,
	"RegisterPush":              whyToken,
	"FileReadTicket":            whyToken,
	"CallRelayFor":              whyToken,
	"LogCallEvent":              whyCall,
	"GetCallLog":                whySetting,
	"SetCallLog":                whySetting,
	"ClearCallLog":              whyHouse,
	"CallIceServers":            whyToken,
	"BeginFileIngest":           whyFiles,
	"BeginSharedFileIngest":     whyFiles,
	"ResumeLargeFile":           whyFiles,
	"SharedIngestRoom":          whyFiles,
	"SendStagedFile":            whyFiles,
	"DiscardStagedFile":         whyFiles,
	"SaveLargeFile":             whyFiles,
	"CanSaveLargeFile":          whyFiles,
	"ImportPicker":              whyFiles,
	"ChooseImportPath":          whyFiles,
	"BrowseDir":                 whyFiles,
	"ChooseFolder":              whyFiles,
	"CanChooseFolder":           whyFiles,
	"ScanChatExport":            whyFiles,
	"EstimateChatImport":        whyFiles,
	"ImportChatExport":          whyFiles,
	"ChronicleLocateExport":     whyFiles,
	"ChronicleLocatedExport":    whyFiles,
	"JoinVoice":                 whyCall,
	"VoiceBeat":                 whyCall,
	"TakeCall":                  whyCall,
	"LeaveVoice":                whyCall,
	"SignalCall":                whyCall,
	"PeekVoice":                 whyCall,
	"UnpeekVoice":               whyCall,
	"SetVoicePeekState":         whyCall,
	"RelaySignal":               whyCall,
	"SendCallNotice":            whyCall,
	"NoteCall":                  whyCall,
	"PastPictures":              whyPictures,
	"UsePastPicture":            whyPictures,
	"ForgetPastPicture":         whyPictures,
}

// botAllowed are the methods a bot may call.
var botAllowed = map[string]bool{}

func init() {
	for _, m := range []string{
		"AcceptMessageRequest", "AddCustomEmoji", "AddGuildGif", "AddMember",
		"AppVersion", "AssignRole", "AttachChronicle", "BanMember", "Bans",
		"BlockedUsers", "BlockUser", "BookingSettings", "BookmarkMessage", "BootID",
		"AdoptBridgeRoom", "ArchiveCursors", "BridgePolicy", "BridgeStatus", "MoveRecord", "CancelBooking", "CancelPendingMember",
		"CancelScheduledSend", "ChannelAccess", "ChannelMembers", "ChatPrefs",
		"CheckFile", "ChronicleAuthors", "ChronicleAuthorStats", "ChronicleImportStatus", "ChronicleInfo",
		"ChronicleLinkAttachPictures",
		"ChronicleLinkLookPreview",
		"ChronicleLinkMine", "ChronicleLinkQueue",
		"ChronicleLinks", "ChronicleClosedNames", "ChroniclePeople", "ChroniclePortraits", "ChronicleNameHistory", "ChronicleRegisterCheck",
		"ChronicleMyOffers", "ChronicleOwnerOffers",
		"MirrorAuthors", "MirrorAuthorsApply", "MirrorRehome", "NameClash", "ProfileNameClash",
		"ChronicleLinkWithdraw", "ChronicleMessages",
		"ChronicleMessagesAfter", "ChroniclePins", "ClaimOwnership", "ClearHeir",
		"ConfirmHeld", "ConnectionMetered", "ContactDevices", "Contacts",
		"CreateCategory", "CreateChannel", "CreateEvent", "CreateGroupDM",
		"CreateGuestLink", "CreateGuild", "CreateThread", "DeclineMessageRequest",
		"DeleteCategory", "DeleteChannel", "DeleteEvent", "DeleteMessage",
		"DeleteRole", "DeleteStory", "DiscardHeld", "DiscardMailboxRecord",
		"DownloadLargeFile", "EditAttachment", "EditMessage",
		"EnsureMedia", "EventICS", "Events", "EventsICS", "ExpireMessage",
		"ExportMarkdown", "FetchAttachment", "FetchFile", "FileGoesAsIs",
		"ForumBoard", "GameSearchEnabled", "GetBootstrap", "GetListenPort",
		"GetMediaRelay", "GetPublicDHT", "GetUnlisted", "GuildPostQuantum", "GifSearchEnabled", "GifSearchMedia",
		"GifSearchStatus", "GovernanceLog", "GuestLinkHistory", "GuildGifs",
		"GuildEmoji", "GuildInsights", "GuildRetention", "Guilds", "GuildsLean", "GuildStats", "GuildStories",
		"HiddenMessages", "HideMessage", "Identity", "ImportMemes", "Inbox",
		"InviteCode", "InviteLink", "JoinEventRoom", "JoinViaInvite", "LargeFileCeiling",
		"LargeFileLimit", "LargeFileLimits", "LargeFileStatus", "LargeTransfers", "LeaveGuild", "LinkCard",
		"MailboxRecords", "MailboxRequirePQ", "MarkBot", "BotAccess", "MarkInboxRead",
		"MarkRead", "MarkReadLatest", "MarkStorySeen", "MediaCounts", "MediaPage",
		"MediaSupport", "MeetingExpiry", "Members", "MessageRequests", "Messages",
		"MessagesBefore", "MessageVersions", "MuteMember", "NetworkStats",
		"NetworkStatus", "NewDMInvite", "NotesDM", "Nudge", "OpenEventGuests",
		"PauseLargeFile", "PersonalInviteDecline", "PersonalInviteDismiss",
		"PersonalInvites", "Panel", "PanelAddItem", "PanelConfigure", "PanelCreate", "PanelItemVersions", "PanelPush", "PanelRemoveItem", "PanelUpdateItem", "ChannelPanels", "PinMessage", "PostStory", "PropsTally", "PurgeMessages",
		"ReachabilityStatus", "ReadmitMember", "ReadReceiptsEnabled", "ReadState", "RecheckBridgeRoom",
		"Receipts", "RecentMedia", "ReleaseMailboxRecord", "RemoveCustomEmoji",
		"RemovedMembers", "RemoveGuildGif", "RemoveLargeFile", "RemoveMember",
		"RemoveUserMemes", "RenameCategory", "RenameChannel", "RenameDM",
		"RenameGuild", "ResolveOwnerConflict", "ResolveSync", "RevealDeleted",
		"RevokeEventGuestLink", "RevokeEventGuests", "RevokeGuestLink",
		"RichPresenceEnabled", "Roles", "RSVPEvent", "SavedMessageIDs",
		"SavedMessages", "SaveSearchedGif", "ScheduledSends", "ScheduleSend",
		"SearchChronicle", "SearchChronicleFrom", "SearchGames", "SearchGifs",
		"SearchMessages", "PrepareAttachment", "DiscardPreparedAttachment", "SendAlbum", "SendAttachment", "SendFile", "SendFileAsIs",
		"SendFileWithoutText", "SendGuildGif", "SendMessage",
		"SendOriginalAttachment", "SendSearchedGif", "SendTyping", "SendVideo",
		"SendVoiceClip", "SetBookingConfig", "SetBridgeAuto", "SetBridgePolicy", "SetBridgeState", "SetChannelAccess",
		"SetChannelLinks", "SetChannelMeta", "SetChannelView", "DashboardPanels", "SetChatArchived", "SetChatPinned",
		"SetChatPinOrder", "SetChatTimer", "SetChroniclePinned", "SetDMIcon",
		"SetForumBanner", "SetForumTags", "SetGames",
		"SetGuestLinkHistory", "SetGuildArchived", "SetGuildDoor", "SetGuildProfile", "SetHeir",
		"SetMemberNickname", "SetNickname", "SetPostLocked",
		"SetPostPinned", "SetPostSolved", "SetPostTags", "SetProfile",
		"SetReadReceiptsEnabled", "SetRetention", "SetRichPresence", "SetSlowMode",
		"SetTypingEnabled", "StartDM", "StartMeeting", "StopTyping",
		"ToggleReaction", "TransferOwnership",
		"TypingEnabled", "UnbanMember", "UnblockUser", "UnbookmarkMessage",
		"UnhideMessage", "UnmuteMember", "UnreadCounts", "UnreadMessages",
		"UpdateEvent", "UpsertRole", "GuildDoor", "DoorTakeAdmitFromRoles", "DoorOriginalGone", "UserMemeImage", "UserMemes",
		"VerifyFingerprint", "VoiceHeldElsewhere", "VoiceRosters", "VoiceSeats",
	} {
		botAllowed[m] = true
	}
}

// BotRPC reports whether a bot may call method and, when it may not, why.
func BotRPC(method string) (ok bool, why string) {
	if botAllowed[method] {
		return true, ""
	}
	if w, known := humanOnly[method]; known {
		return false, w
	}
	return false, "no such method"
}

// RPCArg is one positional argument of a method: its name in the Go source
// and its JSON type.
type RPCArg struct {
	Name string `json:"name"`
	Type string `json:"type"`
}

// RPCInfo describes one method a bot may call.
type RPCInfo struct {
	Name string   `json:"name"`
	Args []RPCArg `json:"args"`
}

// BotRPCs lists the methods a bot may call, by name, with their arguments.
func BotRPCs() []RPCInfo {
	out := make([]RPCInfo, 0, len(botAllowed))
	for m := range botAllowed {
		args := botRPCArgs[m]
		if args == nil {
			args = []RPCArg{}
		}
		out = append(out, RPCInfo{Name: m, Args: args})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// DispatchBot calls method for a bot. args is a JSON array of positional
// arguments, an object naming them (as BotRPCs does), or empty for none.
// Every argument must be given, with the JSON type BotRPCs shows. A method
// closed to bots, or arguments that do not match, are refused before anything
// runs; the rest go through Dispatch exactly as the page's calls do.
func (b *Bridge) DispatchBot(method string, args json.RawMessage) (any, error) {
	if ok, why := BotRPC(method); !ok {
		return nil, fmt.Errorf("%s is not open to bots: %s", method, why)
	}
	pos, err := botArgs(method, args)
	if err != nil {
		return nil, err
	}
	if err := b.botAnchorRefusal(method, pos); err != nil {
		return nil, err
	}
	// A bot's download is not the person's tap: it stays within the space
	// kept for large files (app.roomOnDisk).
	if method == "DownloadLargeFile" {
		return nil, b.botDownloadLargeFile(argStr(pos, 0), argStr(pos, 1))
	}
	return b.Dispatch(method, pos)
}

// botArgs reads a bot's arguments as Dispatch's positional list.
func botArgs(method string, raw json.RawMessage) ([]json.RawMessage, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return nil, checkBotArgs(method, nil)
	}
	switch raw[0] {
	case '[':
		var pos []json.RawMessage
		if err := json.Unmarshal(raw, &pos); err != nil {
			return nil, fmt.Errorf("%s: bad arguments: %w", method, err)
		}
		return pos, checkBotArgs(method, pos)
	case '{':
		var named map[string]json.RawMessage
		if err := json.Unmarshal(raw, &named); err != nil {
			return nil, fmt.Errorf("%s: bad arguments: %w", method, err)
		}
		spec := botRPCArgs[method]
		pos := make([]json.RawMessage, len(spec))
		for i, a := range spec {
			if v, ok := named[a.Name]; ok {
				pos[i] = v
				delete(named, a.Name)
			}
		}
		for n := range named {
			return nil, fmt.Errorf("%s: no argument %q (see rpcs)", method, n)
		}
		return pos, checkBotArgs(method, pos)
	}
	return nil, fmt.Errorf("%s: arguments are a JSON array or object", method)
}

// checkBotArgs refuses arguments that do not match what "rpcs" shows: every
// argument present, none extra, each of its JSON type. Dispatch reads a
// missing or mistyped argument as its zero value, and an empty id can mean
// "all" to a method (review 23); a bot's call must say what it means.
func checkBotArgs(method string, pos []json.RawMessage) error {
	spec := botRPCArgs[method]
	if len(pos) > len(spec) {
		return fmt.Errorf("%s takes %d arguments, not %d (see rpcs)", method, len(spec), len(pos))
	}
	for i, a := range spec {
		if i >= len(pos) || pos[i] == nil {
			return fmt.Errorf("%s: missing argument %q (%s)", method, a.Name, a.Type)
		}
		if !jsonKind(pos[i], a.Type) {
			return fmt.Errorf("%s: argument %q must be %s", method, a.Name, a.Type)
		}
	}
	return nil
}

// jsonKind reports whether raw is a JSON value of the type rpcs names.
func jsonKind(raw json.RawMessage, typ string) bool {
	var v any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil {
		return false
	}
	switch typ {
	case "json":
		return v != nil
	case "string":
		_, ok := v.(string)
		return ok
	case "bool":
		_, ok := v.(bool)
		return ok
	case "int", "int64":
		n, ok := v.(json.Number)
		if !ok {
			return false
		}
		_, err := n.Int64()
		return err == nil
	case "object":
		_, ok := v.(map[string]any)
		return ok
	case "{string: string}":
		m, ok := v.(map[string]any)
		if !ok {
			return false
		}
		for _, e := range m {
			if _, ok := e.(string); !ok {
				return false
			}
		}
		return true
	case "[]string", "[]object":
		l, ok := v.([]any)
		if !ok {
			return false
		}
		for _, e := range l {
			if typ == "[]string" {
				if _, ok := e.(string); !ok {
					return false
				}
			} else if _, ok := e.(map[string]any); !ok {
				return false
			}
		}
		return true
	case "[]int":
		l, ok := v.([]any)
		if !ok {
			return false
		}
		for _, e := range l {
			n, ok := e.(json.Number)
			if !ok {
				return false
			}
			if _, err := n.Int64(); err != nil {
				return false
			}
		}
		return true
	}
	return false
}
