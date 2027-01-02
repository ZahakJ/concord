package app

import (
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"mime"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ZahakJ/concord/internal/chronimport"
	"github.com/ZahakJ/concord/internal/domain"
	"github.com/ZahakJ/concord/internal/imgmeta"
)

// Importing somebody else's community into a guild.
//
// internal/chronimport is the pure half: it reads the export format, counts what
// is in it, and projects what a policy would cost, and it touches nothing but
// the files it was pointed at. THIS file is the half that has consequences —
// creating channels, sealing blobs, signing a manifest and putting an archive in
// front of every member — and its shape follows from three facts about that.
//
// IT TAKES MINUTES. A real import is gigabytes read, thousands of files sealed
// and a manifest signed at the end. That cannot be an RPC somebody waits on, so
// ImportChatExport starts a job and returns an id, progress arrives on the event
// stream, and ChronicleImportStatus answers "how far". One at a time per
// service, enforced by a mutex, because two imports would race on channel
// creation and produce a guild with two of everything.
//
// IT IS OWNER-ONLY, and for the reason AttachChronicle is: a chronicle is a
// claim about a guild's past signed by whoever runs it, and everything this file
// does ends in AttachChronicle, which checks the gate again. The check here is
// the early one, so an hour of work is not spent before the refusal.
//
// IT IS OFFLINE. Not one byte is fetched. See the package doc on
// internal/chronimport for why that is a stance rather than an omission; the
// consequence here is that an attachment the export did not bring becomes a line
// of text naming what is missing, and never a request to a third party.
//
// A note on what it does NOT do. The messages are not delivered into channels —
// nothing is sent, nothing is gossiped as a message, no member's unread count
// moves. A decade of history lands as an ARCHIVE that sits above the live
// scrollback, which is the whole point of the chronicle format: importing four
// hundred thousand messages as four hundred thousand real messages would put
// them through MLS one at a time and leave every member's database the size of
// the export.

const (
	// chatImportProgressEvery is how often a running import reports itself.
	// Every five hundred messages rather than on a timer: the work is uneven —
	// a channel of one-word messages runs a hundred times faster than one full
	// of images — and a bar that moves with the work is the honest one.
	chatImportProgressEvery = 500

	// maxImportedReactionsPerMessage bounds the reaction map on one archived
	// message. An export is a file somebody else wrote, and a thousand entries
	// on one message would be a cheap way to make a chunk that no peer can
	// serve.
	maxImportedReactionsPerMessage = 32

	// chatImportJobRetention is how long a finished job's result stays
	// answerable. Long enough for a client that was closed when the import
	// finished to come back and read the outcome.
	chatImportJobRetention = 30 * time.Minute
)

// ChatImportPhase names what a running import is doing, for the progress line.
type ChatImportPhase = string

const (
	PhaseScanning  ChatImportPhase = "scanning"
	PhaseStructure ChatImportPhase = "structure"
	PhaseEmoji     ChatImportPhase = "emoji"
	PhaseReading   ChatImportPhase = "reading"
	PhaseSealing   ChatImportPhase = "sealing"
	PhaseAttaching ChatImportPhase = "attaching"
	PhaseDone      ChatImportPhase = "done"
	PhaseFailed    ChatImportPhase = "failed"
)

// ChatImportProgress is one beat of a running import.
type ChatImportProgress struct {
	JobID   string `json:"jobId"`
	GuildID string `json:"guildId"`
	Phase   string `json:"phase"`
	// Channel is the source channel being read, or "" for phases that are not
	// per-channel.
	Channel string `json:"channel,omitempty"`
	Done    int64  `json:"done"`
	Total   int64  `json:"total"`
}

// ChatImportResult is what an import actually did, as opposed to what the
// estimate said it would. Every number here is counted, not projected.
type ChatImportResult struct {
	ChronicleID string `json:"chronicleId"`
	Source      string `json:"source"`

	Imported        int64 `json:"imported"`
	SkippedByPolicy int64 `json:"skippedByPolicy"`
	// SkippedMirrored is messages the guild's Discord mirror carries: those
	// after where it started in a mirrored channel (mirrorCuts). An import
	// beside a running mirror adds what came before, never a second copy.
	SkippedMirrored  int64 `json:"skippedMirrored,omitempty"`
	SkippedMalformed int64 `json:"skippedMalformed"`
	// SkippedDuplicates is messages that two overlapping files of one channel
	// both held; each is imported once.
	SkippedDuplicates int64 `json:"skippedDuplicates"`
	// SkippedNotices is the join/pin/boost chatter, never imported and counted
	// separately so the arithmetic against the export's own total closes.
	SkippedNotices int64 `json:"skippedNotices"`

	AttachmentsSealed     int64 `json:"attachmentsSealed"`
	AttachmentBytesSealed int64 `json:"attachmentBytesSealed"`
	// Placeholders is every attachment the archive names and does not hold: the
	// remote-only ones, the ones the policy's tier excluded, the ones whose
	// file turned out to be unreadable, and pictures that could not be cleaned
	// of their metadata.
	Placeholders int64 `json:"placeholders"`

	Channels          int `json:"channels"`
	ChannelsCreated   int `json:"channelsCreated"`
	ChannelsReused    int `json:"channelsReused"`
	CategoriesCreated int `json:"categoriesCreated"`
	Authors           int `json:"authors"`
	EmojiImported     int `json:"emojiImported"`
	EmojiSkipped      int `json:"emojiSkipped"`

	Chunks        int   `json:"chunks"`
	ChunkBytes    int64 `json:"chunkBytes"`
	ManifestBytes int64 `json:"manifestBytes"`
	// Clone is what the export's guild sidecar made: art, roles, packs, tags.
	// Nil for an export without one.
	Clone *CloneReport `json:"clone,omitempty"`
	// AttachmentsStored is how many of the files the import wrote are held
	// on this device when it finished, looked up one by one; Missing is the
	// shortfall, which the result screen reports as a failure.
	AttachmentsStored  int64 `json:"attachmentsStored"`
	AttachmentsMissing int64 `json:"attachmentsMissing"`
	// AttachmentsReused is how many files the archive this import replaced
	// already held, byte for byte, and kept rather than storing again.
	AttachmentsReused int64 `json:"attachmentsReused"`
	// LinksCarried and LinksDropped are the owner's link entries carried to
	// the new archive, and those that could not be (chronlink_carry.go).
	LinksCarried int `json:"linksCarried"`
	LinksDropped int `json:"linksDropped"`
	// LinksError is why the links could not be carried now, or "". They are
	// carried by the next link table the owner's device makes.
	LinksError string `json:"linksError,omitempty"`
}

// ChatImportStatus is what the polling RPC answers.
type ChatImportStatus struct {
	JobID    string            `json:"jobId"`
	GuildID  string            `json:"guildId"`
	Dir      string            `json:"dir"`
	Phase    string            `json:"phase"`
	Channel  string            `json:"channel,omitempty"`
	Done     int64             `json:"done"`
	Total    int64             `json:"total"`
	Running  bool              `json:"running"`
	Error    string            `json:"error,omitempty"`
	Started  int64             `json:"started"`
	Finished int64             `json:"finished,omitempty"`
	Result   *ChatImportResult `json:"result,omitempty"`
}

// chatImportJob is the live state of one import. Every field is guarded by
// Service.importMu — including the ones the worker writes, which is why the
// worker's progress helper takes the lock rather than writing through.
type chatImportJob struct {
	id      string
	guildID string
	dir     string
	phase   string
	channel string
	done    int64
	total   int64
	running bool
	err     string
	started time.Time
	ended   time.Time
	result  *ChatImportResult
}

