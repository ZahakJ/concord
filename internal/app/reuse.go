package app

import (
	"bytes"
	"os"
	"strings"
	"time"

	"github.com/ZahakJ/concord/internal/chronimport"
	"github.com/ZahakJ/concord/internal/store"
	"golang.org/x/crypto/nacl/secretbox"
)

// Importing the same export again updates the guild's archive in place.
//
// The structure was already reused by name. The files were not: each was
// sealed again under a fresh key, so a second import of a 10 GB server stored
// 10 GB more, and the first copy stayed pinned for good. Here each message's
// files are matched, by the source message id, against the files the current
// archive holds for that message, and a file whose cleaned bytes are exactly
// the bytes already stored keeps its token and blob. Only what is new or
// changed is sealed. After the new archive is attached, the pages and the
// files only the old archive named are let go.

// currentArchive is the guild's archive as this device holds it.
func (s *Service) currentArchive(guildID string) (string, chronicleManifest, bool) {
	m, id, ok := s.guildChronicle(guildID)
	return id, m, ok
}

// archiveTokensByMessage is every held page's file tokens, by source message
// id. A page this device does not hold contributes nothing, and its files are
// sealed afresh: the importer holds every page of its own archive.
func (s *Service) archiveTokensByMessage(m chronicleManifest) map[string][]string {
	out := map[string][]string{}
	for _, ref := range m.Chunks {
		ct, held, err := s.store.ChronicleChunkStale(ref.ID)
		if err != nil || !held {
			continue
		}
		msgs, err := openChronicleChunk(ct, ref.Keys)
		if err != nil {
			continue
		}
		for _, msg := range msgs {
			if msg.ID == "" || len(msg.Attach) == 0 {
				continue
			}
			out[msg.ID] = append(out[msg.ID], msg.Attach...)
		}
	}
	return out
}

// sealImportedFileReusing is sealImportedFile, except that a file the
// replaced archive already holds for the same message, byte for byte, keeps
// its token and blob and is pinned for the guild again.
func (s *Service) sealImportedFileReusing(acc *importAccumulator, msgID string, f *os.File, at chronimport.Attachment, size int64) (string, int64, bool) {
	cands := acc.prevTokens[msgID]
	if len(cands) == 0 {
		return s.sealImportedFile(acc.guildID, f, at, size)
	}
	raw, sub, ok := s.cleanImportedFile(f)
	if !ok {
		return "", 0, false
	}
	if tok, ok := s.reusableToken(acc, cands, raw, sub != ""); ok {
		acc.reused++
		return tok, int64(len(raw)), true
	}
	if _, err := f.Seek(0, 0); err != nil {
		return "", 0, false
	}
	return s.sealImportedFile(acc.guildID, f, at, size)
}

// reusableToken finds, among a message's tokens in the replaced archive, one
// not yet reused whose stored blob opens to exactly raw, and pins it for the
// guild. picture says whether raw would be sealed as a picture or a file;
// the token must be the same kind.
func (s *Service) reusableToken(acc *importAccumulator, cands []string, raw []byte, picture bool) (string, bool) {
	for _, tok := range cands {
		if acc.prevUsed[tok] || strings.HasPrefix(tok, "concord://attach/") != picture {
			continue
		}
		id, keys := tokenBlobID(tok), tokenKeys(tok)
		if id == "" || len(keys) != 56 {
			continue
		}
		ct, ok, err := s.store.GetAttachment(id)
		if err != nil || !ok || len(ct) != len(raw)+secretbox.Overhead {
			continue
		}
		var key [32]byte
		var nonce [24]byte
		copy(key[:], keys[:32])
		copy(nonce[:], keys[32:])
		plain, ok := secretbox.Open(nil, ct, &nonce, &key)
		if !ok || !bytes.Equal(plain, raw) {
			continue
		}
		if err := s.store.PinImportedBlob(acc.guildID, id); err != nil {
			continue
		}
		if acc.prevUsed == nil {
			acc.prevUsed = map[string]bool{}
		}
		acc.prevUsed[tok] = true
		return tok, true
	}
	return "", false
}

// tokenKeys is the key and nonce a concord://attach or concord://file v1
// token carries, or nil.
func tokenKeys(tok string) []byte {
	for _, p := range []string{"concord://attach/v1/", "concord://file/v1/"} {
		if rest, ok := strings.CutPrefix(tok, p); ok {
			parts := strings.SplitN(rest, "/", 3)
			if len(parts) < 2 {
				return nil
			}
			k, err := b64url.DecodeString(parts[1])
			if err != nil {
				return nil
			}
			return k
		}
	}
	return nil
}

// releaseReplacedArchive lets go of what only the replaced archive held on
// this device: its pages no longer named by the new one return to the page
// cache, and the files its pages named that the new archive does not
// (keep) are released (store ReleaseImportPinsOf). Only those: the guild's
// other import pins, a link's picture or a mirrored Discord file, are no
// archive's to release. While the blob index is still being built the
// release waits for it, in the background.
func (s *Service) releaseReplacedArchive(guildID string, prev chronicleManifest, prevTokens map[string][]string, newChunks map[string][]byte, keep []string) {
	var old []string
	for _, ref := range prev.Chunks {
		if _, still := newChunks[ref.ID]; !still {
			old = append(old, ref.ID)
		}
	}
	if len(old) > 0 {
		_ = s.store.PinChronicleChunks(old, false)
	}
	kept := make(map[string]bool, len(keep))
	for _, id := range keep {
		kept[id] = true
	}
	seen := map[string]bool{}
	var drop []string
	for _, toks := range prevTokens {
		for _, tok := range toks {
			id := tokenBlobID(tok)
			if id == "" || kept[id] || seen[id] {
				continue
			}
			seen[id] = true
			drop = append(drop, id)
		}
	}
	if len(drop) == 0 {
		return
	}
	release := func() bool {
		gone, err := s.store.ReleaseImportPinsOf(guildID, drop)
		if err == store.ErrBlobRefsIncomplete {
			return false
		}
		s.removeReleasedFiles(gone)
		return true
	}
	if release() {
		return
	}
	go func() {
		t := time.NewTicker(2 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-s.ctx.Done():
				return
			case <-t.C:
				if release() {
					return
				}
			}
		}
	}()
}
