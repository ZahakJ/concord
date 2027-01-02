package app

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/ZahakJ/concord/internal/domain"
	"io"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
	"golang.org/x/crypto/nacl/secretbox"

	"github.com/ZahakJ/concord/internal/identity"
	cnet "github.com/ZahakJ/concord/internal/net"
	"github.com/ZahakJ/concord/internal/textnorm"
)

// Chronicles: owner-signed, content-addressed, lazily-fetched bulk history.
//
// A guild's live history is what its members exchanged while they were members.
// A chronicle is everything that came BEFORE that, or everything that has since
// aged out of it: a decade of conversation carried in from somewhere else, or a
// year that a retention policy swept out of the message table but that nobody
// actually wanted destroyed. Either way it has three properties the live path
// does not, and each one dictates a piece of the design.
//
// IT IS ENORMOUS. A real import is millions of messages. It cannot ride
// gossipsub, it cannot ride a sync payload, and it cannot be held in memory. So
// the bulk is cut into chunks of at most a megabyte of ciphertext, each one
// content-addressed and fetched only when somebody scrolls to it, over a
// dedicated stream protocol with its own frame cap (internal/net/chronicle.go).
// What travels on the ordinary paths is the MANIFEST: the table of contents,
// small enough to gossip and to fold into anti-entropy, from which a client
// knows the archive exists, what is in it, and which chunk holds any given day —
// without a byte of the archive itself.
//
// IT HAS NO AUTHORS PRESENT. Every other record here is signed by somebody who
// is in the guild: a story by its author, a governance op by an admin. The
// people in a chronicle mostly are not members and mostly never will be, and the
// messages predate the group's existence, so there is no key that could attest
// to any of it. The only honest claim anyone can make is "the guild's owner put
// this here", and that is exactly what the manifest's signature says. Every
// authority question therefore roots at one place — the EFFECTIVE owner, the
// head of the transfer chain, never the founding key — and the answer is checked
// on ingest and the signature re-checked on load. A manifest that fails either
// is dropped whole. There is no partial application: half an archive attributed
// to the owner is worse than none.
//
// IT IS OPTIONAL. Nobody is waiting on a page of 2014. That makes it the first
// thing in Concord with a legitimate claim on the metered-connection flag: a
// chunk is a megabyte nobody asked for by name, and refusing to spend a data
// plan on one is a service, where refusing to deliver a message would be a bug.
// See chronicleChunk and the note on Host.Metered.
//
// THE RAW-BYTES RULE. A manifest is stored, served and verified as the exact
// bytes that were signed — json.RawMessage end to end, never a struct that gets
// re-marshalled on the way past. The governance log shows what the alternative
// costs: govOpsFor re-encodes every op from its decoded form before serving it,
// which works only because every field is known to every build, and would break
// the day one is not. A chronicle is the record most likely to grow a field
// (import provenance, per-channel keys, a second signer) and the least likely to
// be re-minted afterwards, because the machine that did the import may be gone.
// So the decoded struct is a VIEW of the manifest, and the bytes are the record.

const (
	// chronicleVersion is the manifest format. A manifest claiming anything else
	// is refused rather than best-guessed: the signature is over the whole
	// record, so a build that cannot read every field cannot honestly say it
	// verified one.
	chronicleVersion = 1

	// maxChronicleManifestBytes caps the table of contents. It has to fit
	// alongside everything else in a 700 KiB sync payload and inside a gossip
	// frame, and it is the one part of an archive that every member stores
	// whether or not they ever read a page. 384 KiB is room for a few thousand
	// chunk entries and a few dozen author portraits; an import too big for one
	// manifest is several chronicles, which the format already allows because
	// nothing anywhere assumes a guild has only one.
	maxChronicleManifestBytes = 384 << 10

	maxChronicleChunks   = 4096
	maxChronicleChannels = 512
	maxChronicleAuthors  = 8192

	// maxChronicleAvatarBytes caps one author portrait carried inline. Inline
	// rather than a blob reference because a portrait is 8 KiB and a fetch is a
	// round trip: an archive whose every name needed a network call to show a
	// face would spend more traffic on faces than on words.
	maxChronicleAvatarBytes = 8 << 10

	maxChronicleSourceLen = 200
	maxChronicleDescLen   = 2000
	maxChronicleNameLen   = 200

	// chronicleChunkMessages and chronicleChunkPlainTarget are the SOFT split
	// points; the ciphertext cap is the hard one, enforced by re-splitting after
	// sealing (see sealChronicleChunks). Two soft limits rather than one because
	// the two failure modes are different: ten thousand one-word messages are
	// cheap to compress and expensive to decode, and one message carrying a
	// paste of a log file is the reverse.
	chronicleChunkMessages    = 1000
	chronicleChunkPlainTarget = 512 << 10

	// maxChronicleChunkPlain and maxChronicleChunkMessages are the HARD caps
	// on what one chunk may decompress to, enforced while it is read (see
	// openChronicleChunk) and honoured by the sealer, which splits a run that
	// would exceed them. A chunk is at most cnet.MaxChronicleChunk of
	// ciphertext, and gzip of one repeated byte is about x1000, so without a
	// cap one chunk is a gigabyte in every member's client that opens it. An
	// honest page is at most about chronicleChunkPlainTarget of raw text plus
	// one message, which JSON escaping can grow sixfold: 16 MiB is several
	// times that and bounds the blow-up at x16 of the ciphertext cap. The
	// message cap is four times the soft split, so a page from a build that
	// splits later still opens; it bounds the per-message overhead, which a
	// stream of empty messages makes the dominant cost.
	maxChronicleChunkPlain    = 16 << 20
	maxChronicleChunkMessages = 4 * chronicleChunkMessages

	// chronicleFetchTimeout is the patience for one peer's answer, matching the
	// attachment fetch: a chunk is a comparable size and a member who cannot
	// serve a megabyte in fifteen seconds is a member worth skipping.
	chronicleFetchTimeout = 15 * time.Second

	// maxSyncChroniclesPerGuild caps how many manifests one sync response
	// carries. Newest first — an older archive is not more urgent for being
	// older, and the requester's digest re-asks for whatever was left out.
	maxSyncChroniclesPerGuild = 4
)

// ErrChronicleMetered is returned when a page of the archive is not held
// locally and the connection is billed by the byte. Not a failure — a refusal,
// and the caller can retake the decision by passing the override. The frontend
// renders it as an offer to wait for Wi-Fi.
var ErrChronicleMetered = errors.New("app: archive pages are fetched on Wi-Fi only")

// ErrChronicleUnavailable means no reachable member could serve a chunk. Kept
// distinct from a decode failure: one is "ask again later", the other is "this
// archive is damaged". Exported because it is not a failure the reader can act
// on: the page exists, and whoever holds it is simply not connected right now.
// The frontend shows it as a waiting state and asks again when a member
// connects, rather than as an error.
var ErrChronicleUnavailable = errors.New("app: no reachable member holds that page of the archive")

// ---- the manifest ----

// chronicleAuthor is one name that appears in the archive. Messages reference
// authors by INDEX rather than by name, which is most of why a chunk compresses
// as well as it does — a busy channel is one integer per message where it would
// otherwise be a repeated display name.
type chronicleAuthor struct {
	Name string `json:"name"`
	// Avatar is a small raster data URI, or empty. Validated on every path
	// exactly as a profile avatar is: it renders into a CSS context on every
	// member's machine, and an archive is precisely the record whose contents
	// nobody in the guild ever wrote or reviewed.
	Avatar string `json:"avatar,omitempty"`
}

// chronicleChannel is one channel as it existed in the SOURCE. The ids are the
// source's, not this guild's — mapping them onto real channels is the importer's
// job, and it happens at import time on the owner's machine. v1 stores the
// mapping so that a reader who was not there can still be told which room a
// conversation happened in.
type chronicleChannel struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Type  string `json:"type,omitempty"`
	Topic string `json:"topic,omitempty"`
	// Mapped is the channel in THIS guild the importer put the history in front
	// of, or "" when the archive was attached without one. It is what lets a
	// reader who was never in the source community be told which room a
	// conversation belongs above, and it is why the mapping is decided ONCE, on
	// the importing machine, rather than re-guessed from names by every member
	// who opens the archive — names change, and two of them re-guessing
	// differently is two members reading the same history under different
	// headings.
	Mapped string `json:"mapped,omitempty"`
}

// chronicleChunkRef is one entry in the index: where a slice of one channel's
// history lives, and the key that opens it. The key rides HERE, in the manifest,
// and the manifest only ever travels MLS-encrypted — which is what lets the
// chunk itself be served to anybody who asks. It is the attachment posture
// exactly: the capability is the key, not the transport.
type chronicleChunkRef struct {
	ID        string `json:"id"` // hex sha256 of the ciphertext
	Channel   string `json:"ch"` // source channel id
	FirstNano int64  `json:"from"`
	LastNano  int64  `json:"to"`
	Count     int    `json:"n"`
	Size      int    `json:"size"` // ciphertext bytes
	Keys      []byte `json:"k"`    // secretbox key(32) || nonce(24)
}

