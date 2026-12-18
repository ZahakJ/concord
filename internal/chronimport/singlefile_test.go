package chronimport

import (
	"path/filepath"
	"testing"
)

// One channel's file on its own scans as that channel, its attachments
// resolve against the folder it sits in, and the guild sidecar beside it is
// not read for it.
func TestSingleFileScansAsOneChannel(t *testing.T) {
	dir := t.TempDir()
	if err := BuildCloneTestExport(dir); err != nil {
		t.Fatal(err)
	}
	whole, err := ScanChatExport(dir)
	if err != nil {
		t.Fatal(err)
	}
	if whole.Sidecar == nil || len(whole.Channels) < 2 {
		t.Fatalf("fixture: sidecar %v, %d channels", whole.Sidecar != nil, len(whole.Channels))
	}
	files, _ := ExportFiles(dir)
	one := files[0]
	if !IsSingleFile(one) || IsSingleFile(dir) || IsSingleFile(filepath.Join(dir, SidecarName)) {
		t.Fatal("IsSingleFile")
	}
	if ExportRoot(one) != dir || ExportRoot(dir) != dir {
		t.Fatal("ExportRoot")
	}
	st, err := ScanChatExport(one)
	if err != nil {
		t.Fatal(err)
	}
	if st.Files != 1 || len(st.Channels) != 1 {
		t.Fatalf("one file scanned as %d files, %d channels", st.Files, len(st.Channels))
	}
	if st.Sidecar != nil || st.Clone != nil {
		t.Fatal("the sidecar was read for a single file")
	}
	if got := st.Channels[0].Files; len(got) != 1 || got[0] != filepath.Base(one) {
		t.Fatalf("channel files %v", got)
	}
	k1, err := CurrentKey(one)
	if err != nil || k1 != st.Key {
		t.Fatalf("key %q vs %q: %v", k1, st.Key, err)
	}
}
