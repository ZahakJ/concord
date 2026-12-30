package mirror

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"

	"github.com/ZahakJ/concord/internal/app"
	"github.com/ZahakJ/concord/internal/chronimport"
	"github.com/ZahakJ/concord/internal/store"
)

// Files (docs/DISCORD-BRIDGE.md 6.2, 6.3): each attachment of a message is
// downloaded into the bridge's own temporary directory under a random name,
// sealed by the core and deleted; a file that is not mirrored gets a line
// in its place and a row in the skipped list, and the message arrives all
// the same.

// Limits are the owner's file limits (6.3).
type Limits struct {
	PerFile int64 // one file; at most app.MaxMirroredFile
	Daily   int64 // bytes downloaded per UTC day
	Pool    int64 // bytes kept pinned on the bridge machine
	// Share is the most of Daily one Discord author's files may take, so
	// one account posting large files cannot spend the day's budget for
	// everyone (review 22).
	Share int64
}

// DefaultLimits are 6.3's defaults; an author's share is a quarter.
var DefaultLimits = Limits{PerFile: 25 << 20, Daily: 2 << 30, Pool: 20 << 30, Share: 512 << 20}

const (
	maxFiles       = 10 // per message (6.1)
	fetchAttempts  = 2  // a stalled or failed download is tried again once, then listed
	problemDisk    = Problem("disk-full")
	problemPool    = Problem("pool-full")
	problemTooBig  = Problem("file-too-large")
	reasonOverCap  = "over-cap"
	reasonBudget   = "budget"
	reasonShare    = "author-share"
	reasonDisk     = "disk-full"
	reasonFailed   = "failed"
	reasonRefused  = "refused"
	reasonTooMany  = "too-many"
	day            = "2006-01-02"
	mib            = 1 << 20
	sealedFileMode = 0o600
)

// fileLine is any one line that files writes, and the only thing heldFiles knows
// them by: a new wording there needs a place here.
var fileLine = regexp.MustCompile("^(?:" +
	`!\[image\]\(concord://attach/v1/[^\s)]+\)|\[file\]\(concord://file/v1/[^\s)]+\)|` +
	"\\*`[^`]+`(?: \\([0-9]+ MB\\))? was not mirrored(?: yet)?[.:].*\\*|" +
	`\*[0-9]+ more files? (?:was|were) not mirrored: .*\*)$`)

// files turns a message's attachments into tokens and lines, in order.
func (r *Runner) files(ctx context.Context, rm *room, e Event) []string {
	var out []string
	author := r.authorKey(e.Author)
	for i, f := range e.Files {
		if ctx.Err() != nil {
			return out
		}
		if i == maxFiles {
			n := len(e.Files) - maxFiles
			out = append(out, fmt.Sprintf("*%d more %s not mirrored: Discord allows ten to a message.*", n, plural(n, "file was", "files were")))
			for _, g := range e.Files[maxFiles:] {
				r.skip(rm, e, g, reasonTooMany)
			}
			break
		}
		out = append(out, r.file(ctx, rm, e, f, author))
	}
	return out
}

func (r *Runner) file(ctx context.Context, rm *room, e Event, f MediaRef, author string) string {
	name := fileName(f.Name)
	if f.Size > r.limits.PerFile {
		r.skip(rm, e, f, reasonOverCap)
		r.problem(problemTooBig)
		return r.overCapLine(name, f.Size)
	}
	today := r.now().UTC().Format(day)
	total, mine, err := r.st.MirrorBytes(r.guild, today, author)
	switch {
	case err != nil:
		// The day's count cannot be read: no download it cannot count
		// (review 22, F5).
		r.logf("mirror: budget: %v", err)
		r.skip(rm, e, f, reasonFailed)
		return fmt.Sprintf("*`%s` was not mirrored yet.*", name)
	case total+max(f.Size, 0) > r.limits.Daily:
		r.skip(rm, e, f, reasonBudget)
		return fmt.Sprintf("*`%s` was not mirrored yet: today's limit for mirrored files is reached.*", name)
	case mine+max(f.Size, 0) > r.limits.Share:
		r.skip(rm, e, f, reasonShare)
		return fmt.Sprintf("*`%s` was not mirrored yet: this author's share of today's limit for mirrored files is reached.*", name)
	}
	var lastErr error
	for range fetchAttempts {
		line, err := r.fetchAndSeal(ctx, f, name, today, author)
		if err == nil {
			return line
		}
		lastErr = err
		switch {
		case errors.Is(err, ErrTooLarge):
			// The announced size was wrong; the bytes decide.
			r.skip(rm, e, f, reasonOverCap)
			r.problem(problemTooBig)
			return r.overCapLine(name, 0)
		case diskFull(err):
			r.skip(rm, e, f, reasonDisk)
			r.problem(problemDisk)
			return fmt.Sprintf("*`%s` was not mirrored yet: the bridge's disk is full.*", name)
		case errors.Is(err, ErrHostRefused), refused(err):
			r.skip(rm, e, f, reasonRefused)
			return fmt.Sprintf("*`%s` was not mirrored.*", name)
		case ctx.Err() != nil:
			return "" // stopping: the caller sends nothing (F2)
		}
	}
	r.logf("mirror: room %s: file of %s: %v", rm.id, e.ID, lastErr)
	r.skip(rm, e, f, reasonFailed)
	return fmt.Sprintf("*`%s` was not mirrored yet.*", name)
}