func (j *chatImportJob) status() ChatImportStatus {
	st := ChatImportStatus{
		JobID: j.id, GuildID: j.guildID, Dir: j.dir, Phase: j.phase,
		Channel: j.channel, Done: j.done, Total: j.total,
		Running: j.running, Error: j.err, Started: j.started.UnixMilli(),
		Result: j.result,
	}
	if !j.ended.IsZero() {
		st.Finished = j.ended.UnixMilli()
	}
	return st
}

// OnChatImport registers a callback fired on every beat of a running import.
func (s *Service) OnChatImport(fn func(ChatImportProgress)) {
	s.mu.Lock()
	s.onChatImport = append(s.onChatImport, fn)
	s.mu.Unlock()
}

func (s *Service) emitChatImport(p ChatImportProgress) {
	s.mu.RLock()
	cbs := append([]func(ChatImportProgress){}, s.onChatImport...)
	s.mu.RUnlock()
	for _, cb := range cbs {
		cb(p)
	}
}

// ScanChatExport reads an export directory and reports what is in it, without
// writing or fetching anything.
//
// The result is cached against the directory's fingerprint (names, sizes,
// modification times), because the wizard's whole flow is scan once and then
// re-estimate on every slider drag, and a re-scan of a hundred gigabytes per
// keystroke is not a flow. A directory that changed underneath us re-scans.
func (s *Service) ScanChatExport(dir string) (*chronimport.Stats, error) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return nil, fmt.Errorf("app: which export directory?")
	}
	if fi, err := os.Stat(dir); err != nil || (!fi.IsDir() && !chronimport.IsSingleFile(dir)) {
		return nil, fmt.Errorf("app: %s is not an export folder or file this device can read", dir)
	}
	if st, ok := s.cachedScan(dir); ok {
		return st, nil
	}
	st, err := chronimport.ScanChatExport(dir)
	if err != nil {
		return nil, err
	}
	s.importMu.Lock()
	// One directory's scan, not a growing pile: a wizard looks at one export.
	// Keeping every directory ever scanned would hold a report the size of the
	// export's channel table for as long as the process lives.
	s.scanCache = map[string]*chronimport.Stats{dir: st}
	s.importMu.Unlock()
	return st, nil
}

// cachedScan returns a still-valid cached scan for a directory.
func (s *Service) cachedScan(dir string) (*chronimport.Stats, bool) {
	s.importMu.Lock()
	st, ok := s.scanCache[dir]
	s.importMu.Unlock()
	if !ok {
		return nil, false
	}
	key, err := chronimport.CurrentKey(dir)
	if err != nil || key != st.Key {
		return nil, false
	}
	return st, true
}

// EstimateChatImport projects what importing a directory under a policy would
// cost. Pure arithmetic over a cached scan — no file is opened unless the
// directory has never been scanned or has changed since it was.
func (s *Service) EstimateChatImport(dir string, policy chronimport.Policy) (chronimport.Estimate, error) {
	st, err := s.ScanChatExport(dir)
	if err != nil {
		return chronimport.Estimate{}, err
	}
	est := chronimport.EstimateChatImport(st, chronimport.NormalizePolicy(policy))
	est.DiskNeeded, est.DiskFree = diskNeeded(est), diskFree(s.store.Path())
	return est, nil
}

// diskNeeded is what an import writes on this device: its pages, index and
// sealed files, and a twentieth again for the database's own pages and
// journal.
func diskNeeded(est chronimport.Estimate) int64 {
	return est.TotalBytes + est.TotalBytes/20
}

// ErrArchiveWouldBeReplaced is ImportChatExport refusing to replace the
// archive a guild already carries without Policy.ReplaceArchive.
var ErrArchiveWouldBeReplaced = errors.New("this guild already carries an imported archive, and importing replaces it")

// ImportChatExport starts an import and returns its job id.
//
// Owner-only, and refused while another import is running. The work happens on
// its own goroutine; progress arrives as chronicle-import events and the outcome
// is readable from ChronicleImportStatus for half an hour afterwards.
func (s *Service) ImportChatExport(guildID, dir string, policy chronimport.Policy) (string, error) {
	dir = strings.TrimSpace(dir)
	self := s.id.Fingerprint()
	if !s.IsGuildOwner(guildID, self) {
		return "", fmt.Errorf("app: only the guild's owner can import an archive")
	}
	s.mu.RLock()
	_, tracked := s.guilds[guildID]
	s.mu.RUnlock()
	if !tracked {
		return "", fmt.Errorf("app: unknown guild %s", guildID)
	}
	if fi, err := os.Stat(dir); err != nil || (!fi.IsDir() && !chronimport.IsSingleFile(dir)) {
		return "", fmt.Errorf("app: %s is not an export folder or file this device can read", dir)
	}
	if m, _, ok := s.guildChronicle(guildID); ok && !policy.ReplaceArchive {
		return "", fmt.Errorf("app: %w: %q, %d messages", ErrArchiveWouldBeReplaced, m.Source, m.Messages)
	}

	policy = chronimport.NormalizePolicy(policy)

	s.importMu.Lock()
	if s.importJob != nil && s.importJob.running {
		running := s.importJob.id
		s.importMu.Unlock()
		return "", fmt.Errorf("app: an import is already running (job %s); wait for it to finish", running)
	}
	job := &chatImportJob{
		id: domain.NewID(), guildID: guildID, dir: dir,
		phase: PhaseScanning, running: true, started: time.Now(),
	}
	s.importJob = job
	s.importMu.Unlock()

	go s.runChatImport(job, policy)
	return job.id, nil
}

// ChronicleImportStatus answers where an import got to. An empty job id asks
// about the most recent one, which is what a client that reconnected mid-import
// needs.
func (s *Service) ChronicleImportStatus(jobID string) (ChatImportStatus, error) {
	s.importMu.Lock()
	defer s.importMu.Unlock()
	if s.importJob == nil {
		return ChatImportStatus{}, nil
	}
	if jobID != "" && s.importJob.id != jobID {
		return ChatImportStatus{}, fmt.Errorf("app: no import with that id")
	}
	if !s.importJob.running && !s.importJob.ended.IsZero() &&
		time.Since(s.importJob.ended) > chatImportJobRetention {
		return ChatImportStatus{}, nil
	}
	return s.importJob.status(), nil
}

// setPhase records where the import is and tells anybody watching.
func (s *Service) setPhase(job *chatImportJob, phase, channel string, done, total int64) {
	s.importMu.Lock()
	job.phase, job.channel, job.done, job.total = phase, channel, done, total
	guildID := job.guildID
	s.importMu.Unlock()
	s.emitChatImport(ChatImportProgress{
		JobID: job.id, GuildID: guildID, Phase: phase,
		Channel: channel, Done: done, Total: total,
	})
}

// finish closes a job out, successfully or otherwise, and emits the last beat.
func (s *Service) finish(job *chatImportJob, res *ChatImportResult, err error) {
	s.importMu.Lock()
	job.running = false
	job.ended = time.Now()
	job.result = res
	if err != nil {
		job.phase, job.err = PhaseFailed, err.Error()
	} else {
		job.phase = PhaseDone
		if res != nil {
			job.done, job.total = res.Imported, res.Imported
		}
	}
	phase, done, total, guildID := job.phase, job.done, job.total, job.guildID
	s.importMu.Unlock()
	s.emitChatImport(ChatImportProgress{
		JobID: job.id, GuildID: guildID, Phase: phase, Done: done, Total: total,
	})
	s.emitGuildUpdate()
}

// runChatImport is the whole pipeline, on its own goroutine.
func (s *Service) runChatImport(job *chatImportJob, policy chronimport.Policy) {
	res, err := s.importChatExport(job, policy)
	s.finish(job, res, err)
}

