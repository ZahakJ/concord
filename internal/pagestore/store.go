package pagestore

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/ZahakJ/concord/internal/pages"
	"modernc.org/sqlite"
)

// Config is a store's operator settings.
type Config struct {
	// Dir holds store.db. Created 0700.
	Dir string
	// MaxDisk is the bytes the operator gives the store (--max-disk). The
	// store holds at most MaxDisk / AllocBytes allocations; past that `open`
	// is refused and nothing is evicted.
	MaxDisk int64
	// DailyBytes is the egress cap a UTC day (CONCORD_STORE_DAILY_GB). There
	// is no unlimited setting: zero or less is refused by New.
	DailyBytes int64
	// Token switches admission from the operator's code to the blind token
	// (slice 2b). Off by default. On, it needs Tokens, and `open` takes
	// only a token: a code alone is refused.
	Token bool
	// Tokens is the token admission: a *Tokens (LoadTokens), which is also
	// the issuer that answers `issue` and `tokenkey`.
	Tokens Admission
	// Now is the clock; nil is time.Now. Tests move it.
	Now func() time.Time
	// Getenv reads the Social switch (CONCORD_SOCIAL); nil is os.Getenv.
	// Open and RunNode refuse to start a store without it.
	Getenv func(string) string
	// Relays is the rendezvous relays the node holds a reservation at and
	// takes circuits from (--relay; slice 3b). None: the node takes no
	// circuit, as before. Only RunNode reads it.
	Relays []peer.AddrInfo
}

// socialOn says whether the Social switch is on for cfg.
func socialOn(cfg Config) bool {
	getenv := cfg.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	return pages.SocialEnabled(getenv)
}

// DefaultDailyGB is the egress cap when CONCORD_STORE_DAILY_GB is unset:
// three times the load of 1,000 users in SOCIAL.md §7.
const DefaultDailyGB = 30

// Store is the disk and the rules. It is safe for concurrent use; writes
// are serialised.
type Store struct {
	db    *sql.DB
	node  []byte // the node id every signed request must name
	cfg   Config
	now   func() time.Time
	admit Admission
	// tokens is the issuer for `issue` and `tokenkey`: set when the token
	// is on and Config.Tokens is a *Tokens.
	tokens *Tokens
	eg     *egress

	mu  sync.Mutex // serialises every write
	lim limits     // the service loop's (service.go)
	mem *inflight  // bytes of bodies and replies in memory (service.go)

	ckmu    sync.Mutex     // orders closing against new work (serve)
	ckWant  chan struct{}  // asks the checkpointer for a checkpoint
	ckDone  atomic.Int64   // checkpoints that finished (for tests)
	ckAsked atomic.Int64   // erasures asked for (for tests)
	ckTried atomic.Int64   // of those, the ones a finished run covered (for tests)
	closing chan struct{}  // closed by Close
	bg      sync.WaitGroup // the GC loop and the checkpointer
	serving sync.WaitGroup // streams being served

	hmu   sync.Mutex
	heads map[string]int64 // session → unix second of its last heads
	keys  map[string]int64 // session → unix second of its last tokenkey

	// issued is what `issue` answers again for a short while (token.go),
	// under mu; memory only.
	issued map[string]issued

	// dirty says this process wrote rows reorder puts in key order since
	// the last reorder (fix check 2b r2, R3). It starts true, so the first
	// GC after a start reorders whatever was written before it.
	dirty    atomic.Bool
	reorders atomic.Int64 // reorders that finished (for tests)
	// tmp is the directory inside Dir where SQLite's sorter writes its
	// temporary files (fix check 2b r2, R2).
	tmp string

	// attached is the host Attach serves on, for Held.
	attached atomic.Pointer[attachedHost]
}

// Open opens (or creates) the store in cfg.Dir for the node whose id is
// node. Operator commands, which verify nothing, may pass a nil node. It
// refuses with ErrSocialOff unless the Social switch is on (cfg.Getenv):
// Command checks it first, and Open checks again, so no other caller opens
// a store with Social off (review F16).
func Open(cfg Config, node []byte) (*Store, error) {
	if !socialOn(cfg) {
		return nil, ErrSocialOff
	}
	return open(cfg, node)
}

// open is Open after the switch.
func open(cfg Config, node []byte) (*Store, error) {
	if cfg.DailyBytes <= 0 {
		return nil, errors.New("pagestore: the daily egress cap must be above zero; there is no unlimited setting")
	}
	if cfg.MaxDisk < AllocBytes {
		return nil, fmt.Errorf("pagestore: max disk %d is below one allocation (%d bytes)", cfg.MaxDisk, AllocBytes)
	}
	s := &Store{node: bytes.Clone(node), cfg: cfg, now: cfg.Now, heads: map[string]int64{}, keys: map[string]int64{},
		issued: map[string]issued{}, lim: defaultLimits,
		closing: make(chan struct{}), ckWant: make(chan struct{}, 1)}
	s.mem = newInflight(s.lim)
	if s.now == nil {
		s.now = time.Now
	}
	if cfg.Token {
		if cfg.Tokens == nil || cfg.Tokens.Kind() != "token" {
			return nil, errors.New("pagestore: token admission is switched on without a token key; switch it off to admit by code")
		}
		s.admit = cfg.Tokens
		s.tokens, _ = cfg.Tokens.(*Tokens)
	} else {
		s.admit = codeAdmission{}
	}
	s.eg = newEgress(cfg.DailyBytes)
	if err := privateDir(cfg.Dir); err != nil {
		return nil, err
	}
	path := filepath.Join(cfg.Dir, "store.db")
	// A database made by an earlier, unreleased build (slice 2a, or 2b
	// before its fix round) is refused, read only, before anything is
	// written to it or made beside it: no store of that shape was ever
	// released, so there is no upgrade.
	if fi, err := os.Stat(path); err == nil && fi.Size() > 0 {
		if err := checkShape(path); err != nil {
			return nil, err
		}
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	f.Close()
	// secure_delete zeroes what a delete frees in the database file; the
	// write-ahead log's old frames are cleared by checkpoint (below).
	// synchronous(FULL): a commit is on the disk before its reply, so a power
	// cut after "Removed." does not bring the allocation back. _txlock:
	// a write transaction takes the lock when it begins, so busy_timeout
	// queues it behind the operator's command instead of failing it.
	// max_page_count is the backstop under --max-disk.
	dsn := fmt.Sprintf("file:%s?_txlock=immediate&_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)"+
		"&_pragma=secure_delete(ON)&_pragma=synchronous(FULL)&_pragma=journal_size_limit(0)&_pragma=max_page_count(%d)",
		path, cfg.MaxDisk/4096+1024)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	s.tmp = filepath.Join(cfg.Dir, "tmp")
	if err := useTempDir(db, s); err != nil {
		db.Close()
		return nil, err
	}
	if _, err := db.Exec(schema); err != nil {
		s.dropTempDir(db)
		db.Close()
		return nil, err
	}
	s.db = db
	var day int64
	if err := addOwnColumn(db); err != nil {
		s.dropTempDir(db)
		db.Close()
		return nil, err
	}
	var marks [4]int64
	if db.QueryRow(`SELECT day, heads, shared, floors, own FROM egress WHERE k = 0`).Scan(&day, &marks[0], &marks[1], &marks[2], &marks[3]) == nil {
		s.eg.load(s.now(), day, marks)
	}
	if err := s.loadOwnUse(); err != nil {
		s.dropTempDir(db)
		db.Close()
		return nil, err
	}
	s.eg.save = func(day int64, m [4]int64) error {
		_, err := s.db.Exec(`INSERT INTO egress (k, day, heads, shared, floors, own) VALUES (0, ?, ?, ?, ?, ?)
			ON CONFLICT(k) DO UPDATE SET day = excluded.day, heads = excluded.heads, shared = excluded.shared, floors = excluded.floors, own = excluded.own`,
			day, m[0], m[1], m[2], m[3])
		return err
	}
	s.eg.saveOwn = s.saveOwnUse
	s.bg.Add(1)
	go s.checkpointer()
	return s, nil
}

// ErrOldStore is a store.db made by an earlier, unreleased build: slice 2a,
// or slice 2b before its fix round, whose tables kept a row id in the order
// of writing. No store of that shape was released, so none is upgraded.
var ErrOldStore = errors.New("pagestore: store.db is from an earlier unreleased build; delete it")

// keyed are the tables schema makes WITHOUT ROWID.
var keyed = []string{"alloc", "slot", "removed", "blocked", "code", "spent", "keyfloor", "ownuse"}

// checkShape is oldShape on a read-only connection of its own. With no
// write-ahead log beside the file nobody has it open, and it is read as
// immutable, which makes no -wal or -shm file; with one, another process
// (a running node) may be writing, and it is read with SQLite's locks,
// in the files already there.
func checkShape(path string) error {
	mode := "immutable=1"
	if _, err := os.Stat(path + "-wal"); err == nil {
		mode = "mode=ro&_pragma=busy_timeout(5000)"
	}
	db, err := sql.Open("sqlite", "file:"+path+"?"+mode)
	if err != nil {
		return err
	}
	defer db.Close()
	return oldShape(db)
}

// oldShape refuses a database in a shape schema does not make: one of the
// keyed tables with a row id, or tokenfloor without its key column. It
// only reads.
func oldShape(db *sql.DB) error {
	for _, t := range keyed {
		var def string
		err := db.QueryRow(`SELECT sql FROM sqlite_master WHERE type = 'table' AND name = ?`, t).Scan(&def)
		if err == sql.ErrNoRows {
			continue
		}
		if err != nil {
			return err
		}
		if !strings.Contains(def, "WITHOUT ROWID") {
			return fmt.Errorf("%w (table %s has a row id)", ErrOldStore, t)
		}
	}
	var tables, keys int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'tokenfloor'`).Scan(&tables); err != nil {
		return err
	}
	if tables == 0 {
		return nil
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('tokenfloor') WHERE name = 'key'`).Scan(&keys); err != nil {
		return err
	}
	if keys == 0 {
		return fmt.Errorf("%w (tokenfloor has no key column)", ErrOldStore)
	}
	return nil
}