// chronicleManifest is the signed table of contents. The decoded form; the
// record is the bytes it was decoded from.
type chronicleManifest struct {
	Version int    `json:"v"`
	GuildID string `json:"guildId"`
	// Source and Desc are free text the importer supplies — "the old forum,
	// 2009-2019" — shown wherever the archive is offered. Length-capped because
	// they ride the manifest into every member's database.
	Source  string `json:"source"`
	Desc    string `json:"desc,omitempty"`
	Created int64  `json:"created"` // unix seconds
	// Signer is the account fingerprint of the owner who attached the archive,
	// and SignerKey their account public key. The key travels rather than being
	// looked up in the roster (the story idiom) for one reason: an owner can
	// hand the crown on or leave, and an archive they legitimately attached must
	// not become unreadable when they do. Membership is what the INGEST gate
	// checks, once; the signature is what every later load checks, forever.
	Signer    string              `json:"signer"`
	SignerKey []byte              `json:"signerKey"`
	Channels  []chronicleChannel  `json:"channels"`
	Authors   []chronicleAuthor   `json:"authors"`
	Chunks    []chronicleChunkRef `json:"chunks"`
	Messages  int64               `json:"messages"`
	Bytes     int64               `json:"bytes"`
	// Attachments/AttachBytes are the archive's media totals. The blobs
	// themselves are ordinary content-addressed attachments referenced by
	// ordinary tokens, so they need no machinery here — only a headline, so a
	// member can be told what fetching the whole thing would cost.
	Attachments int    `json:"attachments,omitempty"`
	AttachBytes int64  `json:"attachBytes,omitempty"`
	Sig         []byte `json:"sig"`
}

// signingBytes is the canonical encoding the owner signs: the manifest with Sig
// zeroed and every author portrait replaced by its sha256 — the storyRecord
// idiom, for the storyRecord reason. Hashing the bulky parts keeps the signed
// form small enough to hash cheaply on every load, while still binding the exact
// bytes: a portrait swapped for another changes the hash and breaks the
// signature just as surely as editing it in place would.
func (m chronicleManifest) signingBytes() []byte {
	c := m
	c.Sig = nil
	if len(m.Authors) > 0 {
		c.Authors = make([]chronicleAuthor, len(m.Authors))
		for i, a := range m.Authors {
			sum := sha256.Sum256([]byte(a.Avatar))
			c.Authors[i] = chronicleAuthor{Name: a.Name, Avatar: hex.EncodeToString(sum[:])}
		}
	}
	b, _ := json.Marshal(c)
	return b
}

// verifySig checks the manifest's own signature and that the key it carries is
// the key it claims. A signature by SOME valid key proves nothing; the binding
// to Signer is what makes the fingerprint comparable to the guild's owner.
func (m chronicleManifest) verifySig() bool {
	if len(m.SignerKey) != ed25519.PublicKeySize || len(m.Sig) != ed25519.SignatureSize {
		return false
	}
	if identity.FingerprintOf(m.SignerKey) != m.Signer {
		return false
	}
	return identity.Verify(m.SignerKey, m.signingBytes(), m.Sig)
}