func (s *Service) importChatExport(job *chatImportJob, policy chronimport.Policy) (*ChatImportResult, error) {
	guildID, dir := job.guildID, job.dir
	// Where the export's relative paths resolve: the folder, or the folder a
	// single exported file sits in.
	root := chronimport.ExportRoot(dir)
	// Where its attachments, avatars and emoji may be read: for a single file
	// only its own media folder (chronimport.AssetRoot).
	assets := chronimport.AssetRoot(dir)

	s.setPhase(job, PhaseScanning, "", 0, 0)
	stats, err := s.ScanChatExport(dir)
	if err != nil {
		return nil, err
	}
	est := chronimport.EstimateChatImport(stats, policy)
	if est.Messages == 0 {
		return nil, fmt.Errorf("app: that policy would import no messages at all")
	}
	// Refuse early what the format cannot hold, rather than after an hour of
	// reading. Both ceilings are the manifest's, and both have the same fix:
	// narrow the policy, or import in several passes.
	if est.ManifestOverCap {
		return nil, fmt.Errorf(
			"app: that import's index would be about %d KB, over the %d KB an archive index can be; "+
				"narrow the date range or leave some channels out and import them separately",
			est.ManifestBytes>>10, maxChronicleManifestBytes>>10)
	}
	if est.ChannelsOverCap {
		return nil, fmt.Errorf(
			"app: that import names %d channels, over the %d one archive can index; "+
				"leave some out and import them as a second archive",
			len(est.Channels), maxChronicleChannels)
	}
	// Refused before a byte is written: an import that fills the disk would
	// fail partway, with pictures stored and an archive not attached.
	if need, free := diskNeeded(est), diskFree(s.store.Path()); free >= 0 && need > free {
		return nil, fmt.Errorf("app: this import needs about %s on this device and the disk holding Concord's data has %s free; "+
			"free some space, or lower the attachment size limit or leave some kinds of files out",
			humanBytes(need), humanBytes(free))
	}
	if est.Chunks > maxChronicleChunks {
		return nil, fmt.Errorf(
			"app: that import would need about %d pages, over the %d an archive can hold; "+
				"narrow the date range or leave some channels out",
			est.Chunks, maxChronicleChunks)
	}

	// ---- the guild itself: art and roles (chronclone.go) ----
	var clone *cloneState
	if stats.Sidecar != nil {
		clone = &cloneState{sc: stats.Sidecar}
		s.setPhase(job, PhaseStructure, "", 0, int64(len(stats.Channels)))
		s.importGuildArt(guildID, assets, clone)
		s.importRoles(guildID, clone)
	}

	// ---- structure ----
	s.setPhase(job, PhaseStructure, "", 0, int64(len(stats.Channels)))
	plan, structRes, err := s.buildImportStructure(guildID, stats, policy, job, clone)
	if err != nil {
		return nil, err
	}

	// ---- emoji ----
	emojiIn, emojiSkip := 0, 0
	if policy.IncludeEmoji {
		s.setPhase(job, PhaseEmoji, "", 0, int64(len(stats.Emoji)))
		var pack map[string]bool
		if clone != nil {
			s.importEmojiPack(guildID, assets, clone)
			s.importStickerPack(guildID, assets, clone)
			pack = clone.emojiNames
		}
		emojiIn, emojiSkip = s.importCustomEmoji(guildID, assets, stats, job, pack)
	}

	// ---- reading ----
	acc := &importAccumulator{
		source:   dir,
		dir:      root,
		assets:   assets,
		policy:   policy,
		plan:     plan,
		guildID:  guildID,
		clone:    clone,
		seen:     map[string]int{},
		imported: map[string]bool{},
		read:     map[string]bool{},
		byChannel: make(map[string][]chronicleMessage,
			len(plan.channels)),
		mirrorCuts: s.mirrorCuts(guildID),
	}
	// Importing again into a guild that carries an archive: each message's
	// files as that archive holds them, by source message id, so a file that
	// is already here is reused rather than sealed and stored a second time
	// (reuse.go).
	_, prevManifest, hadPrev := s.currentArchive(guildID)
	if hadPrev {
		acc.prevTokens = s.archiveTokensByMessage(prevManifest)
	}
	s.setPhase(job, PhaseReading, "", 0, est.Messages)
	if err := s.readChatExport(job, stats, acc, est.Messages); err != nil {
		return nil, err
	}
	if len(acc.byChannel) == 0 {
		return nil, fmt.Errorf("app: nothing survived that policy; there is no archive to attach")
	}

	// ---- sealing ----
	s.setPhase(job, PhaseSealing, "", 0, 0)
	source := policy.Source
	if source == "" {
		name := chronimport.SanitizeName(stats.Guild)
		if name == "" {
			name = "an imported community"
		}
		source = fmt.Sprintf("%s, imported %s", name, time.Now().UTC().Format("2 January 2006"))
	}
	source = clampBytes(source, maxChronicleSourceLen)
	desc := policy.Description
	desc = clampBytes(desc, maxChronicleDescLen)

	channels := acc.manifestChannels()
	raw, chunks, err := s.buildChronicle(guildID, source, desc, channels,
		acc.authors, acc.byChannel, acc.sealed, acc.sealedBytes)
	if err != nil {
		return nil, err
	}

	// ---- attaching ----
	s.setPhase(job, PhaseAttaching, "", 0, int64(len(chunks)))
	// The archive and its author map land together, under the lock that
	// orders link-table editions, so no edition is ever made for the new
	// archive without the map its links are carried by (chronlink_carry.go).
	if err := s.attachWithAuthorMap(guildID, raw, chunks, acc); err != nil {
		return nil, err
	}
	var carry LinkCarry
	var carryErr error
	// The archive this one replaced: its pages, and the files only it
	// named, are let go on this device (reuse.go). Everything the new
	// archive reused is kept.
	if hadPrev {
		s.releaseReplacedArchive(guildID, prevManifest, acc.prevTokens, chunks, acc.blobIDs)
		// The first link table for the new archive carries the old one's
		// links (publishNextTable); the import makes it now rather than at
		// the owner's next confirm.
		carry, carryErr = s.carryLinksNow(guildID)
	}
	if carryErr == nil {
		s.ensureLinkIDs(guildID)
	}

	// What is actually held, not what was written: every picture and file
	// the import stored is looked up again.
	stored, err := s.store.BlobsStored(acc.blobIDs)
	if err != nil {
		stored = -1
	}
	var chunkBytes int64
	for _, ct := range chunks {
		chunkBytes += int64(len(ct))
	}
	return &ChatImportResult{
		ChronicleID:           chronicleIDOf(raw),
		Source:                source,
		Imported:              acc.imported64(),
		SkippedByPolicy:       acc.skippedPolicy,
		SkippedMirrored:       acc.skippedMirrored,
		SkippedMalformed:      stats.Malformed,
		SkippedDuplicates:     stats.Duplicates,
		SkippedNotices:        stats.Notices,
		AttachmentsSealed:     acc.sealed64(),
		AttachmentsStored:     int64(stored),
		AttachmentsMissing:    max(0, int64(len(acc.blobIDs)-stored)),
		AttachmentsReused:     acc.reused,
		LinksCarried:          carry.Carried,
		LinksDropped:          carry.Dropped,
		LinksError:            errText(carryErr),
		AttachmentBytesSealed: acc.sealedBytes,
		Placeholders:          acc.placeholders,
		Channels:              len(channels),
		ChannelsCreated:       structRes.created,
		ChannelsReused:        structRes.reused,
		CategoriesCreated:     structRes.categories,
		Authors:               len(acc.authors),
		EmojiImported:         emojiIn,
		EmojiSkipped:          emojiSkip,
		Chunks:                len(chunks),
		ChunkBytes:            chunkBytes,
		ManifestBytes:         int64(len(raw)),
		Clone:                 clone.report(),
	}, nil
}