// SQLite's sorter (REINDEX, CREATE INDEX, a large ORDER BY) writes what
// passes its memory to temporary files. Left to itself it puts them in
// SQLITE_TMPDIR, TMPDIR or /var/tmp: outside --dir, not zeroed by
// secure_delete, not counted by --max-disk; and REINDEX obj at every GC
// wrote the names, slot ids and hashes of all objects there from about a
// thousand objects on (fix check 2b r2, R2). Kept in memory instead, a
// reorder of 120,000 objects took 74 MiB more (measured); so the files go
// to Dir/tmp, 0700, unlinked by SQLite as soon as they are made.
//
// The directory is one for the process (SQLite's temp_store_directory).
// A node or a command opens one store; when a process opens several (the
// tests), the last opened that is still open names it.
var (
	tempMu     sync.Mutex
	tempStores []*Store
)

func useTempDir(db *sql.DB, s *Store) error {
	if err := privateDir(s.tmp); err != nil {
		return err
	}
	tempMu.Lock()
	defer tempMu.Unlock()
	if err := setTempDir(db, s.tmp); err != nil {
		return err
	}
	tempStores = append(tempStores, s)
	return nil
}

func setTempDir(db *sql.DB, dir string) error {
	_, err := db.Exec(`PRAGMA temp_store_directory = '` + strings.ReplaceAll(dir, "'", "''") + `'`)
	return err
}

// afterSort, when set, runs in reorder after the sort. Only the package's
// tests set it.
var afterSort func()

// tempReady makes the store's temporary directory again if it is gone,
// checks that a file can be made in it, and, with name, names it to SQLite
// again (another store of the process may have named its own). It returns
// the directory as it found it.
func (s *Store) tempReady(name bool) (os.FileInfo, error) {
	tempMu.Lock()
	defer tempMu.Unlock()
	if err := privateDir(s.tmp); err != nil {
		return nil, fmt.Errorf("reorder: temporary directory %s: %w", s.tmp, err)
	}
	f, err := os.CreateTemp(s.tmp, "probe")
	if err != nil {
		return nil, fmt.Errorf("reorder: temporary directory %s is not writable: %w", s.tmp, err)
	}
	f.Close()
	if err := os.Remove(f.Name()); err != nil {
		return nil, fmt.Errorf("reorder: temporary directory %s: %w", s.tmp, err)
	}
	if name {
		if err := setTempDir(s.db, s.tmp); err != nil {
			return nil, err
		}
	}
	return os.Stat(s.tmp)
}

// dropTempDir hands the temporary directory to the last store still open,
// if this one had it.
func (s *Store) dropTempDir(db *sql.DB) {
	tempMu.Lock()
	defer tempMu.Unlock()
	i := slices.Index(tempStores, s)
	if i < 0 {
		return
	}
	last := i == len(tempStores)-1
	tempStores = slices.Delete(tempStores, i, i+1)
	if last && len(tempStores) > 0 {
		_ = setTempDir(db, tempStores[len(tempStores)-1].tmp)
	}
}

// Close stops the store: it takes no new stream, waits for the streams
// being served (close the host first: stopNode) and for its background
// work (the GC loop of Attach, the checkpointer), writes the day's exact
// egress totals if this store charged any, puts in key order what this
// process wrote since the last reorder (an operator's command, or the
// node's last window: fix check 2b r2, R3 and I5), and closes the disk
// after a last checkpoint.
func (s *Store) Close() error {
	s.ckmu.Lock()
	select {
	case <-s.closing:
	default:
		close(s.closing)
	}
	s.ckmu.Unlock()
	s.serving.Wait()
	s.bg.Wait()
	s.eg.flush(s.now())
	s.mu.Lock()
	rerr := s.reorderIfDirty()
	s.mu.Unlock()
	s.checkpoint()
	s.dropTempDir(s.db)
	return errors.Join(rerr, s.db.Close())
}

// enter counts a stream being served, or says the store is closing.
func (s *Store) enter() bool {
	s.ckmu.Lock()
	defer s.ckmu.Unlock()
	select {
	case <-s.closing:
		return false
	default:
	}
	s.serving.Add(1)
	return true
}

// checkpointWait bounds one checkpoint's wait for readers to leave. While
// it waits it holds SQLite's write lock, so it is short: a writer waits at
// most this long behind it (fix check 2a r2, finding 4).
const checkpointWait = 100 * time.Millisecond

// ckEvery and ckFor are how a checkpoint that a reader held up is tried
// again: every quarter second, for a minute. Past that the next erasure or
// GC (ten minutes) asks again.
const (
	ckEvery = 250 * time.Millisecond
	ckFor   = time.Minute
)

// checkpoint writes the write-ahead log back and truncates it, so the
// frames that held erased objects leave the disk (Concord's own store does
// the same, internal/store CheckpointDeletes). It waits at most
// checkpointWait for readers, and reports whether it finished.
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
	ok := err == nil && busy == 0
	if ok {
		s.ckDone.Add(1)
	}
	return ok
}

