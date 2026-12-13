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
	whyLink     = "linking and unlinking this account's devices; one bot is one device"
	whyNet      = "network settings; the operator sets CONCORD_BOOTSTRAP and the config files"
	whyUpdate   = "checking for, replacing and restarting the binary; the operator updates a bot"
	whyToken    = "issues a token or ticket for the local shell"
	whyFiles    = "reads or writes local files outside the bot's files directory; the bot's attach and fetch handle files"
	whyCall     = "calls and voice need a media stack the headless binary does not have"
)

// humanOnly are the methods a bot may not call, with the reason.
var humanOnly = map[string]string{
	"AppLock":                whyLock,
	"SetAppLock":             whyLock,
	"Session":                whyLock,
	"SessionState":           whyLock,
	"LockedAccount":          whyLock,
	"Login":                  whyLock,
	"Logout":                 whyLock,
	"ChangePassphrase":       whyLock,
	"HasIdentity":            whyIdentity,
	"StrandedData":           whyIdentity,
	"ResetIdentity":          whyIdentity,
	"BeginStartOver":         whyIdentity,
	"BeginWipe":              whyIdentity,
	"ConfirmWipe":            whyIdentity,
	"RevealMnemonic":         whyIdentity,
	"CheckRecoveryPhrase":    whyIdentity,
	"RestoreFromMnemonic":    whyIdentity,
	"RestoreOverExisting":    whyIdentity,
	"SetProvisionalName":     whyIdentity,
	"GetRendezvousSource":    whyIdentity,
	"GetRestoreRendezvous":   whyIdentity,
	"SetRendezvousInput":     whyIdentity,
	"ExportArchive":          whyIdentity,
	"ImportArchive":          whyIdentity,
	"PageValues":             whyPage,
	"WritePageValues":        whyPage,
	"ClaimSends":             whyPage,
	"PageKey":                whyPage,
	"SetForeground":          whyPage,
	"SetClientVisible":       whyPage,
	"HoldLinkCode":           whyLink,
	"TakeLinkCode":           whyLink,
	"LinkOffer":              whyLink,
	"CancelLinkOffer":        whyLink,
	"LinkStatus":             whyLink,
	"ConfirmLink":            whyLink,
	"LinkWaiting":            whyLink,
	"RedeemLinkCode":         whyLink,
	"UnlinkDevice":           whyLink,
	"RemoveSeatDevice":       whyLink,
	"DismissSeatNotices":     whyLink,
	"LinkedDevices":          whyLink,
	"SetBootstrap":           whyNet,
	"SetBootstrapLive":       whyNet,
	"SetPublicDHT":           whyNet,
	"SetMediaRelay":          whyNet,
	"SetListenPort":          whyNet,
	"SetMailboxRequirePQ":    whyNet,
	"SetMetered":             whyNet,
	"UpdateState":            whyUpdate,
	"ApplyUpdate":            whyUpdate,
	"ApplyPeerUpdate":        whyUpdate,
	"RestartApp":             whyUpdate,
	"CheckForUpdate":         whyUpdate,
	"CheckPeerUpdate":        whyUpdate,
	"CanSelfUpdate":          whyUpdate,
	"RegisterPush":           whyToken,
	"FileReadTicket":         whyToken,
	"CallRelayFor":           whyToken,
	"CallIceServers":         whyToken,
	"BeginFileIngest":        whyFiles,
	"SendStagedFile":         whyFiles,
	"DiscardStagedFile":      whyFiles,
	"SaveLargeFile":          whyFiles,
	"CanSaveLargeFile":       whyFiles,
	"ImportPicker":           whyFiles,
	"ChooseImportPath":       whyFiles,
	"BrowseDir":              whyFiles,
	"ChooseFolder":           whyFiles,
	"CanChooseFolder":        whyFiles,
	"ScanChatExport":         whyFiles,
	"EstimateChatImport":     whyFiles,
	"ImportChatExport":       whyFiles,
	"ChronicleLocateExport":  whyFiles,
	"ChronicleLocatedExport": whyFiles,
	"JoinVoice":              whyCall,
	"VoiceBeat":              whyCall,
	"TakeCall":               whyCall,
	"LeaveVoice":             whyCall,
	"SignalCall":             whyCall,
	"PeekVoice":              whyCall,
	"UnpeekVoice":            whyCall,
	"SetVoicePeekState":      whyCall,
	"RelaySignal":            whyCall,
	"SendCallNotice":         whyCall,
	"NoteCall":               whyCall,
}