// fetchAndSeal downloads one file under a random name in the bridge's
// temporary directory, has the core seal it, and removes it.
func (r *Runner) fetchAndSeal(ctx context.Context, f MediaRef, name, today, author string) (string, error) {
	if err := os.MkdirAll(r.tmp, 0o700); err != nil {
		return "", err
	}
	var rb [12]byte
	if _, err := rand.Read(rb[:]); err != nil {
		return "", err
	}
	base := "dl-" + hex.EncodeToString(rb[:])
	path := filepath.Join(r.tmp, base)
	out, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, sealedFileMode)
	if err != nil {
		return "", err
	}
	defer os.Remove(path)
	info, err := r.ad.Fetch(ctx, f, out, r.limits.PerFile)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if info.Size > 0 {
		if aerr := r.st.AddMirrorBytes(r.guild, today, author, info.Size); aerr != nil && err == nil {
			err = aerr
		}
	}
	if err != nil {
		return "", err
	}
	token, unpinned, err := r.core.SealMirroredFile(r.guild, r.tmp, base, name, r.limits.Pool)
	if err != nil {
		return "", err
	}
	if unpinned > 0 {
		r.problem(problemPool)
	}
	return token, nil
}

func (r *Runner) overCapLine(name string, size int64) string {
	if size > 0 {
		return fmt.Sprintf("*`%s` (%d MB) was not mirrored. It is over this guild's %d MB limit for mirrored files.*",
			name, (size+mib-1)/mib, r.limits.PerFile/mib)
	}
	return fmt.Sprintf("*`%s` was not mirrored. It is over this guild's %d MB limit for mirrored files.*", name, r.limits.PerFile/mib)
}

func (r *Runner) skip(rm *room, e Event, f MediaRef, reason string) {
	if err := r.st.AddMirrorSkipped(store.MirrorSkip{
		Guild: r.guild, Net: r.net, Room: string(rm.id), Mid: e.ID, Ref: f.ID,
		Name: fileName(f.Name), Size: max(f.Size, 0), Reason: reason, At: r.now().Unix(),
	}); err != nil {
		r.logf("mirror: skipped list: %v", err)
	}
}

func (r *Runner) problem(p Problem) {
	r.mu.Lock()
	r.need[p] = true
	r.mu.Unlock()
}

// fileName is a remote file name as a line shows it: sanitised, with no
// backtick to end the code span early, and never empty. It is never used
// on disk.
func fileName(s string) string {
	// Defanged as a body is: a name like concord://… must not become a
	// token in the line it stands in.
	s = strings.ReplaceAll(chronimport.SanitizeContent(chronimport.SanitizeName(s)), "`", "'")
	s = strings.Join(strings.Fields(s), " ")
	if rs := []rune(s); len(rs) > 120 {
		// The cut can leave a fragment the first pass did not see whole;
		// defused again after it (review 22).
		s = strings.ReplaceAll(chronimport.SanitizeContent(string(rs[:120])), "`", "'")
	}
	if s == "" {
		return "a file"
	}
	return s
}

func diskFull(err error) bool { return errors.Is(err, syscall.ENOSPC) }

// refused is the core's refusal of the bytes (unreadable beneath the
// directory, empty, over its limit).
func refused(err error) bool { return errors.Is(err, app.ErrMirrorFileRefused) }

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// authorKey is the opaque key an author's share of the budget is counted
// under: their persona id, never the Discord id.
func (r *Runner) authorKey(a Author) string {
	r.mu.Lock()
	space := r.space
	r.mu.Unlock()
	return app.PersonaID(r.kPersona, r.net, space, a.ID)
}