// erased runs after anything that deletes. It asks the checkpointer and
// returns at once: the checkpoint runs outside the store's write lock, one
// at a time, and every erasure asked for while one runs is covered by the
// next (fix check 2a r2, finding 4: it ran under the lock, and every
// writer waited up to a second behind a reader).
func (s *Store) erased() {
	s.ckAsked.Add(1)
	select {
	case s.ckWant <- struct{}{}:
	default:
	}
}

// checkpointer runs the checkpoints erased asks for until the store
// closes: at once, and while a reader holds one up, again every ckEvery
// for ckFor.
func (s *Store) checkpointer() {
	defer s.bg.Done()
	for {
		select {
		case <-s.closing:
			return
		case <-s.ckWant:
		}
		asked := s.ckAsked.Load()
		for until := time.Now().Add(ckFor); !s.checkpoint(); {
			if time.Now().After(until) {
				break
			}
			select {
			case <-s.closing:
				return
			case <-time.After(ckEvery):
			}
		}
		s.ckTried.Store(asked)
	}
}

// What the disk holds, all of it (SOCIAL.md §6.4; HANDIN-2a lists it):
//
//   - alloc: an allocation's public key A.pub, its id SHA-256(A.pub)[:16],
//     its counter, and the unix second it was last touched.
//   - slot: a slot's id and public key W.pub, the allocation holding it,
//     its counters, the version, epoch and time of its head and 16 bytes of
//     the head's hash.
//   - obj: sealed objects (heads, chunks, pictures, notes), each with its
//     hash, size and the second of its last put.
//   - removed: ids of allocations and slots the operator removed (store rm).
//   - blocked: hashes the operator blocked (store block).
//   - code: SHA-256 of each unspent admission code, with its expiry.
//   - egress: one row, the UTC day and its four egress totals (marks):
//     heads, shared, floors, and the owners' own reads (fix round 4a r2).
//   - ownuse: each allocation's own reads (getOwn) today, as a mark a step
//     above its use (fix round 4a r4, Q2): an allocation id, the UTC day,
//     the bytes. Only today's rows: the first write of a new day drops the
//     rest.
//   - gc: one row, the unix second of the last GC that ran.
//   - spent: a hash of each token spent this period and the last
//     (token.go), with the period. Dropped a period after its period ends.
//   - tokenfloor: one row, the lowest period a token may name: the periods
//     below it have had their spent rows dropped (review 2b F4); and the
//     id of the token key it is for (fix check 2b F4).
//   - keyfloor: the id of each token key this store has taken a token of,
//     with its own floor, which never falls (fix check 2b r2, I1).
//
// No table keeps an order of writing in SQL (review 2b F3): every table
// that holds a row per page, per code or per operator act is WITHOUT ROWID,
// keyed by a hash, and obj, which holds large blobs and keeps its rowid, is
// given a random one at each insert. The singletons (egress, gc, tokenfloor)
// have the row id 0. In the file, a b-tree page keeps its cells in the
// order they were written; reorder (at each GC) writes those tables and
// the indexes again in key order (fix check 2b, F3).
//
// A dropped slot's row (its id, W.pub and counters) stays 35 days after the
// drop, so that a request signed before the drop cannot bring it back, and
// then goes. Nothing else: no address, no session, no account or device
// key.
const schema = `
CREATE TABLE IF NOT EXISTS alloc (
	id BLOB PRIMARY KEY, pub BLOB NOT NULL, seq INTEGER NOT NULL, touched INTEGER NOT NULL) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS slot (
	id BLOB PRIMARY KEY, alloc BLOB NOT NULL, pub BLOB NOT NULL,
	seq INTEGER NOT NULL DEFAULT 0, dropped INTEGER NOT NULL DEFAULT 0, -- unix second of the drop; 0 is live
	hver INTEGER NOT NULL DEFAULT 0, hepoch INTEGER NOT NULL DEFAULT 0,
	hchanged INTEGER NOT NULL DEFAULT 0, hhash BLOB) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS slot_alloc ON slot(alloc);
CREATE TABLE IF NOT EXISTS obj (
	slot BLOB NOT NULL, name TEXT NOT NULL, hash BLOB NOT NULL, size INTEGER NOT NULL,
	put INTEGER NOT NULL, data BLOB NOT NULL, -- rowid: random
	PRIMARY KEY (slot, name));
CREATE INDEX IF NOT EXISTS obj_hash ON obj(hash);
CREATE TABLE IF NOT EXISTS removed (id BLOB PRIMARY KEY) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS blocked (hash BLOB PRIMARY KEY) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS code (hash BLOB PRIMARY KEY, expires INTEGER NOT NULL) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS egress (
	k INTEGER PRIMARY KEY CHECK (k = 0), day INTEGER NOT NULL,
	heads INTEGER NOT NULL, shared INTEGER NOT NULL, floors INTEGER NOT NULL,
	own INTEGER NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS gc (k INTEGER PRIMARY KEY CHECK (k = 0), last INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS spent (hash BLOB PRIMARY KEY, period INTEGER NOT NULL) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS tokenfloor (k INTEGER PRIMARY KEY CHECK (k = 0), period INTEGER NOT NULL, key BLOB);
CREATE TABLE IF NOT EXISTS keyfloor (key BLOB PRIMARY KEY, period INTEGER NOT NULL) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS ownuse (alloc BLOB PRIMARY KEY, day INTEGER NOT NULL, used INTEGER NOT NULL) WITHOUT ROWID;
`

// reordered are the tables reorder writes again in key order, with their
// keys.
var reordered = []struct{ table, key string }{
	{"alloc", "id"}, {"slot", "id"}, {"removed", "id"}, {"blocked", "hash"}, {"code", "hash"}, {"spent", "hash"},
	{"ownuse", "alloc"},
}