// chronicleIDOf content-addresses a manifest by the EXACT bytes that arrived,
// not by a re-encoding of the decoded struct. Two consequences worth naming:
// the id can be computed without parsing anything, and a build that adds a field
// produces a genuinely different archive rather than silently colliding with the
// old one under the same id.
func chronicleIDOf(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// validChronicleManifest is the shape gate every manifest passes, whoever built
// it — the local builder runs it before signing, and both receive paths run it
// before storing, one implementation so the two cannot drift.
func validChronicleManifest(m chronicleManifest) bool {
	if m.Version != chronicleVersion || m.GuildID == "" || m.Signer == "" {
		return false
	}
	if m.Source == "" || len(m.Source) > maxChronicleSourceLen || len(m.Desc) > maxChronicleDescLen {
		return false
	}
	if m.Created <= 0 {
		return false
	}
	if len(m.Channels) == 0 || len(m.Channels) > maxChronicleChannels {
		return false
	}
	if len(m.Authors) > maxChronicleAuthors {
		return false
	}
	if len(m.Chunks) == 0 || len(m.Chunks) > maxChronicleChunks {
		return false
	}
	seenChannel := make(map[string]bool, len(m.Channels))
	for _, c := range m.Channels {
		if c.ID == "" || len(c.ID) > 128 || seenChannel[c.ID] {
			return false
		}
		if len(c.Name) > maxChronicleNameLen || len(c.Topic) > maxChronicleDescLen || len(c.Type) > 32 {
			return false
		}
		if len(c.Mapped) > 128 {
			return false
		}
		seenChannel[c.ID] = true
	}
	for _, a := range m.Authors {
		if len(a.Name) > maxChronicleNameLen {
			return false
		}
		// An empty portrait is the ordinary case and must stay free; a present
		// one is held to the same whole-string raster gate a guild banner is.
		if a.Avatar != "" && !validImageDataURI(a.Avatar, maxChronicleAvatarBytes) {
			return false
		}
	}
	seenChunk := make(map[string]bool, len(m.Chunks))
	var totalCount int64
	var totalBytes int64
	for _, c := range m.Chunks {
		if !blobIDRe.MatchString(c.ID) || seenChunk[c.ID] {
			return false
		}
		if !seenChannel[c.Channel] {
			return false // a chunk of a channel the index does not list
		}
		if len(c.Keys) != attachKeysLen {
			return false
		}
		if c.Count <= 0 || c.Size <= 0 || c.Size > cnet.MaxChronicleChunk {
			return false
		}
		if c.FirstNano <= 0 || c.LastNano < c.FirstNano {
			return false
		}
		seenChunk[c.ID] = true
		totalCount += int64(c.Count)
		totalBytes += int64(c.Size)
	}
	// The headline totals are what a member is shown before deciding to fetch
	// anything, so they have to be the index's own arithmetic rather than a
	// separate claim the index does not support.
	if m.Messages != totalCount || m.Bytes != totalBytes {
		return false
	}
	// Author indices are NOT checked here: the manifest does not carry the
	// messages that hold them, so the check belongs where a chunk is opened.
	return true
}

// decodeChronicleManifest turns stored or received bytes back into the view,
// re-checking size, shape and signature. Called on EVERY load, not only on
// ingest: a database is a file on a disk somebody else may have written to, and
// the whole value of a signed archive is that the check is cheap enough to
// repeat.
func decodeChronicleManifest(raw []byte) (chronicleManifest, error) {
	var m chronicleManifest
	if len(raw) == 0 || len(raw) > maxChronicleManifestBytes {
		return m, fmt.Errorf("app: chronicle manifest is %d bytes (max %d)", len(raw), maxChronicleManifestBytes)
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return m, fmt.Errorf("app: chronicle manifest is not readable: %w", err)
	}
	if !validChronicleManifest(m) {
		return chronicleManifest{}, fmt.Errorf("app: chronicle manifest failed validation")
	}
	if !m.verifySig() {
		return chronicleManifest{}, fmt.Errorf("app: chronicle manifest signature does not verify")
	}
	return m, nil
}

// ---- chunks ----

// chronicleMessage is one archived message. Short JSON names on purpose: this
// shape is repeated a million times inside a chunk, and the difference between
// "content" and "c" is megabytes across a real import even after gzip.
type chronicleMessage struct {
	ID      string `json:"i,omitempty"` // source id, so ReplyTo can resolve
	Author  int    `json:"a"`           // index into the manifest's author table
	Nano    int64  `json:"t"`           // unix nanoseconds
	Content string `json:"c,omitempty"`
	ReplyTo string `json:"r,omitempty"`
	// Reactions is emoji -> count. Counts, not rosters: the people who reacted
	// are mostly not members and their names would double the archive.
	Reactions map[string]int `json:"x,omitempty"`
	// Attach carries concord://attach/... tokens — the EXISTING format, so an
	// archived picture is fetched by the existing attachment protocol, cached in
	// the existing blob table, and rendered by the existing frontend code. The
	// chronicle adds no media machinery at all.
	Attach []string `json:"m,omitempty"`
	// Pinned, Edited and Bot are what the source showed beside a message: the
	// pin, the "(edited)" mark with its time, and the tag on a bot or webhook.
	// Chunk fields rather than manifest ones: a chunk is content-addressed,
	// not re-encoded for its signature, so a build that does not know them
	// reads the page and ignores them.
	Pinned bool  `json:"p,omitempty"`
	Edited int64 `json:"e,omitempty"`
	Bot    bool  `json:"b,omitempty"`
	// Roles are the guild roles the author held in the source, highest first,
	// as this guild's role ids (the import made the roles). Shown beside the
	// row; and the owner's own device reads them, from the archive he
	// signed, to give a member whose personal invite is confirmed the old
	// roles that grant nothing (PERSONAL-INVITES 13.4). A role deleted since
	// simply stops showing.
	Roles []string `json:"g,omitempty"`
}

// sealChronicleChunk compresses a run of messages, seals it under a fresh key,
// and returns the index entry plus the ciphertext. gzip from the standard
// library rather than a better modern codec: the project ships as one static
// binary with no C toolchain and no optional dependencies, and the difference
// between gzip and the state of the art on chat text is a fraction of what
// splitting into fetch-on-demand chunks already bought.
func sealChronicleChunk(channelID string, msgs []chronicleMessage) (chronicleChunkRef, []byte, error) {
	var plain bytes.Buffer
	zw := gzip.NewWriter(&plain)
	cw := &countingWriter{w: zw}
	enc := json.NewEncoder(cw) // one JSON object per line
	for _, m := range msgs {
		if err := enc.Encode(m); err != nil {
			return chronicleChunkRef{}, nil, err
		}
	}
	if err := zw.Close(); err != nil {
		return chronicleChunkRef{}, nil, err
	}
	if cw.n > maxChronicleChunkPlain || len(msgs) > maxChronicleChunkMessages {
		// Never write a page the reader refuses to open. The caller splits.
		return chronicleChunkRef{}, nil, errChunkOverReadCap
	}

	var key [32]byte
	var nonce [24]byte
	if _, err := rand.Read(key[:]); err != nil {
		return chronicleChunkRef{}, nil, err
	}
	if _, err := rand.Read(nonce[:]); err != nil {
		return chronicleChunkRef{}, nil, err
	}
	ct := secretbox.Seal(nil, plain.Bytes(), &nonce, &key)
	sum := sha256.Sum256(ct)
	ref := chronicleChunkRef{
		ID:        hex.EncodeToString(sum[:]),
		Channel:   channelID,
		FirstNano: msgs[0].Nano,
		LastNano:  msgs[len(msgs)-1].Nano,
		Count:     len(msgs),
		Size:      len(ct),
		Keys:      append(key[:], nonce[:]...),
	}
	return ref, ct, nil
}

// openChronicleChunk reverses it. The ciphertext has already been proved
// authentic by its content address, so a failure here is a manifest whose key
// does not match its own chunk — corrupt, not hostile, and worth saying so
// rather than returning an empty page.
func openChronicleChunk(ct []byte, keys []byte) ([]chronicleMessage, error) {
	if len(keys) != attachKeysLen {
		return nil, fmt.Errorf("app: bad chronicle chunk key")
	}
	var key [32]byte
	var nonce [24]byte
	copy(key[:], keys[:32])
	copy(nonce[:], keys[32:])
	plain, ok := secretbox.Open(nil, ct, &nonce, &key)
	if !ok {
		return nil, fmt.Errorf("app: chronicle chunk key does not open it")
	}
	zr, err := gzip.NewReader(bytes.NewReader(plain))
	if err != nil {
		return nil, fmt.Errorf("app: chronicle chunk is not readable: %w", err)
	}
	defer zr.Close()
	// Bounded while streaming, not after: the point of a cap is not to
	// allocate what it refuses. One byte over the cap is allowed through so
	// that a stream that reaches it is told apart from one that ends exactly
	// on it, and a page that reaches it is refused whole — a page cut at the
	// cap would read as history that stopped there.
	lr := &io.LimitedReader{R: zr, N: maxChronicleChunkPlain + 1}
	var out []chronicleMessage
	dec := json.NewDecoder(lr)
	for {
		var m chronicleMessage
		if err := dec.Decode(&m); err == io.EOF {
			break
		} else if err != nil {
			if lr.N <= 0 {
				return nil, errChunkOverReadCap
			}
			return nil, fmt.Errorf("app: chronicle chunk is not readable: %w", err)
		}
		if len(out) == maxChronicleChunkMessages {
			return nil, errChunkOverReadCap
		}
		out = append(out, m)
	}
	if lr.N <= 0 {
		return nil, errChunkOverReadCap
	}
	return out, nil
}

// errChunkOverReadCap is a page past maxChronicleChunkPlain or
// maxChronicleChunkMessages: refused on open, split on seal.
var errChunkOverReadCap = fmt.Errorf("app: chronicle chunk is over %d bytes or %d messages decompressed",
	maxChronicleChunkPlain, maxChronicleChunkMessages)

// countingWriter counts what passes through it, so the sealer knows a page's
// decompressed size without holding it twice.
type countingWriter struct {
	w io.Writer
	n int
}

func (c *countingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += n
	return n, err
}

// sealChronicleChunks splits one channel's ordered history into sealed chunks,
// each inside the transport's ciphertext cap.
//
// The split is soft-then-hard: cut at a message count or a plaintext size that
// USUALLY lands well inside the cap, seal, and if the result is still too big,
// halve the run and try again. Sealing twice for a pathological batch is cheap
// and happens once, at import; guessing the compression ratio in advance is not
// possible and getting it wrong produces a chunk that no peer will ever serve.
func sealChronicleChunks(channelID string, msgs []chronicleMessage) ([]chronicleChunkRef, map[string][]byte, error) {
	refs := []chronicleChunkRef{}
	out := map[string][]byte{}

	var flush func(run []chronicleMessage) error
	flush = func(run []chronicleMessage) error {
		if len(run) == 0 {
			return nil
		}
		ref, ct, err := sealChronicleChunk(channelID, run)
		over := errors.Is(err, errChunkOverReadCap)
		if err != nil && !over {
			return err
		}
		if over || len(ct) > cnet.MaxChronicleChunk {
			if len(run) == 1 {
				if over {
					return fmt.Errorf("app: a single archived message is over the %d-byte page limit decompressed",
						maxChronicleChunkPlain)
				}
				return fmt.Errorf("app: a single archived message seals to %d bytes, over the %d-byte page limit",
					len(ct), cnet.MaxChronicleChunk)
			}
			half := len(run) / 2
			if err := flush(run[:half]); err != nil {
				return err
			}
			return flush(run[half:])
		}
		refs = append(refs, ref)
		out[ref.ID] = ct
		return nil
	}

	run := make([]chronicleMessage, 0, chronicleChunkMessages)
	raw := 0
	for _, m := range msgs {
		run = append(run, m)
		raw += len(m.Content) + len(m.ID) + len(m.ReplyTo) + 48
		for _, a := range m.Attach {
			raw += len(a) + 4
		}
		if len(run) >= chronicleChunkMessages || raw >= chronicleChunkPlainTarget {
			if err := flush(run); err != nil {
				return nil, nil, err
			}
			run, raw = make([]chronicleMessage, 0, chronicleChunkMessages), 0
		}
	}
	if err := flush(run); err != nil {
		return nil, nil, err
	}
	return refs, out, nil
}

// buildChronicle assembles and signs a complete archive from already-parsed
// material. Deliberately separate from any file format: the importer's job is to
// turn somebody's export into these structures, and this function's job is to
// turn them into something the guild can carry. Splitting them there means the
// signing, sealing and size rules have exactly one implementation however many
// export formats eventually feed it.
//
// byChannel is per-source-channel history; each slice is sorted here rather than
// trusted, because a chunk's time range is an index the reader relies on.
func (s *Service) buildChronicle(guildID, source, desc string, channels []chronicleChannel,
	authors []chronicleAuthor, byChannel map[string][]chronicleMessage,
	attachments int, attachBytes int64) (raw []byte, chunks map[string][]byte, err error) {

	if strings.TrimSpace(source) == "" {
		return nil, nil, fmt.Errorf("app: an archive needs a source label")
	}
	if len(channels) == 0 {
		return nil, nil, fmt.Errorf("app: an archive needs at least one channel")
	}

	m := chronicleManifest{
		Version:     chronicleVersion,
		GuildID:     guildID,
		Source:      strings.TrimSpace(source),
		Desc:        desc,
		Created:     time.Now().Unix(),
		Signer:      s.id.Fingerprint(),
		SignerKey:   s.id.PublicKey(),
		Channels:    channels,
		Authors:     authors,
		Attachments: attachments,
		AttachBytes: attachBytes,
	}
	chunks = map[string][]byte{}
	// Channels in the order the caller listed them, so the index is stable and
	// two runs over the same input produce the same reading order.
	for _, ch := range channels {
		msgs := append([]chronicleMessage(nil), byChannel[ch.ID]...)
		if len(msgs) == 0 {
			continue
		}
		sort.SliceStable(msgs, func(i, j int) bool { return msgs[i].Nano < msgs[j].Nano })
		refs, cts, err := sealChronicleChunks(ch.ID, msgs)
		if err != nil {
			return nil, nil, err
		}
		for id, ct := range cts {
			chunks[id] = ct
		}
		m.Chunks = append(m.Chunks, refs...)
	}
	if len(m.Chunks) == 0 {
		return nil, nil, fmt.Errorf("app: the archive has no messages")
	}
	for _, c := range m.Chunks {
		m.Messages += int64(c.Count)
		m.Bytes += int64(c.Size)
	}

	// Portraits are the only elastic part of the manifest, so they are what
	// gives when it will not fit. Dropping them costs faces; dropping anything
	// else costs history.
	m.Sig = nil
	for {
		if !validChronicleManifest(m) {
			return nil, nil, fmt.Errorf("app: the archive did not pass its own validation")
		}
		m.Sig = s.id.Sign(m.signingBytes())
		raw, err = json.Marshal(m)
		if err != nil {
			return nil, nil, err
		}
		if len(raw) <= maxChronicleManifestBytes {
			return raw, chunks, nil
		}
		dropped := false
		for i := len(m.Authors) - 1; i >= 0; i-- {
			if m.Authors[i].Avatar != "" {
				m.Authors[i].Avatar = ""
				dropped = true
				break
			}
		}
		if !dropped {
			return nil, nil, fmt.Errorf(
				"app: the archive index is %d bytes, over the %d-byte limit; split it into several archives",
				len(raw), maxChronicleManifestBytes)
		}
		m.Sig = nil
	}
}

// ---- ingest ----

// ingestChronicle is the single funnel every manifest from every source passes
// through — our own AttachChronicle, a gossiped announce, a history-sync
// payload. Fail closed at every step, and never partially: a manifest that is
// not the current owner's is not "mostly fine", it is somebody else's claim
// about this guild's past.
//
// Reports whether a NEW manifest was stored, so callers do not re-emit events
// for the same archive arriving from the fourth member in a row.
func (s *Service) ingestChronicle(guildID string, raw []byte) bool {
	m, err := decodeChronicleManifest(raw)
	if err != nil {
		// Refused, as it must be: a build cannot verify fields it cannot read.
		// But not silently, or the member sees empty channels where the
		// archive should be and no reason why (histsync.go).
		if chronicleFromNewerBuild(raw, guildID, s.effectiveOwner(guildID)) {
			s.noteNewerFormat(guildID, "archive")
			histDiagState.note(histArchiveRefused, guildID, "made by a newer Concord")
		} else {
			histDiagState.note(histArchiveRefused, guildID, "did not decode or verify")
		}
		return false
	}
	// The guild binding is under the signature, so a mismatch is dropped rather
	// than rewritten — rewriting would break the signature and store a record no
	// peer could ever re-verify (the storyRecord rule).
	if m.GuildID != guildID {
		histDiagState.note(histArchiveRefused, guildID, "names another guild")
		return false
	}
	// THE OWNER GATE, and the only moment it is asked. The effective owner, not
	// the founding key: a dethroned founder must not be able to attach a decade
	// of history to a guild they no longer run. A manifest arriving before the
	// transfer op that would authorize it is simply refused; we never claim to
	// hold it, so the requester's digest asks for it again on the next beat, by
	// which time the governance log has caught up.
	if owner := s.effectiveOwner(guildID); m.Signer == "" || m.Signer != owner {
		why := "not signed by the guild's owner"
		if owner == "" {
			why = "the guild's owner is not confirmed on this device yet"
		}
		histDiagState.note(histArchiveRefused, guildID, why)
		return false
	}
	inserted, err := s.store.SaveChronicleManifest(chronicleIDOf(raw), guildID, raw)
	if err != nil || !inserted {
		return false
	}
	// Pictures pinned for an archive the guild no longer shows go back to
	// the cache.
	s.unpinReplacedChronicles(guildID)
	return true
}

// chroniclesForSync returns the raw manifests a responder serves for one guild,
// newest first and capped.
func (s *Service) chroniclesForSync(guildID string) []json.RawMessage {
	rows, err := s.store.ChronicleManifests(guildID)
	if err != nil || len(rows) == 0 {
		return nil
	}
	if len(rows) > maxSyncChroniclesPerGuild {
		rows = rows[:maxSyncChroniclesPerGuild]
	}
	out := make([]json.RawMessage, 0, len(rows))
	for _, r := range rows {
		out = append(out, json.RawMessage(r.Raw))
	}
	return out
}

// applySyncedChronicles folds manifests from a history-sync payload into local
// state. The responder attests NOTHING here — like stories, and unlike message
// rows, every record proves itself or is dropped.
func (s *Service) applySyncedChronicles(guildID string, raws []json.RawMessage) {
	changed := false
	for _, raw := range raws {
		if s.ingestChronicle(guildID, raw) {
			changed = true
		}
	}
	if changed {
		s.emitGuildUpdate()
	}
}

// applyChronicleMeta is the gossip arm: the announce that makes an archive
// visible to members who are online now, instead of on the next anti-entropy
// beat. The MLS-authenticated sender is irrelevant and deliberately unused — the
// manifest carries the owner's own signature, so any member may relay it, which
// is exactly the property that keeps an archive reachable after the machine that
// imported it goes away.
func (s *Service) applyChronicleMeta(guildID string, m guildMeta) {
	if len(m.Chronicle) == 0 {
		return
	}
	if s.ingestChronicle(guildID, m.Chronicle) {
		s.emitGuildUpdate()
	}
}

// ---- fetching a page ----

type chronicleRequest struct {
	ChunkID string `json:"chunkId"`
}

// handleChronicleRequest serves a chunk from the local store; an empty response
// means "don't have it", and a peer the page is not for gets the same answer.
//
// A page is served to members of a guild whose archive names it, as an
// attachment is served to members of the guild its message is in (blobFor).
// The ciphertext is worthless without the manifest's key, but a member who
// was removed or banned still holds that key and every page id: without the
// gate every remaining member went on serving them the archive, and any peer
// holding an id could pull a megabyte a request from every device that kept
// the page.
func (s *Service) handleChronicleRequest(_ context.Context, from peer.ID, request []byte) ([]byte, error) {
	var req chronicleRequest
	if err := json.Unmarshal(request, &req); err != nil {
		return []byte{}, nil
	}
	if !blobIDRe.MatchString(req.ChunkID) || !s.chroniclePageFor(from, req.ChunkID) {
		return []byte{}, nil
	}
	ct, ok, err := s.store.ChronicleChunk(req.ChunkID)
	if err != nil || !ok || len(ct) > cnet.MaxChronicleChunk {
		return []byte{}, nil
	}
	return ct, nil
}

// chroniclePageFor reports whether the asking peer is a member of a guild
// whose archive names the page.
func (s *Service) chroniclePageFor(p peer.ID, chunkID string) bool {
	fp := s.presence(p).Fingerprint
	if fp == "" {
		return false
	}
	s.mu.RLock()
	guilds := make([]string, 0, len(s.guilds))
	for id := range s.guilds {
		guilds = append(guilds, id)
	}
	s.mu.RUnlock()
	for _, g := range guilds {
		if s.guildHasMember(g, fp) && s.guildNamesChunk(g, chunkID) {
			return true
		}
	}
	return false
}

// chronicleChunkIndex is the page ids each guild's manifests name, rebuilt
// when the guild's set of manifests changes.
type chronicleChunkIndex struct {
	mu sync.Mutex
	by map[string]*guildChunkSet
}

type guildChunkSet struct {
	manifests string // the manifest ids the set was built from
	chunks    map[string]bool
}

// guildNamesChunk reports whether a manifest held for the guild names the
// page. A manifest the guild has replaced counts while it is held: a member
// still reading the older archive is still a member.
func (s *Service) guildNamesChunk(guildID, chunkID string) bool {
	ids, err := s.store.ChronicleIDs(guildID)
	if err != nil || len(ids) == 0 {
		return false
	}
	key := strings.Join(ids, ",")
	ix := &s.chunkIx
	ix.mu.Lock()
	defer ix.mu.Unlock()
	set := ix.by[guildID]
	if set == nil || set.manifests != key {
		rows, err := s.store.ChronicleManifests(guildID)
		if err != nil {
			return false
		}
		set = &guildChunkSet{manifests: key, chunks: map[string]bool{}}
		for _, r := range rows {
			m, err := decodeChronicleManifest(r.Raw)
			if err != nil || m.GuildID != guildID {
				continue
			}
			for _, c := range m.Chunks {
				set.chunks[c.ID] = true
			}
		}
		if ix.by == nil {
			ix.by = map[string]*guildChunkSet{}
		}
		ix.by[guildID] = set
	}
	return set.chunks[chunkID]
}

// chronicleChunk resolves one chunk's ciphertext: local store, then connected
// guild members, one at a time. Whatever it fetches is hash-verified and saved,
// so every member who reads a page becomes a source for it — the property that
// keeps an archive alive after the importing device is gone.
//
// allowMetered is the caller's override of the metered refusal. It is a
// parameter rather than a setting because the decision belongs to the person
// looking at the screen: the default protects a data plan, and someone who has
// deliberately asked for a page from 2011 while on a train is entitled to it.
func (s *Service) chronicleChunk(guildID, chunkID string, allowMetered bool) ([]byte, error) {
	if !blobIDRe.MatchString(chunkID) {
		return nil, fmt.Errorf("app: bad archive page id")
	}
	if ct, ok, err := s.store.ChronicleChunk(chunkID); err == nil && ok {
		return ct, nil
	}
	// No network (a store opened on its own): nobody to ask for the page.
	if s.host == nil {
		return nil, ErrChronicleUnavailable
	}
	if !allowMetered && s.host.Metered() {
		return nil, ErrChronicleMetered
	}
	v, err, _ := s.chronicleFlight.Do(chunkID, func() (any, error) {
		return s.fetchChronicleChunk(guildID, chunkID)
	})
	if err != nil {
		return nil, err
	}
	return v.([]byte), nil
}

// fetchChronicleChunk walks the guild's connected members until one serves the
// chunk. Sequential, like the attachment fetch and for the same reason: parallel
// megabyte downloads of the same bytes waste bandwidth for no latency win.
func (s *Service) fetchChronicleChunk(guildID, chunkID string) ([]byte, error) {
	// Re-check under the flight: while we waited our turn, the peer we were
	// queued behind may have already saved it.
	if ct, ok, err := s.store.ChronicleChunk(chunkID); err == nil && ok {
		return ct, nil
	}
	req, _ := json.Marshal(chronicleRequest{ChunkID: chunkID})
	for _, p := range s.host.Peers() {
		if !s.guildHasMember(guildID, s.presence(p).Fingerprint) {
			continue
		}
		ctx, cancel := context.WithTimeout(s.ctx, chronicleFetchTimeout)
		ct, err := s.host.RequestChronicleChunk(ctx, p, req)
		cancel()
		if err != nil || len(ct) == 0 {
			continue
		}
		sum := sha256.Sum256(ct)
		if hex.EncodeToString(sum[:]) != chunkID {
			continue // wrong or corrupted bytes; try the next member
		}
		// Not pinned: a page we fetched to READ is a cache entry. Only the
		// device that imported the archive pins, because only it has a copy
		// nobody else can replace.
		_ = s.store.SaveChronicleChunk(chunkID, ct, false)
		return ct, nil
	}
	histDiagState.note(histArchivePage, guildID, "no connected member served it")
	return nil, ErrChronicleUnavailable
}

// ---- the service API ----

// ChronicleChannelView is one channel of an archive as the UI lists it.
type ChronicleChannelView struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Type string `json:"type,omitempty"`
	// Mapped is the real channel in this guild whose scrollback this archived
	// channel sits above, or "" when the import mapped it nowhere.
	Mapped       string `json:"mapped,omitempty"`
	Topic        string `json:"topic,omitempty"`
	Messages     int64  `json:"messages"`
	FirstNano    int64  `json:"firstNano"`
	LastNano     int64  `json:"lastNano"`
	Chunks       int    `json:"chunks"`
	ChunksCached int    `json:"chunksCached"`
}