// ---- structure ----

// plannedChannel is one source channel and where its history landed.
type plannedChannel struct {
	source chronimport.ChannelStats
	ctype  string
	mapped string // the real channel id in this guild
	// history is false for a voice channel: it is created so the guild looks
	// like the community it came from, and it carries nothing, because an
	// export of a voice channel is join and leave notices and no conversation.
	history bool
}

type importPlan struct {
	channels []plannedChannel
	bySource map[string]*plannedChannel
}

type structureResult struct{ created, reused, categories int }

// buildImportStructure creates the categories and channels the import needs and
// works out where each source channel's history goes.
//
// MATCHING IS BY NAME, and reuse is the default. Somebody importing their old
// community into a guild they already made has already created #general, and an
// importer that made a second one would be telling them their setup was wrong.
// The comparison is case-insensitive and whitespace-folded because "General"
// and "general" are the same room to everybody except a string comparison.
//
// Categories are created only if a NEW channel will live in them. Reusing
// Lounge must not mint an empty Voice header around it; a new channel with
// no export category lands under "Imported — {source}" rather than floating
// uncategorised above the owner's own rooms.
func (s *Service) buildImportStructure(guildID string, stats *chronimport.Stats,
	policy chronimport.Policy, job *chatImportJob, clone *cloneState) (*importPlan, structureResult, error) {

	var res structureResult
	plan := &importPlan{bySource: map[string]*plannedChannel{}}

	type nameKey struct{ fold, ctype string }
	seen := map[nameKey]string{}
	s.mu.RLock()
	g, ok := s.guilds[guildID]
	if ok {
		for _, ch := range g.Channels {
			if ch.Parent != "" {
				continue
			}
			seen[nameKey{foldName(ch.Name), ch.ChannelType()}] = ch.ID
		}
	}
	s.mu.RUnlock()
	if !ok {
		return nil, res, fmt.Errorf("app: unknown guild %s", guildID)
	}

	included := chronimport.IncludedChannels(stats, policy)
	type decision struct {
		src    chronimport.ChannelStats
		ctype  string
		name   string
		match  string
		catRaw string
		topic  string
	}
	decisions := make([]decision, 0, len(included))
	newInCat := map[string]int{}
	uncategorisedNew := 0
	for _, c := range included {
		name := chronimport.SanitizeName(c.Name)
		if name == "" {
			name = "imported"
		}
		ctype := chronimport.ChannelTypeOf(c.Type)
		match := seen[nameKey{foldName(name), ctype}]
		catRaw := chronimport.SanitizeName(c.Category)
		topic := c.Topic
		// A THREAD's category fields name its parent channel. Taken at their
		// word they made a category called "tell_us" holding one channel; the
		// thread belongs in its parent's category instead, and the scan has
		// already put it straight after the parent.
		if parent, ok := stats.ThreadParent(c); ok {
			catRaw = chronimport.SanitizeName(parent.Category)
			if clone != nil {
				// A thread of a cloned guild is made a thread, under its
				// parent, below; it needs neither a category nor a topic.
				catRaw = ""
			} else if strings.TrimSpace(topic) == "" {
				topic = "Thread from #" + parent.Name
			}
		} else if chronimport.IsThread(c.Type) {
			catRaw = ""
		}
		if clone != nil && chronimport.IsThread(c.Type) {
			match = "" // threads are never matched against the guild's channels
		}
		decisions = append(decisions, decision{src: c, ctype: ctype, name: name, match: match, catRaw: catRaw, topic: topic})
		if match != "" || (clone != nil && chronimport.IsThread(c.Type)) {
			continue
		}
		if catRaw == "" {
			uncategorisedNew++
		} else {
			newInCat[catRaw]++
		}
	}

	existingCats, _ := s.Categories(guildID)
	catByName := map[string]string{}
	for _, c := range existingCats {
		catByName[foldName(c.Name)] = c.ID
	}
	ensureCat := func(name string) (string, error) {
		if name == "" {
			return "", nil
		}
		if id, ok := catByName[foldName(name)]; ok {
			return id, nil
		}
		cat, err := s.CreateCategory(guildID, name)
		if err != nil {
			return "", fmt.Errorf("app: could not create the category %q: %w", name, err)
		}
		catByName[foldName(name)] = cat.ID
		res.categories++
		return cat.ID, nil
	}

	// New channels with no export category used to float above the owner's
	// own WELCOME. One clearly-named bucket is honest; inventing "Text
	// Channels" / an empty "Voice" around a reused Lounge is not.
	importedCat := ""
	if uncategorisedNew > 0 {
		src := chronimport.SanitizeName(policy.Source)
		if src == "" {
			src = chronimport.SanitizeName(stats.Guild)
		}
		if src == "" {
			src = "imported history"
		}
		importedCat = "Imported — " + src
	}

	// A cloned guild gets every category of the source, the empty ones too, in
	// the source's order; categories sort in the order they were made.
	if clone != nil {
		for _, cat := range clone.sc.SortedCategories() {
			name := chronimport.SanitizeName(cat.Name)
			if name == "" {
				continue
			}
			if _, err := ensureCat(name); err != nil {
				return nil, res, err
			}
		}
	}

	// mappedOf is where each source channel went, for its threads.
	mappedOf := map[string]plannedChannel{}
	for i, d := range decisions {
		var mapped string
		if clone != nil && chronimport.IsThread(d.src.Type) {
			if parent, ok := mappedOf[d.src.CategoryID]; ok && (parent.ctype == "forum" || parent.ctype == "text") {
				// Importing the same server again reuses the thread it made
				// the first time, found by name under the same parent,
				// rather than making a second.
				id := s.threadNamed(guildID, parent.mapped, d.name)
				if id != "" {
					res.reused++
				} else {
					srcCh, _ := clone.sc.ChannelByID(d.src.ID)
					ch, err := s.CreateThread(guildID, parent.mapped, d.name, "", clone.postTags(srcCh))
					if err != nil {
						return nil, res, fmt.Errorf("app: could not create the thread %q: %w", d.name, err)
					}
					id = ch.ID
					res.created++
				}
				pc := plannedChannel{source: d.src, ctype: "thread", mapped: id, history: true}
				plan.channels = append(plan.channels, pc)
				s.setPhase(job, PhaseStructure, d.name, int64(i+1), int64(len(included)))
				continue
			}
			// A thread whose parent did not come across, or sits under an
			// announcement channel, is made a channel of its own as before.
		}
		// History is never imported in front of a restricted channel: the
		// archive is readable by the whole guild, and putting it there would
		// say otherwise. It gets a channel of its own instead (chanaccess.go).
		if d.match != "" && s.channelRestricted(guildID, d.match) {
			d.match = ""
		}
		created := false
		if d.match != "" {
			mapped = d.match
			res.reused++
			// A fresh guild's own #general, still as CreateGuild made it,
			// is the import's to place: an exact clone puts the source's
			// #general there. Anything the owner has touched is theirs.
			created = clone != nil && s.pristineChannel(guildID, d.match)
			if !created {
				s.repairCutTopic(guildID, d.match, d.topic)
			}
		} else {
			created = true
			catName := d.catRaw
			if clone == nil && (catName == "" || newInCat[catName] == 0) {
				catName = importedCat
			}
			// A cloned guild keeps the source's uncategorised channels
			// uncategorised: the sidecar says where everything goes.
			catID, err := ensureCat(catName)
			if err != nil {
				return nil, res, err
			}
			ch, err := s.createChannelWithID(guildID, domain.NewID(), d.name, d.ctype, catID, false)
			if err != nil {
				return nil, res, fmt.Errorf("app: could not create the channel %q: %w", d.name, err)
			}
			mapped = ch.ID
			seen[nameKey{foldName(d.name), d.ctype}] = mapped
			res.created++
			// The topic the source channel had. Best effort: a channel
			// without its topic is still the right channel.
			if topic := chronimport.SanitizeTopic(d.topic); topic != "" {
				_ = s.SetChannelMeta(guildID, ch.ID, ch.Type, ch.Category, ch.Position, topic)
			}
		}
		// The source's place, category and settings go only on a channel this
		// import made. A channel the guild already had, matched by name, is
		// the owner's: an export someone handed them must not move it, blank
		// its topic, put slow mode on it or replace a forum's tags, all of
		// which are signed ops every member applies.
		if clone != nil && created {
			catID, err := ensureCat(d.catRaw)
			if err != nil {
				return nil, res, err
			}
			topic := chronimport.SanitizeTopic(d.topic)
			_ = s.SetChannelMeta(guildID, mapped, d.ctype, catID, i, topic)
			if src, ok := clone.sc.ChannelByID(d.src.ID); ok {
				s.cloneChannelSettings(guildID, mapped, src, clone)
			}
		}
		// A voice room's export is join and leave notices, except where the
		// exporter read its text chat; then it has history like any channel.
		pc := plannedChannel{source: d.src, ctype: d.ctype, mapped: mapped,
			history: d.ctype != "voice" || (clone != nil && d.src.Messages > 0)}
		plan.channels = append(plan.channels, pc)
		mappedOf[d.src.ID] = pc
		s.setPhase(job, PhaseStructure, d.name, int64(i+1), int64(len(included)))
	}
	for i := range plan.channels {
		plan.bySource[plan.channels[i].source.ID] = &plan.channels[i]
	}
	return plan, res, nil
}

