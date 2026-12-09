package bmffmeta

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// A plan knows the cleaned file's size before it writes a byte (a large file
// is sealed with its size bound in), and what it writes is exactly what the
// in-memory cleaner makes, on every file of the corpus.
func TestPlanSizeAndOutputMatchStripBytes(t *testing.T) {
	files, _ := filepath.Glob("testdata/*.*")
	if len(files) < 8 {
		t.Fatalf("corpus has %d files", len(files))
	}
	for _, name := range files {
		in, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		for _, o := range []Options{{}, {DropText: true}} {
			want, wantKind, wantErr := StripBytesWith(in, o)
			p, kind, err := PlanWith(bytes.NewReader(in), int64(len(in)), o)
			if (err == nil) != (wantErr == nil) || kind != wantKind {
				t.Fatalf("%s %+v: plan %v %v, strip %v %v", name, o, kind, err, wantKind, wantErr)
			}
			if err != nil {
				continue
			}
			if p.Size() != int64(len(want)) {
				t.Fatalf("%s %+v: plan says %d bytes, strip wrote %d", name, o, p.Size(), len(want))
			}
			var out bytes.Buffer
			if n, err := p.WriteTo(&out); err != nil || n != p.Size() {
				t.Fatalf("%s: WriteTo %d %v", name, n, err)
			}
			if !bytes.Equal(out.Bytes(), want) {
				t.Fatalf("%s %+v: planned output differs from StripBytesWith", name, o)
			}
		}
	}
}