// ChronicleView is what a member is told about an archive before deciding to
// read any of it: what it is, how big it is, and how much of it this device
// already holds.
type ChronicleView struct {
	ID              string                 `json:"id"`
	GuildID         string                 `json:"guildId"`
	Source          string                 `json:"source"`
	Description     string                 `json:"description,omitempty"`
	Created         int64                  `json:"created"`
	Signer          string                 `json:"signer"`
	Messages        int64                  `json:"messages"`
	Bytes           int64                  `json:"bytes"`
	Attachments     int                    `json:"attachments,omitempty"`
	AttachmentBytes int64                  `json:"attachmentBytes,omitempty"`
	Channels        []ChronicleChannelView `json:"channels"`
	Chunks          int                    `json:"chunks"`
	ChunksCached    int                    `json:"chunksCached"`
	CachedBytes     int64                  `json:"cachedBytes"`
	Pinned          bool                   `json:"pinned"`
	// DiscordServer is the Discord server id the archive came from, as the
	// owner's link table or author map records it, or "".
	DiscordServer string `json:"discordServer,omitempty"`
}

// ChronicleMessageView is one archived message, with its author resolved from
// the manifest's table so the caller never sees an index.
type ChronicleMessageView struct {
	ID        string         `json:"id,omitempty"`
	Author    string         `json:"author"`
	Avatar    string         `json:"avatar,omitempty"`
	Nano      int64          `json:"nano"`
	Content   string         `json:"content"`
	ReplyTo   string         `json:"replyTo,omitempty"`
	Reactions map[string]int `json:"reactions,omitempty"`
	Attach    []string       `json:"attach,omitempty"`
	Pinned    bool           `json:"pinned,omitempty"`
	Edited    int64          `json:"edited,omitempty"`
	Bot       bool           `json:"bot,omitempty"`
	// ReplyAuthor and ReplyText quote the message a reply answers, when that
	// message is on a page this read opened. A reply whose target sits further
	// back carries only ReplyTo, and the row says it answers an earlier message.
	ReplyAuthor string `json:"replyAuthor,omitempty"`
	ReplyText   string `json:"replyText,omitempty"`
	// Roles are the author's roles in the source, highest first, resolved
	// against this guild's roles; RoleColor is the colour the name is drawn
	// in, the first of them that has one, as Discord does.
	Roles     []ChronicleRoleView `json:"roles,omitempty"`
	RoleColor string              `json:"roleColor,omitempty"`
	// AuthorIx is the author's index in the archive's table, which the
	// archive card claims by; Link is the persona's link when it has a valid
	// one (chronlink.go). Display only: a link confers nothing.
	AuthorIx int                `json:"authorIx"`
	Link     *ChronicleLinkView `json:"link,omitempty"`
}