func foldName(s string) string {
	return strings.ToLower(strings.Join(strings.Fields(s), " "))
}

// pristineChannel reports whether a channel is still exactly as a new guild's
// default channel is made (domain.NewGuild): a text channel with no category,
// position, topic, parent, links, forum state, view, slow mode or access rules, that
// nobody has written in (system notices aside).
func (s *Service) pristineChannel(guildID, channelID string) bool {
	s.mu.RLock()
	var c domain.Channel
	found := false
	if g, ok := s.guilds[guildID]; ok {
		for _, x := range g.Channels {
			if x.ID == channelID {
				c, found = x, true
			}
		}
	}
	s.mu.RUnlock()
	if !found || c.ChannelType() != "text" || c.Category != "" || c.Position != 0 || c.Topic != "" ||
		c.Parent != "" || len(c.Links) > 0 || len(c.ForumTags) > 0 || c.Banner != "" || c.Locked || c.View != "" {
		return false
	}
	if s.SlowModeSeconds(guildID, channelID) != 0 || s.channelRestricted(guildID, channelID) {
		return false
	}
	msgs, err := s.store.Messages(channelID, 50)
	if err != nil {
		return false
	}
	for _, m := range msgs {
		if m.Kind != "system" {
			return false
		}
	}
	return true
}

// ---- emoji ----

// importCustomEmoji brings across the custom emoji the export's reactions used,
// where the export brought the picture with it.
//
// Everything that fails is counted rather than fataling: an emoji is decoration,
// and losing a decade of history because one 300 KiB GIF was over the limit
// would be an absurd trade. The three ways one fails — no local file, a name
// that folds to nothing usable, an image the guild's own gate refuses — are all
// reported as one number, because the user's response to all three is the same.
//
// pack is the names the guild's own emoji pack (from the sidecar) already
// created; a reaction's emoji of the same name from another server must not
// replace them.
func (s *Service) importCustomEmoji(guildID, dir string, stats *chronimport.Stats, job *chatImportJob, pack map[string]bool) (imported, skipped int) {
	for i, e := range stats.Emoji {
		s.setPhase(job, PhaseEmoji, e.Name, int64(i+1), int64(len(stats.Emoji)))
		if pack[e.Sanitized] {
			continue
		}
		if !e.Local || e.Sanitized == "" {
			skipped++
			continue
		}
		uri, ok := s.emojiDataURI(dir, e)
		if !ok {
			skipped++
			continue
		}
		if err := s.AddCustomEmoji(guildID, e.Sanitized, uri); err != nil {
			skipped++
			continue
		}
		imported++
	}
	return imported, skipped
}

// emojiDataURI reads an emoji's image off disk and builds the data URI the guild
// emoji path takes, re-running that path's own validation before offering it.
func (s *Service) emojiDataURI(dir string, e chronimport.EmojiStat) (string, bool) {
	// Bounded before the read, not after: the point of a cap is not to allocate
	// the thing you are about to refuse.
	if e.Bytes <= 0 || e.Bytes > maxEmojiBytes {
		return "", false
	}
	f, ok := chronimport.OpenLocalEmoji(dir, e)
	if !ok {
		return "", false
	}
	defer f.Close()
	raw, err := readCapped(f, maxEmojiBytes)
	if err != nil {
		return "", false
	}
	sub := imageSubtypeOf(f.Name())
	if sub == "" {
		return "", false
	}
	uri := "data:image/" + sub + ";base64," + base64.StdEncoding.EncodeToString(raw)
	if !validEmojiImage(uri) {
		return "", false
	}
	return uri, true
}

// imageSubtypeOf maps a filename onto the four raster subtypes every image path
// in this application accepts. Extension rather than content sniffing to match
// what the rest of the codebase does with a data URI's declared type — and a
// file whose extension lies fails validEmojiImage or the renderer, not a
// security boundary, because the subtype only ever lands inside a data: URI
// whose charset is already constrained.
func imageSubtypeOf(path string) string {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png":
		return "png"
	case ".jpg", ".jpeg":
		return "jpeg"
	case ".gif":
		return "gif"
	case ".webp":
		return "webp"
	}
	return ""
}

// ---- reading ----

// importAccumulator holds the growing archive as the export is read.
//
// It holds the whole import in memory, and that is a real ceiling worth naming:
// the manifest caps an archive at 4096 pages of at most a thousand messages, so
// roughly four million messages is the format's own limit and a few hundred
// megabytes of Go structs is the practical one. The SCAN is the part that had to
// stream, because that is the part that runs against a directory nobody has
// measured yet; by the time this runs, the estimate has already refused anything
// the format could not hold. Sealing per channel as the read progresses would
// lower the ceiling further and is the obvious next move if it ever bites — it
// was not done here because buildChronicle is the one place the signing, sealing
// and size rules live, and splitting them to save memory nobody has run out of
// would be trading a real invariant for a hypothetical one.
type importAccumulator struct {
	source string // the folder or file the owner chose
	dir    string // where the channel files are
	assets string // where their attachments, avatars and stickers may be read
	policy chronimport.Policy
	plan   *importPlan
	// guildID is the guild the archive is imported into, recorded with each
	// picture the import pins.
	guildID string
	// clone is the sidecar's side of the import, or nil (chronclone.go).
	clone *cloneState
	// stickerTokens is each sticker picture sealed once, by its source id.
	stickerTokens map[string]string
	// prevTokens is each message's file tokens in the archive this import
	// replaces, by source message id; prevUsed the ones already reused.
	prevTokens map[string][]string
	prevUsed   map[string]bool
	reused     int64
	// mapEntries is the owner's author map of the archive being built, one
	// entry per author index (chronlink_locate.go), and server the Discord
	// server id the export's files name; both saved with the archive.
	mapEntries []authorMapEntry
	server     string
	// blobIDs is every picture and file the import stored, checked against
	// the store at the end so the result reports what is actually held.
	blobIDs []string

	byChannel map[string][]chronicleMessage
	authors   []chronicleAuthor
	seen      map[string]int // author key -> index in authors
	// imported is the set of source message ids that made it in, so a reply
	// whose target did not can drop its reference rather than dangle.
	imported map[string]bool
	// read is every (channel, source id) already taken from a file, so two
	// files of one channel whose ranges overlap import the overlap once.
	read map[string]bool
	// overflow is the index of the shared stand-in author, minted only if the
	// export has more distinct names than a manifest can carry.
	overflow int

	count         int64
	skippedPolicy int64
	// mirrorCuts is, per source channel the mirror carries, the last id
	// the import may take; skippedMirrored counts what it left out.
	mirrorCuts      map[string]string
	skippedMirrored int64
	sealed          int
	sealedBytes     int64
	placeholders    int64
	// refs names the people and channels of the source community that the
	// cards of its bots mention (cardRefs).
	refs *chronimport.Refs
}