// reorder writes the small tables again in key order, and obj's indexes
// and slot's, in one transaction (fix check 2b, F3). A b-tree page keeps
// its cells where they were written, from the end of the page down, so
// the bytes of a page said in what order its rows came, which for alloc
// was the order of opening, exactly, on a store of up to about 45 pages.
// Each table is read ORDER BY its key, emptied, and written again in that
// order; REINDEX does the same for the indexes. secure_delete zeroes the
// pages that held the old order, and erased asks for the checkpoint that
// takes them out of the log. The GC runs it, held or not: what it writes
// does not depend on the clock. Between two runs, the rows written since
// the last lie in their order of writing: that is a window of one GC
// interval. obj's own pages are not written again (they hold the blobs);
// its rows are placed by random row ids, but the few that share a page
// lie in the order they were put.
func (s *Store) reorder() (err error) {
	s.dirty.Store(false)
	defer func() {
		if err != nil {
			s.dirty.Store(true)
		}
	}()
	// The sorter's files go to --dir/tmp or the reorder does not run
	// (box run 2b r3, D2): SQLite looks at temp_store_directory each time
	// and, if it cannot use it, goes on to SQLITE_TMPDIR, TMPDIR, /var/tmp,
	// saying nothing. So the directory is made again if gone and checked
	// writable before, and checked to be the same and still writable
	// after; otherwise the reorder fails, dirty stays set, the GC reports
	// it, and the next GC tries again.
	before, err := s.tempReady(true)
	if err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var on int
	if err := tx.QueryRow(`PRAGMA secure_delete`).Scan(&on); err != nil {
		return err
	}
	if on != 1 {
		if _, err := tx.Exec(`PRAGMA secure_delete = ON`); err != nil {
			return err
		}
	}
	for _, r := range reordered {
		if err := rewriteTable(tx, r.table, r.key); err != nil {
			return fmt.Errorf("reorder %s: %w", r.table, err)
		}
	}
	for _, ix := range []string{"slot_alloc", "obj"} {
		if _, err := tx.Exec(`REINDEX ` + ix); err != nil {
			return fmt.Errorf("reindex %s: %w", ix, err)
		}
	}
	if afterSort != nil {
		afterSort()
	}
	if after, err := s.tempReady(false); err != nil || !os.SameFile(before, after) {
		return fmt.Errorf("reorder: %s changed while it ran; the sorter's files may have gone outside it: %v", s.tmp, err)
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.reorders.Add(1)
	s.erased()
	return nil
}

// reorderIfDirty is reorder when this process wrote since the last one,
// and nothing otherwise (fix check 2b r2, R3: it ran every ten minutes on
// an idle store, under the write lock, 8 s on 120,000 objects in a race
// build). Under s.mu, which every write in this process holds. A write by
// another process (the operator's command) is reordered by that process's
// Close.
func (s *Store) reorderIfDirty() error {
	if !s.dirty.Load() {
		return nil
	}
	return s.reorder()
}

// wrote marks that rows were written that reorder puts in key order.
func (s *Store) wrote() { s.dirty.Store(true) }

// rewriteTable reads table ORDER BY key, deletes every row and inserts
// them again in that order, in tx.
func rewriteTable(tx *sql.Tx, table, key string) error {
	rows, err := tx.Query(`SELECT * FROM ` + table + ` ORDER BY ` + key)
	if err != nil {
		return err
	}
	cols, err := rows.Columns()
	if err != nil {
		rows.Close()
		return err
	}
	var all [][]any
	for rows.Next() {
		v := make([]any, len(cols))
		p := make([]any, len(cols))
		for i := range v {
			p[i] = &v[i]
		}
		if err := rows.Scan(p...); err != nil {
			rows.Close()
			return err
		}
		all = append(all, v)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM ` + table); err != nil {
		return err
	}
	ins := `INSERT INTO ` + table + ` (` + strings.Join(cols, ", ") + `) VALUES (?` + strings.Repeat(", ?", len(cols)-1) + `)`
	st, err := tx.Prepare(ins)
	if err != nil {
		return err
	}
	defer st.Close()
	for _, v := range all {
		if _, err := st.Exec(v...); err != nil {
			return err
		}
	}
	return nil
}

// randomRowid is a row id for obj: uniform in [1, 2^63).
func randomRowid() int64 {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return int64(binary.BigEndian.Uint64(b[:])>>1) | 1
}

// rowCost is what each object and each slot row (live or dropped) counts
// against an allocation's 16 MiB besides its bytes: SQLite's own overhead
// for a row is about 285 bytes (measured), so 16 MiB of tiny objects is at
// most about twice 16 MiB on disk, not ninety times.
const rowCost = 512

// maxVersion is the highest version any counter takes. A counter at the
// top of the range could never be followed, and SQLite's integers are
// signed: so a version above 2^62 is refused by rule.
const maxVersion = 1 << 62

func (s *Store) maxAllocs() int64 { return s.cfg.MaxDisk / AllocBytes }

func (s *Store) cutoff() int64 { return s.now().Unix() - Retention }

// refuse is the one refusal a reader, or anyone whose signature did not
// verify, ever gets.
var refuse = Response{}

func writer(code string) Response { return Response{Code: code} }

// Handle runs one request in process. session names the caller (for the
// `heads` rate and the memory account); it is never written to disk.
func (s *Store) Handle(req Request, body []byte, session string) (Response, []byte) {
	if !bodyFits(Request{Verb: req.Verb, Size: int64(len(body))}) {
		return refuse, nil
	}
	x := &exchange{peer: session}
	defer func() { s.mem.give(x.accts(), x.held) }()
	return s.handle(req, body, x)
}

func (s *Store) handle(req Request, body []byte, x *exchange) (Response, []byte) {
	switch req.Verb {
	case VerbGet:
		if len(req.Key) != 0 || len(req.Sig) != 0 {
			return s.getOwn(req, x)
		}
		return s.get(req, x)
	case VerbHeads:
		return s.headsTable(req, x)
	case VerbIssue:
		return s.issue(body, x)
	case VerbTokenKey:
		return s.tokenKey(x)
	case VerbOpen, VerbRenew, VerbSlot, VerbPut, VerbDel, VerbDrop:
	default:
		return refuse, nil
	}
	sum := sha256.Sum256(body)
	switch s.verified(req, int64(len(body)), sum) {
	case sigBad:
		return refuse, nil
	case sigExpired:
		return Response{Code: CodeExpired, Time: s.now().Unix()}, nil
	}
	if req.Version > maxVersion {
		return writer(CodeRefused), nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var resp Response
	var err error
	switch req.Verb {
	case VerbOpen:
		resp, err = s.open(req, body)
	case VerbRenew:
		resp, err = s.renew(req)
	case VerbSlot:
		resp, err = s.slot(req, body)
	case VerbPut:
		resp, err = s.put(req, body, sum)
	case VerbDel, VerbDrop:
		resp, err = s.del(req)
	}
	if err != nil {
		return writer(CodeRefused), nil
	}
	if resp.OK {
		s.wrote()
	}
	return resp, nil
}

const (
	sigOK = iota
	sigBad
	sigExpired
)

// verified checks the signature, then the expiry window. A request whose
// signature holds and whose expiry does not is told so, with the store's
// time, so a device with a slow clock can say why (review F12); anyone
// else gets the one refusal.
func (s *Store) verified(req Request, size int64, sum [32]byte) int {
	if len(req.Key) != ed25519.PublicKeySize || len(req.Sig) != ed25519.SignatureSize || req.Size != size {
		return sigBad
	}
	if !ed25519.Verify(req.Key, message(req.Verb, s.node, req.Key, req.Name, req.Version, req.Expiry, sum), req.Sig) {
		return sigBad
	}
	now := s.now().Unix()
	if req.Expiry <= now || req.Expiry > now+MaxAhead {
		return sigExpired
	}
	return sigOK
}

func idOf(pub []byte) []byte {
	sl := pages.SlotOf(pub)
	return sl[:]
}

func (s *Store) isRemoved(q querier, id []byte) bool {
	var one int
	return q.QueryRow(`SELECT 1 FROM removed WHERE id = ?`, id).Scan(&one) == nil
}

type querier interface {
	QueryRow(string, ...any) *sql.Row
}

type allocRow struct {
	id      []byte
	seq     uint64
	touched int64
}

// liveAlloc returns the allocation with this id if it has not expired.
func (s *Store) liveAlloc(q querier, id []byte) (allocRow, bool) {
	a := allocRow{id: id}
	err := q.QueryRow(`SELECT seq, touched FROM alloc WHERE id = ? AND touched >= ?`, id, s.cutoff()).Scan(&a.seq, &a.touched)
	return a, err == nil
}

func (s *Store) liveAllocs(q querier) int64 {
	var n int64
	_ = q.QueryRow(`SELECT COUNT(*) FROM alloc WHERE touched >= ?`, s.cutoff()).Scan(&n)
	return n
}

func (s *Store) open(req Request, cred []byte) (Response, error) {
	if req.Kind != s.admit.Kind() || req.Version == 0 {
		return writer(CodeRefused), nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return refuse, err
	}
	defer tx.Rollback()
	id := idOf(req.Key)
	if s.isRemoved(tx, id) {
		return writer(CodeRemoved), nil
	}
	// An expired allocation that GC has not reached yet goes now, with all
	// it held, and the key is free again.
	for _, q := range []string{
		`DELETE FROM obj WHERE slot IN (SELECT slot.id FROM slot JOIN alloc ON alloc.id = slot.alloc WHERE alloc.id = ? AND alloc.touched < ?)`,
		`DELETE FROM slot WHERE alloc IN (SELECT id FROM alloc WHERE id = ? AND touched < ?)`,
		`DELETE FROM alloc WHERE id = ? AND touched < ?`,
	} {
		if _, err := tx.Exec(q, id, s.cutoff()); err != nil {
			return refuse, err
		}
	}
	var one int
	if tx.QueryRow(`SELECT 1 FROM alloc WHERE id = ?`, id).Scan(&one) == nil {
		return writer(CodeRefused), nil
	}
	// The credential first, so only its holder learns that the store is
	// full (review F10). It is spent inside tx, and a full store returns
	// without committing: the spend is rolled back, so a full store spends
	// nobody's code, and evicts nothing.
	if err := s.admit.Admit(tx, cred, s.node, s.now()); err != nil {
		return writer(CodeRefused), nil
	}
	if s.liveAllocs(tx) >= s.maxAllocs() {
		return writer(CodeFull), nil
	}
	if _, err := tx.Exec(`INSERT INTO alloc (id, pub, seq, touched) VALUES (?, ?, ?, ?)`, id, req.Key, req.Version, s.now().Unix()); err != nil {
		return refuse, err
	}
	if err := tx.Commit(); err != nil {
		return refuse, err
	}
	// The spent code's hash, and whatever an expired allocation held,
	// leave the write-ahead log now, not at the next GC (fix check 2a,
	// finding 6).
	s.erased()
	return Response{OK: true}, nil
}

// allocFor finds the live allocation of an A-signed request and checks its
// counter. ok false means resp is the answer.
func (s *Store) allocFor(tx *sql.Tx, req Request) (a allocRow, resp Response, ok bool) {
	id := idOf(req.Key)
	if s.isRemoved(tx, id) {
		return a, writer(CodeRemoved), false
	}
	a, live := s.liveAlloc(tx, id)
	if !live {
		return a, writer(CodeRefused), false
	}
	if req.Version <= a.seq {
		return a, Response{Code: CodeStale, Version: a.seq}, false
	}
	return a, Response{}, true
}

func (s *Store) renew(req Request) (Response, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return refuse, err
	}
	defer tx.Rollback()
	a, resp, ok := s.allocFor(tx, req)
	if !ok {
		return resp, nil
	}
	if _, err := tx.Exec(`UPDATE alloc SET seq = ?, touched = ? WHERE id = ?`, req.Version, s.now().Unix(), a.id); err != nil {
		return refuse, err
	}
	return Response{OK: true}, tx.Commit()
}

func (s *Store) slot(req Request, wpub []byte) (Response, error) {
	if len(wpub) != ed25519.PublicKeySize || req.Name != hex.EncodeToString(idOf(wpub)) ||
		!ed25519.Verify(wpub, ClaimMessage(s.node, wpub, req.Key, req.Version, req.Expiry), req.Claim) {
		return writer(CodeRefused), nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return refuse, err
	}
	defer tx.Rollback()
	a, resp, ok := s.allocFor(tx, req)
	if !ok {
		return resp, nil
	}
	sid := idOf(wpub)
	if s.isRemoved(tx, sid) {
		return writer(CodeRemoved), nil
	}
	var owner []byte
	var dropped int
	err = tx.QueryRow(`SELECT alloc, dropped FROM slot WHERE id = ?`, sid).Scan(&owner, &dropped)
	switch {
	case err == sql.ErrNoRows:
	case err != nil:
		return refuse, err
	case !bytes.Equal(owner, a.id) && dropped == 0:
		// Another live allocation holds it. (An expired one is gone by GC;
		// until then the slot is not free.)
		if _, live := s.liveAlloc(tx, owner); live {
			return writer(CodeRefused), nil
		}
	}
	if !(err == nil && bytes.Equal(owner, a.id) && dropped == 0) {
		var n int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM slot WHERE alloc = ? AND dropped = 0`, a.id).Scan(&n); err != nil {
			return refuse, err
		}
		if n >= MaxSlots {
			return writer(CodeQuota), nil
		}
		// A new row for this allocation counts against its bytes.
		if err != nil || !bytes.Equal(owner, a.id) {
			if r, err := s.quota(tx, a.id, rowCost); r != nil || err != nil {
				return *r, err
			}
		}
	}
	if _, err := tx.Exec(`INSERT INTO slot (id, alloc, pub) VALUES (?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET alloc = excluded.alloc, dropped = 0`, sid, a.id, wpub); err != nil {
		return refuse, err
	}
	// A slot taken over from an expired allocation keeps nothing of it.
	takeover := err == nil && !bytes.Equal(owner, a.id)
	if takeover {
		if _, err := tx.Exec(`DELETE FROM obj WHERE slot = ?`, sid); err != nil {
			return refuse, err
		}
		if _, err := tx.Exec(`UPDATE slot SET hhash = NULL WHERE id = ?`, sid); err != nil {
			return refuse, err
		}
	}
	if _, err := tx.Exec(`UPDATE alloc SET seq = ?, touched = ? WHERE id = ?`, req.Version, s.now().Unix(), a.id); err != nil {
		return refuse, err
	}
	if err := tx.Commit(); err != nil {
		return refuse, err
	}
	if takeover {
		s.erased()
	}
	return Response{OK: true}, nil
}