// botAllowed are the methods a bot may call.
var botAllowed = map[string]bool{}

func init() {
	for _, m := range []string{
		"AcceptMessageRequest", "AddCustomEmoji", "AddGuildGif", "AddMember",
		"AppVersion", "AssignRole", "AttachChronicle", "BanMember", "Bans",
		"BlockedUsers", "BlockUser", "BookingSettings", "BookmarkMessage", "BootID",
		"BridgePolicy", "CancelBooking", "CancelPendingMember",
		"CancelScheduledSend", "ChannelAccess", "ChannelMembers", "ChatPrefs",
		"CheckFile", "ChronicleAuthors", "ChronicleImportStatus", "ChronicleInfo",
		"ChronicleLinkAttachPictures", "ChronicleLinkClaim", "ChronicleLinkConfirm",
		"ChronicleLinkDecline", "ChronicleLinkLookPolicy",
		"ChronicleLinkLookPreview", "ChronicleLinkLookUndoable",
		"ChronicleLinkMine", "ChronicleLinkQueue", "ChronicleLinkRemove",
		"ChronicleLinks", "ChronicleLinkSetLook", "ChronicleLinkUndoLook",
		"ChronicleLinkUseLook", "ChronicleLinkWithdraw", "ChronicleMessages",
		"ChronicleMessagesAfter", "ChroniclePins", "ClaimOwnership", "ClearHeir",
		"ConfirmHeld", "ConnectionMetered", "ContactDevices", "Contacts",
		"CreateCategory", "CreateChannel", "CreateEvent", "CreateGroupDM",
		"CreateGuestLink", "CreateGuild", "CreateThread", "DeclineMessageRequest",
		"DeleteCategory", "DeleteChannel", "DeleteEvent", "DeleteMessage",
		"DeleteRole", "DeleteStory", "DiscardHeld", "DiscardMailboxRecord",
		"DownloadLargeFile", "EditAttachment", "EditMessage", "EmptyTrash",
		"EnsureMedia", "EventICS", "Events", "EventsICS", "ExpireMessage",
		"ExportMarkdown", "FetchAttachment", "FetchFile", "FileGoesAsIs",
		"ForumBoard", "GameSearchEnabled", "GetBootstrap", "GetListenPort",
		"GetMediaRelay", "GetPublicDHT", "GifSearchEnabled", "GifSearchMedia",
		"GifSearchStatus", "GovernanceLog", "GuestLinkHistory", "GuildGifs",
		"GuildInsights", "GuildRetention", "Guilds", "GuildStats", "GuildStories",
		"HiddenMessages", "HideMessage", "Identity", "ImportMemes", "Inbox",
		"InviteCode", "JoinEventRoom", "JoinViaInvite", "LargeFileCeiling",
		"LargeFileStatus", "LargeTransfers", "LeaveGuild", "LinkCard",
		"MailboxRecords", "MailboxRequirePQ", "MarkBot", "MarkInboxRead",
		"MarkRead", "MarkReadLatest", "MarkStorySeen", "MediaCounts", "MediaPage",
		"MediaSupport", "MeetingExpiry", "Members", "MessageRequests", "Messages",
		"MessagesBefore", "MessageVersions", "MuteMember", "NetworkStats",
		"NetworkStatus", "NewDMInvite", "NotesDM", "Nudge", "OpenEventGuests",
		"PauseLargeFile", "PinMessage", "PostStory", "PropsTally", "PurgeMessages",
		"ReachabilityStatus", "ReadmitMember", "ReadReceiptsEnabled", "ReadState",
		"Receipts", "RecentMedia", "ReleaseMailboxRecord", "RemoveCustomEmoji",
		"RemovedMembers", "RemoveGuildGif", "RemoveLargeFile", "RemoveMember",
		"RemoveUserMemes", "RenameCategory", "RenameChannel", "RenameDM",
		"RenameGuild", "ResolveOwnerConflict", "ResolveSync", "RevealDeleted",
		"RevokeEventGuestLink", "RevokeEventGuests", "RevokeGuestLink",
		"RichPresenceEnabled", "Roles", "RSVPEvent", "SavedMessageIDs",
		"SavedMessages", "SaveSearchedGif", "ScheduledSends", "ScheduleSend",
		"SearchChronicle", "SearchChronicleFrom", "SearchGames", "SearchGifs",
		"SearchMessages", "SendAttachment", "SendFile", "SendFileAsIs",
		"SendFileWithoutText", "SendGuildGif", "SendMessage",
		"SendOriginalAttachment", "SendSearchedGif", "SendTyping", "SendVideo",
		"SendVoiceClip", "SetBookingConfig", "SetBridgePolicy", "SetChannelAccess",
		"SetChannelLinks", "SetChannelMeta", "SetChatArchived", "SetChatPinned",
		"SetChatPinOrder", "SetChatTimer", "SetChroniclePinned", "SetDMIcon",
		"SetForumBanner", "SetForumTags", "SetGames", "SetGameSearchEnabled",
		"SetGifSearchEnabled", "SetGuestLinkHistory", "SetGuildProfile", "SetHeir",
		"SetLargeFileCeiling", "SetMemberNickname", "SetNickname", "SetPostLocked",
		"SetPostPinned", "SetPostSolved", "SetPostTags", "SetProfile",
		"SetReadReceiptsEnabled", "SetRetention", "SetRichPresence", "SetSlowMode",
		"SetTypingEnabled", "StartDM", "StartMeeting", "StopTyping",
		"SweepUnstampedAttachments", "ToggleReaction", "TransferOwnership",
		"TypingEnabled", "UnbanMember", "UnblockUser", "UnbookmarkMessage",
		"UnhideMessage", "UnmuteMember", "UnreadCounts", "UnreadMessages",
		"UpdateEvent", "UpsertRole", "UserMemeImage", "UserMemes",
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
// arguments, an object naming them (as BotRPCs does), or empty for none. A
// method closed to bots is refused before anything runs; the rest go through
// Dispatch exactly as the page's calls do.
func (b *Bridge) DispatchBot(method string, args json.RawMessage) (any, error) {
	if ok, why := BotRPC(method); !ok {
		return nil, fmt.Errorf("%s is not open to bots: %s", method, why)
	}
	pos, err := botArgs(method, args)
	if err != nil {
		return nil, err
	}
	return b.Dispatch(method, pos)
}

// botArgs reads a bot's arguments as Dispatch's positional list.
func botArgs(method string, raw json.RawMessage) ([]json.RawMessage, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return nil, nil
	}
	switch raw[0] {
	case '[':
		var pos []json.RawMessage
		if err := json.Unmarshal(raw, &pos); err != nil {
			return nil, fmt.Errorf("%s: bad arguments: %w", method, err)
		}
		return pos, nil
	case '{':
		var named map[string]json.RawMessage
		if err := json.Unmarshal(raw, &named); err != nil {
			return nil, fmt.Errorf("%s: bad arguments: %w", method, err)
		}
		spec := botRPCArgs[method]
		pos := make([]json.RawMessage, len(spec))
		last := -1
		for i, a := range spec {
			if v, ok := named[a.Name]; ok {
				pos[i] = v
				last = i
				delete(named, a.Name)
			}
		}
		for n := range named {
			return nil, fmt.Errorf("%s: no argument %q (see rpcs)", method, n)
		}
		// Trailing arguments left out stay absent, as a shorter positional
		// call leaves them; one left out in the middle is sent as null.
		pos = pos[:last+1]
		for i := range pos {
			if pos[i] == nil {
				pos[i] = json.RawMessage("null")
			}
		}
		return pos, nil
	}
	return nil, fmt.Errorf("%s: arguments are a JSON array or object", method)
}