// maxCardRefs bounds the names kept to read cards by.
const maxCardRefs = 100000

// cardRefs is what the import knows to name the ids in a card: every channel
// the export holds, the sidecar's members, and everyone met so far as an author
// or in a message's mentions.
func (a *importAccumulator) cardRefs(m *chronimport.Message) chronimport.Refs {
	if a.refs == nil {
		a.refs = &chronimport.Refs{Users: map[string]string{}, Channels: map[string]string{}}
		if a.plan != nil {
			for _, pc := range a.plan.channels {
				a.refs.Channels[pc.source.ID] = pc.source.Name
			}
		}
		if a.clone != nil && a.clone.sc != nil {
			for _, c := range a.clone.sc.Channels {
				if _, ok := a.refs.Channels[c.ID]; !ok {
					a.refs.Channels[c.ID] = c.Name
				}
			}
			for _, mb := range a.clone.sc.Members {
				for _, n := range []string{mb.Nickname, mb.GlobalName, mb.Username} {
					if n != "" {
						a.refs.Users[mb.ID] = n
						break
					}
				}
			}
		}
	}
	note := func(au chronimport.Author) {
		if au.ID == "" || len(a.refs.Users) >= maxCardRefs {
			return
		}
		if _, ok := a.refs.Users[au.ID]; !ok {
			a.refs.Users[au.ID] = au.Display()
		}
	}
	note(m.Author)
	for _, au := range m.Mentioned() {
		note(au)
	}
	return *a.refs
}

func (a *importAccumulator) imported64() int64 { return a.count }
func (a *importAccumulator) sealed64() int64   { return int64(a.sealed) }

// manifestChannels is the archive's channel table: the planned channels that
// actually carry history, in the scan's order, with every name held to the
// manifest's own limits. One implementation rather than one here and one in the
// tests — a table built two ways is a table where only one of them is the one
// that gets validated.
func (a *importAccumulator) manifestChannels() []chronicleChannel {
	var out []chronicleChannel
	for _, ch := range a.plan.channels {
		if len(a.byChannel[ch.source.ID]) == 0 {
			continue
		}
		out = append(out, chronicleChannel{
			ID:     ch.source.ID,
			Name:   chronimport.SanitizeName(ch.source.Name),
			Type:   ch.ctype,
			Topic:  chronimport.ManifestTopic(ch.source.Topic),
			Mapped: ch.mapped,
		})
	}
	return out
}

// authorIndex resolves an author to its manifest index, minting one on first
// sight. Beyond the manifest's ceiling every further name collapses into one
// stand-in: a manifest that overflowed would be refused whole, and an archive
// where the eight-thousand-and-first person is "someone" is enormously better
// than no archive.
// avatar is a THUNK, not a string, and that is not fussiness: resolving a
// portrait stats a file and may read it, and calling it per message rather than
// per author would put a million filesystem round trips into a million-message
// import for four distinct faces.
func (a *importAccumulator) authorIndex(au chronimport.Author, avatar func() string) int {
	k := au.Key()
	if i, ok := a.seen[k]; ok {
		return i
	}
	if len(a.authors) >= maxChronicleAuthors-1 {
		if a.overflow == 0 {
			a.authors = append(a.authors, chronicleAuthor{Name: "someone"})
			a.overflow = len(a.authors) - 1
			a.mapEntries = append(a.mapEntries, authorMapEntry{Index: a.overflow, Name: "someone", Display: "someone"})
		}
		a.seen[k] = a.overflow
		return a.overflow
	}
	name := chronimport.SanitizeName(au.Display())
	if name == "" {
		name = "someone"
	}
	a.authors = append(a.authors, chronicleAuthor{Name: name, Avatar: avatar()})
	i := len(a.authors) - 1
	a.seen[k] = i
	a.mapEntries = append(a.mapEntries, authorMapEntry{Index: i, Key: k, Name: au.Name, Display: au.Display(), Bot: au.IsBot, Avatar: au.AvatarURL})
	return i
}

// readChatExport is the second streaming pass: the one that builds the archive.
// Same walker as the scan, same memory discipline, one message at a time.
func (s *Service) readChatExport(job *chatImportJob, stats *chronimport.Stats,
	acc *importAccumulator, total int64) error {

	// Files grouped by the channel they belong to, so the archive is assembled
	// channel by channel and the progress line names a room rather than a file.
	for i := range acc.plan.channels {
		pc := &acc.plan.channels[i]
		if !pc.history {
			continue
		}
		for _, rel := range pc.source.Files {
			path := filepath.Join(acc.dir, rel)
			_, err := chronimport.Walk(path, func(h chronimport.Header) error {
				if acc.server == "" && discordIDRe.MatchString(h.Guild.ID) {
					acc.server = h.Guild.ID
				}
				return nil
			}, func(m *chronimport.Message) error {
				s.appendImported(acc, pc, m)
				if acc.count%chatImportProgressEvery == 0 {
					s.setPhase(job, PhaseReading, pc.source.Name, acc.count, total)
				}
				return nil
			})
			if err != nil {
				// The scan already reported this file; a truncated file yields
				// what it had and the import carries on, because refusing the
				// whole community over one bad file is the wrong trade and the
				// result counts exactly what it kept.
				continue
			}
		}
	}
	s.setPhase(job, PhaseReading, "", acc.count, total)
	return nil
}