type slotRow struct {
	id     []byte
	alloc  []byte
	seq    uint64
	hver   uint64
	hepoch uint32
}

// slotFor finds the live slot of a W-signed request. ok false means resp is
// the answer. A removed slot is said so: the writer proved it holds W.
func (s *Store) slotFor(tx querier, req Request) (sl slotRow, resp Response, ok bool) {
	sl.id = idOf(req.Key)
	if s.isRemoved(tx, sl.id) {
		return sl, writer(CodeRemoved), false
	}
	err := tx.QueryRow(`SELECT slot.alloc, slot.seq, slot.hver, slot.hepoch FROM slot JOIN alloc ON alloc.id = slot.alloc
		WHERE slot.id = ? AND slot.dropped = 0 AND alloc.touched >= ?`, sl.id, s.cutoff()).Scan(&sl.alloc, &sl.seq, &sl.hver, &sl.hepoch)
	if err != nil {
		return sl, writer(CodeRefused), false
	}
	return sl, Response{}, true
}

// used is an allocation's bytes: its objects, and rowCost for each object
// and each slot row it holds, dropped ones included.
func (s *Store) used(q querier, alloc []byte) (int64, error) {
	var n int64
	err := q.QueryRow(`SELECT COALESCE((SELECT SUM(obj.size + ?) FROM obj JOIN slot ON slot.id = obj.slot WHERE slot.alloc = ?), 0)
		+ ? * (SELECT COUNT(*) FROM slot WHERE alloc = ?)`, rowCost, alloc, rowCost, alloc).Scan(&n)
	return n, err
}

// errReputFull is a put again that found no room for its new pages.
var errReputFull = errors.New("pagestore: no room to write the object again on new pages")

// isFull says err is SQLite's "database or disk is full" (SQLITE_FULL),
// which max_page_count (--max-disk) gives.
func isFull(err error) bool {
	var e *sqlite.Error
	return errors.As(err, &e) && e.Code()&0xff == 13
}

// put is the verb put. A row put again goes on new pages; a store with no
// room for the second copy writes it over the old in place (putTx).
func (s *Store) put(req Request, b []byte, sum [32]byte) (Response, error) {
	resp, err := s.putTx(req, b, sum, false)
	if errors.Is(err, errReputFull) {
		return s.putTx(req, b, sum, true)
	}
	return resp, err
}

