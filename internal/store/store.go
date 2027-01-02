// Package store is layer 5 of Concord: local-first, encrypted persistence.
//
// Concord is peer-to-peer with no central database, so each peer keeps its own
// copy of the guilds it belongs to and the message history it has seen. Message
// bodies are the sensitive part, so they are sealed at rest with NaCl secretbox
// under a data key derived from the (passphrase-protected) identity — a stolen
// database file yields no readable messages. Structural metadata (guild names,
// timestamps) is stored in the clear so the app can query and order it.
//
// The backend is modernc.org/sqlite, a pure-Go SQLite with no CGO, keeping the
// whole project buildable without a C toolchain.
package store

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/nacl/secretbox"

	"github.com/ZahakJ/concord/internal/domain"
	"github.com/ZahakJ/concord/internal/textnorm"

	_ "modernc.org/sqlite"
)

const nonceSize = 24

// Store is a peer's local encrypted database.
type Store struct {
	db *sql.DB
	// path is the database file, for asking its filesystem how much room is
	// left (an import checks before writing gigabytes).
	path string
	// rdb serves plain reads (see rd). nil until the schema is migrated, and
	// for a path it cannot open a second time.
	rdb *sql.DB
	key [32]byte // secretbox key for message bodies
	// chronicleCap is the ceiling on UNPINNED archive chunks. A knob rather
	// than a constant because the right number depends on the device: the
	// laptop that performed an import wants its own chronicle pinned and
	// permanent, while a phone that occasionally scrolls into it wants to
	// forget the pages it has read. Guarded by capMu.
	capMu        sync.RWMutex
	chronicleCap int64
	// pqMu serialises read-modify-write of the mailbox pins (mbxpq.go).
	pqMu sync.Mutex

	// emoji caches each guild's custom emoji rows. The sidebar asks for every
	// guild's set on each refresh, and each set is a handful of inline images
	// tens of kilobytes apiece; the rows only change through SaveCustomEmoji
	// and DeleteCustomEmoji, which drop the guild's entry.
	emojiMu  sync.Mutex
	emoji    map[string][]CustomEmojiRow
	emojiTag map[string]string
	emojiGen map[string]uint64 // bumped by every save or delete of a guild's emoji

	// pvol holds data cells between their disk writes (panelvolatile.go).
	pvol panelVolatile

	// Work Open leaves running after it returns (the deadline backfill): Close
	// signals closing and waits for bg.
	closing   chan struct{}
	closeOnce sync.Once
	bg        sync.WaitGroup

	// mediaDraining is set while the background media drain is working
	// through a backlog; RecentMedia then reads without draining first.
	mediaDraining atomic.Bool

	// A checkpoint that gave up is tried again later (CheckpointDeletes).
	// ckptMu guards both flags; closed stops new retries before Close waits
	// for bg.
	ckptMu       sync.Mutex
	ckptRetrying bool
	closed       bool

	// blobRefsLive is set once this process has indexed every row up to the
	// newest (BackfillBlobRefs); until then no blob is removed or banned.
	blobRefsLive atomic.Bool
	// saveFault is a test's injected SaveMessage failure (InjectSaveFault).
	saveFault atomic.Pointer[func(domain.Message) error]
	// fault is a test's injected failure at one named step (InjectFault).
	fault atomic.Pointer[func(op string) error]
}

// Open opens (creating if needed) the SQLite database at path and prepares the
// schema. dataKey must be 32 bytes; it seals message bodies at rest.
func Open(path string, dataKey []byte) (*Store, error) {
	if len(dataKey) != 32 {
		return nil, fmt.Errorf("store: dataKey must be 32 bytes, got %d", len(dataKey))
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("store: open db: %w", err)
	}
	// SQLite handles one writer at a time; keep a single connection to avoid
	// "database is locked" churn, and enable WAL for concurrent readers.
	db.SetMaxOpenConns(1)
	// A lock held by someone else is transient, not fatal, and without a busy
	// timeout SQLite says so by failing the statement immediately. The window is
	// real: a self-update relaunches while the outgoing process is still exiting
	// (see internal/bridge/restart_unix.go), and switching to WAL below needs a
	// brief exclusive lock of its own. Instantly-fatal turned that into "open
	// store: database is locked" and a refusal to start. Five seconds is far
	// longer than any legitimate handover and still short enough that a genuinely
	// stuck lock surfaces as an error rather than a hang.
	//
	// This has to run first: it governs the statements that follow, including the
	// journal_mode switch that is most likely to contend.
	if _, err := db.Exec(`PRAGMA busy_timeout=5000;`); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("store: set busy timeout: %w", err)
	}
	// secure_delete=ON zeroes what a delete or an overwrite frees: the bytes
	// inside a page that stays in use, and whole pages that go to the freelist
	// (the overflow pages of a long body among them), so an erased body's sealed
	// copy does not stay in the file. See CheckpointDeletes for the copies in
	// the write-ahead log.
	//
	// temp_store=MEMORY keeps SQLite's scratch files (statement journals, sort
	// and index spills) off TMPDIR. On a desktop /tmp is often a RAM disk, and
	// one that is full failed message saves with "database or disk is full"
	// while the data's own disk had room (TestTempDirFullStillSaves).
	if _, err := db.Exec(`PRAGMA journal_mode=WAL; PRAGMA foreign_keys=ON; PRAGMA secure_delete=ON; PRAGMA temp_store=MEMORY;`); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("store: set pragmas: %w", err)
	}

	s := &Store{db: db, path: path, chronicleCap: defaultChronicleCap, closing: make(chan struct{})}
	copy(s.key[:], dataKey)
	if err := s.migrate(); err != nil {
		_ = db.Close()
		return nil, err
	}
	// Best effort: an action id kept past its keep only costs a row.
	_ = s.PruneAppliedActions(time.Now())
	s.rdb = openReader(path)
	s.bg.Add(3)
	go s.backfillExpires(expiresBackfillDelay)
	go s.mediaDrainLoop(expiresBackfillDelay + mediaDrainAfterBackfill)
	go s.panelDataFlushLoop()
	return s, nil
}

// openReader opens the pool the store's plain reads go through.
//
// The writer is one connection, and every statement queued behind it: while
// a burst of incoming messages was being stored, each insert holding it for a
// disk sync, the UI's reads (the channel it is opening, the guild list) waited
// their turn, and a burst stalled them for 0.3-1.5 s. In WAL mode readers do not
// block on the writer, so reads get connections of their own: query_only, so
// nothing written can ever go through them, and the same busy timeout for the
// moments WAL itself needs a lock (a checkpoint restarting the log). A reader
// sees everything committed before its statement starts, which is every write
// a caller has already been told succeeded. Durability settings are the
// writer's and unchanged. When the second open fails, reads stay on the writer
// as before.
func openReader(path string) *sql.DB {
	if path == "" || strings.HasPrefix(path, ":memory:") || strings.Contains(path, "mode=memory") {
		return nil
	}
	dsn := path
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	if !strings.HasPrefix(dsn, "file:") {
		dsn = "file:" + (&url.URL{Path: path}).EscapedPath()
		sep = "?"
	}
	dsn += sep + "_pragma=busy_timeout(5000)&_pragma=query_only(1)&_pragma=temp_store(2)"
	rdb, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil
	}
	rdb.SetMaxOpenConns(4)
	rdb.SetMaxIdleConns(4)
	if err := rdb.Ping(); err != nil {
		_ = rdb.Close()
		return nil
	}
	return rdb
}

// rd is where a plain read goes: the reader pool when there is one, else the
// writer. Statements inside a transaction stay on that transaction.
func (s *Store) rd() *sql.DB {
	if s.rdb != nil {
		return s.rdb
	}
	return s.db
}

func (s *Store) migrate() error {
	const schema = `
CREATE TABLE IF NOT EXISTS guilds (
  id       TEXT PRIMARY KEY,
  name     TEXT NOT NULL,
  group_id BLOB NOT NULL,
  owner_id BLOB NOT NULL,
  created  INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS channels (
  id       TEXT PRIMARY KEY,
  guild_id TEXT NOT NULL,
  name     TEXT NOT NULL,
  type     TEXT NOT NULL DEFAULT '',
  category TEXT NOT NULL DEFAULT '',
  position INTEGER NOT NULL DEFAULT 0,
  topic    TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS categories (
  id       TEXT PRIMARY KEY,
  guild_id TEXT NOT NULL,
  name     TEXT NOT NULL,
  position INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS custom_emoji (
  guild_id TEXT NOT NULL,
  name     TEXT NOT NULL,
  image    TEXT NOT NULL,
  created  INTEGER NOT NULL,
  PRIMARY KEY (guild_id, name)
);
CREATE TABLE IF NOT EXISTS guild_gifs (
  guild_id TEXT NOT NULL,
  id       TEXT NOT NULL,
  name     TEXT NOT NULL,
  tags     TEXT NOT NULL DEFAULT '',
  att_keys TEXT NOT NULL,
  subtype  TEXT NOT NULL,
  width    INTEGER NOT NULL DEFAULT 0,
  height   INTEGER NOT NULL DEFAULT 0,
  created  INTEGER NOT NULL,
  PRIMARY KEY (guild_id, id)
);
CREATE TABLE IF NOT EXISTS messages (
  id          TEXT PRIMARY KEY,
  channel_id  TEXT NOT NULL,
  sender      BLOB NOT NULL,
  name        TEXT NOT NULL DEFAULT '',
  kind        TEXT NOT NULL DEFAULT '',
  reply_to    TEXT NOT NULL DEFAULT '',
  dir         TEXT NOT NULL DEFAULT '',
  deleted     INTEGER NOT NULL DEFAULT 0,
  edited      INTEGER NOT NULL DEFAULT 0,
  pinned      INTEGER NOT NULL DEFAULT 0,
  content_enc BLOB NOT NULL,
  nonce       BLOB NOT NULL,
  sent        INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_messages_channel ON messages(channel_id, sent);
CREATE TABLE IF NOT EXISTS contacts (
  peer_id     TEXT PRIMARY KEY,
  fingerprint TEXT NOT NULL,
  verified    INTEGER NOT NULL DEFAULT 0,
  first_seen  INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS settings (
  key   TEXT PRIMARY KEY,
  value TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS message_versions (
  seq         INTEGER PRIMARY KEY AUTOINCREMENT,
  message_id  TEXT NOT NULL,
  content_enc BLOB NOT NULL,
  nonce       BLOB NOT NULL,
  at          INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_message_versions ON message_versions(message_id, seq);
CREATE TABLE IF NOT EXISTS applied_actions (
  id TEXT PRIMARY KEY,
  at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_applied_actions_at ON applied_actions(at);
CREATE TABLE IF NOT EXISTS reactions (
  message_id  TEXT NOT NULL,
  fingerprint TEXT NOT NULL,
  emoji       TEXT NOT NULL,
  PRIMARY KEY (message_id, fingerprint, emoji)
);
CREATE TABLE IF NOT EXISTS profiles (
  fingerprint TEXT PRIMARY KEY,
  name        TEXT NOT NULL DEFAULT '',
  status      TEXT NOT NULL DEFAULT '',
  emoji       TEXT NOT NULL DEFAULT '',
  color       TEXT NOT NULL DEFAULT '',
  avatar      TEXT NOT NULL DEFAULT '',
  updated     INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS nicknames (
  guild_id    TEXT NOT NULL,
  fingerprint TEXT NOT NULL,
  nick        TEXT NOT NULL,
  updated     INTEGER NOT NULL,
  PRIMARY KEY (guild_id, fingerprint)
);
CREATE TABLE IF NOT EXISTS guild_ops (
  guild_id TEXT NOT NULL,
  op_hash  TEXT NOT NULL,
  op_json  BLOB NOT NULL,
  created  INTEGER NOT NULL,
  PRIMARY KEY (guild_id, op_hash)
);
CREATE TABLE IF NOT EXISTS mls_commits (
  group_id BLOB NOT NULL,
  epoch    INTEGER NOT NULL,
  commit_b BLOB NOT NULL,
  created  INTEGER NOT NULL,
  PRIMARY KEY (group_id, epoch)
);
CREATE TABLE IF NOT EXISTS attachments (
  blob_id   TEXT PRIMARY KEY,
  ct        BLOB NOT NULL,
  size      INTEGER NOT NULL,
  created   INTEGER NOT NULL,
  last_used INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS msg_receipts (
  message_id TEXT NOT NULL,
  channel_id TEXT NOT NULL,
  account    TEXT NOT NULL,
  delivered  INTEGER NOT NULL DEFAULT 0,
  read       INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (message_id, account)
);
CREATE INDEX IF NOT EXISTS idx_msg_receipts_channel ON msg_receipts(channel_id);
CREATE TABLE IF NOT EXISTS read_state (
  channel_id TEXT PRIMARY KEY,
  at         INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS page_values (
  k TEXT PRIMARY KEY,
  v BLOB NOT NULL
);
CREATE TABLE IF NOT EXISTS chat_prefs (
  chat_id  TEXT PRIMARY KEY,
  pinned   INTEGER NOT NULL DEFAULT 0,
  pin_key  REAL    NOT NULL DEFAULT 0,
  pin_at   INTEGER NOT NULL DEFAULT 0,
  archived INTEGER NOT NULL DEFAULT 0,
  arch_at  INTEGER NOT NULL DEFAULT 0,
  timer    INTEGER NOT NULL DEFAULT 0,
  timer_at INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS blocked (
  fingerprint TEXT PRIMARY KEY,
  created     INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS events (
  id         TEXT PRIMARY KEY,
  guild_id   TEXT NOT NULL,
  title      TEXT NOT NULL,
  details    TEXT NOT NULL DEFAULT '',
  start_unix INTEGER NOT NULL,
  end_unix   INTEGER NOT NULL DEFAULT 0,
  location   TEXT NOT NULL DEFAULT '',
  created_by TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL DEFAULT 0,
  rsvps      TEXT NOT NULL DEFAULT '',
  guest_url  TEXT NOT NULL DEFAULT '',
  guest_host TEXT NOT NULL DEFAULT '',
  member_code TEXT NOT NULL DEFAULT '',
  location_channel TEXT NOT NULL DEFAULT '',
  repeat_rule TEXT NOT NULL DEFAULT '',
  repeat_until INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_events_guild ON events(guild_id, start_unix);
CREATE TABLE IF NOT EXISTS event_announced (
  event_id TEXT PRIMARY KEY,
  at       INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS pending_members (
  guild_id    TEXT NOT NULL,
  fingerprint TEXT NOT NULL,
  created     INTEGER NOT NULL,
  PRIMARY KEY (guild_id, fingerprint)
);
CREATE TABLE IF NOT EXISTS left_guilds (
  guild_id TEXT PRIMARY KEY,
  at       INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS saved_messages (
  message_id TEXT PRIMARY KEY,
  channel_id TEXT NOT NULL,
  at         INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS scheduled_sends (
  id          TEXT PRIMARY KEY,
  channel_id  TEXT NOT NULL,
  content_enc BLOB NOT NULL,
  nonce       BLOB NOT NULL,
  reply_to    TEXT NOT NULL DEFAULT '',
  fire_at     INTEGER NOT NULL,
  created     INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS stories (
  story_id    TEXT PRIMARY KEY,
  guild_id    TEXT NOT NULL,
  author      TEXT NOT NULL,
  preset      TEXT NOT NULL,
  content_enc BLOB NOT NULL,
  nonce       BLOB NOT NULL,
  color1      TEXT NOT NULL DEFAULT '',
  color2      TEXT NOT NULL DEFAULT '',
  posted_at   INTEGER NOT NULL,
  expires_at  INTEGER NOT NULL,
  sig         BLOB NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_stories_guild ON stories(guild_id, posted_at);
CREATE TABLE IF NOT EXISTS story_seen (
  story_id TEXT PRIMARY KEY,
  at       INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS story_tombstones (
  story_id   TEXT PRIMARY KEY,
  guild_id   TEXT NOT NULL,
  author     TEXT NOT NULL,
  at         INTEGER NOT NULL,
  expires_at INTEGER NOT NULL,
  sig        BLOB NOT NULL
);
CREATE TABLE IF NOT EXISTS chronicle_manifests (
  chronicle_id TEXT PRIMARY KEY,
  guild_id     TEXT NOT NULL,
  raw          BLOB NOT NULL,
  created      INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_chronicle_manifests_guild ON chronicle_manifests(guild_id, created);
CREATE TABLE IF NOT EXISTS chronicle_chunks (
  chunk_id  TEXT PRIMARY KEY,
  ct        BLOB NOT NULL,
  size      INTEGER NOT NULL,
  created   INTEGER NOT NULL,
  last_used INTEGER NOT NULL,
  pinned    INTEGER NOT NULL DEFAULT 0
);
`
	if _, err := s.db.Exec(schema); err != nil {
		return fmt.Errorf("store: migrate: %w", err)
	}
	// Tolerant column add for databases created before the name column existed.
	// SQLite errors "duplicate column name" if it's already present; ignore that.
	for _, col := range []string{
		`ALTER TABLE messages ADD COLUMN name TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE messages ADD COLUMN kind TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE messages ADD COLUMN reply_to TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE messages ADD COLUMN deleted INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE messages ADD COLUMN edited INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE messages ADD COLUMN pinned INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE messages ADD COLUMN updated INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE messages ADD COLUMN expired INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE messages ADD COLUMN dir TEXT NOT NULL DEFAULT ''`,
		// The author's own signature, and whether the row reached us relayed with
		// nothing proving who wrote it. Existing rows get NULL and 0: history
		// written before signatures existed is kept, not destroyed, and it is not
		// retroactively accused either — nobody relayed it to us, we were there.
		`ALTER TABLE messages ADD COLUMN sig BLOB`,
		`ALTER TABLE messages ADD COLUMN unverified INTEGER NOT NULL DEFAULT 0`,
		// Bookkeeping a human never said: today, a bare game-move token. It is
		// DERIVED from the plaintext at insert time and never travels — every
		// peer computes the same answer from the same body — so it is not a
		// field anyone can lie about, and an older build that does not know the
		// column simply counts the row. Rows written before this column existed
		// default to 0 and go on counting; the badge they inflate is one a
		// living game already moved past.
		`ALTER TABLE messages ADD COLUMN quiet INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE custom_emoji ADD COLUMN author BLOB`,
		`ALTER TABLE custom_emoji ADD COLUMN sig BLOB`,
		`ALTER TABLE guild_gifs ADD COLUMN author BLOB`,
		`ALTER TABLE guild_gifs ADD COLUMN sig BLOB`,
		// A recurring event is one record with a rule, not a row per occurrence.
		// Existing rows default to "" and 0, which is exactly "happens once" —
		// the only thing an event could be before these columns existed.
		`ALTER TABLE events ADD COLUMN repeat_rule TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE events ADD COLUMN repeat_until INTEGER NOT NULL DEFAULT 0`,
		// Closing a post was purely in-memory: SetPostLocked moved the flag, the
		// meta frame carried it to everyone, and the next restart forgot it on
		// every device at once. locked_by is who did it, recorded from the
		// MLS-AUTHENTICATED sender rather than adopted from the frame — which
		// is also why it never needs a wire field of its own.
		`ALTER TABLE channels ADD COLUMN locked INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE channels ADD COLUMN locked_by TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE channels ADD COLUMN type TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE channels ADD COLUMN category TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE channels ADD COLUMN position INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE channels ADD COLUMN topic TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE guilds ADD COLUMN kind TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE guilds ADD COLUMN icon TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE guilds ADD COLUMN banner TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE guilds ADD COLUMN description TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE profiles ADD COLUMN mailbox_pub BLOB`,
		`ALTER TABLE profiles ADD COLUMN presence TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE profiles ADD COLUMN bio TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE profiles ADD COLUMN banner TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE profiles ADD COLUMN games TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE profiles ADD COLUMN color2 TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE profiles ADD COLUMN frame TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE profiles ADD COLUMN effect TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE profiles ADD COLUMN style TEXT NOT NULL DEFAULT ''`,
		// Optional identity extras. birthday holds the month and day ONLY
		// ("MM-DD") — Concord never asks for or stores a birth year, so a
		// column wide enough for one must never learn to carry it.
		`ALTER TABLE profiles ADD COLUMN birthday TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE channels ADD COLUMN parent TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE channels ADD COLUMN links TEXT NOT NULL DEFAULT ''`,
		// Forum metadata. forum_tags is the palette on a forum channel (JSON),
		// post_tags the tag IDs on a post (JSON); pinned/solved are the post's
		// board state. All default to empty/0, so a database written before
		// forums had tags reads back as a forum with no tags — which is exactly
		// what it was.
		`ALTER TABLE channels ADD COLUMN forum_tags TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE channels ADD COLUMN post_tags TEXT NOT NULL DEFAULT ''`,
		// A forum's own banner: a data URI or "preset:<id>". Shared, unlike the
		// board's layout/sort, which stay device-local — a banner is part of what
		// the forum IS, so every member should see the same one.
		`ALTER TABLE channels ADD COLUMN banner TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE channels ADD COLUMN pinned INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE channels ADD COLUMN solved INTEGER NOT NULL DEFAULT 0`,
		// Guest-opened events: the shareable browser-guest link and the account
		// fingerprint of the member whose node hosts the room (eventguest.go).
		`ALTER TABLE events ADD COLUMN guest_url TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE events ADD COLUMN guest_host TEXT NOT NULL DEFAULT ''`,
		// The members' invite code into the same room (one-tap Join for people
		// already in the guild/DM; eventguest.go).
		`ALTER TABLE events ADD COLUMN member_code TEXT NOT NULL DEFAULT ''`,
		// Channel-located events: the id of the guild channel the event happens
		// in ("" = free-text location). Same tolerant additive shape as the
		// rest — an older database reads back as all-free-text, which is
		// exactly what those events were.
		`ALTER TABLE events ADD COLUMN location_channel TEXT NOT NULL DEFAULT ''`,
		// A blob the local chronicle references is exempt from the attachment
		// LRU. Without it, the device that imported a decade of history would
		// evict the pictures out of its own archive within a gigabyte of ordinary
		// chat — and unlike an ordinary attachment there is nobody else to fetch
		// them back from, because the import happened here and nowhere else.
		`ALTER TABLE attachments ADD COLUMN pinned INTEGER NOT NULL DEFAULT 0`,
		// A text channel's view: "" (the timeline) or "dashboard" (a grid of
		// its panels). A database written before it reads back as all
		// timelines, which is what every channel was.
		`ALTER TABLE channels ADD COLUMN chan_view TEXT NOT NULL DEFAULT ''`,
	} {
		if _, err := s.db.Exec(col); err != nil && !strings.Contains(err.Error(), "duplicate column") {
			return fmt.Errorf("store: migrate: %w", err)
		}
	}
	// Image-text search is gone (it needed an OCR engine installed outside the
	// binary). Drop the table it filled: the rows are sealed, but they are text
	// read out of people's screenshots, and a feature described as removed should
	// not leave its data sitting in the database forever.
	if _, err := s.db.Exec(`DROP TABLE IF EXISTS attachment_ocr`); err != nil {
		return fmt.Errorf("store: migrate: %w", err)
	}
	if err := s.migrateSyncMarks(); err != nil {
		return err
	}
	if err := s.migrateUnprotected(); err != nil {
		return err
	}
	if err := s.migrateHidden(); err != nil {
		return err
	}
	if err := s.migrateBlobRefs(); err != nil {
		return err
	}
	if err := s.migrateLargeFiles(); err != nil {
		return err
	}
	if err := s.migrateChroniclePins(); err != nil {
		return err
	}
	if err := s.migrateMailboxPQ(); err != nil {
		return err
	}
	if err := s.migrateChannelKeys(); err != nil {
		return err
	}
	if err := s.migrateImportPins(); err != nil {
		return err
	}
	if err := s.migrateExpires(); err != nil {
		return err
	}
	if err := s.migrateChatTimer(); err != nil {
		return err
	}
	if err := s.migrateMedia(); err != nil {
		return err
	}
	if err := s.migrateProfileRecords(); err != nil {
		return err
	}
	if err := s.migrateOwnerPins(); err != nil {
		return err
	}
	if err := s.migrateChronLink(); err != nil {
		return err
	}
	if err := s.migratePInvite(); err != nil {
		return err
	}
	if err := s.migrateBridge(); err != nil {
		return err
	}
	if err := s.migratePanels(); err != nil {
		return err
	}
	// Index on (channel_id, updated) — added after the column exists. Without it,
	// MAX(updated) per channel is a full-partition scan; LatestTimestamp runs per
	// channel on every sync and presence refresh.
	if _, err := s.db.Exec(
		`CREATE INDEX IF NOT EXISTS idx_messages_channel_updated ON messages(channel_id, updated)`); err != nil {
		return fmt.Errorf("store: migrate: %w", err)
	}
	// Global (sent, id) index for SearchMessages' keyset pagination: each page
	// asks for the next batch older than a (sent, id) cursor across ALL
	// channels, which idx_messages_channel (channel-first) can't serve — without
	// this, every page re-sorts the whole table. Timestamps and ids are already
	// stored in the clear, so the index reveals nothing new.
	if _, err := s.db.Exec(
		`CREATE INDEX IF NOT EXISTS idx_messages_sent ON messages(sent, id)`); err != nil {
		return fmt.Errorf("store: migrate: %w", err)
	}
	// The disappearing-message sweeper asks "which rows are due?" every 15
	// seconds. Almost no row carries a deadline, so without this the answer was
	// a scan of the whole messages table, sealed bodies included, on the one
	// connection every UI call also waits for. Partial, so it holds only the
	// rows that have a deadline and costs nothing for the rest.
	if _, err := s.db.Exec(
		`CREATE INDEX IF NOT EXISTS idx_messages_expires ON messages(expires) WHERE expires > 0`); err != nil {
		return fmt.Errorf("store: migrate: %w", err)
	}
	return nil
}