// ChronicleRoleView is one role on an archive author's card.
type ChronicleRoleView struct {
	Name  string `json:"name"`
	Color string `json:"color,omitempty"`
}

// maxArchiveRolesShown bounds the roles one archived message carries to the UI.
const maxArchiveRolesShown = 32

// archiveRoles resolves a message's role ids against the guild's roles. The
// map is read once per page by the caller.
func archiveRoles(ids []string, roles map[string]Role) ([]ChronicleRoleView, string) {
	var out []ChronicleRoleView
	color := ""
	for _, id := range ids {
		r, ok := roles[id]
		if !ok {
			continue
		}
		if color == "" && r.Color != "" {
			color = r.Color
		}
		out = append(out, ChronicleRoleView{Name: r.Name, Color: r.Color})
		if len(out) == maxArchiveRolesShown {
			break
		}
	}
	return out, color
}

// guildRolesSnapshot copies a guild's role table for a read that resolves
// archived role ids.
func (s *Service) guildRolesSnapshot(guildID string) map[string]Role {
	s.mu.RLock()
	defer s.mu.RUnlock()
	st, ok := s.govState[guildID]
	if !ok {
		return nil
	}
	out := make(map[string]Role, len(st.Roles))
	for k, v := range st.Roles {
		out[k] = v
	}
	return out
}

// replyQuoteRunes bounds the quoted line of a reply.
const replyQuoteRunes = 140

// placeholderRe matches the line the importer writes for a file the archive
// does not hold (placeholderLine), so a quote can name the file instead of
// showing the bracketed line.
var placeholderRe = regexp.MustCompile(`\[attachment not exported: (.+?)(?:, [0-9.]+ (?:bytes|KB|MB|GB))?\]`)

// replyQuote is the one line a reply shows of what it answers.
func replyQuote(content string) string {
	content = placeholderRe.ReplaceAllString(content, "📎 $1")
	content = strings.Join(strings.Fields(content), " ")
	r := []rune(content)
	if len(r) > replyQuoteRunes {
		return string(r[:replyQuoteRunes]) + "…"
	}
	return content
}

// AttachChronicle records a signed archive against a guild and makes it
// available to every member. Owner-only, checked twice over: the caller must be
// the effective owner, and the manifest must be signed by them — the second
// check is not redundant, because it is the one every OTHER member will run.
//
// Everything is verified before anything is stored. A chunk whose bytes do not
// match its content address, or an index entry with no chunk behind it, fails
// the whole call: an archive that is 90% present is an archive whose reader
// discovers the missing tenth by scrolling into a hole.
func (s *Service) AttachChronicle(guildID string, manifestRaw []byte, chunks map[string][]byte) error {
	if err := s.mintBarred(guildID); err != nil { // see publishMeta
		return err
	}
	self := s.id.Fingerprint()
	if !s.IsGuildOwner(guildID, self) {
		return fmt.Errorf("app: only the guild's owner can attach an archive")
	}
	m, err := decodeChronicleManifest(manifestRaw)
	if err != nil {
		return err
	}
	if m.GuildID != guildID {
		return fmt.Errorf("app: that archive was signed for a different guild")
	}
	if m.Signer != self {
		return fmt.Errorf("app: that archive was signed by somebody else")
	}
	for _, ref := range m.Chunks {
		ct, ok := chunks[ref.ID]
		if !ok {
			return fmt.Errorf("app: the archive index names a page that is not in the bundle")
		}
		if len(ct) != ref.Size {
			return fmt.Errorf("app: an archive page is %d bytes, the index says %d", len(ct), ref.Size)
		}
		sum := sha256.Sum256(ct)
		if hex.EncodeToString(sum[:]) != ref.ID {
			return fmt.Errorf("app: an archive page does not match its own content address")
		}
	}

	id := chronicleIDOf(manifestRaw)
	// Chunks first: a manifest visible to peers whose pages are not yet on disk
	// would advertise an archive this device cannot serve.
	for _, ref := range m.Chunks {
		// Pinned. This device performed the import, so its copy is the original
		// and there is nobody to fetch it back from.
		if err := s.store.SaveChronicleChunk(ref.ID, chunks[ref.ID], true); err != nil {
			return err
		}
	}
	if _, err := s.store.SaveChronicleManifest(id, guildID, manifestRaw); err != nil {
		return err
	}
	s.emitGuildUpdate()

	// Tell the guild now, rather than leaving it to the sixty-second
	// anti-entropy beat. The manifest is the whole announcement — it is small
	// by construction and self-verifying, so a member who hears it can start
	// reading immediately, and one who is offline gets it from the digest sync
	// like everything else.
	s.mu.RLock()
	g, tracked := s.guilds[guildID]
	var groupID []byte
	if tracked {
		groupID = g.GroupID
	}
	s.mu.RUnlock()
	if tracked {
		s.publishMeta(groupID, guildMeta{Type: "chronicle", Chronicle: manifestRaw})
	}
	return nil
}