func (s *Store) putTx(req Request, b []byte, sum [32]byte, inPlace bool) (Response, error) {
	if len(b) == 0 || len(b) > MaxObject {
		return writer(CodeRefused), nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return refuse, err
	}
	defer tx.Rollback()
	sl, resp, ok := s.slotFor(tx, req)
	if !ok {
		return resp, nil
	}
	var one int
	if tx.QueryRow(`SELECT 1 FROM blocked WHERE hash = ?`, sum[:]).Scan(&one) == nil {
		return writer(CodeBlocked), nil
	}
	now := s.now().Unix()
	old := int64(-1)
	_ = tx.QueryRow(`SELECT size FROM obj WHERE slot = ? AND name = ?`, sl.id, req.Name).Scan(&old)
	grow := int64(len(b)) + rowCost // a new row
	if old >= 0 {
		grow = int64(len(b)) - old // a head replaced in its row
	}

	if req.Name == HeadName {
		version, epoch, ok := headOf(b, pages.Slot(sl.id))
		if !ok || version != req.Version {
			return writer(CodeRefused), nil
		}
		// The stored one plus one; a slot that never had a head takes any.
		if sl.hver != 0 && version != sl.hver+1 {
			return Response{Code: CodeStale, Version: sl.hver}, nil
		}
		if epoch < sl.hepoch {
			return Response{Code: CodeStale, Version: sl.hver}, nil
		}
		if r, err := s.quota(tx, sl.alloc, grow); r != nil || err != nil {
			return *r, err
		}
		if _, err := tx.Exec(`UPDATE slot SET hver = ?, hepoch = ?, hchanged = ?, hhash = ? WHERE id = ?`,
			version, epoch, now, sum[:16], sl.id); err != nil {
			return refuse, err
		}
	} else {
		if req.Name != hex.EncodeToString(sum[:]) {
			return writer(CodeRefused), nil
		}
		if req.Version <= sl.seq {
			return Response{Code: CodeStale, Version: sl.seq}, nil
		}
		if old < 0 {
			if r, err := s.quota(tx, sl.alloc, grow); r != nil || err != nil {
				return *r, err
			}
		}
		if _, err := tx.Exec(`UPDATE slot SET seq = ? WHERE id = ?`, req.Version, sl.id); err != nil {
			return refuse, err
		}
	}
	// A put of the same named object again is its touch (the daily
	// refresh). A head is touched only by a new version (as-built item 7).
	// A new row takes a random row id, so obj keeps no order of writing
	// (review 2b F3). A row put again is written as a new row first, on
	// new pages and under a new random row id, and the old row is deleted
	// after (fix check 2b r2, R1): written over in place, a head kept the
	// overflow pages of its first put, and the file offsets of the heads
	// gave the order of opening, exactly. Insert first, under a name of the
	// same length no client can give, as the fix check tried it: the new
	// bytes then never go to the pages the old row frees. It costs about
	// twice the writing of an overwrite. A store at max_page_count has no
	// room for the second copy; then, and only then, the row is written
	// over in place.
	if old >= 0 && inPlace {
		if _, err := tx.Exec(`UPDATE obj SET hash = ?, size = ?, put = ?, data = ? WHERE slot = ? AND name = ?`,
			sum[:], len(b), now, b, sl.id, req.Name); err != nil {
			return refuse, err
		}
	} else {
		name := req.Name
		if old >= 0 {
			name = "~" + req.Name[1:]
		}
		if _, err := tx.Exec(`INSERT INTO obj (rowid, slot, name, hash, size, put, data) VALUES (?, ?, ?, ?, ?, ?, ?)`,
			randomRowid(), sl.id, name, sum[:], len(b), now, b); err != nil {
			if old >= 0 && isFull(err) {
				return refuse, errReputFull
			}
			return refuse, err
		}
		if old >= 0 {
			if _, err := tx.Exec(`DELETE FROM obj WHERE slot = ? AND name = ?`, sl.id, req.Name); err != nil {
				return refuse, err
			}
			if _, err := tx.Exec(`UPDATE obj SET name = ? WHERE slot = ? AND name = ?`, req.Name, sl.id, name); err != nil {
				if isFull(err) {
					return refuse, errReputFull
				}
				return refuse, err
			}
		}
	}
	if _, err := tx.Exec(`UPDATE alloc SET touched = ? WHERE id = ?`, now, sl.alloc); err != nil {
		return refuse, err
	}
	if err := tx.Commit(); err != nil {
		return refuse, err
	}
	// A replaced head leaves the write-ahead log now (fix check 2a,
	// finding 6). A named object put again is the same bytes (its name is
	// their hash), so its touch erases nothing.
	if req.Name == HeadName && old >= 0 {
		s.erased()
	}
	return Response{OK: true}, nil
}

// quota returns a non-nil refusal when growing the allocation by grow bytes
// passes AllocBytes.
func (s *Store) quota(tx *sql.Tx, alloc []byte, grow int64) (*Response, error) {
	if grow <= 0 {
		return nil, nil
	}
	used, err := s.used(tx, alloc)
	if err != nil {
		return &refuse, err
	}
	if used+grow > AllocBytes {
		r := writer(CodeQuota)
		return &r, nil
	}
	return nil, nil
}

// headOf checks a head the way a reader would, against the slot it is put
// in: a door, a room or an owner slot's head (slice 4) of a listed size,
// signed by the slot's key. An owner slot has no epoch: it is zero.
func headOf(b []byte, slot pages.Slot) (version uint64, epoch uint32, ok bool) {
	if d, err := pages.ParseDoor(b, slot); err == nil {
		return d.Version, d.Epoch, true
	}
	if r, err := pages.ParseRoom(b, slot); err == nil {
		return r.Version, r.Epoch, true
	}
	if o, err := pages.ParseOwner(b, slot); err == nil {
		return o.Version, 0, true
	}
	return 0, 0, false
}

// del is `del` (one object) and `drop` (the whole slot, which leaves the
// allocation and its count of 12). What it deletes is then checkpointed out
// of the write-ahead log.
func (s *Store) del(req Request) (Response, error) {
	resp, err := s.delTx(req)
	if err == nil && resp.OK {
		s.erased()
	}
	return resp, err
}

func (s *Store) delTx(req Request) (Response, error) {
	if req.Verb == VerbDrop && req.Name != "" {
		return writer(CodeRefused), nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return refuse, err
	}
	defer tx.Rollback()
	sl, resp, ok := s.slotFor(tx, req)
	if !ok {
		return resp, nil
	}
	if req.Version <= sl.seq {
		return Response{Code: CodeStale, Version: sl.seq}, nil
	}
	if req.Verb == VerbDrop {
		_, err = tx.Exec(`DELETE FROM obj WHERE slot = ?`, sl.id)
		if err == nil {
			_, err = tx.Exec(`UPDATE slot SET dropped = ?, hhash = NULL, seq = ? WHERE id = ?`, max(s.now().Unix(), 1), req.Version, sl.id)
		}
	} else {
		_, err = tx.Exec(`DELETE FROM obj WHERE slot = ? AND name = ?`, sl.id, req.Name)
		if err == nil && req.Name == HeadName {
			// The version stays, so an old head cannot come back.
			_, err = tx.Exec(`UPDATE slot SET hhash = NULL WHERE id = ?`, sl.id)
		}
		if err == nil {
			_, err = tx.Exec(`UPDATE slot SET seq = ? WHERE id = ?`, req.Version, sl.id)
		}
	}
	if err == nil {
		_, err = tx.Exec(`UPDATE alloc SET touched = ? WHERE id = ?`, s.now().Unix(), sl.alloc)
	}
	if err != nil {
		return refuse, err
	}
	return Response{OK: true}, tx.Commit()
}