// appendImported turns one exported message into an archived one, or counts why
// it did not.
func (s *Service) appendImported(acc *importAccumulator, pc *plannedChannel, m *chronimport.Message) {
	key := pc.source.ID + "\x00" + m.ID
	if acc.read == nil {
		acc.read = map[string]bool{}
	}
	if acc.read[key] {
		return // counted by the scan as a duplicate
	}
	acc.read[key] = true
	if m.Skippable() {
		return // counted by the scan as a notice, never imported
	}
	nano, ok := m.At()
	if !ok {
		return // counted by the scan as malformed
	}
	if !acc.policy.InRange(nano) {
		acc.skippedPolicy++
		return
	}
	if cut, ok := acc.mirrorCuts[pc.source.ID]; ok && mirrorOwns(cut, m.ID, nano) {
		acc.skippedMirrored++
		return
	}

	if emptyStarter(m) {
		acc.skippedPolicy++
		return
	}
	tokens, notes := s.importAttachments(acc, m)
	shown := map[string]bool{}
	for _, st := range m.StickerRefs() {
		if tok, ok := s.importSticker(acc, st); ok {
			tokens = append(tokens, tok)
			shown[st.Name] = true
		}
	}
	text := messageText(m, shown, acc.cardRefs(m))
	// A poll or a forward the export marks, and keeps no words of, says what
	// it was; before, it imported as nothing and was dropped.
	if line := m.Unexported(); line != "" {
		text = strings.TrimSpace(line + "\n" + text)
	}
	content := importedBody(text, notes)
	// A message with no text, no card, no picture and no file: the export
	// recorded it and kept nothing of it. It says so rather than vanish (a
	// poll or a forward the export tool does not mark comes out like this).
	if content == "" && len(tokens) == 0 {
		content = chronimport.EmptyLine
	}

	author := acc.authorIndex(m.Author, func() string { return s.importedAvatar(acc.assets, m.Author) })
	if author < len(acc.mapEntries) {
		e := &acc.mapEntries[author]
		e.Messages++
		if f := nano / 1e9; e.First == 0 || f < e.First {
			e.First = f
		}
	}
	cm := chronicleMessage{
		ID:      m.ID,
		Author:  author,
		Nano:    nano,
		Content: content,
		Attach:  tokens,
		Pinned:  m.IsPinned,
		Bot:     m.Author.IsBot,
	}
	if acc.clone != nil {
		cm.Roles = acc.clone.memberRoles[m.Author.ID]
	}
	if ed, ok := chronimport.ParseStamp(m.TimestampEdited); ok && ed.UnixNano() > 0 {
		cm.Edited = ed.UnixNano()
	}
	if m.Reference != nil && acc.imported[m.Reference.MessageID] {
		// Only a reference the archive can actually resolve. A reply pointing at
		// a message the policy left out would render as a dangling quote, which
		// is worse than a reply that simply reads as one.
		cm.ReplyTo = m.Reference.MessageID
	}
	if acc.policy.IncludeReactions && len(m.Reactions) > 0 {
		cm.Reactions = importedReactions(m.Reactions)
	}

	acc.byChannel[pc.source.ID] = append(acc.byChannel[pc.source.ID], cm)
	acc.imported[m.ID] = true
	acc.count++
}

// emptyStarter is a thread's starter notice with nothing in it: the export
// tools write the thread's first message that way, and a row saying "message
// not in the export" at the top of every thread would be noise, not news.
func emptyStarter(m *chronimport.Message) bool {
	return m.Type == "ThreadStarterMessage" && len(m.Attachments) == 0 && m.Unexported() == "" &&
		importedBody(messageText(m, nil, chronimport.Refs{}), nil) == ""
}

// messageText is everything a message SAID, before sanitizing: its body, the
// text of the embeds that are not previews of a link in it, and a line naming
// each sticker. A bot's answer is often an embed and nothing else, and a
// sticker reply is a sticker and nothing else; both used to import as empty
// and be dropped.
//
// shown names the stickers carried as pictures, which need no line.
func messageText(m *chronimport.Message, shown map[string]bool, refs chronimport.Refs) string {
	parts := []string{}
	if strings.TrimSpace(m.Content) != "" {
		parts = append(parts, m.Content)
	}
	if et := m.EmbedCards(refs); et != "" {
		parts = append(parts, et)
	}
	for _, name := range m.StickerNames() {
		if shown[name] {
			continue
		}
		parts = append(parts, chronimport.StickerLine(name))
	}
	return strings.Join(parts, "\n")
}

// importSticker seals a sticker's picture as an image on the message, once
// per sticker however many messages use it. Only a raster sticker the export
// holds, under the art caps, checked by its bytes.
func (s *Service) importSticker(acc *importAccumulator, st chronimport.StickerRef) (string, bool) {
	if !st.Raster() || strings.TrimSpace(st.SourceURL) == "" {
		return "", false
	}
	key := st.ID + "\x00" + st.SourceURL
	if tok, ok := acc.stickerTokens[key]; ok {
		return tok, tok != ""
	}
	if acc.stickerTokens == nil {
		acc.stickerTokens = map[string]string{}
	}
	acc.stickerTokens[key] = ""
	a, err := chronimport.ReadImageAsset(acc.assets, st.SourceURL, chronimport.MaxArtBytes, chronimport.MaxArtSide)
	if err != nil || len(a.Raw) > maxAttachmentPlain {
		return "", false
	}
	raw, err := imgmeta.Strip(a.Raw)
	if err != nil {
		return "", false
	}
	blobID, keys, err := s.sealImportedBlob(acc.guildID, raw)
	if err != nil {
		return "", false
	}
	acc.blobIDs = append(acc.blobIDs, blobID)
	tok := fmt.Sprintf("concord://attach/v1/%s/%s/%s/%dx%d", blobID, keys, a.Subtype, a.W, a.H)
	acc.stickerTokens[key] = tok
	acc.sealed++
	acc.sealedBytes += int64(len(raw))
	return tok, true
}