// guildChronicle loads the guild's current archive: the newest manifest that
// still verifies. Newest rather than all of them because v1's reading surface
// is one archive per guild — the format allows several and the store keeps
// several, so the day the UI wants to show a shelf of them, nothing has to be
// migrated.
func (s *Service) guildChronicle(guildID string) (chronicleManifest, string, bool) {
	rows, err := s.store.ChronicleManifests(guildID)
	if err != nil {
		return chronicleManifest{}, "", false
	}
	for _, r := range rows {
		sum := sha256.Sum256(r.Raw)
		if m, ok := s.manifests.get(guildID, r.ChronicleID, sum); ok {
			return m, r.ChronicleID, true
		}
		m, err := decodeChronicleManifest(r.Raw)
		if err != nil {
			// Stored bytes that no longer verify: the signature is checked on
			// every load precisely so this is a skipped row rather than a
			// forgery served onward.
			continue
		}
		if m.GuildID != guildID {
			continue
		}
		s.manifests.put(guildID, r.ChronicleID, sum, m)
		return m, r.ChronicleID, true
	}
	return chronicleManifest{}, "", false
}

// manifestCache keeps the last manifest each guild's archive verified as,
// with the hash of the bytes it verified. A load whose stored bytes hash the
// same is those bytes, already verified; any other bytes are decoded and
// verified again. Decoding and verifying a large archive's manifest took a
// few milliseconds on every link view, archive page and roster drawn.
type manifestCache struct {
	mu sync.Mutex
	by map[string]cachedManifest
}

type cachedManifest struct {
	id  string
	sum [32]byte
	m   chronicleManifest
}

func (c *manifestCache) get(guildID, id string, sum [32]byte) (chronicleManifest, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.by[guildID]
	if !ok || e.id != id || e.sum != sum {
		return chronicleManifest{}, false
	}
	return e.m, true
}

func (c *manifestCache) put(guildID, id string, sum [32]byte, m chronicleManifest) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.by == nil {
		c.by = map[string]cachedManifest{}
	}
	c.by[guildID] = cachedManifest{id: id, sum: sum, m: m}
}

// ChronicleInfo describes a guild's archive, or the zero view when it has none.
func (s *Service) ChronicleInfo(guildID string) (ChronicleView, error) {
	// The gallery's index of the archive, built ahead of the first Media tab.
	go s.warmArchiveMedia(guildID)
	m, id, ok := s.guildChronicle(guildID)
	if !ok {
		return ChronicleView{}, nil
	}
	ids := make([]string, 0, len(m.Chunks))
	for _, c := range m.Chunks {
		ids = append(ids, c.ID)
	}
	held, cached, pinned, err := s.store.ChronicleChunkPresence(ids)
	if err != nil {
		return ChronicleView{}, err
	}

	// Per-channel headline numbers come from the index, so they are available
	// without fetching a single page.
	byChannel := map[string]*ChronicleChannelView{}
	view := ChronicleView{
		ID: id, GuildID: guildID, Source: m.Source, Description: m.Desc,
		Created: m.Created, Signer: m.Signer,
		Messages: m.Messages, Bytes: m.Bytes,
		Attachments: m.Attachments, AttachmentBytes: m.AttachBytes,
		Chunks: len(m.Chunks), ChunksCached: len(held), CachedBytes: cached,
		Pinned: pinned > 0 && pinned == len(held),
	}
	if amap, _ := s.loadAuthorMap(guildID); amap != nil {
		view.DiscordServer = amap.DiscordServer
	} else if row, had, _ := s.store.LinkTable(guildID); had {
		if t, err := decodeLinkTable(row.Raw); err == nil && t.Chronicle == id {
			view.DiscordServer = t.DiscordServer
		}
	}
	for _, c := range m.Channels {
		cv := &ChronicleChannelView{ID: c.ID, Name: c.Name, Type: c.Type, Mapped: c.Mapped, Topic: c.Topic}
		byChannel[c.ID] = cv
	}
	for _, c := range m.Chunks {
		cv, ok := byChannel[c.Channel]
		if !ok {
			continue
		}
		cv.Messages += int64(c.Count)
		cv.Chunks++
		if held[c.ID] {
			cv.ChunksCached++
		}
		if cv.FirstNano == 0 || c.FirstNano < cv.FirstNano {
			cv.FirstNano = c.FirstNano
		}
		if c.LastNano > cv.LastNano {
			cv.LastNano = c.LastNano
		}
	}
	for _, c := range m.Channels {
		view.Channels = append(view.Channels, *byChannel[c.ID])
	}
	return view, nil
}

// ChronicleMessages reads a page of the archive, newest-backwards: the messages
// in one channel strictly older than beforeNano (0 meaning "the newest"), up to
// limit, returned oldest-first so the caller can render them in reading order.
//
// Pages come from cached chunks where possible and are fetched where not, which
// is where allowMetered comes in — see chronicleChunk. A refusal is
// ErrChronicleMetered and nothing else has happened; the caller can offer the
// choice and call again.
func (s *Service) ChronicleMessages(guildID, channelID string, beforeNano int64, limit int, allowMetered bool) ([]ChronicleMessageView, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	m, chronicleID, ok := s.guildChronicle(guildID)
	if !ok {
		return nil, fmt.Errorf("app: this guild has no archive")
	}
	if beforeNano <= 0 {
		beforeNano = int64(^uint64(0) >> 1) // max int64: start at the newest
	}

	// The chunks of this channel that could hold anything older than the
	// cursor, newest first — the index alone answers that, so a page deep in
	// history costs one fetch rather than a walk through everything after it.
	var refs []chronicleChunkRef
	for _, c := range m.Chunks {
		if c.Channel == channelID && c.FirstNano < beforeNano {
			refs = append(refs, c)
		}
	}
	if len(refs) == 0 {
		return []ChronicleMessageView{}, nil
	}
	sort.Slice(refs, func(i, j int) bool { return refs[i].LastNano > refs[j].LastNano })

	var picked []chronicleMessage
	// Every message on the pages this read opened, by source id, so a reply
	// can quote its target when the target is on one of them, which for a
	// conversation is nearly always.
	byID := map[string]chronicleMessage{}
	opened := 0
	var lastErr error
	stopped := false
	for _, ref := range refs {
		ct, err := s.chronicleChunk(guildID, ref.ID, allowMetered)
		if err != nil {
			// A metered refusal ends the call: it is a decision, not a failure,
			// and the caller has to be able to offer it as one.
			if errors.Is(err, ErrChronicleMetered) {
				return nil, err
			}
			// A page no reachable member holds yet is a stretch of history
			// not loaded, not a stretch that is not there: the read stops at
			// it, so the pages behind it never join the cursor's side
			// seamlessly. What was read so far is returned WITH
			// ErrChronicleUnavailable, so the caller draws the rows and then
			// waits at the missing page, rather than taking a short page for
			// the start of the archive.
			if errors.Is(err, ErrChronicleUnavailable) {
				if len(picked) > 0 {
					stopped = true
					break
				}
				return nil, err
			}
			// Anything else is one page nobody could serve, which must not hide
			// the pages behind it — but must not be silently reported as an
			// empty stretch of history either. Remembered, and raised only if
			// NOTHING could be read.
			lastErr = err
			continue
		}
		msgs, err := openChronicleChunk(ct, ref.Keys)
		if err != nil {
			lastErr = err
			continue
		}
		opened++
		for _, msg := range msgs {
			if msg.ID != "" {
				byID[msg.ID] = msg
			}
		}
		// Newest-first within the chunk, so the cut at limit takes the messages
		// nearest the cursor.
		for i := len(msgs) - 1; i >= 0; i-- {
			if msgs[i].Nano >= beforeNano {
				continue
			}
			picked = append(picked, msgs[i])
			if len(picked) >= limit {
				break
			}
		}
		if len(picked) >= limit {
			break
		}
	}
	if opened == 0 && lastErr != nil {
		return nil, lastErr
	}
	// Back into reading order.
	for i, j := 0, len(picked)-1; i < j; i, j = i+1, j-1 {
		picked[i], picked[j] = picked[j], picked[i]
	}
	views := s.archivePageViews(guildID, chronicleID, m, picked, byID)
	if stopped {
		return views, ErrChronicleUnavailable
	}
	return views, nil
}

// ChronicleMessagesAfter is the page AFTER a point in a channel's archive:
// up to limit messages newer than afterNano, in reading order. The feed uses
// it below a jump into the middle of the archive (a picture opened from the
// Media tab), to read on towards the present.
func (s *Service) ChronicleMessagesAfter(guildID, channelID string, afterNano int64, limit int, allowMetered bool) ([]ChronicleMessageView, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	m, chronicleID, ok := s.guildChronicle(guildID)
	if !ok {
		return nil, fmt.Errorf("app: this guild has no archive")
	}
	var refs []chronicleChunkRef
	for _, c := range m.Chunks {
		if c.Channel == channelID && c.LastNano > afterNano {
			refs = append(refs, c)
		}
	}
	sort.Slice(refs, func(i, j int) bool { return refs[i].FirstNano < refs[j].FirstNano })
	var picked []chronicleMessage
	byID := map[string]chronicleMessage{}
	opened := 0
	var lastErr error
	stopped := false
	for _, ref := range refs {
		ct, err := s.chronicleChunk(guildID, ref.ID, allowMetered)
		if err != nil {
			if errors.Is(err, ErrChronicleMetered) {
				return nil, err
			}
			// As ChronicleMessages: a page nobody holds yet stops the read,
			// so later pages never join across it.
			if errors.Is(err, ErrChronicleUnavailable) {
				if len(picked) > 0 {
					stopped = true
					break
				}
				return nil, err
			}
			lastErr = err
			continue
		}
		msgs, err := openChronicleChunk(ct, ref.Keys)
		if err != nil {
			lastErr = err
			continue
		}
		opened++
		for _, msg := range msgs {
			if msg.ID != "" {
				byID[msg.ID] = msg
			}
		}
		for _, msg := range msgs {
			if msg.Nano <= afterNano {
				continue
			}
			picked = append(picked, msg)
			if len(picked) >= limit {
				break
			}
		}
		if len(picked) >= limit {
			break
		}
	}
	if opened == 0 && lastErr != nil {
		return nil, lastErr
	}
	views := s.archivePageViews(guildID, chronicleID, m, picked, byID)
	if stopped {
		return views, ErrChronicleUnavailable
	}
	return views, nil
}