// get serves one object. Every refusal is the same; the size is said before
// any byte, and a reply over the reader's cap carries no body and spends no
// egress. The object's own size is held in the memory account before its
// bytes are read, and charged to egress before they are sent; serve gives
// back what is not sent.
func (s *Store) get(req Request, x *exchange) (Response, []byte) {
	if len(req.Slot) != pages.SlotSize || req.Max <= 0 {
		return refuse, nil
	}
	cut := s.cutoff()
	var alloc, hash []byte
	var size int64
	err := s.db.QueryRow(`SELECT slot.alloc, obj.size, obj.hash FROM obj JOIN slot ON slot.id = obj.slot JOIN alloc ON alloc.id = slot.alloc
		WHERE obj.slot = ? AND obj.name = ? AND slot.dropped = 0 AND obj.put >= ? AND alloc.touched >= ?`,
		req.Slot, req.Name, cut, cut).Scan(&alloc, &size, &hash)
	if err != nil {
		return refuse, nil
	}
	if size > req.Max {
		return Response{OK: true, Size: size}, nil
	}
	// Held under the reader's peer and under the reads of the allocation:
	// readers of one page, however many identities they use, hold at most
	// the group's share (fix check 2a, finding 2), and never the share its
	// owner writes through (r2, finding 2).
	x.group = "r:" + string(alloc)
	if !s.mem.take(x.accts(), size, s.lim.memWait) {
		return refuse, nil
	}
	x.held += size
	ch, ok := s.eg.get(s.now(), string(alloc), size, s.liveAllocs(s.db))
	if !ok {
		return refuse, nil
	}
	if h := getHook.Load(); h != nil {
		(*h)()
	}
	var data []byte
	// The same object the size was read from: a replaced or deleted one is
	// refused, and its charge given back.
	if err := s.db.QueryRow(`SELECT data FROM obj WHERE slot = ? AND name = ? AND hash = ?`, req.Slot, req.Name, hash).Scan(&data); err != nil || int64(len(data)) != size {
		s.eg.refund(ch, size)
		return refuse, nil
	}
	x.charge = ch
	return Response{OK: true, Size: size, Body: true}, data
}

// getOwn serves one object to its slot's owner: a `get` signed by the key
// whose slot it reads (fix round 4a, M1). The owner is told "absent" apart
// from "not now", which a reader is never told (one refusal for all), and
// its reads are paid from a budget of their own, never from the readers'
// shared half or the page's floor: readers who spend a page's egress for
// the day do not stop its owner from reading its own heads, and so from
// writing (SOCIAL §8 "Reads in a loop"). They are paid from the cap's own
// part (a twentieth, on the disk with the day) and at most ownDaily bytes
// an allocation a UTC day: about the whole allocation read twice, which a
// publish needs at most once (egress.own).
func (s *Store) getOwn(req Request, x *exchange) (Response, []byte) {
	if len(req.Slot) != pages.SlotSize || req.Max <= 0 || len(req.Key) != ed25519.PublicKeySize {
		return refuse, nil
	}
	switch s.verified(req, 0, sha256.Sum256(nil)) {
	case sigBad:
		return refuse, nil
	case sigExpired:
		return Response{Code: CodeExpired, Time: s.now().Unix()}, nil
	}
	if !bytes.Equal(idOf(req.Key), req.Slot) {
		return refuse, nil // a key reads its own slot only
	}
	cut := s.cutoff()
	var alloc, hash []byte
	var size int64
	err := s.db.QueryRow(`SELECT slot.alloc, obj.size, obj.hash FROM obj JOIN slot ON slot.id = obj.slot JOIN alloc ON alloc.id = slot.alloc
		WHERE obj.slot = ? AND obj.name = ? AND slot.dropped = 0 AND obj.put >= ? AND alloc.touched >= ?`,
		req.Slot, req.Name, cut, cut).Scan(&alloc, &size, &hash)
	if errors.Is(err, sql.ErrNoRows) {
		return writer(CodeAbsent), nil
	}
	if err != nil {
		return writer(CodeBusy), nil
	}
	if size > req.Max {
		return Response{OK: true, Size: size}, nil
	}
	x.group = "w:" + string(alloc)
	if !s.mem.take(x.accts(), size, s.lim.memWait) {
		return writer(CodeBusy), nil
	}
	x.held += size
	ch, ok := s.eg.own(s.now(), string(alloc), size, s.liveAllocs(s.db))
	if !ok {
		return writer(CodeBusy), nil
	}
	var data []byte
	if err := s.db.QueryRow(`SELECT data FROM obj WHERE slot = ? AND name = ? AND hash = ?`, req.Slot, req.Name, hash).Scan(&data); err != nil || int64(len(data)) != size {
		s.eg.refund(ch, size)
		return writer(CodeBusy), nil
	}
	x.charge = ch
	return Response{OK: true, Size: size, Body: true}, data
}

// loadOwnUse reads today's own use of each allocation (fix round 4a r4,
// Q2) into the egress account. A store.db from before has the table made
// empty by schema.
func (s *Store) loadOwnUse() error {
	rows, err := s.db.Query(`SELECT alloc, day, used FROM ownuse`)
	if err != nil {
		return err
	}
	defer rows.Close()
	by := map[int64]map[string]int64{}
	for rows.Next() {
		var a []byte
		var day, used int64
		if err := rows.Scan(&a, &day, &used); err != nil {
			return err
		}
		if by[day] == nil {
			by[day] = map[string]int64{}
		}
		by[day][string(a)] = used
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for day, used := range by {
		s.eg.loadOwn(s.now(), day, used) // only today's are taken
	}
	return nil
}

// saveOwnUse writes the given allocations' own marks for day and drops the
// rows of any other day, in one transaction. A new row lands where it was
// written in its page, so the table is reordered with the others.
func (s *Store) saveOwnUse(day int64, marks map[string]int64) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM ownuse WHERE day <> ?`, day); err != nil {
		return err
	}
	for a, n := range marks {
		if _, err := tx.Exec(`INSERT INTO ownuse (alloc, day, used) VALUES (?, ?, ?)
			ON CONFLICT(alloc) DO UPDATE SET day = excluded.day, used = excluded.used`, []byte(a), day, n); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.wrote()
	return nil
}

// addOwnColumn gives a store.db made before fix round 4a r2 the egress
// table's own column (N7): its day's own total starts at zero.
func addOwnColumn(db *sql.DB) error {
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('egress') WHERE name = 'own'`).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return nil
	}
	_, err := db.Exec(`ALTER TABLE egress ADD COLUMN own INTEGER NOT NULL DEFAULT 0`)
	return err
}

// getHook, when set, runs in get between the lookup of an object's size and
// the read of its bytes. Only a test sets it, to replace the object there.
var getHook atomic.Pointer[func()]

// HeadsID is a slot's name in the table of heads:
// SHA-256("concord store heads v1" 0x00 ‖ slot)[:16]. A reader finds its
// own slots by hashing them; anyone else learns no slot it can `get`
// (review F3a; SOCIAL.md §3.4).
func HeadsID(slot pages.Slot) [16]byte {
	h := sha256.New()
	h.Write([]byte(labelHeads))
	h.Write(slot[:])
	var id [16]byte
	copy(id[:], h.Sum(nil))
	return id
}

const labelHeads = "concord store heads v1\x00"