// RecordContact registers a peer on first sight (trust-on-first-use). Repeated
// sightings preserve the original first_seen and verified flag.
func (s *Store) RecordContact(peerID, fingerprint string) error {
	_, err := s.db.Exec(
		`INSERT INTO contacts (peer_id, fingerprint, verified, first_seen)
		 VALUES (?, ?, 0, ?)
		 ON CONFLICT(peer_id) DO NOTHING`,
		peerID, fingerprint, time.Now().UnixNano(),
	)
	if err != nil {
		return fmt.Errorf("store: record contact: %w", err)
	}
	return nil
}

// SetVerified marks a contact as human-verified.
func (s *Store) SetVerified(peerID string) error {
	res, err := s.db.Exec(`UPDATE contacts SET verified = 1 WHERE peer_id = ?`, peerID)
	if err != nil {
		return fmt.Errorf("store: set verified: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("store: unknown contact %s", peerID)
	}
	return nil
}

// SetVerifiedByFingerprint marks every contact carrying this fingerprint as
// human-verified (a peer may appear under multiple transient peer IDs, but the
// fingerprint is the stable identity).
func (s *Store) SetVerifiedByFingerprint(fingerprint string) error {
	res, err := s.db.Exec(`UPDATE contacts SET verified = 1 WHERE fingerprint = ?`, fingerprint)
	if err != nil {
		return fmt.Errorf("store: verify by fingerprint: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("store: unknown fingerprint")
	}
	return nil
}

// ImportVerifiedFingerprint marks a fingerprint verified before any peer
// carrying it has been sighted — device linking transfers the account's
// verifications, and the new device usually hasn't met those peers yet. The
// placeholder row is keyed by the fingerprint itself ("fpr:…" can't collide
// with a real libp2p peer ID); a later real sighting just adds another row,
// and every verified-lookup already aggregates by fingerprint.
func (s *Store) ImportVerifiedFingerprint(fingerprint string) error {
	_, err := s.db.Exec(
		`INSERT INTO contacts (peer_id, fingerprint, verified, first_seen)
		 VALUES (?, ?, 1, ?)
		 ON CONFLICT(peer_id) DO UPDATE SET verified = 1`,
		PlaceholderPeerID(fingerprint), fingerprint, time.Now().UnixNano(),
	)
	if err != nil {
		return fmt.Errorf("store: import verified: %w", err)
	}
	return nil
}

// PlaceholderPeerID is the key of the row ImportVerifiedFingerprint writes for
// a fingerprint no device of which has been sighted. It names no device.
func PlaceholderPeerID(fingerprint string) string { return "fpr:" + fingerprint }

// VerifiedFingerprints returns the set of fingerprints the user has verified.
func (s *Store) VerifiedFingerprints() (map[string]bool, error) {
	rows, err := s.rd().Query(`SELECT DISTINCT fingerprint FROM contacts WHERE verified = 1`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var f string
		if err := rows.Scan(&f); err != nil {
			return nil, err
		}
		out[f] = true
	}
	return out, rows.Err()
}

// PruneContacts deletes unverified contacts whose fingerprint isn't in keep,
// and reports how many went. It exists because contacts used to be recorded for
// every peer the transport dialed: with the public DHT enabled that meant every
// IPFS node in reach, which buried the handful of people you actually know
// under hundreds of strangers. Recording is now gated (see rememberPeer), and
// this clears what the old behaviour left behind.
//
// Verified contacts are never touched, whatever else is true of them —
// verification is a human act and only a human should undo it.
func (s *Store) PruneContacts(keep map[string]bool) (int, error) {
	rows, err := s.rd().Query(`SELECT peer_id, fingerprint FROM contacts WHERE verified = 0`)
	if err != nil {
		return 0, fmt.Errorf("store: prune contacts: %w", err)
	}
	var doomed []string
	for rows.Next() {
		var peerID, fpr string
		if err := rows.Scan(&peerID, &fpr); err != nil {
			rows.Close()
			return 0, fmt.Errorf("store: prune contacts: %w", err)
		}
		if !keep[fpr] {
			doomed = append(doomed, peerID)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("store: prune contacts: %w", err)
	}
	for _, peerID := range doomed {
		if _, err := s.db.Exec(`DELETE FROM contacts WHERE peer_id = ?`, peerID); err != nil {
			return 0, fmt.Errorf("store: prune contacts: %w", err)
		}
	}
	return len(doomed), nil
}

// Contacts returns all known contacts, first-seen order.
func (s *Store) Contacts() ([]domain.Contact, error) {
	rows, err := s.rd().Query(`SELECT peer_id, fingerprint, verified, first_seen FROM contacts ORDER BY first_seen`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.Contact
	for rows.Next() {
		var c domain.Contact
		var verified int
		var seen int64
		if err := rows.Scan(&c.PeerID, &c.Fingerprint, &verified, &seen); err != nil {
			return nil, err
		}
		c.Verified = verified != 0
		c.FirstSeen = time.Unix(0, seen).UTC()
		out = append(out, c)
	}
	return out, rows.Err()
}

// SaveGuild upserts a guild and its channels.
func (s *Store) SaveGuild(g domain.Guild) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit

	_, err = tx.Exec(
		`INSERT INTO guilds (id, name, group_id, owner_id, created, kind, icon, banner, description)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(id) DO UPDATE SET name=excluded.name, icon=excluded.icon,
		   banner=excluded.banner, description=excluded.description`,
		g.ID, g.Name, g.GroupID, g.OwnerID, g.Created.UnixNano(), g.Kind, g.Icon, g.Banner, g.Description,
	)
	if err != nil {
		return fmt.Errorf("store: save guild: %w", err)
	}
	for _, c := range g.Channels {
		if _, err := tx.Exec(
			`INSERT INTO channels (id, guild_id, name, type, category, position, topic, parent, links,
			   forum_tags, post_tags, pinned, solved, banner, locked, locked_by, chan_view)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			 ON CONFLICT(id) DO UPDATE SET name=excluded.name, type=excluded.type,
			   category=excluded.category, position=excluded.position, topic=excluded.topic,
			   parent=excluded.parent, links=excluded.links, forum_tags=excluded.forum_tags,
			   post_tags=excluded.post_tags, pinned=excluded.pinned, solved=excluded.solved,
			   banner=excluded.banner, locked=excluded.locked, locked_by=excluded.locked_by,
			   chan_view=excluded.chan_view`,
			c.ID, g.ID, c.Name, c.Type, c.Category, c.Position, c.Topic, c.Parent, encodeLinks(c.Links),
			encodeForumTags(c.ForumTags), encodeLinks(c.Tags), boolToInt(c.Pinned), boolToInt(c.Solved),
			c.Banner, boolToInt(c.Locked), c.LockedBy, c.View,
		); err != nil {
			return fmt.Errorf("store: save channel: %w", err)
		}
	}
	return tx.Commit()
}

// Guilds loads all guilds with their channels.
func (s *Store) Guilds() ([]domain.Guild, error) {
	rows, err := s.rd().Query(`SELECT id, name, group_id, owner_id, created, kind, icon, banner, description FROM guilds ORDER BY created`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var guilds []domain.Guild
	for rows.Next() {
		var g domain.Guild
		var created int64
		if err := rows.Scan(&g.ID, &g.Name, &g.GroupID, &g.OwnerID, &created, &g.Kind, &g.Icon, &g.Banner, &g.Description); err != nil {
			return nil, err
		}
		g.Created = time.Unix(0, created).UTC()
		guilds = append(guilds, g)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	for i := range guilds {
		chans, err := s.channelsFor(guilds[i].ID)
		if err != nil {
			return nil, err
		}
		guilds[i].Channels = chans
	}
	return guilds, nil
}

func (s *Store) channelsFor(guildID string) ([]domain.Channel, error) {
	rows, err := s.rd().Query(
		`SELECT id, guild_id, name, type, category, position, topic, parent, links,
		        forum_tags, post_tags, pinned, solved, banner, locked, locked_by, chan_view FROM channels
		 WHERE guild_id = ? ORDER BY position ASC, rowid ASC`, guildID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.Channel
	for rows.Next() {
		var c domain.Channel
		var links, forumTags, postTags string
		var pinned, solved, locked int
		if err := rows.Scan(&c.ID, &c.GuildID, &c.Name, &c.Type, &c.Category, &c.Position, &c.Topic, &c.Parent,
			&links, &forumTags, &postTags, &pinned, &solved, &c.Banner, &locked, &c.LockedBy, &c.View); err != nil {
			return nil, err
		}
		c.Links = decodeLinks(links)
		c.ForumTags = decodeForumTags(forumTags)
		c.Tags = decodeLinks(postTags)
		c.Pinned, c.Solved, c.Locked = pinned != 0, solved != 0, locked != 0
		out = append(out, c)
	}
	return out, rows.Err()
}

// encodeForumTags/decodeForumTags pack a forum's tag palette as JSON ("" = none).
// A row that fails to decode yields no tags rather than an error: the palette is
// decoration on a channel, and refusing to load the guild because one channel's
// tag blob is corrupt would lose the messages too.
func encodeForumTags(tags []domain.ForumTag) string {
	if len(tags) == 0 {
		return ""
	}
	b, err := json.Marshal(tags)
	if err != nil {
		return ""
	}
	return string(b)
}

func decodeForumTags(raw string) []domain.ForumTag {
	if raw == "" {
		return nil
	}
	var out []domain.ForumTag
	if json.Unmarshal([]byte(raw), &out) != nil {
		return nil
	}
	return out
}

// encodeLinks/decodeLinks pack a channel's consumer links as JSON ("" = none).
func encodeLinks(links []string) string {
	if len(links) == 0 {
		return ""
	}
	b, err := json.Marshal(links)
	if err != nil {
		return ""
	}
	return string(b)
}

func decodeLinks(raw string) []string {
	if raw == "" {
		return nil
	}
	var out []string
	if json.Unmarshal([]byte(raw), &out) != nil {
		return nil
	}
	return out
}

// SaveCategory upserts a guild category (layout metadata). Category ids are
// one key across every guild this device holds, so an existing row is changed
// only when it belongs to the same guild; a row of another guild is left as it
// is.
func (s *Store) SaveCategory(c domain.Category) error {
	_, err := s.db.Exec(
		`INSERT INTO categories (id, guild_id, name, position) VALUES (?, ?, ?, ?)
		 ON CONFLICT(id) DO UPDATE SET name=excluded.name, position=excluded.position
		 WHERE categories.guild_id = excluded.guild_id`,
		c.ID, c.GuildID, c.Name, c.Position)
	if err != nil {
		return fmt.Errorf("store: save category: %w", err)
	}
	return nil
}

// Categories returns a guild's categories, ordered by position.
func (s *Store) Categories(guildID string) ([]domain.Category, error) {
	rows, err := s.rd().Query(
		`SELECT id, guild_id, name, position FROM categories WHERE guild_id = ? ORDER BY position ASC, rowid ASC`,
		guildID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.Category
	for rows.Next() {
		var c domain.Category
		if err := rows.Scan(&c.ID, &c.GuildID, &c.Name, &c.Position); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// UpdateChannelForumMeta writes just one channel's forum state, and its view
// (the other per-channel field set through mutateChannel). SaveGuild would
// also do it, but it upserts EVERY channel in the guild — so pinning one post in
// a forum with five hundred of them would rewrite five hundred rows, on an action
// a moderator repeats. Narrow by design.
func (s *Store) UpdateChannelForumMeta(c domain.Channel) error {
	_, err := s.db.Exec(
		`UPDATE channels SET forum_tags=?, post_tags=?, pinned=?, solved=?, banner=?, locked=?, locked_by=?, chan_view=? WHERE id=?`,
		encodeForumTags(c.ForumTags), encodeLinks(c.Tags), boolToInt(c.Pinned), boolToInt(c.Solved),
		c.Banner, boolToInt(c.Locked), c.LockedBy, c.View, c.ID)
	if err != nil {
		return fmt.Errorf("store: update channel forum meta: %w", err)
	}
	return nil
}

// UpdateChannelName renames one channel. Its own statement rather than a field
// on UpdateChannelMeta: that method is called by the channel_updated lane with a
// bare four-field Channel, and adding name there would blank every channel's
// name each time somebody moved one — the same hazard the forum banner dodged.
func (s *Store) UpdateChannelName(id, name string) error {
	if _, err := s.db.Exec(`UPDATE channels SET name=? WHERE id=?`, name, id); err != nil {
		return fmt.Errorf("store: rename channel: %w", err)
	}
	return nil
}

// UpdateChannelMeta sets a channel's type/category/position/topic (layout +
// advisory metadata).
func (s *Store) UpdateChannelMeta(channelID, ctype, category string, position int, topic string) error {
	_, err := s.db.Exec(
		`UPDATE channels SET type=?, category=?, position=?, topic=? WHERE id=?`,
		ctype, category, position, topic, channelID)
	return err
}

// DeleteChannel removes a channel and its messages/reactions.
func (s *Store) DeleteChannel(channelID string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck
	if err := purgeChannelTx(tx, channelID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM channels WHERE id=?`, channelID); err != nil {
		return err
	}
	return tx.Commit()
}

// PurgeChannel deletes everything a channel holds (messages, reactions,
// receipts, versions, refused envelopes, sync marks) and keeps the channel
// itself: what an honest client does when it is excluded from a restricted
// channel. With the marks gone, being let back in syncs it from the start.
func (s *Store) PurgeChannel(channelID string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck
	if err := purgeChannelTx(tx, channelID); err != nil {
		return err
	}
	return tx.Commit()
}

func purgeChannelTx(tx *sql.Tx, channelID string) error {
	// Media first, while the message rows still say which blobs are whose: an
	// attachment no other channel's message names goes with this channel, and
	// its refs with it, so the large-file sweep (OrphanLargeFiles) finds the
	// rest. Saved and scheduled messages and the media index name the channel
	// directly.
	for _, q := range []string{
		`DELETE FROM attachments WHERE blob_id IN (
		   SELECT r.blob_id FROM blob_refs r JOIN messages m ON m.id = r.message_id
		   WHERE m.channel_id = ?1 AND NOT EXISTS (
		     SELECT 1 FROM blob_refs r2 JOIN messages m2 ON m2.id = r2.message_id
		     WHERE r2.blob_id = r.blob_id AND m2.channel_id != ?1))`,
		`DELETE FROM blob_refs WHERE message_id IN (SELECT id FROM messages WHERE channel_id = ?1)`,
		`DELETE FROM media_index WHERE channel_id = ?1`,
		`DELETE FROM saved_messages WHERE channel_id = ?1`,
		`DELETE FROM scheduled_sends WHERE channel_id = ?1`,
	} {
		if _, err := tx.Exec(q, channelID); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`DELETE FROM reactions WHERE message_id IN (SELECT id FROM messages WHERE channel_id=?)`, channelID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM msg_receipts WHERE channel_id=?`, channelID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM hidden_messages WHERE channel_id=?`, channelID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM unprotected_messages WHERE channel_id=?`, channelID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM message_versions WHERE message_id IN (SELECT id FROM messages WHERE channel_id=?)`, channelID); err != nil {
		return err
	}
	if err := dropPanelsWhere(tx, `SELECT id FROM messages WHERE channel_id = ?`, channelID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM messages WHERE channel_id=?`, channelID); err != nil {
		return err
	}
	if err := forgetRefusedTx(tx, `channel_id = ?`, channelID); err != nil {
		return err
	}
	return forgetSyncMarksTx(tx, channelID)
}

// DeleteCategory removes a category and un-categorizes its channels (they stay).
func (s *Store) DeleteCategory(guildID, categoryID string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck
	if _, err := tx.Exec(`UPDATE channels SET category='' WHERE guild_id=? AND category=?`, guildID, categoryID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM categories WHERE id=? AND guild_id=?`, categoryID, guildID); err != nil {
		return err
	}
	return tx.Commit()
}

// SaveEvent upserts one calendar event. guild_id, created_by and created_at
// are deliberately NOT in the update set: identity and authorship are
// immutable, so even a caller that was lied to cannot move an event between
// guilds or reassign its author by re-saving it. RSVPs ride the row as JSON —
// the map is small (one short word per member) and is always read and written
// together with its event.
func (s *Store) SaveEvent(e domain.Event) error {
	rsvps := ""
	if len(e.RSVPs) > 0 {
		b, err := json.Marshal(e.RSVPs)
		if err != nil {
			return fmt.Errorf("store: save event: %w", err)
		}
		rsvps = string(b)
	}
	_, err := s.db.Exec(
		`INSERT INTO events (id, guild_id, title, details, start_unix, end_unix, location, created_by, created_at, updated_at, rsvps, guest_url, guest_host, member_code, location_channel, repeat_rule, repeat_until)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(id) DO UPDATE SET
		   title=excluded.title, details=excluded.details,
		   start_unix=excluded.start_unix, end_unix=excluded.end_unix,
		   location=excluded.location, updated_at=excluded.updated_at,
		   rsvps=excluded.rsvps, guest_url=excluded.guest_url, guest_host=excluded.guest_host,
		   member_code=excluded.member_code, location_channel=excluded.location_channel,
		   repeat_rule=excluded.repeat_rule, repeat_until=excluded.repeat_until`,
		e.ID, e.GuildID, e.Title, e.Details, e.StartUnix, e.EndUnix,
		e.Location, e.CreatedBy, e.CreatedAt, e.UpdatedAt, rsvps, e.GuestURL, e.GuestHost, e.MemberCode, e.LocationChannelID,
		e.Repeat, e.RepeatUntil)
	if err != nil {
		return fmt.Errorf("store: save event: %w", err)
	}
	return nil
}

// DeleteEvent removes one event. Guild-scoped so a caller fed a foreign event
// id cannot delete another guild's entry through this guild's lane.
func (s *Store) DeleteEvent(guildID, id string) error {
	_, err := s.db.Exec(`DELETE FROM events WHERE guild_id=? AND id=?`, guildID, id)
	if err == nil {
		// The announcement marker dies with its event — a reused row would
		// silence a future event that happened to mint the same id.
		_, _ = s.db.Exec(`DELETE FROM event_announced WHERE event_id=?`, id)
	}
	return err
}

// EventAnnounced reports whether this node already posted (or witnessed) the
// in-channel start announcement for an event. Device-local by design: the
// marker is "I don't need to post", not shared state — cross-device dedup is
// done by looking for the announcement message itself (see announceEventStart).
func (s *Store) EventAnnounced(id string) (bool, error) {
	var n int
	err := s.rd().QueryRow(`SELECT COUNT(*) FROM event_announced WHERE event_id=?`, id).Scan(&n)
	return n > 0, err
}

// MarkEventAnnounced records that an event's start announcement is handled.
func (s *Store) MarkEventAnnounced(id string) error {
	_, err := s.db.Exec(`INSERT OR IGNORE INTO event_announced (event_id, at) VALUES (?, ?)`,
		id, time.Now().Unix())
	return err
}

func scanEvent(scan func(dest ...any) error) (domain.Event, error) {
	var e domain.Event
	var rsvps string
	if err := scan(&e.ID, &e.GuildID, &e.Title, &e.Details, &e.StartUnix,
		&e.EndUnix, &e.Location, &e.CreatedBy, &e.CreatedAt, &e.UpdatedAt, &rsvps,
		&e.GuestURL, &e.GuestHost, &e.MemberCode, &e.LocationChannelID,
		&e.Repeat, &e.RepeatUntil); err != nil {
		return domain.Event{}, err
	}
	if rsvps != "" {
		_ = json.Unmarshal([]byte(rsvps), &e.RSVPs)
	}
	return e, nil
}

// EventByID fetches one event regardless of guild. Global on purpose: callers
// compare the returned GuildID against the lane the reference arrived on, the
// same cross-guild-hijack check channel_added performs — a lookup scoped to
// the claimed guild would report "unknown" and let an upsert overwrite another
// guild's row through the primary key.
func (s *Store) EventByID(id string) (domain.Event, bool, error) {
	row := s.rd().QueryRow(
		`SELECT id, guild_id, title, details, start_unix, end_unix, location, created_by, created_at, updated_at, rsvps, guest_url, guest_host, member_code, location_channel, repeat_rule, repeat_until
		 FROM events WHERE id=?`, id)
	e, err := scanEvent(row.Scan)
	if err == sql.ErrNoRows {
		return domain.Event{}, false, nil
	}
	if err != nil {
		return domain.Event{}, false, err
	}
	return e, true, nil
}

// Events returns a guild's calendar ordered by start time.
func (s *Store) Events(guildID string) ([]domain.Event, error) {
	rows, err := s.rd().Query(
		`SELECT id, guild_id, title, details, start_unix, end_unix, location, created_by, created_at, updated_at, rsvps, guest_url, guest_host, member_code, location_channel, repeat_rule, repeat_until
		 FROM events WHERE guild_id=? ORDER BY start_unix ASC, created_at ASC, id ASC`, guildID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.Event
	for rows.Next() {
		e, err := scanEvent(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// CustomEmojiRow is one guild custom emoji. Author/Sig carry the adding admin's
// account key and their signature over the record, so a peer that receives it
// second-hand can check the authority behind it instead of the messenger.
type CustomEmojiRow struct {
	GuildID, Name, Image string
	Author, Sig          []byte
}

// SaveCustomEmoji upserts a guild custom emoji.
func (s *Store) SaveCustomEmoji(e CustomEmojiRow) error {
	_, err := s.db.Exec(
		`INSERT INTO custom_emoji (guild_id, name, image, created, author, sig) VALUES (?, ?, ?, ?, ?, ?)
		 ON CONFLICT(guild_id, name) DO UPDATE SET
		   image=excluded.image, author=excluded.author, sig=excluded.sig`,
		e.GuildID, e.Name, e.Image, time.Now().UnixNano(), nilIfEmpty(e.Author), nilIfEmpty(e.Sig))
	s.forgetEmoji(e.GuildID)
	if err != nil {
		return fmt.Errorf("store: save custom emoji: %w", err)
	}
	return nil
}

// DeleteCustomEmoji removes a guild custom emoji.
func (s *Store) DeleteCustomEmoji(guildID, name string) error {
	_, err := s.db.Exec(`DELETE FROM custom_emoji WHERE guild_id=? AND name=?`, guildID, name)
	s.forgetEmoji(guildID)
	return err
}

func (s *Store) forgetEmoji(guildID string) {
	s.emojiMu.Lock()
	delete(s.emoji, guildID)
	delete(s.emojiTag, guildID)
	if s.emojiGen == nil {
		s.emojiGen = map[string]uint64{}
	}
	s.emojiGen[guildID]++
	s.emojiMu.Unlock()
}

// CustomEmojiWithTag is a guild's emoji and their tag from one reading, so
// an answer never pairs one set's pictures with another set's tag.
func (s *Store) CustomEmojiWithTag(guildID string) ([]CustomEmojiRow, string, error) {
	for i := 0; ; i++ {
		s.emojiMu.Lock()
		gen := s.emojiGen[guildID]
		s.emojiMu.Unlock()
		rows, err := s.CustomEmoji(guildID)
		if err != nil {
			return nil, "", err
		}
		tag, err := s.CustomEmojiTag(guildID)
		if err != nil {
			return nil, "", err
		}
		s.emojiMu.Lock()
		same := s.emojiGen[guildID] == gen
		s.emojiMu.Unlock()
		if same || i == 3 {
			return rows, tag, nil
		}
	}
}

// CustomEmojiTag is a short hash over a guild's custom emoji, names and
// pictures, that changes whenever any of them does; "" for a guild with none.
// Every guild-list answer carries it, and a big guild's pictures run to
// megabytes, so it is worked out once per change rather than per call.
func (s *Store) CustomEmojiTag(guildID string) (string, error) {
	s.emojiMu.Lock()
	t, ok := s.emojiTag[guildID]
	gen := s.emojiGen[guildID]
	s.emojiMu.Unlock()
	if ok {
		return t, nil
	}
	rows, err := s.CustomEmoji(guildID)
	if err != nil {
		return "", err
	}
	if len(rows) > 0 {
		h := sha256.New()
		for _, e := range rows {
			h.Write([]byte(e.Name))
			h.Write([]byte{0})
			h.Write([]byte(e.Image))
			h.Write([]byte{0})
		}
		t = hex.EncodeToString(h.Sum(nil)[:8])
	}
	s.emojiMu.Lock()
	// Kept only if no save or delete came in between: that one's tag would
	// be stale from the start.
	if s.emojiGen[guildID] == gen {
		if s.emojiTag == nil {
			s.emojiTag = map[string]string{}
		}
		s.emojiTag[guildID] = t
	}
	s.emojiMu.Unlock()
	return t, nil
}

// CustomEmoji returns a guild's custom emoji, ordered by name. The slice is the
// caller's own; the rows' byte fields are shared and must not be written to.
func (s *Store) CustomEmoji(guildID string) ([]CustomEmojiRow, error) {
	s.emojiMu.Lock()
	cached, ok := s.emoji[guildID]
	gen := s.emojiGen[guildID]
	s.emojiMu.Unlock()
	if ok {
		return append([]CustomEmojiRow(nil), cached...), nil
	}
	rows, err := s.rd().Query(`SELECT guild_id, name, image, author, sig FROM custom_emoji WHERE guild_id=? ORDER BY name`, guildID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CustomEmojiRow
	for rows.Next() {
		var e CustomEmojiRow
		if err := rows.Scan(&e.GuildID, &e.Name, &e.Image, &e.Author, &e.Sig); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	s.emojiMu.Lock()
	// Kept only if no save or delete came in while the rows were read.
	if s.emojiGen[guildID] == gen {
		if s.emoji == nil {
			s.emoji = map[string][]CustomEmojiRow{}
		}
		s.emoji[guildID] = out
	}
	s.emojiMu.Unlock()
	return append([]CustomEmojiRow(nil), out...), nil
}

// GuildGifRow is one entry in a guild's GIF pack: the searchable text plus a
// reference to the encrypted attachment blob that holds the image. The bytes
// live in the attachments table like any other image — this row is metadata.
type GuildGifRow struct {
	GuildID, ID, Name, Tags, Keys, Subtype string
	Width, Height                          int
	// Author is the adding admin's account public key and Sig their signature
	// over the record (app.gifSigningBytes). See CustomEmojiRow.
	Author, Sig []byte
}

// SaveGuildGif upserts one guild GIF (id = the attachment blob id).
func (s *Store) SaveGuildGif(g GuildGifRow) error {
	_, err := s.db.Exec(
		`INSERT INTO guild_gifs (guild_id, id, name, tags, att_keys, subtype, width, height, created, author, sig)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(guild_id, id) DO UPDATE SET
		   name=excluded.name, tags=excluded.tags, att_keys=excluded.att_keys,
		   subtype=excluded.subtype, width=excluded.width, height=excluded.height,
		   author=excluded.author, sig=excluded.sig`,
		g.GuildID, g.ID, g.Name, g.Tags, g.Keys, g.Subtype, g.Width, g.Height, time.Now().UnixNano(),
		nilIfEmpty(g.Author), nilIfEmpty(g.Sig))
	if err != nil {
		return fmt.Errorf("store: save guild gif: %w", err)
	}
	return nil
}

// DeleteGuildGif removes one guild GIF. The blob stays: messages already sent
// from it still point at that attachment.
func (s *Store) DeleteGuildGif(guildID, id string) error {
	_, err := s.db.Exec(`DELETE FROM guild_gifs WHERE guild_id=? AND id=?`, guildID, id)
	return err
}

// GuildGifs returns a guild's pack, newest first (how a picker wants it).
func (s *Store) GuildGifs(guildID string) ([]GuildGifRow, error) {
	rows, err := s.rd().Query(
		`SELECT guild_id, id, name, tags, att_keys, subtype, width, height, author, sig
		 FROM guild_gifs WHERE guild_id=? ORDER BY created DESC`, guildID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []GuildGifRow
	for rows.Next() {
		var g GuildGifRow
		if err := rows.Scan(&g.GuildID, &g.ID, &g.Name, &g.Tags, &g.Keys, &g.Subtype, &g.Width, &g.Height, &g.Author, &g.Sig); err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// GuildGif returns one entry of a guild's pack.
func (s *Store) GuildGif(guildID, id string) (GuildGifRow, bool, error) {
	var g GuildGifRow
	err := s.rd().QueryRow(
		`SELECT guild_id, id, name, tags, att_keys, subtype, width, height, author, sig
		 FROM guild_gifs WHERE guild_id=? AND id=?`, guildID, id).
		Scan(&g.GuildID, &g.ID, &g.Name, &g.Tags, &g.Keys, &g.Subtype, &g.Width, &g.Height, &g.Author, &g.Sig)
	if err == sql.ErrNoRows {
		return GuildGifRow{}, false, nil
	}
	if err != nil {
		return GuildGifRow{}, false, err
	}
	return g, true, nil
}

// SaveNickname upserts a per-guild nickname for a member (an empty nick clears
// it, reverting to the member's global profile name).
func (s *Store) SaveNickname(guildID, fingerprint, nick string) error {
	if nick == "" {
		_, err := s.db.Exec(`DELETE FROM nicknames WHERE guild_id=? AND fingerprint=?`, guildID, fingerprint)
		return err
	}
	_, err := s.db.Exec(
		`INSERT INTO nicknames (guild_id, fingerprint, nick, updated) VALUES (?, ?, ?, ?)
		 ON CONFLICT(guild_id, fingerprint) DO UPDATE SET nick=excluded.nick, updated=excluded.updated`,
		guildID, fingerprint, nick, time.Now().UnixNano())
	if err != nil {
		return fmt.Errorf("store: save nickname: %w", err)
	}
	return nil
}

// SaveGuildOp stores one governance op (keyed by its content hash, so a
// re-received op is idempotent). op_json is the caller's canonical encoding.
func (s *Store) SaveGuildOp(guildID, opHash string, opJSON []byte) error {
	_, err := s.db.Exec(
		`INSERT INTO guild_ops (guild_id, op_hash, op_json, created) VALUES (?, ?, ?, ?)
		 ON CONFLICT(guild_id, op_hash) DO NOTHING`,
		guildID, opHash, opJSON, time.Now().UnixNano())
	if err != nil {
		return fmt.Errorf("store: save guild op: %w", err)
	}
	return nil
}

// DeleteGuildOp drops one stored governance op: the repair of a log that
// took a rewrite of a pinned handover before this build refused it.
func (s *Store) DeleteGuildOp(guildID, opHash string) error {
	_, err := s.db.Exec(`DELETE FROM guild_ops WHERE guild_id = ? AND op_hash = ?`, guildID, opHash)
	return err
}

// GuildOps returns the raw op encodings for a guild (unordered; the caller
// replays them in canonical order).
func (s *Store) GuildOps(guildID string) ([][]byte, error) {
	rows, err := s.rd().Query(`SELECT op_json FROM guild_ops WHERE guild_id=?`, guildID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out [][]byte
	for rows.Next() {
		var b []byte
		if err := rows.Scan(&b); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// AllGuildOps returns every stored op across all guilds as guildID → [opJSON],
// for warming the in-memory governance state at startup.
func (s *Store) AllGuildOps() (map[string][][]byte, error) {
	rows, err := s.rd().Query(`SELECT guild_id, op_json FROM guild_ops`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][][]byte{}
	for rows.Next() {
		var g string
		var b []byte
		if err := rows.Scan(&g, &b); err != nil {
			return nil, err
		}
		out[g] = append(out[g], b)
	}
	return out, rows.Err()
}

// Nicknames returns every stored per-guild nickname as guildID → fingerprint →
// nick, for warming the in-memory cache at startup.
func (s *Store) Nicknames() (map[string]map[string]string, error) {
	rows, err := s.rd().Query(`SELECT guild_id, fingerprint, nick FROM nicknames`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]map[string]string{}
	for rows.Next() {
		var g, fpr, nick string
		if err := rows.Scan(&g, &fpr, &nick); err != nil {
			return nil, err
		}
		if out[g] == nil {
			out[g] = map[string]string{}
		}
		out[g][fpr] = nick
	}
	return out, rows.Err()
}

// DeleteGuild removes a guild and all of its local data (channels, messages,
// reactions). Used when leaving/deleting a server.
func (s *Store) DeleteGuild(guildID string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck

	rows, err := tx.Query(`SELECT id FROM channels WHERE guild_id = ?`, guildID)
	if err != nil {
		return err
	}
	var chIDs []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		chIDs = append(chIDs, id)
	}
	rows.Close()

	for _, ch := range chIDs {
		if _, err := tx.Exec(`DELETE FROM reactions WHERE message_id IN (SELECT id FROM messages WHERE channel_id = ?)`, ch); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM msg_receipts WHERE channel_id = ?`, ch); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM hidden_messages WHERE channel_id = ?`, ch); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM unprotected_messages WHERE channel_id = ?`, ch); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM message_versions WHERE message_id IN (SELECT id FROM messages WHERE channel_id = ?)`, ch); err != nil {
			return err
		}
		if err := dropPanelsWhere(tx, `SELECT id FROM messages WHERE channel_id = ?`, ch); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM messages WHERE channel_id = ?`, ch); err != nil {
			return err
		}
		if err := forgetRefusedTx(tx, `channel_id = ?`, ch); err != nil {
			return err
		}
		if err := forgetSyncMarksTx(tx, ch); err != nil {
			return err
		}
	}
	// Refused frames with no channel are bound to the guild's group.
	if err := forgetRefusedTx(tx, `group_id IN (SELECT group_id FROM guilds WHERE id = ?)`, guildID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM channels WHERE guild_id = ?`, guildID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM nicknames WHERE guild_id = ?`, guildID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM guild_ops WHERE guild_id = ?`, guildID); err != nil {
		return err
	}
	// The pictures this device pinned while reading the guild's archive go
	// back to the cache: a device that left does not pass them on.
	if _, err := unpinChronicleTx(tx, `guild_id = ?`, guildID); err != nil {
		return err
	}
	// The Discord bridge's policy and personas (bridge.go). Message origins
	// went with the messages, by trigger.
	if _, err := tx.Exec(`DELETE FROM bridge_policies WHERE guild_id = ?`, guildID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM bridge_personas WHERE guild_id = ?`, guildID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM bridge_persona_names WHERE guild_id = ?`, guildID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM bridge_policy_seqs WHERE guild_id = ?`, guildID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM bridge_status WHERE guild_id = ?`, guildID); err != nil {
		return err
	}
	// A bridge's own state for the guild (review 22, F6): its cursors,
	// sent rows, file pool, skipped list and day's counts.
	for _, table := range []string{"mirror_cursor", "mirror_sent", "mirror_pool", "mirror_skipped", "mirror_budget"} {
		if _, err := tx.Exec(`DELETE FROM `+table+` WHERE guild = ?`, guildID); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`DELETE FROM guilds WHERE id = ?`, guildID); err != nil {
		return err
	}
	return tx.Commit()
}

// MarkGuildLeft records that the user of THIS device deliberately left (or
// deleted) a guild. The row is local intent memory: deleting a guild's data is
// not enough to make leaving stick, because copies of the invite survive
// elsewhere — a linked device's hello offer, a re-link handover, a contact's
// push — and each of them re-adds the guild unless an adoption path can ask
// "did I mean to be rid of this?" and refuse.
func (s *Store) MarkGuildLeft(guildID string) error {
	_, err := s.db.Exec(
		`INSERT INTO left_guilds (guild_id, at) VALUES (?, ?)
		 ON CONFLICT(guild_id) DO UPDATE SET at = excluded.at`,
		guildID, time.Now().Unix())
	return err
}

// GuildIsLeft reports whether the user deliberately left guildID — the veto
// every NON-user-initiated adoption path must consult before re-adding it.
func (s *Store) GuildIsLeft(guildID string) bool {
	var n int
	err := s.rd().QueryRow(
		`SELECT COUNT(1) FROM left_guilds WHERE guild_id = ?`, guildID).Scan(&n)
	return err == nil && n > 0
}

// ClearGuildLeft lifts the leave-tombstone. Called when the USER joins the
// guild again on purpose — a tombstone that outranked an explicit re-join
// would lock them out of a guild they want back.
func (s *Store) ClearGuildLeft(guildID string) error {
	_, err := s.db.Exec(`DELETE FROM left_guilds WHERE guild_id = ?`, guildID)
	return err
}

// LeftAt reports when this device's user left guildID, in unix seconds, or 0
// when there is no tombstone.
func (s *Store) LeftAt(guildID string) int64 {
	var at int64
	if err := s.rd().QueryRow(`SELECT at FROM left_guilds WHERE guild_id = ?`, guildID).Scan(&at); err != nil {
		return 0
	}
	return at
}

// LeftGuildsSince lists every tombstoned guild with the time it was left, for
// the account's other devices (see the hello's Left field).
func (s *Store) LeftGuildsSince() (map[string]int64, error) {
	rows, err := s.rd().Query(`SELECT guild_id, at FROM left_guilds`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var id string
		var at int64
		if err := rows.Scan(&id, &at); err != nil {
			return nil, err
		}
		out[id] = at
	}
	return out, rows.Err()
}

// LeftGuilds lists every tombstoned guild ID (debugging/inspection).
func (s *Store) LeftGuilds() ([]string, error) {
	rows, err := s.rd().Query(`SELECT guild_id FROM left_guilds ORDER BY at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// SaveMessage stores a message, sealing its content at rest. Saving the same
// message ID twice is a no-op, which makes gossip re-delivery and history sync
// idempotent. The bool reports whether a new row was inserted.
//
// A message marked Deleted (an archive's tombstone) is stored as a tombstone:
// no body, no signature, and labelled disappeared when it is marked Expired.
// InjectSaveFault makes SaveMessage fail with what f returns, while f is set
// and returns an error. Tests only: a disk that fails at the worst moment.
func (s *Store) InjectSaveFault(f func(domain.Message) error) {
	if f == nil {
		s.saveFault.Store(nil)
		return
	}
	s.saveFault.Store(&f)
}

func (s *Store) SaveMessage(m domain.Message) (bool, error) {
	if err := s.failAt(OpSaveMessage); err != nil {
		return false, fmt.Errorf("store: save message: %w", err)
	}
	if f := s.saveFault.Load(); f != nil {
		if err := (*f)(m); err != nil {
			return false, fmt.Errorf("store: save message: %w", err)
		}
	}
	var nonce [nonceSize]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return false, err
	}
	expired := false
	if m.Deleted {
		m.Content, m.Sig, m.Unverified, m.Unprotected = "", nil, false, false
		expired = m.Expired
	}
	sealed := secretbox.Seal(nil, []byte(m.Content), &nonce, &s.key)

	// The row, its place on the gallery's queue and its blob references are
	// one transaction: a row saved without them would never be indexed,
	// since saving the same id again is a no-op.
	blobs := BlobIDsIn(m.Content)
	tx, err := s.db.Begin()
	if err != nil {
		return false, fmt.Errorf("store: save message: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit
	res, err := tx.Exec(
		`INSERT INTO messages (id, channel_id, sender, name, kind, reply_to, dir, content_enc, nonce, sent, sig, unverified, quiet, expires, deleted, expired)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(id) DO NOTHING`,
		m.ID, m.ChannelID, m.Sender, m.Name, m.Kind, m.ReplyTo, domain.ValidDir(m.Dir), sealed, nonce[:], m.Sent.UnixNano(),
		nilIfEmpty(m.Sig), boolToInt(m.Unverified), boolToInt(IsQuiet(m.Content)), EphemeralExpiry(m.Content),
		boolToInt(m.Deleted), boolToInt(expired),
	)
	if err != nil {
		return false, fmt.Errorf("store: save message: %w", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return false, nil
	}
	if m.Unprotected {
		if _, err := tx.Exec(`INSERT OR IGNORE INTO unprotected_messages (message_id, channel_id) VALUES (?, ?)`, m.ID, m.ChannelID); err != nil {
			return false, fmt.Errorf("store: save message: %w", err)
		}
	}
	if err := s.writeOrigin(tx, m); err != nil {
		return false, fmt.Errorf("store: save message: %w", err)
	}
	if err := queueMedia(tx, m); err != nil {
		return false, fmt.Errorf("store: save message: %w", err)
	}
	if err := insertBlobRefs(tx, m.ID, m.Sender, blobs); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("store: save message: %w", err)
	}
	return true, nil
}

// SameAuthoredMessage reports whether two copies of a message carry the same
// authorship claim: the fields an author signature covers (app.messageSigV1),
// compared as stored. Proof attached to one copy says nothing about the other
// unless every one of them agrees.
func SameAuthoredMessage(a, b domain.Message) bool {
	return a.ID == b.ID && a.ChannelID == b.ChannelID &&
		bytes.Equal(a.Sender, b.Sender) && a.Name == b.Name && a.Kind == b.Kind &&
		a.ReplyTo == b.ReplyTo && domain.ValidDir(a.Dir) == domain.ValidDir(b.Dir) &&
		a.Sent.UnixNano() == b.Sent.UnixNano() && a.Content == b.Content
}

// ProveRelayedMessage settles a row we hold MARKED (it reached us through
// another member's history, unsigned) against a copy of the same message that
// has just arrived on the live lane, where MLS authenticated its sender. The
// caller has already checked that sender and any signature the frame carries.
//
// When the two agree, the mark is cleared and the frame's signature adopted.
// When they disagree, the relayed copy was never the author's word — a stale
// or invented version under the message's id — and the authenticated one
// replaces it, unless the held row has since been edited or deleted, which a
// first-send frame cannot speak to. Rows that are not marked are never touched:
// this only ever adds proof. Reports whether the stored row changed.
func (s *Store) ProveRelayedMessage(m domain.Message) (bool, error) {
	held, ok, err := s.MessageByID(m.ID)
	if err != nil || !ok || !held.Unverified || held.Deleted || held.Expired {
		return false, err
	}
	if SameAuthoredMessage(held, m) {
		_, err := s.db.Exec(`UPDATE messages SET unverified = 0, sig = ? WHERE id = ? AND unverified = 1`, nilIfEmpty(m.Sig), m.ID)
		return err == nil, err
	}
	// Only the person the held row names can correct it. Another member's frame
	// reusing the id is not a correction of somebody else's words, and letting
	// it replace them would hand any member a way to erase a relayed message.
	if held.Edited || held.ChannelID != m.ChannelID || !bytes.Equal(held.Sender, m.Sender) {
		return false, nil
	}
	var nonce [nonceSize]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return false, err
	}
	sealed := secretbox.Seal(nil, []byte(m.Content), &nonce, &s.key)
	// The new body and its blob references are written together.
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit
	if _, err := tx.Exec(
		`UPDATE messages SET name = ?, kind = ?, reply_to = ?, dir = ?, content_enc = ?, nonce = ?, sent = ?,
		 sig = ?, unverified = 0, quiet = ?, expires = ? WHERE id = ? AND unverified = 1`,
		m.Name, m.Kind, m.ReplyTo, domain.ValidDir(m.Dir), sealed, nonce[:], m.Sent.UnixNano(),
		nilIfEmpty(m.Sig), boolToInt(IsQuiet(m.Content)), EphemeralExpiry(m.Content), m.ID,
	); err != nil {
		return false, err
	}
	if err := noteBlobRefs(tx, m.ID, m.Sender, m.Content); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

// LatestTimestamp returns the newest change time (UnixNano) in a channel — the
// max over message send times and later state updates (edit/delete/pin/react) —
// or 0. It drives "last activity" ordering. It is NOT a sync cursor any more:
// it moves on live delivery and on update stamps, and a cursor that does either
// skips history (see syncmarks.go).
func (s *Store) LatestTimestamp(channelID string) (int64, error) {
	// Two single-column MAXes, each served by a covering index
	// (idx_messages_channel on sent, idx_messages_channel_updated on updated),
	// then the larger. The old nested MAX(MAX(sent),MAX(updated)) couldn't use
	// either index and scanned the whole channel partition.
	var maxSent, maxUpdated sql.NullInt64
	if err := s.rd().QueryRow(
		`SELECT MAX(sent) FROM messages WHERE channel_id = ?`, channelID).Scan(&maxSent); err != nil {
		return 0, err
	}
	if err := s.rd().QueryRow(
		`SELECT MAX(updated) FROM messages WHERE channel_id = ?`, channelID).Scan(&maxUpdated); err != nil {
		return 0, err
	}
	return maxInt64(maxSent.Int64, maxUpdated.Int64), nil
}

// LatestTimestamps is LatestTimestamp for many channels in one statement. Each
// channel still costs two index probes — the correlated MAXes are served by
// the same covering indexes the single-channel form uses — but the sidebar
// asks for every channel of every guild at once, and paying a statement round
// trip per probe was most of what that cost. A GROUP BY over messages would
// read every row instead of two per channel. Channels with no messages map
// to 0.
func (s *Store) LatestTimestamps(channelIDs []string) (map[string]int64, error) {
	out := make(map[string]int64, len(channelIDs))
	if len(channelIDs) == 0 {
		return out, nil
	}
	ids, err := json.Marshal(channelIDs)
	if err != nil {
		return nil, err
	}
	rows, err := s.rd().Query(
		`SELECT j.value,
		        (SELECT MAX(sent) FROM messages WHERE channel_id = j.value),
		        (SELECT MAX(updated) FROM messages WHERE channel_id = j.value)
		 FROM json_each(?) j`, string(ids))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var maxSent, maxUpdated sql.NullInt64
		if err := rows.Scan(&id, &maxSent, &maxUpdated); err != nil {
			return nil, err
		}
		out[id] = maxInt64(maxSent.Int64, maxUpdated.Int64)
	}
	return out, rows.Err()
}

// UnreadCounts returns, per channel, how many normal (non-system) messages are
// strictly newer than that channel's cursor in sinceNano — WITHOUT decrypting a
// single body. The prior approach fetched and secretbox-opened up to 200 rows
// per channel just to count them, on every login and read-state event.
//
// `quiet` is how a body-shaped exemption survives that: it is decided once,
// from the plaintext, at the moment the row is written, so counting stays a
// single COUNT(*) over an index. Today it means a bare game move — twenty
// turns are twenty messages on the wire and one card to look at.
//
// All channels go in one statement: the cursors travel as a JSON object and
// each channel's count is a correlated COUNT over its own idx_messages_channel
// range, exactly the per-channel query this used to issue once per channel.
// The rows examined are the same; what goes is a statement round trip per
// channel, which on an account with a few hundred channels was most of the
// cost of every login and every read-state event from another device.
func (s *Store) UnreadCounts(sinceNano map[string]int64) (map[string]int, error) {
	out := make(map[string]int, len(sinceNano))
	if len(sinceNano) == 0 {
		return out, nil
	}
	cursors, err := json.Marshal(throughMillis(sinceNano))
	if err != nil {
		return nil, err
	}
	rows, err := s.rd().Query(
		`SELECT j.key, (SELECT COUNT(*) FROM messages
		                WHERE channel_id = j.key AND sent > j.value
		                  AND deleted = 0 AND quiet = 0 AND kind IN ('', 'guest')
		                  AND id NOT IN (SELECT message_id FROM hidden_messages WHERE hidden = 1))
		 FROM json_each(?) j`, string(cursors))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var ch string
		var n int
		if err := rows.Scan(&ch, &n); err != nil {
			return nil, err
		}
		out[ch] = n
	}
	return out, rows.Err()
}

// SenderCount is one distinct sender credential and how many rows it accounts
// for in an UnreadBySender answer.
type SenderCount struct {
	Sender []byte
	N      int
}

// UnreadBySender breaks one channel's unread count down by sender, using
// exactly the predicate UnreadCounts uses so the parts sum to the whole.
//
// It exists so a caller holding a block list can subtract the senders it hides
// without decrypting anything: `sender` is a plaintext column, and grouping on
// it costs one row per participant rather than one per message. Callers with an
// empty block list should not call this at all — UnreadCounts is already the
// answer, and it is the path every login takes.
func (s *Store) UnreadBySender(channelID string, since int64) ([]SenderCount, error) {
	rows, err := s.rd().Query(
		`SELECT sender, COUNT(*) FROM messages
		 WHERE channel_id = ? AND sent > ? AND deleted = 0 AND quiet = 0 AND kind IN ('', 'guest')
		 AND id NOT IN (SELECT message_id FROM hidden_messages WHERE hidden = 1)
		 GROUP BY sender`,
		channelID, throughMilli(since))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SenderCount
	for rows.Next() {
		var sc SenderCount
		if err := rows.Scan(&sc.Sender, &sc.N); err != nil {
			return nil, err
		}
		out = append(out, sc)
	}
	return out, rows.Err()
}

// UnreadBySenderAll is UnreadBySender for every channel in sinceNano at once,
// for the caller that has a block list to subtract and every channel of every
// guild to subtract it from. Channels with nothing unread are absent.
func (s *Store) UnreadBySenderAll(sinceNano map[string]int64) (map[string][]SenderCount, error) {
	out := map[string][]SenderCount{}
	if len(sinceNano) == 0 {
		return out, nil
	}
	cursors, err := json.Marshal(throughMillis(sinceNano))
	if err != nil {
		return nil, err
	}
	rows, err := s.rd().Query(
		`SELECT m.channel_id, m.sender, COUNT(*)
		 FROM json_each(?) j
		 JOIN messages m ON m.channel_id = j.key AND m.sent > j.value
		 WHERE m.deleted = 0 AND m.quiet = 0 AND m.kind IN ('', 'guest')
		 AND m.id NOT IN (SELECT message_id FROM hidden_messages WHERE hidden = 1)
		 GROUP BY m.channel_id, m.sender`, string(cursors))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var ch string
		var sc SenderCount
		if err := rows.Scan(&ch, &sc.Sender, &sc.N); err != nil {
			return nil, err
		}
		out[ch] = append(out[ch], sc)
	}
	return out, rows.Err()
}

// Messages returns up to limit most-recent messages for a channel, oldest
// first, decrypting bodies. A limit <= 0 returns all messages.
func (s *Store) Messages(channelID string, limit int) ([]domain.Message, error) {
	q := `SELECT id, channel_id, sender, name, kind, reply_to, dir, deleted, edited, pinned, expired, content_enc, nonce, sent, sig, unverified, EXISTS(SELECT 1 FROM unprotected_messages u WHERE u.message_id = messages.id)
	      FROM messages WHERE channel_id = ? AND id NOT IN (SELECT message_id FROM hidden_messages WHERE hidden = 1) ORDER BY sent DESC`
	args := []any{channelID}
	if limit > 0 {
		q += ` LIMIT ?`
		args = append(args, limit)
	}
	rows, err := s.rd().Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var msgs []domain.Message
	for rows.Next() {
		var m domain.Message
		var enc, nonceB []byte
		var sent int64
		var deleted, edited, pinned, expired, unverified, unprotected int
		if err := rows.Scan(&m.ID, &m.ChannelID, &m.Sender, &m.Name, &m.Kind, &m.ReplyTo, &m.Dir, &deleted, &edited, &pinned, &expired, &enc, &nonceB, &sent, &m.Sig, &unverified, &unprotected); err != nil {
			return nil, err
		}
		m.Edited = edited != 0
		m.Pinned = pinned != 0
		m.Expired = expired != 0
		m.Unverified = unverified != 0
		m.Unprotected = unprotected != 0
		if deleted != 0 {
			m.Deleted = true // leave content blank
		} else {
			content, err := s.open(enc, nonceB)
			if err != nil {
				return nil, err
			}
			m.Content = content
		}
		m.Sent = time.Unix(0, sent).UTC()
		msgs = append(msgs, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// Reverse into chronological order (we queried DESC to honour LIMIT).
	for i, j := 0, len(msgs)-1; i < j; i, j = i+1, j-1 {
		msgs[i], msgs[j] = msgs[j], msgs[i]
	}

	reacts, err := s.reactionsForChannel(channelID)
	if err != nil {
		return nil, err
	}
	for i := range msgs {
		msgs[i].Reactions = reacts[msgs[i].ID]
	}
	return msgs, nil
}

// FirstUnseenFromOthers returns the send time (UnixNano) of the oldest row in
// a channel that counts towards its unread badge, was sent after afterNano and
// before beforeNano, and is not from sender. It is what a send asks before it
// moves the read mark: a mark past that row would mark read a message nobody
// looked at.
func (s *Store) FirstUnseenFromOthers(channelID string, afterNano, beforeNano int64, sender []byte) (int64, bool, error) {
	var sent sql.NullInt64
	err := s.rd().QueryRow(
		`SELECT MIN(sent) FROM messages
		 WHERE channel_id = ? AND sent > ? AND sent < ? AND sender != ?
		   AND deleted = 0 AND quiet = 0 AND kind IN ('', 'guest')
		   AND id NOT IN (SELECT message_id FROM hidden_messages WHERE hidden = 1)`,
		channelID, afterNano, beforeNano, sender).Scan(&sent)
	if err != nil {
		return 0, false, err
	}
	return sent.Int64, sent.Valid, nil
}

// UnreadRows returns the newest limit rows of a channel that count towards
// its unread badge (live, not quiet, a person speaking) and were sent after
// afterNano, oldest first, without reactions. It is what the client needs to
// turn a cheap unread count into an exact one (its own lines and mentions need
// the bodies): before this the client fetched the channel's whole newest page
// (200 rows decrypted, every reaction in the channel loaded) once per unread
// channel, after every unlock.
func (s *Store) UnreadRows(channelID string, afterNano int64, limit int) ([]domain.Message, error) {
	if limit <= 0 || limit > 200 {
		limit = 200
	}
	rows, err := s.rd().Query(
		`SELECT id, channel_id, sender, name, kind, reply_to, content_enc, nonce, sent
		 FROM messages WHERE channel_id = ? AND sent > ? AND deleted = 0 AND quiet = 0 AND kind IN ('', 'guest')
		 AND id NOT IN (SELECT message_id FROM hidden_messages WHERE hidden = 1) ORDER BY sent DESC LIMIT ?`, channelID, throughMilli(afterNano), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var msgs []domain.Message
	for rows.Next() {
		var m domain.Message
		var enc, nonceB []byte
		var sent int64
		if err := rows.Scan(&m.ID, &m.ChannelID, &m.Sender, &m.Name, &m.Kind, &m.ReplyTo, &enc, &nonceB, &sent); err != nil {
			return nil, err
		}
		if m.Content, err = s.open(enc, nonceB); err != nil {
			return nil, err
		}
		m.Sent = time.Unix(0, sent).UTC()
		msgs = append(msgs, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i, j := 0, len(msgs)-1; i < j; i, j = i+1, j-1 {
		msgs[i], msgs[j] = msgs[j], msgs[i]
	}
	return msgs, nil
}

// NewestMessage is Messages(channelID, 1) without the reactions: the DM list's
// preview line wants the last thing said, and Messages loads every reaction in
// the channel to decorate the one row it returns.
func (s *Store) NewestMessage(channelID string) (domain.Message, bool, error) {
	var m domain.Message
	var enc, nonceB []byte
	var sent int64
	var deleted int
	err := s.rd().QueryRow(
		`SELECT id, channel_id, sender, kind, deleted, content_enc, nonce, sent
		 FROM messages WHERE channel_id = ? AND id NOT IN (SELECT message_id FROM hidden_messages WHERE hidden = 1) ORDER BY sent DESC LIMIT 1`, channelID).
		Scan(&m.ID, &m.ChannelID, &m.Sender, &m.Kind, &deleted, &enc, &nonceB, &sent)
	if err == sql.ErrNoRows {
		return domain.Message{}, false, nil
	}
	if err != nil {
		return domain.Message{}, false, err
	}
	m.Sent = time.Unix(0, sent).UTC()
	if deleted != 0 {
		m.Deleted = true
		return m, true, nil
	}
	if m.Content, err = s.open(enc, nonceB); err != nil {
		return domain.Message{}, false, err
	}
	return m, true, nil
}

// MessagesBefore returns up to limit messages in a channel strictly OLDER than
// beforeNano, oldest-first — the page to prepend when the reader scrolls to the
// top of the loaded window. This is what lets history past the initial 200-row
// load actually be seen; the rows have been in the DB all along.
func (s *Store) MessagesBefore(channelID string, beforeNano int64, limit int) ([]domain.Message, error) {
	if limit <= 0 {
		limit = 200
	}
	rows, err := s.rd().Query(
		`SELECT id, channel_id, sender, name, kind, reply_to, dir, deleted, edited, pinned, expired, content_enc, nonce, sent, sig, unverified, EXISTS(SELECT 1 FROM unprotected_messages u WHERE u.message_id = messages.id)
		 FROM messages WHERE channel_id = ? AND sent < ? AND id NOT IN (SELECT message_id FROM hidden_messages WHERE hidden = 1) ORDER BY sent DESC LIMIT ?`,
		channelID, beforeNano, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var msgs []domain.Message
	for rows.Next() {
		var m domain.Message
		var enc, nonceB []byte
		var sent int64
		var deleted, edited, pinned, expired, unverified, unprotected int
		if err := rows.Scan(&m.ID, &m.ChannelID, &m.Sender, &m.Name, &m.Kind, &m.ReplyTo, &m.Dir, &deleted, &edited, &pinned, &expired, &enc, &nonceB, &sent, &m.Sig, &unverified, &unprotected); err != nil {
			return nil, err
		}
		m.Edited = edited != 0
		m.Pinned = pinned != 0
		m.Expired = expired != 0
		m.Unverified = unverified != 0
		m.Unprotected = unprotected != 0
		if deleted != 0 {
			m.Deleted = true
		} else {
			content, err := s.open(enc, nonceB)
			if err != nil {
				return nil, err
			}
			m.Content = content
		}
		m.Sent = time.Unix(0, sent).UTC()
		msgs = append(msgs, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i, j := 0, len(msgs)-1; i < j; i, j = i+1, j-1 {
		msgs[i], msgs[j] = msgs[j], msgs[i]
	}
	reacts, err := s.reactionsForChannel(channelID)
	if err != nil {
		return nil, err
	}
	for i := range msgs {
		msgs[i].Reactions = reacts[msgs[i].ID]
	}
	return msgs, nil
}

func (s *Store) open(enc, nonceB []byte) (string, error) {
	if len(nonceB) != nonceSize {
		return "", fmt.Errorf("store: bad nonce length %d", len(nonceB))
	}
	var nonce [nonceSize]byte
	copy(nonce[:], nonceB)
	plain, ok := secretbox.Open(nil, enc, &nonce, &s.key)
	if !ok {
		return "", fmt.Errorf("store: message decryption failed (wrong key or corrupt db)")
	}
	return string(plain), nil
}

// ToggleReaction adds a reaction if absent, or removes it if present (so a
// second tap of the same emoji un-reacts). Returns whether it is now added.
func (s *Store) ToggleReaction(messageID, fingerprint, emoji string) (bool, error) {
	// A deleted message takes no reactions: its delete removed them.
	var deleted int
	if err := s.rd().QueryRow(`SELECT deleted FROM messages WHERE id = ?`, messageID).Scan(&deleted); err == nil && deleted != 0 {
		return false, nil
	}
	var one int
	err := s.rd().QueryRow(
		`SELECT 1 FROM reactions WHERE message_id=? AND fingerprint=? AND emoji=?`,
		messageID, fingerprint, emoji,
	).Scan(&one)
	if err == nil {
		_, derr := s.db.Exec(
			`DELETE FROM reactions WHERE message_id=? AND fingerprint=? AND emoji=?`,
			messageID, fingerprint, emoji)
		s.touchMessage(messageID)
		return false, derr
	}
	if err != sql.ErrNoRows {
		return false, err
	}
	_, ierr := s.db.Exec(
		`INSERT INTO reactions (message_id, fingerprint, emoji) VALUES (?, ?, ?)`,
		messageID, fingerprint, emoji)
	s.touchMessage(messageID)
	return true, ierr
}

// touchMessage bumps a message's updated time so history sync serves its new
// state (reactions live in their own table but ride along with the message).
func (s *Store) touchMessage(id string) {
	_, _ = s.db.Exec(`UPDATE messages SET updated = ? WHERE id = ?`, time.Now().UnixNano(), id)
}

// reactionsForChannel loads all reactions for a channel's messages, grouped as
// messageID -> emoji -> [fingerprints].
func (s *Store) reactionsForChannel(channelID string) (map[string]map[string][]string, error) {
	rows, err := s.rd().Query(
		`SELECT r.message_id, r.emoji, r.fingerprint
		 FROM reactions r JOIN messages m ON m.id = r.message_id
		 WHERE m.channel_id = ?`, channelID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]map[string][]string{}
	for rows.Next() {
		var mid, emoji, fpr string
		if err := rows.Scan(&mid, &emoji, &fpr); err != nil {
			return nil, err
		}
		if out[mid] == nil {
			out[mid] = map[string][]string{}
		}
		out[mid][emoji] = append(out[mid][emoji], fpr)
	}
	return out, rows.Err()
}

// reactionsForMessage is reactionsForChannel for one message: the same shape,
// read off the reactions primary key instead of every reaction in the channel.
// Nil when the message has none, as reactionsForChannel's map lookup gives.
func reactionsForMessage(q querier, messageID string) (map[string][]string, error) {
	rows, err := q.Query(
		`SELECT emoji, fingerprint FROM reactions WHERE message_id = ?`, messageID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out map[string][]string
	for rows.Next() {
		var emoji, fpr string
		if err := rows.Scan(&emoji, &fpr); err != nil {
			return nil, err
		}
		if out == nil {
			out = map[string][]string{}
		}
		out[emoji] = append(out[emoji], fpr)
	}
	return out, rows.Err()
}

// propsEmoji is the fixed set of reactions that count as "props" — the
// celebratory subset, not every emoji (a 😢 is sympathy, not applause). The
// bare ❤ rides along with ❤️ because pickers disagree about the variation
// selector and the two render as the same glyph.
var propsEmoji = []string{"🏆", "⭐", "💯", "❤️", "❤", "👏"}

// PropsTally counts the props each member has RECEIVED in a guild: reactions
// from the set above on messages they authored, keyed by account fingerprint.
// One grouped join resolves messages to the guild through their channel row
// instead of walking channels one by one. fprOf turns a stored sender
// credential into its account fingerprint (identity-layer knowledge the store
// doesn't have) and thereby also collapses a person's devices onto one row.
//
// Every viewer computes this from their own replica, so the totals are
// eventually consistent exactly like the reaction counts they are derived
// from — and there is no authority to trust or distrust: your number is what
// your own history shows.
func (s *Store) PropsTally(guildID string, fprOf func(sender []byte) string) (map[string]int, error) {
	ph := strings.TrimSuffix(strings.Repeat("?,", len(propsEmoji)), ",")
	args := []any{guildID}
	for _, e := range propsEmoji {
		args = append(args, e)
	}
	rows, err := s.rd().Query(
		`SELECT m.sender, COUNT(*)
		 FROM reactions r
		 JOIN messages m ON m.id = r.message_id
		 JOIN channels c ON c.id = m.channel_id
		 WHERE c.guild_id = ? AND m.deleted = 0 AND r.emoji IN (`+ph+`)
		 GROUP BY m.sender`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var sender []byte
		var n int
		if err := rows.Scan(&sender, &n); err != nil {
			return nil, err
		}
		out[fprOf(sender)] += n
	}
	return out, rows.Err()
}

// PropsFor is one member's received-props count — just a read of the tally.
func (s *Store) PropsFor(guildID, fingerprint string, fprOf func(sender []byte) string) (int, error) {
	tally, err := s.PropsTally(guildID, fprOf)
	if err != nil {
		return 0, err
	}
	return tally[fingerprint], nil
}

// FirstSignedSent reports when the earliest message held that carries its
// sender's signature was sent (UnixNano). It reads every row, and is asked
// once per account (app/unsignedrule.go).
func (s *Store) FirstSignedSent(sender []byte) (int64, bool, error) {
	var at sql.NullInt64
	err := s.rd().QueryRow(
		`SELECT MIN(sent) FROM messages WHERE sender = ? AND sig IS NOT NULL AND unverified = 0 AND deleted = 0 AND sent > 0`,
		sender).Scan(&at)
	if err != nil {
		return 0, false, err
	}
	return at.Int64, at.Valid, nil
}

// MessageByID loads a single message (with reactions) for post-reaction refresh.
func (s *Store) MessageByID(id string) (domain.Message, bool, error) {
	if err := s.failAt(OpReadMessage); err != nil {
		return domain.Message{}, false, fmt.Errorf("store: read message: %w", err)
	}
	return s.messageByID(s.db, id)
}

func (s *Store) messageByID(q querier, id string) (domain.Message, bool, error) {
	var m domain.Message
	var enc, nonceB []byte
	var sent int64
	var deleted int
	var edited, pinned, expired, unverified, unprotected int
	err := q.QueryRow(
		`SELECT id, channel_id, sender, name, kind, reply_to, dir, deleted, edited, pinned, expired, content_enc, nonce, sent, sig, unverified, EXISTS(SELECT 1 FROM unprotected_messages u WHERE u.message_id = messages.id)
		 FROM messages WHERE id = ?`, id,
	).Scan(&m.ID, &m.ChannelID, &m.Sender, &m.Name, &m.Kind, &m.ReplyTo, &m.Dir, &deleted, &edited, &pinned, &expired, &enc, &nonceB, &sent, &m.Sig, &unverified, &unprotected)
	if err == sql.ErrNoRows {
		return domain.Message{}, false, nil
	}
	if err != nil {
		return domain.Message{}, false, err
	}
	m.Edited = edited != 0
	m.Pinned = pinned != 0
	m.Expired = expired != 0
	m.Unverified = unverified != 0
	m.Unprotected = unprotected != 0
	if deleted != 0 {
		m.Deleted = true
	} else if content, oerr := s.open(enc, nonceB); oerr == nil {
		m.Content = content
	}
	m.Sent = time.Unix(0, sent).UTC()
	if m.Reactions, err = reactionsForMessage(q, m.ID); err != nil {
		return domain.Message{}, false, err
	}
	return m, true, nil
}

// TogglePinned flips a message's pinned flag. Any guild member may pin (the
// action itself arrives over the authenticated encrypted channel). A deleted
// message is not pinned again: its delete unpinned it.
func (s *Store) TogglePinned(id string) (bool, error) {
	var pinned, deleted int
	err := s.rd().QueryRow(`SELECT pinned, deleted FROM messages WHERE id = ?`, id).Scan(&pinned, &deleted)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if deleted != 0 {
		return false, nil
	}
	newVal := 1 - pinned
	if _, err := s.db.Exec(`UPDATE messages SET pinned = ?, updated = ? WHERE id = ?`, newVal, time.Now().UnixNano(), id); err != nil {
		return false, err
	}
	return newVal == 1, nil
}

// ---- saved messages (bookmarks) ----
// Purely local, deliberately: a bookmark is the reader's business, so it never
// rides any wire. The familiar shape of this is a "Saved Messages" pile; the
// prior workaround here (forward-to-Notes) lost the jump-back link.

func (s *Store) BookmarkMessage(messageID, channelID string) error {
	_, err := s.db.Exec(
		`INSERT INTO saved_messages (message_id, channel_id, at) VALUES (?, ?, ?)
		 ON CONFLICT(message_id) DO UPDATE SET at = excluded.at`,
		messageID, channelID, time.Now().Unix())
	return err
}

func (s *Store) UnbookmarkMessage(messageID string) error {
	_, err := s.db.Exec(`DELETE FROM saved_messages WHERE message_id = ?`, messageID)
	return err
}

func (s *Store) MessageIsBookmarked(messageID string) bool {
	var n int
	err := s.rd().QueryRow(
		`SELECT COUNT(1) FROM saved_messages WHERE message_id = ?`, messageID).Scan(&n)
	return err == nil && n > 0
}

// SavedMessages returns the bookmarked messages, most recently saved first.
// A bookmark whose message has since been deleted (or belongs to a guild the
// user left) simply doesn't join — stale rows are pruned as they're noticed.
func (s *Store) BookmarkedMessages() ([]domain.Message, error) {
	rows, err := s.rd().Query(
		`SELECT m.id, m.channel_id, m.sender, m.name, m.kind, m.reply_to, m.dir, m.edited, m.pinned, m.content_enc, m.nonce, m.sent
		 FROM saved_messages sv JOIN messages m ON m.id = sv.message_id
		 WHERE m.deleted = 0 AND m.id NOT IN (SELECT message_id FROM hidden_messages WHERE hidden = 1) ORDER BY sv.at DESC LIMIT 200`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []domain.Message
	for rows.Next() {
		var m domain.Message
		var enc, nonceB []byte
		var sent int64
		var edited, pinned int
		if err := rows.Scan(&m.ID, &m.ChannelID, &m.Sender, &m.Name, &m.Kind, &m.ReplyTo, &m.Dir, &edited, &pinned, &enc, &nonceB, &sent); err != nil {
			return nil, err
		}
		content, err := s.open(enc, nonceB)
		if err != nil {
			continue
		}
		m.Content = content
		m.Edited = edited != 0
		m.Pinned = pinned != 0
		m.Sent = time.Unix(0, sent).UTC()
		out = append(out, m)
	}
	return out, rows.Err()
}

// InboxHit is one message the inbox scan thinks concerns you, plus the one
// thing SQL could decide that Go could not cheaply re-derive: whether it is a
// reply to something you wrote.
type InboxHit struct {
	domain.Message
	RepliesToYou bool
	// Mirrored: the row carries a bridge's origin (message_origins). Its
	// @words were written on another network and address nobody here.
	Mirrored bool
}

// newestFirstPage is the keyset condition for one page of a newest-first walk
// ordered by (sent DESC, id ASC), for a table alias prefix such as "m.".
//
// Its shape is chosen for the query planner, not for brevity. The obvious
// spelling, `sent < ? OR (sent = ? AND id > ?)`, and no condition at all on
// the first page, both leave SQLite without a range it can walk
// idx_messages_sent backwards over: it sorted every row older than the cursor
// into a temporary b-tree to hand back 256 of them, once per page, so a scan
// of N pages cost N full sorts. `sent <= ?` always gives it that range — the
// first page bounds at the largest int64 — and the remaining test only
// excludes the rows at the cursor's own instant that were already returned,
// which sorts nothing but a run of equal timestamps.
func newestFirstPage(alias string, curSent int64, curID string) (string, []any) {
	switch {
	case curSent <= 0:
		return ` AND ` + alias + `sent <= ?`, []any{int64(math.MaxInt64)}
	case curID == "":
		// First page under a caller-supplied bound: strictly older.
		return ` AND ` + alias + `sent < ?`, []any{curSent}
	default:
		// Later pages tiebreak on id so same-nanosecond rows can't slip
		// between two pages.
		return ` AND ` + alias + `sent <= ? AND (` + alias + `sent < ? OR ` + alias + `id > ?)`,
			[]any{curSent, curSent, curID}
	}
}

// InboxCandidates walks history newest-first and returns the messages that
// either reply to something you sent or contain one of `terms` in the body.
//
// It is a CANDIDATE scan, not the answer. The terms are matched as plain
// case-insensitive substrings here, and the caller applies the real rule — word
// boundaries, whether a role name counts in the guild the message landed in —
// because that rule needs the roster and the roster is not the store's business.
// A substring pre-filter that over-matches is cheap; one that under-matches
// would silently lose a mention, so this side is deliberately the generous one.
//
// The reply test is the interesting half: it runs in SQL as an EXISTS against
// the messages primary key, so "was this a reply to me" costs an index lookup
// per candidate row rather than a second pass in Go. The rest is the same
// bounded decrypt-and-scan as SearchMessages, for the same reason — there is no
// index over message bodies and there deliberately never will be.
//
// afterNano bounds the scan at the old end, which is what makes the unread
// count cheap in the steady state: the caller passes the moment it last looked.
func (s *Store) InboxCandidates(self []byte, terms []string, beforeNano, afterNano int64, limit int) ([]InboxHit, error) {
	if len(self) == 0 {
		return nil, nil
	}
	if limit <= 0 {
		limit = 50
	}
	needles := make([]string, 0, len(terms))
	for _, t := range terms {
		if t = strings.ToLower(strings.TrimSpace(t)); t != "" {
			needles = append(needles, t)
		}
	}

	// m.unverified = 0: a row nobody proved (it came unsigned through another
	// member's history) addresses nobody, by name, by reply or by alert word.
	where := `m.deleted = 0 AND m.kind = '' AND m.unverified = 0 AND m.sender <> ? ` + "AND m.id NOT IN (SELECT message_id FROM hidden_messages WHERE hidden = 1)"
	args := []any{self}
	if afterNano > 0 {
		where += ` AND m.sent > ?`
		args = append(args, afterNano)
	}

	var out []InboxHit
	curSent, curID := beforeNano, ""
	const batch = 256
	const maxScan = 20000
	for scanned := 0; len(out) < limit && scanned < maxScan; {
		q := `SELECT m.id, m.channel_id, m.sender, m.name, m.kind, m.reply_to, m.dir,
		             m.deleted, m.edited, m.pinned, m.content_enc, m.nonce, m.sent,
		             (m.reply_to <> '' AND EXISTS(
		                 SELECT 1 FROM messages p WHERE p.id = m.reply_to AND p.sender = ?)),
		             EXISTS(SELECT 1 FROM message_origins o WHERE o.id = m.id)
		 FROM messages m WHERE ` + where
		pageArgs := append([]any{self}, args...)
		clause, cargs := newestFirstPage("m.", curSent, curID)
		q += clause
		pageArgs = append(pageArgs, cargs...)
		q += ` ORDER BY m.sent DESC, m.id ASC LIMIT ?`
		pageArgs = append(pageArgs, batch)

		rows, err := s.rd().Query(q, pageArgs...)
		if err != nil {
			return nil, err
		}
		fetched := 0
		for rows.Next() && len(out) < limit && scanned < maxScan {
			fetched++
			var m domain.Message
			var enc, nonceB []byte
			var sent int64
			var deleted, edited, pinned, replied, mirrored int
			if err := rows.Scan(&m.ID, &m.ChannelID, &m.Sender, &m.Name, &m.Kind, &m.ReplyTo, &m.Dir,
				&deleted, &edited, &pinned, &enc, &nonceB, &sent, &replied, &mirrored); err != nil {
				rows.Close()
				return nil, err
			}
			curSent, curID = sent, m.ID
			scanned++
			content, err := s.open(enc, nonceB)
			if err != nil {
				continue // an undecryptable row is skipped, never fatal
			}
			hit := replied != 0
			if !hit {
				lower := strings.ToLower(content)
				for _, n := range needles {
					if strings.Contains(lower, n) {
						hit = true
						break
					}
				}
			}
			if !hit {
				continue
			}
			m.Content = content
			m.Edited = edited != 0
			m.Pinned = pinned != 0
			m.Sent = time.Unix(0, sent).UTC()
			out = append(out, InboxHit{Message: m, RepliesToYou: replied != 0, Mirrored: mirrored != 0})
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
		if fetched < batch {
			break // history exhausted
		}
	}
	return out, nil
}

// SearchFilter optionally narrows SearchMessages. The zero value matches
// everything. Every field describes metadata the schema stores in the clear,
// so the narrowing happens in SQL — before any row is decrypted. The fields
// mirror the operators frontend/src/lib/search.js parses (from:, in:,
// before:, after:), so the bridge can hand them straight through.
type SearchFilter struct {
	// FromSender is a case-insensitive substring of the sender's display name
	// (SQLite's lower(), so the folding is ASCII-only).
	FromSender string
	// InChannel is a channel id, or a channel name (leading '#' ignored).
	InChannel string
	// BeforeUnix and AfterUnix bound sent strictly, in Unix nanoseconds (the
	// resolution of the sent column). BeforeUnix doubles as a keyset cursor:
	// pass the oldest hit's Sent.UnixNano() back in to fetch the next page.
	BeforeUnix int64
	AfterUnix  int64
}

// SearchMessages scans stored messages for a case-insensitive substring
// match, newest first, up to limit. Search runs entirely locally over the
// user's own (at-rest-encrypted) history — no server ever sees the query.
// An optional SearchFilter narrows the scan in SQL before anything is
// decrypted.
//
// Why this is a scan and not an index: this build's SQLite ships FTS5, and a
// contentless (content=”) virtual table keyed by message id — fed from the
// plaintext SaveMessage/UpdateContent briefly hold — would make queries
// instant. But an FTS index stores every token of every message (the full
// vocabulary plus positions), which is recoverable plaintext, and this
// database file is not encrypted as a whole: at-rest privacy comes only from
// the sealed content_enc column (see the package comment). Writing such an
// index next to it would hand a stolen database most of every message and
// quietly void "a stolen database file yields no readable messages". Until
// the file itself is sealed (SQLCipher-style), search stays decrypt-and-scan,
// and the effort here goes into bounding the scan instead: clear-text filters
// are pushed into WHERE, and decryption proceeds in keyset-paged batches
// under a hard per-call budget.
func (s *Store) SearchMessages(query string, limit int, filter ...SearchFilter) ([]domain.Message, error) {
	if limit <= 0 {
		limit = 50
	}
	var f SearchFilter
	if len(filter) > 0 {
		f = filter[0]
	}
	// An empty needle is a legitimate query: "everything from Bilal" is a whole
	// thought, and the WHERE clause below is what answers it. It used to return
	// nil here, which is why a bare operator answered "0 results" — the panel
	// offers `from:` and `has:` as chips and types the prefix for you, so
	// following that affordance had to lead somewhere. With no filter either it
	// means "the newest page of history", bounded by the same scan budget as
	// any other query; the caller decides whether that is a question worth
	// asking (the search box refuses to ask it).

	where := `deleted = 0 AND kind = '' AND id NOT IN (SELECT message_id FROM hidden_messages WHERE hidden = 1)`
	var args []any
	if f.FromSender != "" {
		where += ` AND instr(lower(name), ?) > 0`
		args = append(args, strings.ToLower(f.FromSender))
	}
	if f.InChannel != "" {
		where += ` AND (channel_id = ? OR channel_id IN (SELECT id FROM channels WHERE lower(name) = ?))`
		args = append(args, f.InChannel, strings.ToLower(strings.TrimPrefix(f.InChannel, "#")))
	}
	if f.AfterUnix > 0 {
		where += ` AND sent > ?`
		args = append(args, f.AfterUnix)
	}

	// Arabic is matched however it was spelled: alef forms, alef maqsura and
	// ya, ta marbuta and ha, with or without tashkeel (internal/textnorm).
	// Both sides are folded here, at match time, so nothing stored changes.
	needle := textnorm.NewNeedle(query)
	var out []domain.Message

	// Keyset cursor: the strictly-descending (sent, id) position of the last
	// row examined, seeded by BeforeUnix. Each page fetches (and decrypts) at
	// most batch rows; maxScan caps the decryption work of one call, so a
	// query with no matches in an enormous history returns bounded-late
	// instead of grinding through everything — the caller resumes deeper via
	// BeforeUnix if it wants more.
	curSent, curID := f.BeforeUnix, ""
	const batch = 256     // rows fetched and decrypted per page
	const maxScan = 20000 // decryption budget per call
	for scanned := 0; len(out) < limit && scanned < maxScan; {
		q := `SELECT id, channel_id, sender, name, kind, reply_to, dir, deleted, edited, pinned, content_enc, nonce, sent
		 FROM messages WHERE ` + where
		pageArgs := append([]any{}, args...)
		clause, cargs := newestFirstPage("", curSent, curID)
		q += clause
		pageArgs = append(pageArgs, cargs...)
		q += ` ORDER BY sent DESC, id ASC LIMIT ?`
		pageArgs = append(pageArgs, batch)

		rows, err := s.rd().Query(q, pageArgs...)
		if err != nil {
			return nil, err
		}
		fetched := 0
		for rows.Next() && len(out) < limit && scanned < maxScan {
			fetched++
			var m domain.Message
			var enc, nonceB []byte
			var sent int64
			var deleted, edited, pinned int
			if err := rows.Scan(&m.ID, &m.ChannelID, &m.Sender, &m.Name, &m.Kind, &m.ReplyTo, &m.Dir, &deleted, &edited, &pinned, &enc, &nonceB, &sent); err != nil {
				rows.Close()
				return nil, err
			}
			curSent, curID = sent, m.ID
			scanned++
			content, err := s.open(enc, nonceB)
			if err != nil {
				continue // skip undecryptable rows rather than abort the search
			}
			if !needle.Contains(content) {
				continue
			}

			m.Content = content
			m.Edited = edited != 0
			m.Pinned = pinned != 0
			m.Sent = time.Unix(0, sent).UTC()
			out = append(out, m)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
		if fetched < batch {
			break // history exhausted
		}
	}
	return out, nil
}

// UpdateContent replaces a message's (encrypted) content, but only if bySender
// authored it. Marks the message edited. Returns whether a row changed.
//
// newSig is the author's re-signature over the row as it will now read, or nil
// when the editing client did not send one (an older peer). The row's old
// signature covered the old body and cannot survive the edit either way, so it
// is replaced rather than left standing: a stale signature is worse than none,
// because every peer downstream would refuse the row rather than merely
// disbelieve it. A row that ends up with no signature is not marked unverified —
// the edit itself arrived authenticated, on the live lane or from a trusted sync
// source, which is a different question from who wrote the words.
// setDir distinguishes "this edit did not mention the direction" from "this
// edit set it back to per-line": both arrive as an empty newDir, and only one
// of them should overwrite what is stored.
func (s *Store) UpdateContent(id string, bySender []byte, newContent string, newSig []byte, newDir string, setDir bool) (bool, error) {
	if err := s.failAt(OpEdit); err != nil {
		return false, fmt.Errorf("store: edit: %w", err)
	}
	var sender, oldEnc, oldNonce []byte
	var sent int64
	err := s.rd().QueryRow(`SELECT sender, content_enc, nonce, sent FROM messages WHERE id = ?`, id).Scan(&sender, &oldEnc, &oldNonce, &sent)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if len(bySender) == 0 || string(sender) != string(bySender) {
		return false, nil
	}
	var nonce [nonceSize]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return false, err
	}
	sealed := secretbox.Seal(nil, []byte(newContent), &nonce, &s.key)
	q := `UPDATE messages SET content_enc = ?, nonce = ?, edited = 1, updated = ?, sig = ?, unverified = 0`
	args := []any{sealed, nonce[:], time.Now().UnixNano(), nilIfEmpty(newSig)}
	if setDir {
		q += `, dir = ?`
		args = append(args, domain.ValidDir(newDir))
	}
	q += ` WHERE id = ?`
	args = append(args, id)
	// The new body and its blob references are written together.
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit
	if _, err := tx.Exec(q, args...); err != nil {
		return false, err
	}
	if old, oerr := s.open(oldEnc, oldNonce); oerr == nil {
		_ = s.recordVersion(tx, id, old, sent, newContent, time.Now().UnixNano())
	}
	if err := noteBlobRefs(tx, id, sender, newContent); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

// MarkDeleted tombstones a message. The author may always delete their own; a
// moderator (force=true, decided by the caller from ManageMessages) may delete
// anyone's. Returns the deleted message and whether a row changed.
func (s *Store) MarkDeleted(id string, bySender []byte, force bool) (domain.Message, bool, error) {
	return s.markDeleted(id, bySender, force, false)
}

// MarkDisappeared tombstones a message whose disappearing timer ran out on
// this device, labels it "disappeared" and unpins it, in the same write. The
// tombstone keeps its deadline only when the row was live and proven when it
// expired: the unstamped-attachment sweep reads such a tombstone as the
// sender's record of the timer they had on, and a deleted row's proof is not
// kept (the delete clears the mark along with the signature).
func (s *Store) MarkDisappeared(id string) (domain.Message, bool, error) {
	return s.markDeleted(id, nil, true, true)
}

func (s *Store) markDeleted(id string, bySender []byte, force, expire bool) (domain.Message, bool, error) {
	var m domain.Message
	var chID string
	var sent int64
	err := s.rd().QueryRow(
		`SELECT channel_id, sender, sent FROM messages WHERE id = ?`, id,
	).Scan(&chID, &m.Sender, &sent)
	if err == sql.ErrNoRows {
		return domain.Message{}, false, nil
	}
	if err != nil {
		return domain.Message{}, false, err
	}
	if !force && (len(bySender) == 0 || string(m.Sender) != string(bySender)) {
		return domain.Message{}, false, nil // not the author and not a moderator
	}
	// The signature dies with the body it covered. Keeping it would make every
	// tombstone a record that fails verification on the next peer to receive it,
	// which is how deletes would stop propagating. The pin goes with the message.
	q := `UPDATE messages SET deleted = 1, updated = ?, sig = NULL, unverified = 0, pinned = 0 WHERE id = ?`
	if expire {
		// The CASE reads the row as it was before this write. A row expired a
		// second time (the core's sweeper and the view can both reach it)
		// keeps what the first expiry decided.
		q = `UPDATE messages SET deleted = 1, updated = ?, sig = NULL, unverified = 0, expired = 1, pinned = 0,
		 expires = CASE WHEN expired = 1 OR (deleted = 0 AND unverified = 0) THEN expires ELSE 0 END WHERE id = ?`
	}
	tx, err := s.db.Begin()
	if err != nil {
		return domain.Message{}, false, err
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit
	if _, err := tx.Exec(q, time.Now().UnixNano(), id); err != nil {
		return domain.Message{}, false, err
	}
	if err := dropRemnants(tx, id); err != nil {
		return domain.Message{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return domain.Message{}, false, err
	}
	m.ID = id
	m.ChannelID = chID
	m.Deleted = true
	m.Sent = time.Unix(0, sent).UTC()
	return m, true, nil
}

// dropRemnants removes what a message leaves beside its row when it is deleted
// for everyone or expires: its earlier versions, the reactions to it, the
// receipts for it, this device's bookmark of it and any hide of it (a
// tombstone needs no hide). The pin is a column of the row and is cleared by
// the caller's own update.
func dropRemnants(q querier, id string) error {
	for _, stmt := range []string{
		`DELETE FROM hidden_messages WHERE message_id = ?`,
		`DELETE FROM reactions WHERE message_id = ?`,
		`DELETE FROM msg_receipts WHERE message_id = ?`,
		`DELETE FROM saved_messages WHERE message_id = ?`,
	} {
		if _, err := q.Exec(stmt, id); err != nil {
			return fmt.Errorf("store: drop remnants: %w", err)
		}
	}
	// A panel anchored here goes with it (panels.go).
	if err := dropPanel(q, id); err != nil {
		return err
	}
	return dropVersions(q, id)
}

// EraseContent overwrites a message's stored body with an encrypted empty
// string — a REAL delete, for DMs. Once erased there is nothing left to recover
// in-app on either side (both honest clients run this when they process the
// delete). The row survives as a tombstone (deleted=1) so the "deleted" marker
// can still show; only the content is gone.
func (s *Store) EraseContent(id string) error {
	var nonce [nonceSize]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return err
	}
	sealed := secretbox.Seal(nil, []byte(""), &nonce, &s.key)
	_, err := s.db.Exec(
		`UPDATE messages SET content_enc = ?, nonce = ? WHERE id = ?`,
		sealed, nonce[:], id,
	)
	if err != nil {
		return err
	}
	if err := forgetRefusedTx(s.db, `message_id = ?`, id); err != nil {
		return err
	}
	return dropVersions(s.db, id)
}

// MessageContent returns one message's decrypted body (empty if the row is
// missing or its content was erased). Used to let a moderator reveal a
// soft-deleted guild message's original text.
func (s *Store) MessageContent(id string) (string, error) {
	var enc, nonceB []byte
	err := s.rd().QueryRow(`SELECT content_enc, nonce FROM messages WHERE id = ?`, id).Scan(&enc, &nonceB)
	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return s.open(enc, nonceB)
}

// CheckpointDeletes writes the write-ahead log back into the database and
// truncates it, after a batch of deletes. Until then the log holds the pages
// as they were before the batch, the erased bodies' sealed copies with them,
// and the database file holds its own old copies of the pages.
//
// The checkpoint runs on the one writer connection, and a TRUNCATE checkpoint
// waits for every reader to leave the old snapshot. Under the store's usual
// five-second busy timeout one open read held every write for five seconds,
// so the checkpoint waits at most checkpointWait and then gives up; the work
// left over is tried again in the background, a few times over about a
// minute (checkpointRetries), each try bounded the same way. Past that it is
// done by the next batch's checkpoint, or by SQLite's own automatic
// checkpoint as the log grows. A one-time batch (ClearDeletedBodies at
// start-up) may have no next batch for a long while.
func (s *Store) CheckpointDeletes() {
	if !s.checkpoint() {
		s.retryCheckpoint()
	}
}

// checkpoint runs one bounded TRUNCATE checkpoint and reports whether it
// finished: the whole log written back and truncated.
func (s *Store) checkpoint() bool {
	ctx := context.Background()
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return false
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, fmt.Sprintf(`PRAGMA busy_timeout=%d`, checkpointWait.Milliseconds())); err != nil {
		return false
	}
	var busy, logPages, done int
	err = conn.QueryRowContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&busy, &logPages, &done)
	_, _ = conn.ExecContext(ctx, `PRAGMA busy_timeout=5000`)
	return err == nil && busy == 0
}

// retryCheckpoint starts the background retries, unless they are already
// running or the store is closing.
func (s *Store) retryCheckpoint() {
	s.ckptMu.Lock()
	defer s.ckptMu.Unlock()
	if s.closed || s.ckptRetrying {
		return
	}
	s.ckptRetrying = true
	s.bg.Add(1)
	go func() {
		defer s.bg.Done()
		defer func() {
			s.ckptMu.Lock()
			s.ckptRetrying = false
			s.ckptMu.Unlock()
		}()
		wait := checkpointRetryFirst
		for i := 0; i < checkpointRetries; i++ {
			t := time.NewTimer(wait)
			select {
			case <-s.closing:
				t.Stop()
				return
			case <-t.C:
			}
			if s.checkpoint() {
				return
			}
			wait *= 2
		}
	}()
}

// checkpointWait bounds how long CheckpointDeletes holds the writer while a
// reader finishes.
const checkpointWait = 50 * time.Millisecond

// A checkpoint that gave up is tried again checkpointRetries times, the first
// after checkpointRetryFirst and each wait twice the one before (1 s to 32 s,
// about a minute in all). Variables so the tests can shorten them.
var (
	checkpointRetries    = 6
	checkpointRetryFirst = time.Second
)

// PurgeDeletedContent permanently erases the retained body of every soft-deleted
// message (guild deletes keep content for moderator reveal). Returns how many
// rows were scrubbed. This is the "empty trash" action: after it, "Show
// original" has nothing left to show. channelIDs scopes it to a guild's
// channels; empty scopes it to the whole device.
func (s *Store) PurgeDeletedContent(channelIDs []string) (int, error) {
	var nonce [nonceSize]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return 0, err
	}
	sealed := secretbox.Seal(nil, []byte(""), &nonce, &s.key)

	q := `UPDATE messages SET content_enc = ?, nonce = ? WHERE deleted = 1`
	args := []any{sealed, nonce[:]}
	if len(channelIDs) > 0 {
		ph := make([]string, len(channelIDs))
		for i, id := range channelIDs {
			ph[i] = "?"
			args = append(args, id)
		}
		q += ` AND channel_id IN (` + strings.Join(ph, ",") + `)`
	}
	res, err := s.db.Exec(q, args...)
	if err != nil {
		return 0, err
	}
	if err := forgetRefusedTx(s.db, `message_id IN (SELECT id FROM messages WHERE deleted = 1)`); err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	if n > 0 {
		s.CheckpointDeletes()
	}
	return int(n), nil
}

// ClearDeletedBodies erases the body still held at rest by every deleted row
// outside keepChannels, and returns how many rows it cleared. It works in
// batches of at most pruneBatch rows, one transaction each, so the single
// connection is given back between them. A cleared body is the sealed empty
// string, as EraseContent writes, and is not matched again: the loop ends on
// its own. Once anything was cleared the log is written back, as after any
// batch of deletes (CheckpointDeletes).
//
// Before a body is erased, the blobs it names are recorded under its row in
// the blob index, whether or not the backfill has reached that row yet, so
// ReleaseErasedBlobs can let them go once the index is complete.
func (s *Store) ClearDeletedBodies(keepChannels []string) (int, error) {
	total := 0
	for {
		n, err := s.clearDeletedBodiesChunk(keepChannels, pruneBatch)
		total += n
		// A batch can stop short of pruneBatch at the byte bound, so only an
		// empty one ends the loop.
		if err != nil || n == 0 {
			if total > 0 {
				s.CheckpointDeletes()
			}
			return total, err
		}
	}
}

func (s *Store) clearDeletedBodiesChunk(keepChannels []string, limit int) (int, error) {
	var nonce [nonceSize]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return 0, err
	}
	sealed := secretbox.Seal(nil, []byte(""), &nonce, &s.key)
	// A sealed empty body is exactly secretbox.Overhead bytes long, so a row
	// still holding words is told apart without opening it.
	where := `deleted = 1 AND length(content_enc) > ?`
	args := []any{secretbox.Overhead}
	if len(keepChannels) > 0 {
		ph := make([]string, len(keepChannels))
		for i, id := range keepChannels {
			ph[i] = "?"
			args = append(args, id)
		}
		where += ` AND channel_id NOT IN (` + strings.Join(ph, ",") + `)`
	}
	args = append(args, limit)
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit
	rows, err := tx.Query(`SELECT id, content_enc, nonce FROM messages WHERE `+where+` LIMIT ?`, args...)
	if err != nil {
		return 0, fmt.Errorf("store: clear deleted bodies: %w", err)
	}
	type held struct {
		id         string
		enc, nonce []byte
	}
	var batch []held
	size := 0
	for rows.Next() {
		var h held
		if err := rows.Scan(&h.id, &h.enc, &h.nonce); err != nil {
			rows.Close()
			return 0, err
		}
		batch = append(batch, h)
		// The same byte bound as a backfill batch: the bodies are opened.
		if size += len(h.enc); size >= blobRefsBatchBytes {
			break
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	for _, h := range batch {
		if body, err := s.open(h.enc, h.nonce); err == nil {
			if err := insertBlobRefs(tx, h.id, nil, BlobIDsIn(body)); err != nil {
				return 0, err
			}
		}
		if _, err := tx.Exec(`UPDATE messages SET content_enc = ?, nonce = ? WHERE id = ?`, sealed, nonce[:], h.id); err != nil {
			return 0, fmt.Errorf("store: clear deleted bodies: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return len(batch), nil
}

// PruneMessagesBefore deletes messages in the given channels sent before cutoff
// (UnixNano), and returns how many rows went.
//
// Two carve-outs, both of which are an explicit "keep this" from a person:
// pinned messages, which the guild decided to keep, and saved messages, which
// this device's owner decided to keep. A retention policy is housekeeping for
// the messages nobody marked; silently eating the ones somebody deliberately
// kept would make the feature untrustworthy the first time it happened.
//
// Reactions are removed in the same transaction because nothing in this schema
// cascades — an orphaned reaction row would otherwise outlive its message
// forever. Attachments are not touched here: they are a size-bounded cache
// keyed by blob id and evicted by last use (see putAttachment), so a blob whose
// last referent just went is simply the next thing evicted under pressure, and
// deleting it eagerly would also drop a blob still referenced from a channel
// with a longer policy.
// pruneBatch bounds one delete transaction. The store runs on a single
// connection, so an unbounded first sweep over a long history would hold it for
// the whole delete and stall every read the UI makes behind it. Batching gives
// those reads the connection back between chunks; the caller loops.
const pruneBatch = 2000

func (s *Store) PruneMessagesBefore(channelIDs []string, cutoff int64) (int, error) {
	if len(channelIDs) > 0 {
		ph := strings.TrimSuffix(strings.Repeat("?,", len(channelIDs)), ",")
		args := make([]any, 0, len(channelIDs)+1)
		for _, id := range channelIDs {
			args = append(args, id)
		}
		if err := forgetRefusedTx(s.db, `channel_id IN (`+ph+`) AND sent < ?`, append(args, cutoff)...); err != nil {
			return 0, err
		}
	}
	total := 0
	for {
		n, err := s.pruneMessagesChunk(channelIDs, cutoff)
		if err != nil {
			return total, err
		}
		total += n
		if n < pruneBatch {
			if total > 0 {
				s.CheckpointDeletes()
			}
			return total, nil
		}
	}
}

func (s *Store) pruneMessagesChunk(channelIDs []string, cutoff int64) (int, error) {
	if len(channelIDs) == 0 {
		return 0, nil
	}
	ph := make([]string, len(channelIDs))
	args := []any{}
	for i, id := range channelIDs {
		ph[i] = "?"
		args = append(args, id)
	}
	in := strings.Join(ph, ",")
	// One id list, computed once and reused by both statements, so the reaction
	// delete and the message delete cannot disagree about which rows go. The
	// index this rides is idx_messages_channel(channel_id, sent), which makes it
	// a range scan over exactly the doomed rows rather than a table scan.
	victims := `SELECT id FROM messages
		    WHERE channel_id IN (` + in + `) AND sent < ? AND pinned = 0
		      AND id NOT IN (SELECT message_id FROM saved_messages)
		    LIMIT ?`
	args = append(args, cutoff, pruneBatch)

	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit

	if _, err := tx.Exec(`DELETE FROM hidden_messages WHERE message_id IN (`+victims+`)`, args...); err != nil {
		return 0, fmt.Errorf("store: prune hidden: %w", err)
	}
	if _, err := tx.Exec(`DELETE FROM reactions WHERE message_id IN (`+victims+`)`, args...); err != nil {
		return 0, fmt.Errorf("store: prune reactions: %w", err)
	}
	if _, err := tx.Exec(`DELETE FROM msg_receipts WHERE message_id IN (`+victims+`)`, args...); err != nil {
		return 0, fmt.Errorf("store: prune receipts: %w", err)
	}
	if _, err := tx.Exec(`DELETE FROM message_versions WHERE message_id IN (`+victims+`)`, args...); err != nil {
		return 0, fmt.Errorf("store: prune versions: %w", err)
	}
	if err := dropPanelsWhere(tx, victims, args...); err != nil {
		return 0, err
	}
	// A pruned row names no blob any more; the blob itself stays a cached,
	// evictable entry, as before.
	if _, err := tx.Exec(`DELETE FROM blob_refs WHERE message_id IN (`+victims+`)`, args...); err != nil {
		return 0, fmt.Errorf("store: prune blob refs: %w", err)
	}
	res, err := tx.Exec(`DELETE FROM messages WHERE id IN (`+victims+`)`, args...)
	if err != nil {
		return 0, fmt.Errorf("store: prune messages: %w", err)
	}
	n, _ := res.RowsAffected()
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("store: prune commit: %w", err)
	}
	return int(n), nil
}

// SetPinned sets a message's pinned flag outright. TogglePinned is the right
// call for a user clicking "pin"; this is for a restore, where flipping a flag
// would mean running the same archive twice undid itself.
func (s *Store) SetPinned(id string, pinned bool) error {
	v := 0
	if pinned {
		v = 1
	}
	_, err := s.db.Exec(`UPDATE messages SET pinned = ? WHERE id = ?`, v, id)
	return err
}

// AddReaction records one reaction if it is not already there. Idempotent, for
// the same reason SetPinned exists: ToggleReaction would remove it on a second
// pass over the same archive.
func (s *Store) AddReaction(messageID, fingerprint, emoji string) error {
	_, err := s.db.Exec(
		`INSERT INTO reactions (message_id, fingerprint, emoji) VALUES (?, ?, ?)
		 ON CONFLICT(message_id, fingerprint, emoji) DO NOTHING`,
		messageID, fingerprint, emoji)
	return err
}

// SavedMessageIDs lists every bookmarked message id. Unlike BookmarkedMessages
// this joins nothing and caps nothing — an archive has to carry the whole set,
// including bookmarks whose message is soft-deleted, or a restore would quietly
// drop them.
func (s *Store) SavedMessageIDs() (map[string]bool, error) {
	rows, err := s.rd().Query(`SELECT message_id FROM saved_messages`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

// SaveBookmark records a bookmark without touching the message. Used by an
// archive restore, where the message is written separately (and may already be
// present). Idempotent.
func (s *Store) SaveBookmark(messageID, channelID string, at int64) error {
	_, err := s.db.Exec(
		`INSERT INTO saved_messages (message_id, channel_id, at) VALUES (?, ?, ?)
		 ON CONFLICT(message_id) DO NOTHING`, messageID, channelID, at)
	return err
}

// AttachmentBlobs returns every cached attachment, for an archive that opted
// into carrying them. This is a CACHE, not a record: it is bounded and evicted
// by least-recent use, so what comes back is whatever survived, never a
// guarantee of every file ever shared.
func (s *Store) AttachmentBlobs() (map[string][]byte, error) {
	rows, err := s.rd().Query(`SELECT blob_id, ct FROM attachments`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]byte{}
	for rows.Next() {
		var id string
		var ct []byte
		if err := rows.Scan(&id, &ct); err != nil {
			return nil, err
		}
		out[id] = ct
	}
	return out, rows.Err()
}

// SetSetting stores a key/value app setting (e.g. the display name).
func (s *Store) SetSetting(key, value string) error {
	if err := s.failAt(OpSetSetting); err != nil {
		return fmt.Errorf("store: set setting: %w", err)
	}
	_, err := s.db.Exec(
		`INSERT INTO settings (key, value) VALUES (?, ?)
		 ON CONFLICT(key) DO UPDATE SET value = excluded.value`,
		key, value,
	)
	if err != nil {
		return fmt.Errorf("store: set setting: %w", err)
	}
	return nil
}

// DeleteSetting removes a stored setting. Absent is not an error.
func (s *Store) DeleteSetting(key string) error {
	if _, err := s.db.Exec(`DELETE FROM settings WHERE key = ?`, key); err != nil {
		return fmt.Errorf("store: delete setting: %w", err)
	}
	return nil
}

// GetSetting returns a stored setting, or "" if unset.
func (s *Store) GetSetting(key string) (string, error) {
	var v string
	err := s.rd().QueryRow(`SELECT value FROM settings WHERE key = ?`, key).Scan(&v)
	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("store: get setting: %w", err)
	}
	return v, nil
}

// ProfileRow is a peer's learned profile as persisted (see app.Profile).
type ProfileRow struct {
	Fingerprint, Name, Status, Emoji, Color, Avatar string
	Banner                                          string
	Presence, Bio                                   string
	Birthday                                        string // "MM-DD" — never a year
	MailboxPub                                      []byte
	Games                                           string // JSON array of games ("" = none)
	Color2, Frame, Effect, Style                    string
}

// SaveProfile upserts a peer's learned profile so display names (and their
// mailbox key) survive restarts instead of living only in memory.
func (s *Store) SaveProfile(p ProfileRow) error {
	_, err := s.db.Exec(
		`INSERT INTO profiles (fingerprint, name, status, emoji, color, avatar, banner, presence, bio, birthday, mailbox_pub, games, color2, frame, effect, style, updated)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(fingerprint) DO UPDATE SET
		   name=excluded.name, status=excluded.status, emoji=excluded.emoji,
		   color=excluded.color, avatar=excluded.avatar, banner=excluded.banner,
		   presence=excluded.presence, bio=excluded.bio,
		   birthday=excluded.birthday, mailbox_pub=excluded.mailbox_pub,
		   games=excluded.games, color2=excluded.color2,
		   frame=excluded.frame, effect=excluded.effect, style=excluded.style, updated=excluded.updated`,
		p.Fingerprint, p.Name, p.Status, p.Emoji, p.Color, p.Avatar, p.Banner, p.Presence, p.Bio, p.Birthday, p.MailboxPub, p.Games, p.Color2, p.Frame, p.Effect, p.Style, time.Now().UnixNano(),
	)
	if err != nil {
		return fmt.Errorf("store: save profile: %w", err)
	}
	return nil
}

// Profiles returns every learned peer profile.
func (s *Store) Profiles() ([]ProfileRow, error) {
	rows, err := s.rd().Query(`SELECT fingerprint, name, status, emoji, color, avatar, banner, presence, bio, birthday, mailbox_pub, games, color2, frame, effect, style FROM profiles`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ProfileRow
	for rows.Next() {
		var p ProfileRow
		if err := rows.Scan(&p.Fingerprint, &p.Name, &p.Status, &p.Emoji, &p.Color, &p.Avatar, &p.Banner, &p.Presence, &p.Bio, &p.Birthday, &p.MailboxPub, &p.Games, &p.Color2, &p.Frame, &p.Effect, &p.Style); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// AdvanceReadState records that the user has read a channel through at
// (UnixMilli), keeping the newest value seen. Reports whether the stored
// cursor actually advanced (false = we already knew a newer read time, e.g.
// a stale marker from another device arriving late).
func (s *Store) AdvanceReadState(channelID string, at int64) (bool, error) {
	res, err := s.db.Exec(
		`INSERT INTO read_state (channel_id, at) VALUES (?, ?)
		 ON CONFLICT(channel_id) DO UPDATE SET at=excluded.at WHERE excluded.at > read_state.at`,
		channelID, at)
	if err != nil {
		return false, fmt.Errorf("store: advance read state: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

// ReadMark returns one channel's read-through time (UnixMilli), 0 for none.
func (s *Store) ReadMark(channelID string) (int64, error) {
	var at int64
	err := s.rd().QueryRow(`SELECT at FROM read_state WHERE channel_id = ?`, channelID).Scan(&at)
	if err == sql.ErrNoRows {
		return 0, nil
	}
	return at, err
}

// CapReadState lowers every read cursor above limit to to (both UnixMilli),
// reporting how many moved. It is the only write that moves a cursor back,
// and exists to repair cursors stamped from a clock running fast.
func (s *Store) CapReadState(limit, to int64) (int64, error) {
	res, err := s.db.Exec(`UPDATE read_state SET at = ? WHERE at > ?`, to, limit)
	if err != nil {
		return 0, fmt.Errorf("store: cap read state: %w", err)
	}
	return res.RowsAffected()
}

// NewestSent returns the newest message send time (UnixNano) per channel;
// channels with no messages map to 0.
func (s *Store) NewestSent(channelIDs []string) (map[string]int64, error) {
	out := make(map[string]int64, len(channelIDs))
	if len(channelIDs) == 0 {
		return out, nil
	}
	ids, err := json.Marshal(channelIDs)
	if err != nil {
		return nil, err
	}
	rows, err := s.rd().Query(
		`SELECT j.value, (SELECT MAX(sent) FROM messages WHERE channel_id = j.value)
		 FROM json_each(?) j`, string(ids))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var sent sql.NullInt64
		if err := rows.Scan(&id, &sent); err != nil {
			return nil, err
		}
		out[id] = sent.Int64
	}
	return out, rows.Err()
}

// DeleteReadState drops the read cursors for channels that no longer exist
// (guild left, channel removed), so the table doesn't accumulate orphans.
func (s *Store) DeleteReadState(channelIDs []string) error {
	for _, id := range channelIDs {
		if _, err := s.db.Exec(`DELETE FROM read_state WHERE channel_id = ?`, id); err != nil {
			return err
		}
	}
	return nil
}

// ReadState returns every channel's read-through time (UnixMilli).
func (s *Store) ReadState() (map[string]int64, error) {
	rows, err := s.rd().Query(`SELECT channel_id, at FROM read_state`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var id string
		var at int64
		if err := rows.Scan(&id, &at); err != nil {
			return nil, err
		}
		out[id] = at
	}
	return out, rows.Err()
}

// CommitRow is one MLS commit in a group's ordered commit log.
type CommitRow struct {
	Epoch  uint64
	Commit []byte
}

// SaveCommit records the MLS commit that produced epoch for a group. The log
// lets reconnecting members replay membership changes they missed (commits must
// apply gaplessly, so without this a missed commit strands them at an old
// epoch). Saving the same epoch twice is a no-op.
func (s *Store) SaveCommit(groupID []byte, epoch uint64, commit []byte) error {
	_, err := s.db.Exec(
		`INSERT INTO mls_commits (group_id, epoch, commit_b, created) VALUES (?, ?, ?, ?)
		 ON CONFLICT(group_id, epoch) DO NOTHING`,
		groupID, int64(epoch), commit, time.Now().UnixNano(),
	)
	if err != nil {
		return fmt.Errorf("store: save commit: %w", err)
	}
	return nil
}

// CommitsAfter returns a group's logged commits with epoch > afterEpoch, in
// ascending epoch order.
func (s *Store) CommitsAfter(groupID []byte, afterEpoch uint64) ([]CommitRow, error) {
	rows, err := s.rd().Query(
		`SELECT epoch, commit_b FROM mls_commits WHERE group_id = ? AND epoch > ? ORDER BY epoch ASC`,
		groupID, int64(afterEpoch),
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CommitRow
	for rows.Next() {
		var r CommitRow
		var epoch int64
		if err := rows.Scan(&epoch, &r.Commit); err != nil {
			return nil, err
		}
		r.Epoch = uint64(epoch)
		out = append(out, r)
	}
	return out, rows.Err()
}

// PruneCommits drops a group's oldest commit-log rows, keeping any row that is
// within the last keepRecent epochs OR newer than notBefore. A row has to be
// past BOTH horizons to go: the count is what bounds the log in a guild that
// churns membership all day, and the age is what stops a quiet guild's short
// log being trimmed to nothing the moment it passes the count. It reports how
// many rows it removed.
//
// The log is a cache, not a record: it exists so a member who missed a commit
// can be bridged without re-joining. What makes trimming it safe is that the
// member who falls behind the horizon is not stranded — the sync answers
// "epoch gap", which routes them to the re-add heal (see heal.go). What makes
// trimming it NECESSARY is that nothing else ever deleted a row, so a
// long-lived guild's commit log grew without bound, was read in full by
// CommitsAfter on every catch-up, and was copied to disk forever.
func (s *Store) PruneCommits(groupID []byte, keepRecent int, notBefore time.Time) (int, error) {
	if keepRecent < 0 {
		keepRecent = 0
	}
	res, err := s.db.Exec(
		`DELETE FROM mls_commits
		  WHERE group_id = ?
		    AND created < ?
		    AND epoch <= (SELECT MAX(epoch) FROM mls_commits WHERE group_id = ?) - ?`,
		groupID, notBefore.UnixNano(), groupID, int64(keepRecent),
	)
	if err != nil {
		return 0, fmt.Errorf("store: prune commits: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, nil
	}
	return int(n), nil
}

// syncedKinds are the stored message kinds that travel in history sync — the
// one list both ends of it read. The responder serves exactly these and the
// applier accepts exactly these, so a kind cannot be served to a peer that
// throws it away, or accepted from a peer that never sends it.
//
// It is every kind a row is ever WRITTEN with: ordinary chat, system notices,
// a guest's words relayed by a meeting's host (whose author name the client
// honours only under the owner's signature, so serving it grants nothing),
// the invitation card in a 1:1, and a missed-call line. The action kinds
// (edit, delete, pin, reaction) are never stored as rows — their effect is,
// and it travels as the target row's state. "app" is gone with the feature
// that wrote it; rows of it left over in old databases stay where they are.
var syncedKinds = []string{"", "system", "guest", "invite", "call-missed"}

// syncedKindsSQL is syncedKinds as a SQL list, for the serving query.
var syncedKindsSQL = func() string {
	q := make([]string, len(syncedKinds))
	for i, k := range syncedKinds {
		q[i] = "'" + k + "'"
	}
	return "(" + strings.Join(q, ", ") + ")"
}()

// IsSyncedKind reports whether rows of this kind travel in history sync.
func IsSyncedKind(kind string) bool {
	for _, k := range syncedKinds {
		if k == kind {
			return true
		}
	}
	return false
}

// MessagesChangedSince returns up to limit channel messages sent OR updated
// strictly after sinceNano, oldest first, including deleted tombstones (blank
// content) and per-message reactions. It is the server side of history sync,
// serving state changes (edit/delete/pin/react) to messages older than the
// cursor as well as new ones.
func (s *Store) MessagesChangedSince(channelID string, sinceNano int64, limit int) ([]domain.Message, error) {
	if limit <= 0 {
		limit = 200
	}
	rows, err := s.rd().Query(
		`SELECT id, channel_id, sender, name, kind, reply_to, dir, deleted, edited, pinned, content_enc, nonce, sent, updated, sig, unverified
		 FROM messages WHERE channel_id = ? AND (sent > ? OR updated > ?) AND kind IN `+syncedKindsSQL+`
		 ORDER BY sent ASC LIMIT ?`, channelID, sinceNano, sinceNano, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []domain.Message
	for rows.Next() {
		var m domain.Message
		var enc, nonceB []byte
		var sent, updated int64
		var deleted, edited, pinned, unverified int
		if err := rows.Scan(&m.ID, &m.ChannelID, &m.Sender, &m.Name, &m.Kind, &m.ReplyTo, &m.Dir, &deleted, &edited, &pinned, &enc, &nonceB, &sent, &updated, &m.Sig, &unverified); err != nil {
			return nil, err
		}
		// Served as it is held: a row this device keeps marked goes out saying
		// so (an optional field every older reader ignores, and every reader
		// recomputes for itself anyway). It is what stops an author's own device
		// from vouching for a relayed row that merely carries the author's name —
		// see app.messageAttestationFrom.
		m.Unverified = unverified != 0
		if deleted != 0 {
			m.Deleted = true // tombstone: content stays blank
		} else {
			content, err := s.open(enc, nonceB)
			if err != nil {
				continue // skip undecryptable rows rather than abort the sync
			}
			m.Content = content
		}
		m.Edited = edited != 0
		m.Pinned = pinned != 0
		m.Sent = time.Unix(0, sent).UTC()
		if updated != 0 {
			m.Updated = time.Unix(0, updated).UTC()
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	reacts, err := s.reactionsForChannel(channelID)
	if err != nil {
		return nil, err
	}
	for i := range out {
		out[i].Reactions = reacts[out[i].ID]
	}
	return out, nil
}

// UpsertSyncedMessage applies a message received via history sync: it inserts
// unknown messages and reconciles state (edit/delete/pin/reactions) on known
// ones. Deletion is one-way (a tombstone always wins); edit/pin state is
// adopted only when the remote copy changed more recently than ours; reaction
// rows for fingerprints other than selfFingerprint are replaced by the remote
// snapshot (own reactions are never touched, so un-synced local toggles
// survive). Reports whether anything changed. A deleted row is stored with no
// body, whether it is inserted or deletes a row held live.
//
// trusted gates the DESTRUCTIVE reconcile branches (tombstoning or overwriting a
// message we already hold). Those mutate an existing, already-authenticated
// message, so a malicious backfill peer could otherwise censor or rewrite any
// message by ID. Inserts of genuinely new (gap-fill) messages are always
// allowed so ordinary-member catch-up keeps working; only the caller-designated
// trusted sources (guild owner / SyncHost) may mutate existing rows.
func (s *Store) UpsertSyncedMessage(m domain.Message, selfFingerprint string, trusted bool) (bool, error) {
	// One transaction, as a batch is: an inserted row and its place on the
	// gallery's queue are written together or not at all.
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback() //nolint:errcheck
	changed, err := s.upsertSyncedMessage(tx, m, selfFingerprint, SyncRules{Trusted: trusted})
	if err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return changed, nil
}

// SyncRules is what the caller decided about the rows one source served for
// one channel.
type SyncRules struct {
	// Trusted lets the rows change rows already held (see UpsertSyncedMessage).
	Trusted bool
	// NotBefore (UnixNano, 0 for none) is the channel's retention cutoff: a
	// row sent before it that this device does not hold is skipped, unless it
	// is pinned, which retention keeps, and the source is trusted. A row
	// already held is reconciled as usual.
	NotBefore int64
}

func (s *Store) upsertSyncedMessage(q querier, m domain.Message, selfFingerprint string, rules SyncRules) (bool, error) {
	trusted := rules.Trusted
	// A deleted row taken from history sync never keeps a body: not the one
	// the serving member put in the tombstone, and not the one held here.
	if m.Deleted {
		m.Content = ""
	}
	var curDeleted, curEdited, curPinned, curUnverified int
	var curUpdated, curSent int64
	var cur domain.Message
	var curEnc, curNonce []byte
	var curChannel string
	err := q.QueryRow(
		`SELECT deleted, edited, pinned, updated, unverified, sender, name, kind, reply_to, dir, sent, content_enc, nonce, channel_id
		 FROM messages WHERE id = ?`, m.ID,
	).Scan(&curDeleted, &curEdited, &curPinned, &curUpdated, &curUnverified,
		&cur.Sender, &cur.Name, &cur.Kind, &cur.ReplyTo, &cur.Dir, &curSent, &curEnc, &curNonce, &curChannel)
	// A row is the same message only in the same channel. A served row whose id
	// we hold in another channel changes nothing here, reactions included.
	if err == nil && curChannel != m.ChannelID {
		return false, nil
	}
	// sameWords: the served copy says exactly what the row we hold says, by the
	// same person, in the same place, stamped the same moment. Only then can
	// what one copy proves about authorship be carried over to the other.
	sameWords := false
	if err == nil && curDeleted == 0 && !m.Deleted {
		if content, oerr := s.open(curEnc, curNonce); oerr == nil {
			cur.ID, cur.ChannelID, cur.Content = m.ID, m.ChannelID, content
			cur.Sent = time.Unix(0, curSent).UTC()
			sameWords = SameAuthoredMessage(cur, m)
		}
	}

	remoteUpdated := int64(0)
	if !m.Updated.IsZero() {
		remoteUpdated = m.Updated.UnixNano()
	}

	changed := false
	inserted := false
	switch {
	case err == sql.ErrNoRows && !RetainedAt(servedForRetention(m, trusted), rules.NotBefore):
		// Past the channel's retention: every device that keeps the policy
		// has pruned it, so it is not taken back. Skipped, not refused: the
		// rest of the batch goes on, and the cursor moves past it.
		return false, nil
	case err == sql.ErrNoRows:
		var nonce [nonceSize]byte
		if _, err := rand.Read(nonce[:]); err != nil {
			return false, err
		}
		sealed := secretbox.Seal(nil, []byte(m.Content), &nonce, &s.key)
		if _, err := q.Exec(
			`INSERT INTO messages (id, channel_id, sender, name, kind, reply_to, dir, deleted, edited, pinned, content_enc, nonce, sent, updated, sig, unverified, quiet, expires)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			m.ID, m.ChannelID, m.Sender, m.Name, m.Kind, m.ReplyTo, domain.ValidDir(m.Dir),
			boolToInt(m.Deleted), boolToInt(m.Edited), boolToInt(m.Pinned && !m.Deleted),
			sealed, nonce[:], m.Sent.UnixNano(), remoteUpdated,
			nilIfEmpty(m.Sig), boolToInt(m.Unverified), boolToInt(IsQuiet(m.Content)), EphemeralExpiry(m.Content),
		); err != nil {
			return false, fmt.Errorf("store: upsert synced message: %w", err)
		}
		if err := s.writeOrigin(q, m); err != nil {
			return false, fmt.Errorf("store: upsert synced message: %w", err)
		}
		if err := queueMedia(q, m); err != nil {
			return false, fmt.Errorf("store: upsert synced message: %w", err)
		}
		if err := noteBlobRefs(q, m.ID, m.Sender, m.Content); err != nil {
			return false, err
		}
		changed = true
		inserted = true
	case err != nil:
		return false, err
	case curUnverified != 0 && !m.Unverified && sameWords:
		// We hold the row marked and this copy proves it: the author's signature
		// checked out, or the author's own account served it (the caller decides
		// which, app.messageAttestation). Proof needs no trusted messenger — it is
		// about words we already hold — so any member may bring it.
		if _, err := q.Exec(`UPDATE messages SET unverified = 0, sig = ? WHERE id = ?`, nilIfEmpty(m.Sig), m.ID); err != nil {
			return false, err
		}
		if trusted && remoteUpdated > curUpdated {
			if _, err := q.Exec(`UPDATE messages SET edited = ?, pinned = ?, updated = ? WHERE id = ?`,
				boolToInt(m.Edited), boolToInt(m.Pinned), remoteUpdated, m.ID); err != nil {
				return false, err
			}
		}
		changed = true
	case !trusted:
		// Row already exists and the serving peer isn't a trusted sync source:
		// refuse to tombstone or overwrite it. Only reaction reconciliation (below,
		// which never touches our own rows) is allowed from an untrusted backfill.
	case curUnverified == 0 && m.Unverified && sameWords:
		// A trusted member's copy is newer — a reaction, a pin — but carries no
		// signature, and the same words are proven here (by MLS on the live lane,
		// or by a signature). The newer state is adopted and the proof kept.
		// Taking the responder's unsigned copy wholesale is how a message that
		// arrived live and signed came to be flagged as unproven the first time
		// somebody reacted to it on an older owner's device.
		if remoteUpdated > curUpdated {
			if _, err := q.Exec(`UPDATE messages SET edited = ?, pinned = ?, updated = ? WHERE id = ?`,
				boolToInt(m.Edited), boolToInt(m.Pinned), remoteUpdated, m.ID); err != nil {
				return false, err
			}
			changed = true
		}
	default:
		if m.Deleted && curDeleted == 0 {
			var nonce [nonceSize]byte
			if _, err := rand.Read(nonce[:]); err != nil {
				return false, err
			}
			sealed := secretbox.Seal(nil, []byte(""), &nonce, &s.key)
			if _, err := q.Exec(
				`UPDATE messages SET deleted = 1, updated = ?, sig = NULL, unverified = 0, pinned = 0, content_enc = ?, nonce = ? WHERE id = ?`,
				maxInt64(remoteUpdated, curUpdated), sealed, nonce[:], m.ID,
			); err != nil {
				return false, err
			}
			if err := dropRemnants(q, m.ID); err != nil {
				return false, err
			}
			changed = true
		} else if remoteUpdated > curUpdated && curDeleted == 0 {
			var nonce [nonceSize]byte
			if _, err := rand.Read(nonce[:]); err != nil {
				return false, err
			}
			sealed := secretbox.Seal(nil, []byte(m.Content), &nonce, &s.key)
			if _, err := q.Exec(
				`UPDATE messages SET content_enc = ?, nonce = ?, edited = ?, pinned = ?, updated = ?, sig = ?, unverified = ? WHERE id = ?`,
				sealed, nonce[:], boolToInt(m.Edited), boolToInt(m.Pinned), remoteUpdated,
				nilIfEmpty(m.Sig), boolToInt(m.Unverified), m.ID,
			); err != nil {
				return false, err
			}
			// A trusted peer served a newer body for a row we already hold: that
			// is an edit we are only now hearing about, and the body it replaced
			// is text we had already received.
			if old, oerr := s.open(curEnc, curNonce); oerr == nil {
				at := remoteUpdated
				if at == 0 {
					at = time.Now().UnixNano()
				}
				_ = s.recordVersion(q, m.ID, old, curSent, m.Content, at)
			}
			if err := noteBlobRefs(q, m.ID, m.Sender, m.Content); err != nil {
				return false, err
			}
			changed = true
		}
	}

	// Reconcile reactions when the remote copy is at least as fresh as ours — but
	// only from a trusted source, or for a message we just inserted (whose reaction
	// set arrives with it). An untrusted backfill peer must not rewrite the
	// reaction rows of a message we already hold. A deleted message has none.
	if remoteUpdated >= curUpdated && (trusted || inserted) && !m.Deleted && curDeleted == 0 {
		if rc, err := replaceReactionsExceptSelf(q, m.ID, m.Reactions, selfFingerprint); err == nil && rc {
			changed = true
		}
	}
	return changed, nil
}

// servedForRetention is m as the retention skip judges it: the pin a served
// row claims counts only from a trusted source, the one whose pins this
// device adopts for rows it holds.
func servedForRetention(m domain.Message, trusted bool) domain.Message {
	if !trusted {
		m.Pinned = false
	}
	return m
}

// RetainedAt reports whether a channel whose retention cutoff is notBefore
// (UnixNano, 0 for none) keeps m: it was sent at or after the cutoff, or it is
// a pinned message, which retention never prunes (PruneMessagesBefore).
func RetainedAt(m domain.Message, notBefore int64) bool {
	return notBefore <= 0 || m.Sent.UnixNano() >= notBefore || (m.Pinned && !m.Deleted)
}

// querier is what *sql.DB and *sql.Tx share, so a statement sequence can run
// on either: on its own, or inside one transaction with others.
type querier interface {
	Exec(query string, args ...any) (sql.Result, error)
	Query(query string, args ...any) (*sql.Rows, error)
	QueryRow(query string, args ...any) *sql.Row
}

// syncBatchRows bounds how many rows one UpsertSyncedMessages transaction
// applies. The store runs on a single connection, so an open transaction
// holds every other reader and writer in the process until it commits; a
// bounded batch keeps that wait to milliseconds while still paying one
// commit for hundreds of rows instead of one per statement.
const syncBatchRows = 256

// UpsertSyncedMessages is UpsertSyncedMessage for a whole channel's catch-up,
// with the same rules row for row, followed for each row that changed by the
// MessageByID read the caller wants to emit — all inside one transaction per
// syncBatchRows rows instead of an autocommit, and so an fsync, per
// statement. It returns the changed rows as MessageByID would read them, in
// input order.
//
// A row whose own statements fail is skipped and the rest applied, which is
// what the per-row loop it replaces did. A batch whose commit fails is lost
// whole and reported, with the rows already returned from earlier batches
// still applied.
func (s *Store) UpsertSyncedMessages(msgs []domain.Message, selfFingerprint string, trusted bool) ([]domain.Message, error) {
	return s.UpsertSyncedMessagesWith(msgs, selfFingerprint, SyncRules{Trusted: trusted})
}

// UpsertSyncedMessagesWith is UpsertSyncedMessages under the given rules.
func (s *Store) UpsertSyncedMessagesWith(msgs []domain.Message, selfFingerprint string, rules SyncRules) ([]domain.Message, error) {
	var out []domain.Message
	for start := 0; start < len(msgs); start += syncBatchRows {
		end := min(start+syncBatchRows, len(msgs))
		tx, err := s.db.Begin()
		if err != nil {
			return out, err
		}
		var applied []domain.Message
		for _, m := range msgs[start:end] {
			changed, err := s.upsertSyncedMessage(tx, m, selfFingerprint, rules)
			if err != nil || !changed {
				continue
			}
			if full, ok, err := s.messageByID(tx, m.ID); err == nil && ok {
				applied = append(applied, full)
			}
		}
		if err := tx.Commit(); err != nil {
			return out, fmt.Errorf("store: commit synced messages: %w", err)
		}
		out = append(out, applied...)
	}
	return out, nil
}

// replaceReactionsExceptSelf makes a message's reaction rows for other peers
// match the given snapshot, leaving selfFingerprint's rows untouched. Reports
// whether the stored set actually changed.
func replaceReactionsExceptSelf(q querier, messageID string, snapshot map[string][]string, selfFingerprint string) (bool, error) {
	want := map[string]bool{} // "fpr\x00emoji" for everyone but self
	for emoji, fprs := range snapshot {
		for _, fpr := range fprs {
			if fpr != selfFingerprint {
				want[fpr+"\x00"+emoji] = true
			}
		}
	}

	rows, err := q.Query(
		`SELECT fingerprint, emoji FROM reactions WHERE message_id = ? AND fingerprint != ?`,
		messageID, selfFingerprint)
	if err != nil {
		return false, err
	}
	have := map[string]bool{}
	for rows.Next() {
		var fpr, emoji string
		if err := rows.Scan(&fpr, &emoji); err != nil {
			rows.Close()
			return false, err
		}
		have[fpr+"\x00"+emoji] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return false, err
	}

	changed := false
	for k := range have {
		if !want[k] {
			fpr, emoji, _ := strings.Cut(k, "\x00")
			if _, err := q.Exec(
				`DELETE FROM reactions WHERE message_id = ? AND fingerprint = ? AND emoji = ?`,
				messageID, fpr, emoji); err != nil {
				return false, err
			}
			changed = true
		}
	}
	for k := range want {
		if !have[k] {
			fpr, emoji, _ := strings.Cut(k, "\x00")
			if _, err := q.Exec(
				`INSERT INTO reactions (message_id, fingerprint, emoji) VALUES (?, ?, ?)
				 ON CONFLICT(message_id, fingerprint, emoji) DO NOTHING`,
				messageID, fpr, emoji); err != nil {
				return false, err
			}
			changed = true
		}
	}
	return changed, nil
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// nilIfEmpty stores an absent signature as SQL NULL rather than a zero-length
// blob, so "has a signature" is one predicate in the database and not two.
func nilIfEmpty(b []byte) any {
	if len(b) == 0 {
		return nil
	}
	return b
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

// maxAttachmentStore caps the local attachment cache; least-recently-used
// blobs are evicted past it. Evicting the last replica of a blob is accepted
// for now — availability spreads to every member who has viewed the image.
var maxAttachmentStore int64 = 1 << 30 // 1 GiB; a var so tests can lower it

// SaveAttachment stores an attachment blob (already-encrypted ciphertext; the
// key travels inside the referencing message, never here). Content-addressed
// and idempotent: saving the same blob twice is a no-op.
func (s *Store) SaveAttachment(blobID string, ct []byte) error {
	if err := s.failAt(OpSaveAttachment); err != nil {
		return fmt.Errorf("store: save attachment: %w", err)
	}
	now := time.Now().UnixNano()
	// A banned blob (ReleaseBlobs) is not stored again, from a fetch, an
	// archive or anywhere else.
	_, err := s.db.Exec(
		`INSERT INTO attachments (blob_id, ct, size, created, last_used)
		 SELECT ?, ?, ?, ?, ? WHERE NOT EXISTS (SELECT 1 FROM banned_blobs WHERE blob_id = ?)
		 ON CONFLICT(blob_id) DO NOTHING`,
		blobID, ct, len(ct), now, now, blobID,
	)
	if err != nil {
		return fmt.Errorf("store: save attachment: %w", err)
	}
	s.evictAttachments()
	return nil
}

// GetAttachment loads a blob's ciphertext, bumping its recency.
func (s *Store) GetAttachment(blobID string) ([]byte, bool, error) {
	var ct []byte
	err := s.rd().QueryRow(`SELECT ct FROM attachments WHERE blob_id = ?`, blobID).Scan(&ct)
	if err == sql.ErrNoRows {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	_, _ = s.db.Exec(`UPDATE attachments SET last_used = ? WHERE blob_id = ?`, time.Now().UnixNano(), blobID)
	return ct, true, nil
}

// PinAttachment exempts a blob from the attachment LRU, or returns it to the
// cache. Used for the blobs a locally-imported chronicle references: they exist
// on this device because an import put them here, so evicting one loses it
// outright rather than merely costing a re-fetch.
func (s *Store) PinAttachment(blobID string, pinned bool) error {
	v := 0
	if pinned {
		v = 1
	}
	if _, err := s.db.Exec(`UPDATE attachments SET pinned = ? WHERE blob_id = ?`, v, blobID); err != nil {
		return fmt.Errorf("store: pin attachment: %w", err)
	}
	return nil
}

// AttachmentPinned reports whether a blob is exempt from the LRU. Reports
// ok=false for a blob that is not held at all, which is a different answer from
// "held and evictable" and worth being able to tell apart: the importer's
// guarantee is that a picture it sealed is BOTH present and pinned, and a check
// that could not distinguish the two would pass on a blob that had already been
// swept.
func (s *Store) AttachmentPinned(blobID string) (pinned, ok bool, err error) {
	var v int
	err = s.rd().QueryRow(`SELECT pinned FROM attachments WHERE blob_id = ?`, blobID).Scan(&v)
	if err == sql.ErrNoRows {
		return false, false, nil
	}
	if err != nil {
		return false, false, err
	}
	return v != 0, true, nil
}

// evictAttachments drops least-recently-used blobs while the cache exceeds
// its size cap. Pinned blobs are never candidates — which means a pinned pile
// larger than the cap simply stops eviction rather than looping on rows it may
// not touch, so the delete's own row count is the loop's exit condition.
// Best-effort.
func (s *Store) evictAttachments() {
	for i := 0; i < 64; i++ { // hard bound on the loop, just in case
		var total sql.NullInt64
		// The cache budget is everything but an importer's own pictures
		// (import_pins): those are the archive, held for the guild, and are
		// never evicted. Counting them made a large import evict each picture
		// it had just stored, before it could be pinned, once the first
		// gigabyte was in. The planner answers it from idx_attachments_budget: size
		// sits after the blob in the row, so a scan of the table read every
		// picture to sum them.
		if err := s.rd().QueryRow(`SELECT SUM(size) FROM attachments a
			WHERE a.pinned = 0 OR NOT EXISTS (SELECT 1 FROM import_pins p WHERE p.blob_id = a.blob_id)`).Scan(&total); err != nil || total.Int64 <= maxAttachmentStore {
			return
		}
		res, err := s.db.Exec(
			`DELETE FROM attachments WHERE blob_id IN
			   (SELECT blob_id FROM attachments WHERE pinned = 0 ORDER BY last_used ASC LIMIT 1)`,
		)
		if err != nil {
			return
		}
		if n, err := res.RowsAffected(); err != nil || n == 0 {
			return // nothing evictable left
		}
	}
}

// ---- chronicles (owner-signed bulk history archives) ----

// defaultChronicleCap is the ceiling on cached archive chunks that no device
// has pinned. Half the attachment cache: an archive is read far less often than
// a picture is looked at, and every page of it is re-fetchable from any member
// who has read it, so the cheapest place to keep a chunk nobody has opened
// lately is somebody else's disk.
const defaultChronicleCap = 512 << 20 // 512 MiB

// SetChronicleCap changes the unpinned-chunk ceiling. Pinned chunks are exempt
// and are not counted against it — the pin is a statement that this device is
// the archive's home, and a home does not evict.
func (s *Store) SetChronicleCap(bytes int64) {
	if bytes < 0 {
		bytes = 0
	}
	s.capMu.Lock()
	s.chronicleCap = bytes
	s.capMu.Unlock()
	s.evictChronicleChunks()
}

func (s *Store) chronicleCapBytes() int64 {
	s.capMu.RLock()
	defer s.capMu.RUnlock()
	return s.chronicleCap
}

// ChronicleManifestRow is one stored manifest. Raw is the exact signed bytes
// that arrived — never a re-encoding of a decoded struct, because the signature
// covers a canonical form that a round trip through Go's json package would not
// necessarily reproduce, and because a field this build does not know about
// still has to reach the build that does.
type ChronicleManifestRow struct {
	ChronicleID string
	GuildID     string
	Raw         []byte
	Created     int64
}

// SaveChronicleManifest stores a manifest verbatim, keyed by its content
// address, and reports whether a NEW row was written. Idempotent: the same
// archive arriving from four members costs one row and three no-ops, and the
// insert's own row count is what tells the caller which of the four it was —
// cheaper and racier-proof than reading before writing.
func (s *Store) SaveChronicleManifest(chronicleID, guildID string, raw []byte) (bool, error) {
	res, err := s.db.Exec(
		`INSERT INTO chronicle_manifests (chronicle_id, guild_id, raw, created)
		 VALUES (?, ?, ?, ?)
		 ON CONFLICT(chronicle_id) DO NOTHING`,
		chronicleID, guildID, raw, time.Now().Unix(),
	)
	if err != nil {
		return false, fmt.Errorf("store: save chronicle manifest: %w", err)
	}
	n, err := res.RowsAffected()
	return err == nil && n > 0, nil
}

// ChronicleManifests returns a guild's manifests, newest first.
func (s *Store) ChronicleManifests(guildID string) ([]ChronicleManifestRow, error) {
	rows, err := s.rd().Query(
		`SELECT chronicle_id, guild_id, raw, created FROM chronicle_manifests
		  WHERE guild_id = ? ORDER BY created DESC, chronicle_id ASC`, guildID)
	if err != nil {
		return nil, fmt.Errorf("store: chronicle manifests: %w", err)
	}
	defer rows.Close()
	var out []ChronicleManifestRow
	for rows.Next() {
		var r ChronicleManifestRow
		if err := rows.Scan(&r.ChronicleID, &r.GuildID, &r.Raw, &r.Created); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ChronicleIDs returns the ids of a guild's manifests, newest first, without
// their bytes.
func (s *Store) ChronicleIDs(guildID string) ([]string, error) {
	rows, err := s.rd().Query(
		`SELECT chronicle_id FROM chronicle_manifests
		  WHERE guild_id = ? ORDER BY created DESC, chronicle_id ASC`, guildID)
	if err != nil {
		return nil, fmt.Errorf("store: chronicle ids: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// SaveChronicleChunk stores one sealed chunk. pinned marks it exempt from the
// cache ceiling; an already-pinned chunk stays pinned, so a peer fetching a
// page of the archive it imported itself cannot demote its own copy.
func (s *Store) SaveChronicleChunk(chunkID string, ct []byte, pinned bool) error {
	now := time.Now().UnixNano()
	p := 0
	if pinned {
		p = 1
	}
	_, err := s.db.Exec(
		`INSERT INTO chronicle_chunks (chunk_id, ct, size, created, last_used, pinned)
		 VALUES (?, ?, ?, ?, ?, ?)
		 ON CONFLICT(chunk_id) DO UPDATE SET
		   last_used = excluded.last_used,
		   pinned = MAX(chronicle_chunks.pinned, excluded.pinned)`,
		chunkID, ct, len(ct), now, now, p,
	)
	if err != nil {
		return fmt.Errorf("store: save chronicle chunk: %w", err)
	}
	s.evictChronicleChunks()
	return nil
}

// ChronicleChunk loads a chunk's ciphertext, bumping its recency.
func (s *Store) ChronicleChunk(chunkID string) ([]byte, bool, error) {
	var ct []byte
	err := s.rd().QueryRow(`SELECT ct FROM chronicle_chunks WHERE chunk_id = ?`, chunkID).Scan(&ct)
	if err == sql.ErrNoRows {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	_, _ = s.db.Exec(`UPDATE chronicle_chunks SET last_used = ? WHERE chunk_id = ?`, time.Now().UnixNano(), chunkID)
	return ct, true, nil
}

// ChronicleChunkStale is ChronicleChunk without the LRU touch.
//
// Reading a chunk normally means somebody is looking at that stretch of
// history, and last_used is what decides which pages survive the cache cap. A
// SEARCH is not that: it sweeps everything this device happens to hold, so
// touching each row would reshuffle the whole archive's eviction order behind
// one keystroke and make the pages the reader actually visits look cold.
func (s *Store) ChronicleChunkStale(chunkID string) ([]byte, bool, error) {
	var ct []byte
	err := s.rd().QueryRow(`SELECT ct FROM chronicle_chunks WHERE chunk_id = ?`, chunkID).Scan(&ct)
	if err == sql.ErrNoRows {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return ct, true, nil
}

// PinChronicleChunks pins or unpins a set of chunks in one transaction.
func (s *Store) PinChronicleChunks(chunkIDs []string, pinned bool) error {
	if len(chunkIDs) == 0 {
		return nil
	}
	v := 0
	if pinned {
		v = 1
	}
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("store: pin chronicle chunks: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, id := range chunkIDs {
		if _, err := tx.Exec(`UPDATE chronicle_chunks SET pinned = ? WHERE chunk_id = ?`, v, id); err != nil {
			return fmt.Errorf("store: pin chronicle chunks: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: pin chronicle chunks: %w", err)
	}
	if !pinned {
		s.evictChronicleChunks()
	}
	return nil
}

// ChronicleChunkPresence reports which of the given chunks this device holds,
// how many bytes they occupy and how many are pinned — the numbers behind "312
// of 1,204 pages, 84 MB, kept on this device". It reads the index and the size
// column only: asking the same question by loading each chunk would pull the
// whole archive through memory to count it.
func (s *Store) ChronicleChunkPresence(chunkIDs []string) (present map[string]bool, bytes int64, pinned int, err error) {
	present = make(map[string]bool, len(chunkIDs))
	// Batched rather than one giant IN clause: an archive may index thousands of
	// chunks, and a parameter list that long is a portability question nobody
	// should have to answer.
	const batch = 400
	for start := 0; start < len(chunkIDs); start += batch {
		end := start + batch
		if end > len(chunkIDs) {
			end = len(chunkIDs)
		}
		ids := chunkIDs[start:end]
		args := make([]any, len(ids))
		for i, id := range ids {
			args[i] = id
		}
		q := `SELECT chunk_id, size, pinned FROM chronicle_chunks WHERE chunk_id IN (?` +
			strings.Repeat(",?", len(ids)-1) + `)`
		rows, qerr := s.rd().Query(q, args...)
		if qerr != nil {
			return nil, 0, 0, fmt.Errorf("store: chronicle chunk presence: %w", qerr)
		}
		for rows.Next() {
			var id string
			var size int64
			var p int
			if serr := rows.Scan(&id, &size, &p); serr != nil {
				rows.Close()
				return nil, 0, 0, serr
			}
			present[id] = true
			bytes += size
			pinned += p
		}
		rerr := rows.Err()
		rows.Close()
		if rerr != nil {
			return nil, 0, 0, rerr
		}
	}
	return present, bytes, pinned, nil
}

// evictChronicleChunks drops least-recently-used UNPINNED chunks while the
// unpinned cache exceeds its ceiling. Pinned chunks are neither counted nor
// candidates: they are the archive's home copy, and there is no re-fetch behind
// them. Best-effort.
func (s *Store) evictChronicleChunks() {
	ceiling := s.chronicleCapBytes()
	for i := 0; i < 4096; i++ {
		var total sql.NullInt64
		if err := s.rd().QueryRow(
			`SELECT SUM(size) FROM chronicle_chunks WHERE pinned = 0`).Scan(&total); err != nil || total.Int64 <= ceiling {
			return
		}
		res, err := s.db.Exec(
			`DELETE FROM chronicle_chunks WHERE chunk_id IN
			   (SELECT chunk_id FROM chronicle_chunks WHERE pinned = 0 ORDER BY last_used ASC LIMIT 1)`,
		)
		if err != nil {
			return
		}
		if n, err := res.RowsAffected(); err != nil || n == 0 {
			return
		}
	}
}

// ---- pending guild members (added, not yet joined) ----

func (s *Store) AddPendingMember(guildID, fpr string) error {
	_, err := s.db.Exec("INSERT OR IGNORE INTO pending_members (guild_id, fingerprint, created) VALUES (?, ?, ?)", guildID, fpr, time.Now().UnixNano())
	return err
}

func (s *Store) RemovePendingMember(guildID, fpr string) error {
	_, err := s.db.Exec("DELETE FROM pending_members WHERE guild_id = ? AND fingerprint = ?", guildID, fpr)
	return err
}

// PendingMembers returns guildID -> [fingerprints] for every recorded pending
// member (loaded into memory at startup).
func (s *Store) PendingMembers() (map[string][]string, error) {
	rows, err := s.rd().Query("SELECT guild_id, fingerprint FROM pending_members")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]string{}
	for rows.Next() {
		var g, f string
		if err := rows.Scan(&g, &f); err != nil {
			return nil, err
		}
		out[g] = append(out[g], f)
	}
	return out, rows.Err()
}

// ---- blocked users ----

// BlockFingerprint adds an account fingerprint to the block list (idempotent).
func (s *Store) BlockFingerprint(fpr string) error {
	_, err := s.db.Exec("INSERT OR IGNORE INTO blocked (fingerprint, created) VALUES (?, ?)", fpr, time.Now().UnixNano())
	return err
}

// UnblockFingerprint removes an account fingerprint from the block list.
func (s *Store) UnblockFingerprint(fpr string) error {
	_, err := s.db.Exec("DELETE FROM blocked WHERE fingerprint = ?", fpr)
	return err
}

// BlockedFingerprints lists every blocked account fingerprint.
func (s *Store) BlockedFingerprints() ([]string, error) {
	rows, err := s.rd().Query("SELECT fingerprint FROM blocked")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var f string
		if err := rows.Scan(&f); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// ---- scheduled sends (send-later queue) ----
// Queued on the device that scheduled them and fired by the service's periodic
// sweep, so a message survives the window closing — it only needs this device's
// Concord running when the time comes. The draft body is exactly as sensitive
// as a sent message body, so it is sealed at rest the same way.

// ScheduledSend is one queued send-later message. FireAt/Created are unix
// seconds; Content is the plaintext draft (sealed in the database).
type ScheduledSend struct {
	ID        string
	ChannelID string
	Content   string
	ReplyTo   string
	FireAt    int64
	Created   int64
}

// AddScheduledSend queues a send-later message, sealing its body at rest.
func (s *Store) AddScheduledSend(ss ScheduledSend) error {
	var nonce [nonceSize]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return err
	}
	sealed := secretbox.Seal(nil, []byte(ss.Content), &nonce, &s.key)
	_, err := s.db.Exec(
		`INSERT INTO scheduled_sends (id, channel_id, content_enc, nonce, reply_to, fire_at, created)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		ss.ID, ss.ChannelID, sealed, nonce[:], ss.ReplyTo, ss.FireAt, ss.Created,
	)
	if err != nil {
		return fmt.Errorf("store: add scheduled send: %w", err)
	}
	return nil
}

// DueScheduledSends returns every queued send whose fire time is at or before
// now (unix seconds), soonest first, decrypting bodies. Rows are NOT deleted
// here — the caller deletes each one only after the send succeeds, so a failed
// send stays queued for the next sweep.
func (s *Store) DueScheduledSends(now int64) ([]ScheduledSend, error) {
	return s.scheduledSendsWhere(`WHERE fire_at <= ?`, now)
}

// ScheduledSends returns the whole queue, soonest first, for the manager UI.
func (s *Store) ScheduledSends() ([]ScheduledSend, error) {
	return s.scheduledSendsWhere(``)
}

func (s *Store) scheduledSendsWhere(where string, args ...any) ([]ScheduledSend, error) {
	rows, err := s.rd().Query(
		`SELECT id, channel_id, content_enc, nonce, reply_to, fire_at, created
		 FROM scheduled_sends `+where+` ORDER BY fire_at ASC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ScheduledSend
	for rows.Next() {
		var ss ScheduledSend
		var enc, nonceB []byte
		if err := rows.Scan(&ss.ID, &ss.ChannelID, &enc, &nonceB, &ss.ReplyTo, &ss.FireAt, &ss.Created); err != nil {
			return nil, err
		}
		content, err := s.open(enc, nonceB)
		if err != nil {
			continue
		}
		ss.Content = content
		out = append(out, ss)
	}
	return out, rows.Err()
}

// DeleteScheduledSend removes one queued send (sent or cancelled).
func (s *Store) DeleteScheduledSend(id string) error {
	_, err := s.db.Exec(`DELETE FROM scheduled_sends WHERE id = ?`, id)
	return err
}

// ---- stories (guild-scoped, 24h-expiring banner posts) ----
// A story is a signed record: preset + caption + accent colors, no media. The
// caption is what the author WROTE — content, exactly as sensitive as a message
// body — so it is sealed at rest like one (content_enc/nonce). The preset id,
// colors, times and signature are structural metadata, stored clear so listing
// and expiry sweeps never have to decrypt anything. story_seen is LOCAL state
// ("I opened this") that never leaves the device — Moments v1 deliberately has
// no view receipts, so there is nothing to gossip.

// StoryRow is one stored story. Caption is plaintext in memory (sealed only at
// rest); Sig is the author's Ed25519 signature, kept verbatim so the row can be
// re-served over history sync and re-verified by the receiver.
type StoryRow struct {
	StoryID   string
	GuildID   string
	Author    string // author's account fingerprint
	Preset    string // banner preset id, e.g. "preset:galaxy"
	Caption   string
	Color1    string
	Color2    string
	PostedAt  int64 // unix seconds
	ExpiresAt int64 // unix seconds
	Sig       []byte
}

// SaveStory stores a story, sealing its caption at rest. Saving the same
// story_id twice is a no-op — gossip re-delivery and overlapping history syncs
// replay records, and idempotence here is what makes that harmless. The bool
// reports whether a new row was inserted. Insert-only on purpose: a story is
// immutable once signed, so an "update" arriving under a known id is either a
// replay (fine to drop) or a forgery attempt (must be dropped).
func (s *Store) SaveStory(r StoryRow) (bool, error) {
	var nonce [nonceSize]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return false, err
	}
	sealed := secretbox.Seal(nil, []byte(r.Caption), &nonce, &s.key)
	res, err := s.db.Exec(
		`INSERT INTO stories (story_id, guild_id, author, preset, content_enc, nonce, color1, color2, posted_at, expires_at, sig)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(story_id) DO NOTHING`,
		r.StoryID, r.GuildID, r.Author, r.Preset, sealed, nonce[:],
		r.Color1, r.Color2, r.PostedAt, r.ExpiresAt, r.Sig,
	)
	if err != nil {
		return false, fmt.Errorf("store: save story: %w", err)
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// GuildStories returns a guild's unexpired stories, newest first, decrypting
// captions. Expiry is judged against the caller's clock (nowUnix) rather than
// relying on the sweep having run — a story must never be shown past its time
// just because the hourly GC hasn't fired yet.
func (s *Store) GuildStories(guildID string, nowUnix int64) ([]StoryRow, error) {
	rows, err := s.rd().Query(
		`SELECT story_id, guild_id, author, preset, content_enc, nonce, color1, color2, posted_at, expires_at, sig
		 FROM stories WHERE guild_id = ? AND expires_at > ?
		 ORDER BY posted_at DESC, story_id ASC`, guildID, nowUnix)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []StoryRow
	for rows.Next() {
		var r StoryRow
		var enc, nonceB []byte
		if err := rows.Scan(&r.StoryID, &r.GuildID, &r.Author, &r.Preset, &enc, &nonceB,
			&r.Color1, &r.Color2, &r.PostedAt, &r.ExpiresAt, &r.Sig); err != nil {
			return nil, err
		}
		caption, err := s.open(enc, nonceB)
		if err != nil {
			return nil, err
		}
		r.Caption = caption
		out = append(out, r)
	}
	return out, rows.Err()
}

// DeleteExpiredStories removes every story past its expiry, and the local
// seen-markers with them — a marker for a dead story is meaningless, and a
// future story that happened to mint the same id must not arrive pre-seen.
// Returns how many stories went.
func (s *Store) DeleteExpiredStories(nowUnix int64) (int, error) {
	if _, err := s.db.Exec(
		`DELETE FROM story_seen WHERE story_id IN
		   (SELECT story_id FROM stories WHERE expires_at <= ?)`, nowUnix); err != nil {
		return 0, fmt.Errorf("store: expire stories: %w", err)
	}
	res, err := s.db.Exec(`DELETE FROM stories WHERE expires_at <= ?`, nowUnix)
	if err != nil {
		return 0, fmt.Errorf("store: expire stories: %w", err)
	}
	// Tombstones outlive their story only until the story would have expired
	// anyway — past that, expiry itself is the retraction.
	_, _ = s.db.Exec(`DELETE FROM story_tombstones WHERE expires_at <= ?`, nowUnix)
	n, _ := res.RowsAffected()
	return int(n), nil
}

// StoryByID fetches one story (caption decrypted); sql.ErrNoRows if absent.
func (s *Store) StoryByID(storyID string) (StoryRow, error) {
	var w StoryRow
	var enc, nonceB []byte
	err := s.rd().QueryRow(
		`SELECT story_id, guild_id, author, preset, content_enc, nonce, color1, color2, posted_at, expires_at, sig
		 FROM stories WHERE story_id = ?`, storyID).
		Scan(&w.StoryID, &w.GuildID, &w.Author, &w.Preset, &enc, &nonceB, &w.Color1, &w.Color2, &w.PostedAt, &w.ExpiresAt, &w.Sig)
	if err != nil {
		return StoryRow{}, err
	}
	caption, err := s.open(enc, nonceB)
	if err != nil {
		return StoryRow{}, err
	}
	w.Caption = caption
	return w, nil
}

// StoryTombstone is a persisted, author-signed retraction — kept whole so sync
// can re-serve it verifiably until the story would have expired on its own.
type StoryTombstone struct {
	StoryID   string
	GuildID   string
	Author    string
	At        int64
	ExpiresAt int64
	Sig       []byte
}

func (s *Store) TombstoneStory(t StoryTombstone) error {
	_, err := s.db.Exec(
		`INSERT OR IGNORE INTO story_tombstones (story_id, guild_id, author, at, expires_at, sig)
		 VALUES (?, ?, ?, ?, ?, ?)`,
		t.StoryID, t.GuildID, t.Author, t.At, t.ExpiresAt, t.Sig)
	return err
}

func (s *Store) DeleteStory(storyID string) error {
	if _, err := s.db.Exec(`DELETE FROM stories WHERE story_id = ?`, storyID); err != nil {
		return err
	}
	_, err := s.db.Exec(`DELETE FROM story_seen WHERE story_id = ?`, storyID)
	return err
}

func (s *Store) StoryIsTombstoned(storyID string) bool {
	var n int
	err := s.rd().QueryRow(`SELECT COUNT(*) FROM story_tombstones WHERE story_id = ?`, storyID).Scan(&n)
	return err == nil && n > 0
}

// StoryTombstones returns a guild's still-relevant retractions, newest first.
func (s *Store) StoryTombstones(guildID string, nowUnix int64) ([]StoryTombstone, error) {
	rows, err := s.rd().Query(
		`SELECT story_id, guild_id, author, at, expires_at, sig FROM story_tombstones
		 WHERE guild_id = ? AND expires_at > ? ORDER BY at DESC LIMIT 40`, guildID, nowUnix)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []StoryTombstone
	for rows.Next() {
		var t StoryTombstone
		if err := rows.Scan(&t.StoryID, &t.GuildID, &t.Author, &t.At, &t.ExpiresAt, &t.Sig); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// MarkStorySeen records locally that the user opened a story. Idempotent — the
// first open's timestamp is the one that sticks.
func (s *Store) MarkStorySeen(storyID string) error {
	_, err := s.db.Exec(`INSERT OR IGNORE INTO story_seen (story_id, at) VALUES (?, ?)`,
		storyID, time.Now().Unix())
	return err
}

// StoryIsSeen reports whether the user has opened a story on this device.
func (s *Store) StoryIsSeen(storyID string) (bool, error) {
	var n int
	err := s.rd().QueryRow(`SELECT COUNT(*) FROM story_seen WHERE story_id = ?`, storyID).Scan(&n)
	return n > 0, err
}

// ---- storage stats (read-only aggregates for the Stats panel) ----

// DBSizeBytes is the on-disk size of the SQLite database.
func (s *Store) DBSizeBytes() (int64, error) {
	var pageCount, pageSize int64
	if err := s.rd().QueryRow("PRAGMA page_count").Scan(&pageCount); err != nil {
		return 0, err
	}
	if err := s.rd().QueryRow("PRAGMA page_size").Scan(&pageSize); err != nil {
		return 0, err
	}
	return pageCount * pageSize, nil
}

// GuildStorageStats aggregates the message footprint of a set of channels.
// Bytes is the stored (encrypted) message payload — a close proxy for text size.
type GuildStorageStats struct {
	Messages int64
	Bytes    int64
	Oldest   int64 // unix seconds, 0 if none
	Newest   int64
}

// GuildStorage sums message count/bytes/age across the given channel IDs.
func (s *Store) GuildStorage(channelIDs []string) (GuildStorageStats, error) {
	var st GuildStorageStats
	if len(channelIDs) == 0 {
		return st, nil
	}
	ph := make([]string, len(channelIDs))
	args := make([]any, len(channelIDs))
	for i, id := range channelIDs {
		ph[i] = "?"
		args[i] = id
	}
	// `sent` is stored as UnixNano; divide to unix seconds for the view.
	q := "SELECT COUNT(*), COALESCE(SUM(LENGTH(content_enc)),0), " +
		"COALESCE(MIN(sent),0)/1000000000, COALESCE(MAX(sent),0)/1000000000 " +
		"FROM messages WHERE deleted = 0 AND channel_id IN (" + strings.Join(ph, ",") + ")"
	err := s.rd().QueryRow(q, args...).Scan(&st.Messages, &st.Bytes, &st.Oldest, &st.Newest)
	return st, err
}

// PostStats is what a forum board needs to know about one post, DERIVED from
// the post's own messages rather than carried on its channel record. Opening is
// the post's first real message: its author is MLS-authenticated, which makes
// deriving strictly more trustworthy than a self-asserted "author" field on a
// channel announcement — and free, because the row is already here.
//
// Zero values are meaningful: a post whose history has not synced yet has no
// author, no body and no timestamp. The board renders that as a pending card;
// it must not render it as a post by nobody.
type PostStats struct {
	AuthorKey  []byte // opening message's sender (account key), nil if unsynced
	AuthorName string // sender's self-asserted name at post time (decorative)
	Opening    string // opening message body, full text — callers truncate
	Created    int64  // opening message time, UnixNano; 0 if unsynced
	OpeningID  string // the opening message's id: a mirrored post is drawn by its origin
	Replies    int    // real messages after the opening one; never negative
	LastAt     int64  // newest sent/updated time in the post, UnixNano
	// Media is the first image attachment token belonging to the POST ITSELF —
	// the opening message, or one of the attachment-only messages the composer
	// posts immediately after it under the same author.
	//
	// Derived here rather than scraped out of Opening by the client, which is
	// what the board did first and why no real post ever showed a picture: the
	// composer sends attachments as their own messages, so the token was never
	// in the opening body at all, and even inline it lost a race with the
	// 240-character excerpt cut. Prose length silently deciding whether your
	// picture appears is not a bug you find by reading the code.
	Media string
}

// postStatsBatch is how many channel ids go into one IN (…) clause. SQLite has a
// hard ceiling on bound variables per statement, so a forum that grows past it
// would start failing outright rather than getting slower — the kind of bug that
// only appears on the busiest board in the guild, years in.
const postStatsBatch = 400

// openingBatchScan bounds how many of a post's earliest messages are examined to
// find where the post ends and the conversation begins. Six covers a composer
// that staged five attachments; beyond that the extra messages are replies by
// any reasonable reading, and the cap is what keeps a busy post costing the same
// as a quiet one.
const openingBatchScan = 6

// attachmentOnly reports whether a message body is nothing but attachment
// tokens — what the composer posts after an opening message when pictures were
// staged with it. Anything with words in it is somebody talking.
func attachmentOnly(body string) bool {
	return strings.TrimSpace(attachTokenRe.ReplaceAllString(body, "")) == ""
}

// firstImageToken returns the first inline IMAGE attachment token in a body, or
// "" if there is none. File tokens are deliberately not media: a card shows a
// picture, not a spreadsheet.
func firstImageToken(body string) string {
	return imageTokenRe.FindString(body)
}

// Mirrors the token grammar in internal/app/attach.go and lib/attachments.js.
// v1 and v2 both, since an image sent with a spoiler or a description is still
// the picture this post is about.
var (
	imageTokenRe  = regexp.MustCompile(`!\[image\]\(concord://attach/v[12]/[^)\s]+\)`)
	attachTokenRe = regexp.MustCompile(`!?\[(?:image|file)\]\(concord://(?:attach|file)/v[12]/[^)\s]+\)`)
)

// PostStatsFor derives PostStats for a set of post channels in three queries per
// batch, not three per post. A forum with two hundred posts refreshes on every
// guild update; the per-post shape of this (a MessageCount here, a
// LatestTimestamp there) is how a board becomes visibly slow on a laptop.
//
// "Real message" means a non-deleted normal or relayed-guest message: system
// notices are the room's history of itself, and counting tombstones would make
// the board advertise replies that are not there.
func (s *Store) PostStatsFor(channelIDs []string) (map[string]PostStats, error) {
	out := make(map[string]PostStats, len(channelIDs))
	for start := 0; start < len(channelIDs); start += postStatsBatch {
		end := min(start+postStatsBatch, len(channelIDs))
		if err := s.postStatsInto(channelIDs[start:end], out); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// postStatsInto accumulates one batch's worth of stats into out.
func (s *Store) postStatsInto(channelIDs []string, out map[string]PostStats) error {
	if len(channelIDs) == 0 {
		return nil
	}
	ph := make([]string, len(channelIDs))
	args := make([]any, len(channelIDs))
	for i, id := range channelIDs {
		ph[i] = "?"
		args[i] = id
	}
	in := "(" + strings.Join(ph, ",") + ")"
	const realMsg = ` AND deleted = 0 AND (kind = '' OR kind = 'guest')`

	// Opening message per channel. The bare columns alongside MIN(sent) are
	// SQLite's documented min/max special case: they come from the row that
	// produced the minimum, so this is one grouped scan instead of a correlated
	// subquery per post. (Only guaranteed with a single MIN/MAX aggregate, which
	// is why the reply count below is its own query rather than another column.)
	rows, err := s.rd().Query(
		`SELECT channel_id, id, sender, name, content_enc, nonce, MIN(sent) FROM messages
		 WHERE channel_id IN `+in+realMsg+` GROUP BY channel_id`, args...)
	if err != nil {
		return fmt.Errorf("store: post openings: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var chID, msgID, name string
		var sender, enc, nonceB []byte
		var sent int64
		if err := rows.Scan(&chID, &msgID, &sender, &name, &enc, &nonceB, &sent); err != nil {
			return err
		}
		st := out[chID]
		st.AuthorKey, st.AuthorName, st.Created, st.OpeningID = sender, name, sent, msgID
		// A body we cannot open is not a reason to drop the whole board: show the
		// post with an empty excerpt, which is also what a deleted opening gives.
		if body, err := s.open(enc, nonceB); err == nil {
			st.Opening = body
		}
		out[chID] = st
	}
	if err := rows.Err(); err != nil {
		return err
	}

	// The post's OPENING BATCH: the opening message plus the attachment-only
	// messages the composer sends straight after it, by the same author, before
	// anyone else has spoken. Those are part of the post, not replies to it —
	// counting them made every post with a picture claim a reply it never had,
	// and quietly excluded it from "unanswered", which is the board's headline
	// filter.
	//
	// Bounded by openingBatchScan rows per post: a window function does the
	// limiting in SQLite so this stays one query, and the bound means a post
	// with a thousand messages costs the same as one with ten.
	lead, err := s.rd().Query(
		`SELECT channel_id, sender, content_enc, nonce FROM (
		   SELECT channel_id, sender, content_enc, nonce, sent,
		          ROW_NUMBER() OVER (PARTITION BY channel_id ORDER BY sent ASC) rn
		   FROM messages WHERE channel_id IN `+in+realMsg+`
		 ) WHERE rn <= ? ORDER BY channel_id, sent ASC`,
		append(append([]any{}, args...), openingBatchScan)...)
	if err != nil {
		return fmt.Errorf("store: post opening batch: %w", err)
	}
	defer lead.Close()
	batch := map[string]int{} // channel -> messages that are part of the post
	for lead.Next() {
		var chID string
		var sender, enc, nonceB []byte
		if err := lead.Scan(&chID, &sender, &enc, &nonceB); err != nil {
			return err
		}
		st := out[chID]
		// Stop at the first message that is not the author still attaching: a
		// word from them, or anyone else's message, ends the post and begins the
		// conversation.
		body, err := s.open(enc, nonceB)
		if err != nil {
			continue
		}
		first := batch[chID] == 0
		sameAuthor := len(st.AuthorKey) > 0 && bytes.Equal(sender, st.AuthorKey)
		if !first && (!sameAuthor || !attachmentOnly(body) || batch[chID] < 0) {
			batch[chID] = -batch[chID] // negative marks "closed", keeping the count
			continue
		}
		if st.Media == "" {
			if tok := firstImageToken(body); tok != "" {
				st.Media = tok
				out[chID] = st
			}
		}
		batch[chID]++
	}
	if err := lead.Err(); err != nil {
		return err
	}

	counts, err := s.groupedCount(`SELECT channel_id, COUNT(*) FROM messages
		 WHERE channel_id IN `+in+realMsg+` GROUP BY channel_id`, args)
	if err != nil {
		return fmt.Errorf("store: post reply counts: %w", err)
	}
	for chID, n := range counts {
		st := out[chID]
		lead := batch[chID]
		if lead < 0 {
			lead = -lead
		}
		if lead < 1 {
			lead = 1 // the opening message always belongs to the post
		}
		if int(n) > lead {
			st.Replies = int(n) - lead
		}
		out[chID] = st
	}

	// Activity ordering counts everything, including edits and system notices:
	// the board's "3h ago" is when the post last moved, not when it last gained
	// a reply. Matches LatestTimestamp, which is what ChannelView.LastActivity
	// already reports for the same channels.
	act, err := s.rd().Query(
		`SELECT channel_id, MAX(sent), MAX(updated) FROM messages
		 WHERE channel_id IN `+in+` GROUP BY channel_id`, args...)
	if err != nil {
		return fmt.Errorf("store: post activity: %w", err)
	}
	defer act.Close()
	for act.Next() {
		var chID string
		var maxSent, maxUpdated sql.NullInt64
		if err := act.Scan(&chID, &maxSent, &maxUpdated); err != nil {
			return err
		}
		st := out[chID]
		st.LastAt = maxInt64(maxSent.Int64, maxUpdated.Int64)
		out[chID] = st
	}
	return act.Err()
}

// groupedCount runs a "SELECT key, COUNT(*) … GROUP BY key" and collects it.
func (s *Store) groupedCount(query string, args []any) (map[string]int64, error) {
	rows, err := s.rd().Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var key string
		var n int64
		if err := rows.Scan(&key, &n); err != nil {
			return nil, err
		}
		out[key] = n
	}
	return out, rows.Err()
}

// AttachmentTotals is the global blob store footprint. Blobs are content-
// addressed + deduped and not guild-tagged, so this is a whole-device total.
func (s *Store) AttachmentTotals() (count int64, bytes int64, err error) {
	err = s.rd().QueryRow("SELECT COUNT(*), COALESCE(SUM(LENGTH(ct)),0) FROM attachments").Scan(&count, &bytes)
	return count, bytes, err
}

// Close closes the database.
func (s *Store) Close() error {
	s.ckptMu.Lock()
	s.closed = true
	s.ckptMu.Unlock()
	if s.closing != nil {
		s.closeOnce.Do(func() { close(s.closing) })
	}
	s.bg.Wait()
	s.noteBlobRefsThrough()
	if s.rdb != nil {
		_ = s.rdb.Close()
	}
	err := s.db.Close()
	// sql.DB.Close refuses new statements and shuts idle connections, but it
	// does not wait for one in use: a write already running finished after
	// Close returned, after the service had closed, racing a process exit or,
	// in the tests, the removal of the data directory. The connection is shut
	// as it is given back, so wait for that, bounded by the busy timeout's
	// order of magnitude so a wedged statement cannot hold shutdown forever.
	//
	// The read pool needs the same wait. A read still running when Close
	// returned held the last connection to the file, and closing that
	// connection checkpoints the log and deletes concord.db-wal and -shm: the
	// data directory was still changing after the store said it was closed,
	// and a backup copy taken right then found a file gone from under it.
	deadline := time.Now().Add(closeDrain)
	for s.openConnections() > 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	return err
}

// openConnections counts the connections both pools still hold.
func (s *Store) openConnections() int {
	n := s.db.Stats().OpenConnections
	if s.rdb != nil {
		n += s.rdb.Stats().OpenConnections
	}
	return n
}

// closeDrain bounds how long Close waits for a statement in flight.
const closeDrain = 10 * time.Second

// IsQuiet: a message body that is bookkeeping rather than something a person
// said. Today that is exactly one thing — a bare game-move token, and nothing
// but the token: a body with words around it is somebody talking, whatever
// else it also carries.
//
// It mirrors isGameToken in lib/games.js, and it has to: the same message
// reaches every peer, and each one decides for itself whether it counts. The
// grammar is deliberately narrow (the token, alone, trimmed) so the two can
// only agree.
func IsQuiet(content string) bool {
	c := strings.TrimSpace(content)
	if c == "" {
		return false
	}
	m := gameTokenRe.FindString(c)
	return m != "" && m == c
}

var gameTokenRe = regexp.MustCompile(`^\[game\]\(concord://game/v1/[A-Za-z0-9_-]+\)$`)

// ---- guild insights -------------------------------------------------------

// GuildActivity is the shape of a guild's own traffic, counted from the rows
// already on this device. Nothing here is transmitted, nothing is recorded,
// and no other member is asked: a peer-to-peer app already holds the history
// its owner is entitled to see, which is exactly why the panel that shows this
// costs nothing to run and cannot be wrong about someone else's data.
//
// Sender counts key on the ACCOUNT key, not the display name: two members can
// pick the same name, and one member can change theirs.
type GuildActivity struct {
	PerChannel map[string]int64 // channel id -> messages
	PerWeek    []int64          // oldest-first, one entry per week in the window
	WeekStart  int64            // unix seconds of the first bucket's Monday
	Senders    map[string]int64 // account key (hex) -> messages
	Quiet      int64            // messages counted as quiet (game moves and the like)
}

// GuildActivitySince counts a guild's messages by channel, by week and by
// sender over the last `weeks` weeks. One pass per axis, all three served by
// idx_messages_sent — the same index the inbox's keyset pager uses.
//
// System notices are excluded everywhere: "created this channel" is not
// activity, and counting it makes a guild that was set up in one sitting look
// like a busy one.
func (s *Store) GuildActivitySince(channelIDs []string, sinceNano int64, weeks int) (GuildActivity, error) {
	out := GuildActivity{PerChannel: map[string]int64{}, Senders: map[string]int64{}}
	if len(channelIDs) == 0 || weeks <= 0 {
		return out, nil
	}
	ph := make([]string, len(channelIDs))
	base := make([]any, 0, len(channelIDs)+1)
	for i, id := range channelIDs {
		ph[i] = "?"
		base = append(base, id)
	}
	in := "(" + strings.Join(ph, ",") + ")"
	where := " FROM messages WHERE deleted = 0 AND kind = '' AND channel_id IN " + in

	rows, err := s.rd().Query("SELECT channel_id, COUNT(*)"+where+" GROUP BY channel_id", base...)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var id string
		var n int64
		if err := rows.Scan(&id, &n); err != nil {
			rows.Close()
			return out, err
		}
		out.PerChannel[id] = n
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return out, err
	}

	// The weekly histogram. Bucketed HERE rather than in SQL: the week a
	// message belongs to is a local-calendar question (a Sunday-night message
	// is in a different week in Auckland than in Los Angeles), and SQLite's
	// date functions would answer it in UTC.
	out.WeekStart = sinceNano / 1e9
	out.PerWeek = make([]int64, weeks)
	args := append(append([]any{}, base...), sinceNano)
	rows2, err := s.rd().Query("SELECT sent"+where+" AND sent >= ?", args...)
	if err != nil {
		return out, err
	}
	for rows2.Next() {
		var sent int64
		if err := rows2.Scan(&sent); err != nil {
			rows2.Close()
			return out, err
		}
		i := int((sent - sinceNano) / (7 * 24 * 3600 * 1e9))
		if i >= 0 && i < weeks {
			out.PerWeek[i]++
		}
	}
	rows2.Close()
	if err := rows2.Err(); err != nil {
		return out, err
	}

	rows3, err := s.rd().Query("SELECT sender, COUNT(*)"+where+" AND sent >= ? GROUP BY sender", args...)
	if err != nil {
		return out, err
	}
	for rows3.Next() {
		var sender []byte
		var n int64
		if err := rows3.Scan(&sender, &n); err != nil {
			rows3.Close()
			return out, err
		}
		out.Senders[hex.EncodeToString(sender)] = n
	}
	rows3.Close()
	return out, rows3.Err()
}

// Read marks are kept in whole milliseconds (readstate.go) while a message's
// sent time is in nanoseconds, so a mark made "through" a message's own time
// truncates below it. An unread cursor therefore covers the whole millisecond
// it names: a row is unread only if it was sent in a later millisecond. 0 (from
// the beginning) stays 0.
func throughMilli(ns int64) int64 {
	if ns <= 0 {
		return ns
	}
	return ns - ns%int64(time.Millisecond) + int64(time.Millisecond) - 1
}

func throughMillis(sinceNano map[string]int64) map[string]int64 {
	out := make(map[string]int64, len(sinceNano))
	for ch, ns := range sinceNano {
		out[ch] = throughMilli(ns)
	}
	return out
}