// archivePageViews draws a page of archived messages, in reading order, with
// the reply quotes the opened pages can resolve.
func (s *Service) archivePageViews(guildID, chronicleID string, m chronicleManifest, picked []chronicleMessage, byID map[string]chronicleMessage) []ChronicleMessageView {
	// The pictures of this page: pinned if held, and remembered so a picture
	// fetched for it is pinned when it arrives, within the bounds.
	s.noteChroniclePictures(guildID, chronicleID, picked)

	roles := s.guildRolesSnapshot(guildID)
	links := s.archiveLinks(guildID, m)
	out := make([]ChronicleMessageView, 0, len(picked))
	for _, msg := range picked {
		v := archiveView(m, msg, roles, links)
		if t, ok := byID[msg.ReplyTo]; ok && msg.ReplyTo != "" {
			if t.Author >= 0 && t.Author < len(m.Authors) {
				v.ReplyAuthor = m.Authors[t.Author].Name
			}
			v.ReplyText = replyQuote(domain.CleanBody(t.Content))
			if v.ReplyText == "" && len(t.Attach) > 0 {
				v.ReplyText = "an attachment"
			}
		}
		out = append(out, v)
	}
	return out
}

// archiveView is one archived message as the UI draws it, without its reply quote.
func archiveView(m chronicleManifest, msg chronicleMessage, roles map[string]Role, links map[int]*ChronicleLinkView) ChronicleMessageView {
	v := ChronicleMessageView{
		ID: msg.ID, Nano: msg.Nano, Content: domain.CleanBody(msg.Content), ReplyTo: msg.ReplyTo,
		Reactions: msg.Reactions, Attach: msg.Attach,
		Pinned: msg.Pinned, Edited: msg.Edited, Bot: msg.Bot,
		AuthorIx: -1,
	}
	if msg.Author >= 0 && msg.Author < len(m.Authors) {
		v.Author = m.Authors[msg.Author].Name
		v.Avatar = m.Authors[msg.Author].Avatar
		v.AuthorIx = msg.Author
		v.Link = links[msg.Author]
	}
	v.Roles, v.RoleColor = archiveRoles(msg.Roles, roles)
	return v
}

// maxChroniclePins bounds the archived pins one channel lists.
const maxChroniclePins = 250

// chroniclePinIndex remembers, per archive, which pages have been looked at
// for pins and the pinned messages each held, so the Pins tab opens a page
// once, not on every visit. A member's pages arrive as they scroll, so a page
// not held last time is looked at when it is. Keyed by archive id: a new
// import is a new archive and starts a fresh index.
type chroniclePinIndex struct {
	mu      sync.Mutex
	archive string
	scanned map[string]bool               // chunk id -> looked at
	pins    map[string][]chronicleMessage // chunk id -> its pinned messages
}

func (s *Service) pinIndex(archive string) *chroniclePinIndex {
	ix := &s.pinIx
	ix.mu.Lock()
	if ix.archive != archive {
		ix.archive = archive
		ix.scanned = map[string]bool{}
		ix.pins = map[string][]chronicleMessage{}
	}
	return ix // locked; the caller unlocks
}

// ChroniclePins lists the archived messages that were pinned in the source
// channels whose history sits under a live channel, newest first, for the
// Pins tab. Like search it reads only the pages this device holds: the
// importer holds them all, and a member's list grows as pages arrive. Each
// page is opened once (chroniclePinIndex).
func (s *Service) ChroniclePins(guildID, channelID string) ([]ChronicleMessageView, error) {
	out := []ChronicleMessageView{}
	m, archive, ok := s.guildChronicle(guildID)
	if !ok {
		return out, nil
	}
	sources := map[string]bool{}
	for _, c := range m.Channels {
		if c.Mapped == channelID || c.ID == channelID {
			sources[c.ID] = true
		}
	}
	if len(sources) == 0 {
		return out, nil
	}
	ix := s.pinIndex(archive)
	defer ix.mu.Unlock()
	var pinned []chronicleMessage
	for _, ref := range m.Chunks {
		if !sources[ref.Channel] {
			continue
		}
		if !ix.scanned[ref.ID] {
			ct, held, err := s.store.ChronicleChunkStale(ref.ID)
			if err != nil || !held {
				continue // not here yet; looked at once it is
			}
			msgs, err := openChronicleChunk(ct, ref.Keys)
			if err != nil {
				continue
			}
			var p []chronicleMessage
			for _, msg := range msgs {
				if msg.Pinned {
					p = append(p, msg)
				}
			}
			ix.scanned[ref.ID] = true
			if len(p) > 0 {
				ix.pins[ref.ID] = p
			}
		}
		pinned = append(pinned, ix.pins[ref.ID]...)
	}
	sort.SliceStable(pinned, func(i, j int) bool { return pinned[i].Nano > pinned[j].Nano })
	if len(pinned) > maxChroniclePins {
		pinned = pinned[:maxChroniclePins]
	}
	roles := s.guildRolesSnapshot(guildID)
	links := s.archiveLinks(guildID, m)
	for _, msg := range pinned {
		out = append(out, archiveView(m, msg, roles, links))
	}
	return out, nil
}

// ---- searching the archive ------------------------------------------------

// maxChronicleSearchMessages bounds one archive search.
//
// Live search has maxScan for exactly this reason and this is the same idea
// with a heavier unit: every candidate here costs a secretbox open, a gunzip
// and a JSON decode of up to a thousand messages, not a row read. 200k is a
// large archive scanned in well under a second on the machine that imported it,
// and the honesty line says so when it is not enough.
//
// Raised from 200k when a real import (a Discord server of 685k messages)
// left two thirds of its history unsearchable. A full pass over that archive
// is about a second on the importing machine, and only a search that finds
// fewer hits than it asked for pays it: once the hits are in, the rest of the
// pages are counted from the index and not opened.
const maxChronicleSearchMessages = 1000000

// ChronicleSearchHit is one archived message that matched, with the channel it
// lived in — a result panel has to be able to say where a line came from, and
// an archived channel may not map to a live one at all.
type ChronicleSearchHit struct {
	ChannelID   string `json:"channelId"`
	ChannelName string `json:"channelName"`
	// Mapped is the live channel this archived one sits above, if any — what a
	// "jump to it" has to open.
	Mapped string `json:"mapped,omitempty"`
	// ID is the archived message's id, for opening the archive at it.
	ID      string `json:"id,omitempty"`
	Author  string `json:"author"`
	Avatar  string `json:"avatar,omitempty"`
	Nano    int64  `json:"nano"`
	Content string `json:"content"`
	// AuthorIx and Link as on ChronicleMessageView.
	AuthorIx int                `json:"authorIx"`
	Link     *ChronicleLinkView `json:"link,omitempty"`
}

// ChronicleSearchResult is the hits AND what was actually looked at, because
// the second half is the part that was missing.
//
// The search panel says "ALL CONVERSATIONS". It scanned the messages table and
// nothing else, so 1,981 imported messages — visible on the screen behind it,
// scrolling perfectly — answered "0 results" to three phrases read straight off
// them. Silently answering "no" about text the reader is looking at is the
// worst of the available answers.
//
// Searched/Total are message counts. They differ whenever this device does not
// hold the whole archive, which is the normal case for everybody except the
// person who imported it: chunks arrive as they are scrolled to and are evicted
// under a cache cap, so a member's coverage is a thin and shifting slice. The
// panel prints the difference rather than implying it searched everything.
type ChronicleSearchResult struct {
	Hits     []ChronicleSearchHit `json:"hits"`
	Searched int64                `json:"searched"`
	Total    int64                `json:"total"`
	// Pages is the archive's page count and PagesHeld how many of them this
	// device holds, which is what was searched ("searched N of M pages on
	// this device"); ChronicleFetchPages brings the rest.
	Pages     int `json:"pages"`
	PagesHeld int `json:"pagesHeld"`
	// Truncated: the budget ran out before the archive did.
	Truncated bool `json:"truncated"`
}

// ChronicleFetchResult is what one ChronicleFetchPages call did. Missing is
// how many pages are still not on this device and have not failed to come in
// this run: zero ends a "search the rest".
type ChronicleFetchResult struct {
	Fetched int `json:"fetched"`
	Failed  int `json:"failed"`
	Missing int `json:"missing"`
	Pages   int `json:"pages"`
}

// maxChronicleFetchPages is the most pages one ChronicleFetchPages call asks
// for: the caller loops, one call a page, so it can show progress and stop.
const maxChronicleFetchPages = 4