// headsTable is the table of changed heads: HeadsID 16 ‖ version 8 ‖
// SHA-256(head)[:16] for every live slot whose head changed in the span,
// sorted by HeadsID. One a minute per session, paid from the heads tenth
// only.
func (s *Store) headsTable(req Request, x *exchange) (Response, []byte) {
	span, ok := Spans[req.Since]
	if !ok || req.Max <= 0 {
		return refuse, nil
	}
	now := s.now()
	if !s.turn(s.heads, x.peer, now.Unix()) {
		return refuse, nil
	}
	since := int64(0)
	if span > 0 {
		since = now.Unix() - span
	}
	cut := s.cutoff()
	const from = ` FROM slot JOIN alloc ON alloc.id = slot.alloc
		JOIN obj ON obj.slot = slot.id AND obj.name = 'head'
		WHERE slot.dropped = 0 AND slot.hhash IS NOT NULL AND slot.hchanged >= ? AND alloc.touched >= ? AND obj.put >= ?`
	var count int64
	if s.db.QueryRow(`SELECT COUNT(*)`+from, since, cut, cut).Scan(&count) != nil {
		return refuse, nil
	}
	size := count * headEntrySz
	if size > req.Max {
		return Response{OK: true, Size: size}, nil
	}
	// Held before the table is built, and the table is built to at most
	// what was held: under the reader's own peer (and address) only, so
	// strangers who stall their tables hold their own keys, not one key
	// every reader of the table shares (fix check 2a r2, finding 2).
	x.group = ""
	if !s.mem.take(x.accts(), size, s.lim.memWait) {
		return refuse, nil
	}
	x.held += size
	rows, err := s.db.Query(`SELECT slot.id, slot.hver, slot.hhash`+from+` LIMIT ?`, since, cut, cut, count)
	if err != nil {
		return refuse, nil
	}
	defer rows.Close()
	out := make([]byte, 0, size)
	for rows.Next() {
		var id, h []byte
		var v uint64
		if rows.Scan(&id, &v, &h) != nil || len(id) != 16 || len(h) != 16 {
			return refuse, nil
		}
		hid := HeadsID(pages.Slot(id))
		out = append(out, hid[:]...)
		out = binary.BigEndian.AppendUint64(out, v)
		out = append(out, h...)
	}
	if rows.Err() != nil {
		return refuse, nil
	}
	// Sorted by the name a reader looks up, which says nothing about when
	// or in what order slots were written.
	n := len(out) / headEntrySz
	idx := make([]int, n)
	for i := range idx {
		idx[i] = i
	}
	slices.SortFunc(idx, func(a, b int) int {
		return bytes.Compare(out[a*headEntrySz:a*headEntrySz+16], out[b*headEntrySz:b*headEntrySz+16])
	})
	sorted := make([]byte, 0, len(out))
	for _, i := range idx {
		sorted = append(sorted, out[i*headEntrySz:(i+1)*headEntrySz]...)
	}
	out = sorted
	ch, ok := s.eg.heads(now, int64(len(out)))
	if !ok {
		return refuse, nil
	}
	x.charge = ch
	return Response{OK: true, Size: int64(len(out)), Body: true}, out
}

// headsTurn records a session's `heads` and says whether its minute is up.
func (s *Store) headsTurn(session string, now int64) bool { return s.turn(s.heads, session, now) }

// turn records a session's request in a rate table (s.heads for `heads`,
// s.keys for `tokenkey`) and says whether its minute is up. The table of
// sessions is bounded: when full, the oldest entry goes, so throwaway
// identities can thin the rate but never refuse an honest reader (review
// F9). A request refused for its size is still recorded: it ran the query,
// and the rate is what keeps that query from running in a loop.
func (s *Store) turn(m map[string]int64, session string, now int64) bool {
	s.hmu.Lock()
	defer s.hmu.Unlock()
	if last, seen := m[session]; seen && now-last < headsPerMin {
		return false
	}
	if _, seen := m[session]; !seen && len(m) >= maxSessions {
		for k, t := range m {
			if now-t >= headsPerMin {
				delete(m, k)
			}
		}
		if len(m) >= maxSessions {
			var oldest string
			ot := int64(math.MaxInt64)
			for k, t := range m {
				if t < ot {
					oldest, ot = k, t
				}
			}
			delete(m, oldest)
		}
	}
	m[session] = now
	return true
}

// GC deletes everything untouched for 35 days, spent-out codes, and the
// heads rate of idle sessions. It runs at start and every ten minutes.
func (s *Store) GC() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cut := s.cutoff()
	for _, q := range []string{
		`DELETE FROM obj WHERE put < ?`,
		`DELETE FROM obj WHERE slot IN (SELECT slot.id FROM slot JOIN alloc ON alloc.id = slot.alloc WHERE alloc.touched < ?)`,
		`DELETE FROM slot WHERE alloc IN (SELECT id FROM alloc WHERE touched < ?)`,
		`DELETE FROM alloc WHERE touched < ?`,
		`DELETE FROM slot WHERE dropped != 0 AND dropped < ?`,
	} {
		if err := s.execWrote(q, cut); err != nil {
			return err
		}
	}
	defer s.erased()
	if err := s.execWrote(`UPDATE slot SET hhash = NULL WHERE hhash IS NOT NULL AND NOT EXISTS (SELECT 1 FROM obj WHERE obj.slot = slot.id AND obj.name = 'head')`); err != nil {
		return err
	}
	if err := s.execWrote(`DELETE FROM code WHERE expires <= ?`, s.now().Unix()); err != nil {
		return err
	}
	// The spent set of a period is kept a period after it ends, so a clock
	// stepped back across a boundary finds it (review 2b F4); and the floor
	// is raised past what is dropped, so no clock reopens a period whose
	// rows are gone. The floor never falls for one key.
	if keep := int64(Period(s.now())) - 1; keep > 0 {
		if err := s.dropSpent(keep); err != nil {
			return err
		}
	}
	if err := s.reorderIfDirty(); err != nil {
		return err
	}
	s.hmu.Lock()
	for _, m := range []map[string]int64{s.heads, s.keys} {
		for k, t := range m {
			if s.now().Unix()-t >= headsPerMin {
				delete(m, k)
			}
		}
	}
	s.hmu.Unlock()
	return nil
}

// execWrote runs q and marks the store written if it changed a row.
func (s *Store) execWrote(q string, args ...any) error {
	res, err := s.db.Exec(q, args...)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		s.wrote()
	}
	return nil
}

// dropSpent raises the floor to keep and drops the spent rows below it, in
// one transaction, the floor first (fix check 2b, F4: two statements, and a
// crash between them left rows gone under a low floor). The floor never
// falls for one key; a new token key starts it again (Admit). With the
// token off the key is not known, and the floor keeps the one it has.
// The rows dropped may be any key's, so every key in keyfloor is raised
// too: a key put back after another finds its own floor where it was
// (fix check 2b r2, I1: key A, then B, then A again, and a token spent
// under A at the start opened a second page).
func (s *Store) dropSpent(keep int64) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var id []byte
	if s.tokens != nil {
		id = s.tokens.id[:]
	}
	if _, err := tx.Exec(`INSERT INTO tokenfloor (k, period, key) VALUES (0, ?, ?)
		ON CONFLICT(k) DO UPDATE SET
			period = CASE WHEN excluded.key IS NULL OR key IS NULL OR key = excluded.key
				THEN MAX(period, excluded.period) ELSE excluded.period END,
			key = COALESCE(excluded.key, key)`, keep, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE keyfloor SET period = ? WHERE period < ?`, keep, keep); err != nil {
		return err
	}
	if id != nil {
		if _, err := tx.Exec(`INSERT INTO keyfloor (key, period) VALUES (?, ?)
			ON CONFLICT(key) DO UPDATE SET period = MAX(period, excluded.period)`, id, keep); err != nil {
			return err
		}
	}
	res, err := tx.Exec(`DELETE FROM spent WHERE period < ?`, keep)
	if err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		s.wrote()
	}
	return nil
}
