package bridgecmd

import (
	"io"
	"os"
	"path/filepath"
	"sync"
)

// The bridge's own log, kept in its directory (bridge.log, and the one
// before as bridge.log.1): the app it runs under drops its stderr, and a
// mirror that stops relaying must be able to say why. Every line has passed
// the token redactor before it gets here (RedactWriter wraps this), the file
// is the owner's alone (0600), and its size is capped.

const (
	logFileName = "bridge.log"
	// logFileMax is one generation's size; two are kept.
	logFileMax = 2 << 20
)

// rotatingFile appends to path and, past max bytes, moves it to path.1 and
// starts again. Writes it cannot make are dropped: the log never stops the
// bridge.
type rotatingFile struct {
	mu   sync.Mutex
	path string
	max  int64
	f    *os.File
	size int64
}

func openRotating(path string, max int64) *rotatingFile {
	r := &rotatingFile{path: path, max: max}
	r.open()
	return r
}

// open opens the log for appending, and only a regular file of that name:
// a link planted there would have the bridge append to, and take over the
// mode of, whatever it points at. A new file is made exclusively; one that
// exists is opened only if what was opened is the file the name itself is
// (not what a link leads to).
func (r *rotatingFile) open() {
	r.f, r.size = nil, 0
	f, err := os.OpenFile(r.path, os.O_CREATE|os.O_EXCL|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		named, lerr := os.Lstat(r.path)
		if lerr != nil || !named.Mode().IsRegular() {
			return
		}
		if f, err = os.OpenFile(r.path, os.O_WRONLY|os.O_APPEND, 0o600); err != nil {
			return
		}
		if st, err := f.Stat(); err != nil || !os.SameFile(named, st) {
			_ = f.Close()
			return
		}
	}
	_ = f.Chmod(0o600)
	st, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return
	}
	r.f, r.size = f, st.Size()
}

func (r *rotatingFile) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.f != nil && r.size+int64(len(p)) > r.max {
		_ = r.f.Close()
		_ = os.Rename(r.path, r.path+".1")
		r.open()
	}
	if r.f == nil {
		// Not opened yet (the directory was made after this was), or lost:
		// tried again, so the log starts when it can.
		r.open()
	}
	if r.f == nil {
		return len(p), nil
	}
	n, _ := r.f.Write(p)
	r.size += int64(n)
	return len(p), nil
}

// tee writes to each writer in turn and stops at none: a stderr that is
// closed or full must not cost the log its line (io.MultiWriter stops at
// the first error).
type tee []io.Writer

func (t tee) Write(p []byte) (int, error) {
	for _, w := range t {
		_, _ = w.Write(p)
	}
	return len(p), nil
}

// logTo is where this process logs: stderr, and the rotating file in dir
// when there is one. The caller wraps it in the redactor.
func logTo(dir string) io.Writer {
	if dir == "" {
		return os.Stderr
	}
	return tee{openRotating(filepath.Join(dir, logFileName), logFileMax), os.Stderr}
}