// ChronicleFetchPages asks the guild's members for up to n archive pages this
// device does not hold, newest first (the order search reads them in), one
// after another. It is the reader's own ask ("search the rest"), so a metered
// connection does not refuse it. A page no member serves is not asked for
// again for pageRetryAfter, so a loop over this call ends, and a later press
// finds what a member who came online since holds.
func (s *Service) ChronicleFetchPages(guildID string, n int) (ChronicleFetchResult, error) {
	var out ChronicleFetchResult
	m, _, ok := s.guildChronicle(guildID)
	if !ok {
		return out, nil
	}
	n = min(max(n, 1), maxChronicleFetchPages)
	refs := append([]chronicleChunkRef(nil), m.Chunks...)
	sort.Slice(refs, func(i, j int) bool { return refs[i].LastNano > refs[j].LastNano })
	ids := make([]string, 0, len(refs))
	for _, r := range refs {
		ids = append(ids, r.ID)
	}
	held, _, _, err := s.store.ChronicleChunkPresence(ids)
	if err != nil {
		return out, err
	}
	out.Pages = len(refs)
	for _, id := range ids {
		if held[id] || s.chronFetchFailed(id, false) {
			continue
		}
		if out.Fetched+out.Failed >= n {
			out.Missing++
			continue
		}
		if _, err := s.chronicleChunk(guildID, id, true); err != nil {
			s.chronFetchFailed(id, true)
			out.Failed++
			continue
		}
		out.Fetched++
	}
	return out, nil
}

// chronFetchFailed reports whether page id failed to come in less than
// pageRetryAfter ago, and with mark records that it just did. Keyed by page
// id, which names one page in any archive.
func (s *Service) chronFetchFailed(id string, mark bool) bool {
	s.chronFetchMu.Lock()
	defer s.chronFetchMu.Unlock()
	if s.chronFetchTried == nil {
		s.chronFetchTried = map[string]time.Time{}
	}
	if mark {
		s.chronFetchTried[id] = time.Now()
		return true
	}
	at, ok := s.chronFetchTried[id]
	if ok && time.Since(at) > pageRetryAfter {
		delete(s.chronFetchTried, id)
		return false
	}
	return ok
}

// SearchChronicle scans the archive pages this device already holds.
//
// Deliberately LOCAL ONLY. It reads chunks out of the store and never fetches
// one from a peer: a search runs on a debounce as the user types, and fetching
// would turn every keystroke into a burst of requests to everyone in the guild
// for pages nobody asked to read. What is here is searched; what is not is
// counted and reported.
func (s *Service) SearchChronicle(guildID, query string, limit int) (ChronicleSearchResult, error) {
	return s.SearchChronicleFrom(guildID, query, limit, false)
}

// SearchChronicleFrom is SearchChronicle, narrowed with fromMe to the
// personas linked to the viewer (the `from: me` filter). With fromMe an empty
// query lists those personas' messages.
func (s *Service) SearchChronicleFrom(guildID, query string, limit int, fromMe bool) (ChronicleSearchResult, error) {
	out := ChronicleSearchResult{Hits: []ChronicleSearchHit{}}
	q := strings.ToLower(strings.TrimSpace(query))
	if (q == "" && !fromMe) || guildID == "" {
		return out, nil
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	m, _, ok := s.guildChronicle(guildID)
	if !ok {
		return out, nil
	}
	// A query with Arabic in it is matched however the Arabic was spelled
	// (internal/textnorm), as live search does; any other keeps the
	// allocation-free ASCII fast path below.
	arabic := textnorm.HasArabic(q)
	needle := textnorm.NewNeedle(q)
	out.Total = m.Messages
	links := s.archiveLinks(guildID, m)
	var mine map[int]bool
	if fromMe {
		mine = map[int]bool{}
		self := s.id.Fingerprint()
		for ix, l := range links {
			if l.Member == self {
				mine[ix] = true
			}
		}
		if len(mine) == 0 {
			return out, nil
		}
	}

	chans := map[string]chronicleChannel{}
	for _, c := range m.Channels {
		chans[c.ID] = c
	}
	// Newest chunk first: a search reads like a feed, and the answer somebody
	// wants first is nearly always the most recent one.
	refs := append([]chronicleChunkRef(nil), m.Chunks...)
	sort.Slice(refs, func(i, j int) bool { return refs[i].LastNano > refs[j].LastNano })
	ids := make([]string, 0, len(refs))
	for _, r := range refs {
		ids = append(ids, r.ID)
	}
	held, _, _, err := s.store.ChronicleChunkPresence(ids)
	if err != nil {
		return out, err
	}
	out.Pages = len(refs)
	for _, r := range refs {
		if held[r.ID] {
			out.PagesHeld++
		}
	}

	// The held pages, newest first, are opened and scanned a batch at a
	// time in parallel (a page is a secretbox open, a gunzip and a JSON
	// decode, independent of every other), and the batch's hits are taken in
	// page order, so the answer is the one a serial scan gives. A batch is a
	// few pages per worker: once the hits are in, at most one batch was
	// opened for nothing.
	var todo []chronicleChunkRef
	for _, ref := range refs {
		if held[ref.ID] {
			todo = append(todo, ref)
		}
	}
	workers := min(max(runtime.NumCPU()/2, 1), 4)
	type pageHits struct {
		n    int
		hits []ChronicleSearchHit
	}
	scan := func(ref chronicleChunkRef) pageHits {
		ct, ok, err := s.store.ChronicleChunkStale(ref.ID)
		if err != nil || !ok {
			return pageHits{}
		}
		msgs, err := openChronicleChunk(ct, ref.Keys)
		if err != nil {
			return pageHits{}
		}
		ph := pageHits{n: len(msgs)}
		ch := chans[ref.Channel]
		for i := len(msgs) - 1; i >= 0; i-- {
			msg := msgs[i]
			if mine != nil && !mine[msg.Author] {
				continue
			}
			if q != "" && (msg.Content == "" || (arabic && !needle.Contains(msg.Content)) || (!arabic && !containsFold(msg.Content, q))) {
				continue
			}
			hit := ChronicleSearchHit{
				ChannelID: ref.Channel, ChannelName: ch.Name, Mapped: ch.Mapped, ID: msg.ID,
				Nano: msg.Nano, Content: domain.CleanBody(msg.Content), AuthorIx: -1,
			}
			if msg.Author >= 0 && msg.Author < len(m.Authors) {
				hit.Author = m.Authors[msg.Author].Name
				hit.Avatar = m.Authors[msg.Author].Avatar
				hit.AuthorIx = msg.Author
				hit.Link = links[msg.Author]
			}
			ph.hits = append(ph.hits, hit)
			if len(ph.hits) >= limit {
				break
			}
		}
		return ph
	}
	for start := 0; start < len(todo); {
		if len(out.Hits) >= limit {
			// Enough hits. Keep counting what this device holds, because the
			// honesty line is about coverage, but from the index: opening a
			// page only to count it was most of the cost of every search that
			// matched anything.
			for _, ref := range todo[start:] {
				out.Searched += int64(ref.Count)
			}
			break
		}
		if out.Searched >= maxChronicleSearchMessages {
			out.Truncated = true
			break
		}
		end := min(start+workers*2, len(todo))
		batch := todo[start:end]
		res := make([]pageHits, len(batch))
		var wg sync.WaitGroup
		next := make(chan int)
		for w := 0; w < min(workers, len(batch)); w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := range next {
					res[i] = scan(batch[i])
				}
			}()
		}
		for i := range batch {
			next <- i
		}
		close(next)
		wg.Wait()
		for _, ph := range res {
			out.Searched += int64(ph.n)
			for _, h := range ph.hits {
				if len(out.Hits) < limit {
					out.Hits = append(out.Hits, h)
				}
			}
		}
		start = end
	}
	sort.Slice(out.Hits, func(i, j int) bool { return out.Hits[i].Nano > out.Hits[j].Nano })
	if out.Searched > out.Total {
		out.Searched = out.Total // a manifest that under-counts must not read as >100%
	}
	return out, nil
}

// SetChroniclePinned keeps a guild's archive on this device permanently, or
// returns it to the cache. Pinning is what the importing machine does to its own
// copy and what anyone else does when they want the history available offline;
// unpinning does not delete anything, it only makes the pages evictable again.
func (s *Service) SetChroniclePinned(guildID string, pinned bool) error {
	m, _, ok := s.guildChronicle(guildID)
	if !ok {
		return fmt.Errorf("app: this guild has no archive")
	}
	ids := make([]string, 0, len(m.Chunks))
	for _, c := range m.Chunks {
		ids = append(ids, c.ID)
	}
	if err := s.store.PinChronicleChunks(ids, pinned); err != nil {
		return err
	}
	s.emitGuildUpdate()
	return nil
}

// SetChronicleCacheLimit sets how many bytes of UNPINNED archive pages this
// device keeps. Pinned pages are exempt and uncounted.
func (s *Service) SetChronicleCacheLimit(bytes int64) {
	s.store.SetChronicleCap(bytes)
}

// containsFold reports whether s contains the lower-case q, ignoring case,
// without allocating a lowered copy of s when s is plain ASCII (most chat).
func containsFold(s, q string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return strings.Contains(strings.ToLower(s), q)
		}
	}
	if len(q) > len(s) {
		return false
	}
	for i := 0; i+len(q) <= len(s); i++ {
		j := 0
		for ; j < len(q); j++ {
			c := s[i+j]
			if 'A' <= c && c <= 'Z' {
				c += 'a' - 'A'
			}
			if c != q[j] {
				break
			}
		}
		if j == len(q) {
			return true
		}
	}
	return false
}