// importedReactions folds an export's reaction list into the count map a chunk
// carries, bounded.
func importedReactions(rs []chronimport.Reaction) map[string]int {
	out := map[string]int{}
	for _, r := range rs {
		if len(out) >= maxImportedReactionsPerMessage {
			break
		}
		label := reactionLabel(r.Emoji)
		if label == "" || r.Count <= 0 {
			continue
		}
		out[label] += r.Count
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// reactionLabel is how one emoji is written into a chunk.
//
// A CUSTOM emoji has to go through the same name fold the emoji import itself
// uses, because the two have to name the same thing. The export calls it
// "Party-Parrot!"; importCustomEmoji creates a guild emoji called
// "party_parrot" (that charset is all a guild emoji name may contain); and
// SanitizeContent already rewrites "<:Party-Parrot:1234>" in a message BODY to
// ":party_parrot:". Leaving the reaction tally spelling it ":Party-Parrot:"
// meant the one place the picture was most likely to appear was the one place
// it never resolved — the pill rendered as a literal shortcode, in an archive
// nobody can edit, for as long as the archive exists.
func reactionLabel(e chronimport.Emoji) string {
	if !e.Custom() {
		return chronimport.SanitizeName(e.Label())
	}
	name := chronimport.SanitizeEmojiName(e.Name)
	if name == "" {
		// Nothing usable survives the fold, so there is no emoji this could
		// name. Dropping it beats a pill reading "::".
		return ""
	}
	return ":" + name + ":"
}

// importedAvatar returns an author's portrait as a data URI, or "" — which is
// the ordinary answer for an export made without its media.
//
// A portrait small enough to ride the manifest as it is rides it, cleaned like
// any avatar set on this device. A bigger one, which is every face an export
// with media brings, is redrawn small from its pixels (shrinkPortrait). One that
// can be neither is dropped: the name still imports, and the faces are the part
// buildChronicle already gives up first when an index will not fit.
func (s *Service) importedAvatar(dir string, au chronimport.Author) string {
	f, ok := chronimport.OpenLocalAvatar(dir, au)
	if !ok {
		return ""
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || fi.Size() <= 0 || fi.Size() > portraitReadCap {
		return ""
	}
	raw, err := readCapped(f, portraitReadCap)
	if err != nil {
		return ""
	}
	if sub := imageSubtypeOf(f.Name()); sub != "" && len(raw) <= (maxChronicleAvatarBytes/4)*3 {
		uri := "data:image/" + sub + ";base64," + base64.StdEncoding.EncodeToString(raw)
		// The portrait rides the archive manifest to every member, so it is
		// cleaned like any avatar set on this device.
		if uri, err = cleanImageURI(uri); err == nil && validImageDataURI(uri, maxChronicleAvatarBytes) {
			return uri
		}
	}
	small, ok := shrinkPortrait(raw)
	if !ok {
		return ""
	}
	uri := "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(small)
	if !validImageDataURI(uri, maxChronicleAvatarBytes) {
		return ""
	}
	return uri
}

// importAttachments seals the media the policy admits and writes a placeholder
// line for the media it does not.
//
// The placeholder is the whole self-containment stance made visible: an archive
// says what it holds and what it does not, in the message where the file was,
// rather than leaving a reader to wonder whether 2014 really had no pictures in
// it.
func (s *Service) importAttachments(acc *importAccumulator, m *chronimport.Message) (tokens, notes []string) {
	for i := range m.Attachments {
		at := m.Attachments[i]
		kind := chronimport.KindOf(at)
		f, local := chronimport.OpenLocalAttachment(acc.assets, at)
		size := at.FileSizeBytes
		if local {
			if fi, err := f.Stat(); err == nil {
				size = fi.Size()
			} else {
				f.Close()
				local = false
			}
		}
		if local {
			tok, sealed, ok := "", int64(0), false
			if acc.policy.TakesAttachment(kind, size) && size > 0 && size <= maxFilePlain {
				tok, sealed, ok = s.sealImportedFileReusing(acc, m.ID, f, at, size)
			}
			f.Close()
			if ok {
				tokens = append(tokens, tok)
				acc.sealed++
				acc.sealedBytes += sealed
				if id := tokenBlobID(tok); id != "" {
					acc.blobIDs = append(acc.blobIDs, id)
				}
				continue
			}
		}
		acc.placeholders++
		notes = append(notes, placeholderLine(at, size))
	}
	return tokens, notes
}

// threadNamed is the thread named name under parent, or "".
func (s *Service) threadNamed(guildID, parent, name string) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	g, ok := s.guilds[guildID]
	if !ok {
		return ""
	}
	for _, c := range g.Channels {
		if c.Parent == parent && foldName(c.Name) == foldName(name) {
			return c.ID
		}
	}
	return ""
}

// repairCutTopic gives a channel the whole of its source topic when the topic
// it has is exactly what an import before 0.69.12 left of it: the first 100
// characters. Such a topic was written by that import, not by the owner, so
// restoring it moves nothing the owner chose. Any other topic is left alone;
// the channel's type, category and place are kept.
func (s *Service) repairCutTopic(guildID, channelID, source string) {
	full, cut := chronimport.SanitizeTopic(source), chronimport.SanitizeName(source)
	if full == cut || cut == "" {
		return
	}
	s.mu.RLock()
	var ch domain.Channel
	found := false
	if g, ok := s.guilds[guildID]; ok {
		for _, c := range g.Channels {
			if c.ID == channelID {
				ch, found = c, true
				break
			}
		}
	}
	s.mu.RUnlock()
	if !found || ch.Topic != cut {
		return
	}
	_ = s.SetChannelMeta(guildID, ch.ID, ch.ChannelType(), ch.Category, ch.Position, full)
}

// tokenBlobID is the blob id in a concord://attach or concord://file token.
func tokenBlobID(tok string) string {
	for _, p := range []string{"concord://attach/v1/", "concord://file/v1/"} {
		if rest, ok := strings.CutPrefix(tok, p); ok {
			id, _, _ := strings.Cut(rest, "/")
			return id
		}
	}
	return ""
}

// importedBody is an archived message's text: the export's body, sanitized,
// with a line for each attachment the archive does not hold. The joined text
// is defused as a whole, because the placeholder lines carry file names out of
// the export ("@everyone.png" is a broadcast in the renderer's eyes) and a
// check on each part is a check on every part but the seams.
func importedBody(raw string, notes []string) string {
	content := chronimport.SanitizeContent(raw)
	if len(notes) > 0 {
		if content != "" {
			content += "\n"
		}
		content += strings.Join(notes, "\n")
	}
	return chronimport.Defuse(content)
}

// readCapped reads all of r, refusing it if it is over max bytes rather than
// reading on: an asset can grow after its size was checked.
func readCapped(r io.Reader, max int64) ([]byte, error) {
	raw, err := io.ReadAll(io.LimitReader(r, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(raw)) > max {
		return nil, fmt.Errorf("app: imported file is over %d bytes", max)
	}
	return raw, nil
}

// placeholderLine is what stands in for a file the archive does not hold.
func placeholderLine(at chronimport.Attachment, size int64) string {
	name := chronimport.SanitizeName(at.FileName)
	if name == "" {
		name = "a file"
	}
	name = clampBytes(name, maxFilenameLen)
	if size <= 0 {
		return fmt.Sprintf("[attachment not exported: %s]", name)
	}
	return fmt.Sprintf("[attachment not exported: %s, %s]", name, humanBytes(size))
}

func humanBytes(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(n)/float64(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/float64(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.0f KB", float64(n)/float64(1<<10))
	}
	return fmt.Sprintf("%d bytes", n)
}

// sealImportedFile seals one asset into a blob and returns the token the archive
// carries. The blob is PINNED: this device performed the import, so its copy is
// the original, and letting the attachment LRU evict a picture out of an archive
// nobody else has a copy of would destroy it. The pin records guildID, whose
// members alone it is passed on to.
// cleanImportedFile reads an export's file and cleans it as
// sealImportedFile would seal it: the bytes, and the picture subtype ("" for a
// file).
func (s *Service) cleanImportedFile(f *os.File) ([]byte, string, bool) {
	raw, err := readCapped(f, maxFilePlain)
	if err != nil || len(raw) == 0 {
		return nil, "", false
	}
	sub := imageSubtypeOf(f.Name())
	if sub != "" && len(raw) > maxAttachmentPlain {
		sub = ""
	}
	switch imgmeta.Format(raw) {
	case "jpeg", "png", "gif", "webp":
		clean, err := imgmeta.Strip(raw)
		if err != nil {
			return nil, "", false
		}
		raw = clean
	}
	return raw, sub, true
}

func (s *Service) sealImportedFile(guildID string, f *os.File, at chronimport.Attachment, size int64) (string, int64, bool) {
	path := f.Name()
	raw, err := readCapped(f, maxFilePlain)
	if err != nil || len(raw) == 0 {
		return "", 0, false
	}
	// What was read is what is sealed and counted, whatever the stat said.
	size = int64(len(raw))
	sub := imageSubtypeOf(path)
	// An image over the inline ceiling is still a file, and a file token renders
	// as a download card rather than being refused — which is what the live path
	// would do with the same bytes.
	if sub != "" && len(raw) > maxAttachmentPlain {
		sub = ""
	}
	// Cleaned like a live send. A JPEG, PNG, GIF or WebP the stripper cannot
	// read is never sealed with its raw bytes, which would carry its metadata
	// to every member: the attachment is dropped, as importedAvatar drops a
	// portrait it cannot read, and the caller writes a placeholder and counts
	// it. The message itself still imports.
	switch imgmeta.Format(raw) {
	case "jpeg", "png", "gif", "webp":
		clean, err := imgmeta.Strip(raw)
		if err != nil {
			return "", 0, false
		}
		raw, size = clean, int64(len(clean))
	}
	// Stored pinned in one step. A failure (a full disk, say) drops the file
	// to a placeholder line rather than writing a token for nothing.
	blobID, keys, err := s.sealImportedBlob(guildID, raw)
	if err != nil {
		return "", 0, false
	}

	if sub != "" {
		return fmt.Sprintf("concord://attach/v1/%s/%s/%s/0x0", blobID, keys, sub), size, true
	}
	name := chronimport.SanitizeName(at.FileName)
	if name == "" {
		name = filepath.Base(path)
	}
	name = clampBytes(name, maxFilenameLen)
	mimeType := mime.TypeByExtension(filepath.Ext(path))
	if i := strings.Index(mimeType, ";"); i >= 0 {
		mimeType = mimeType[:i]
	}
	if !mimeRe.MatchString(mimeType) {
		mimeType = "application/octet-stream"
	}
	return fmt.Sprintf("concord://file/v1/%s/%s/%d/%s/%s", blobID, keys, size,
		b64url.EncodeToString([]byte(mimeType)), b64url.EncodeToString([]byte(name))), size, true
}
