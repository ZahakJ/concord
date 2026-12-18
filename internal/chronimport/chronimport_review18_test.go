package chronimport

import (
	"io"
	"os"
	"path/filepath"
	"testing"
)

// Review 14, A1. An archive that unpacks "x.json" and "x.json_Files -> .."
// must not put the whole folder back in reach: the media folder is walked
// from the folder above it, links refused, so a linked one is no media folder.
func TestReview14ALinkedMediaFolderReachesTheParent(t *testing.T) {
	home := t.TempDir()
	_ = os.MkdirAll(filepath.Join(home, ".ssh"), 0o700)
	_ = os.WriteFile(filepath.Join(home, ".ssh", "id_ed25519"), []byte("PRIVATE KEY"), 0o600)
	export := filepath.Join(home, "friends - general [123456789012345678].json")
	body := `{"guild":{"id":"1","name":"friends"},
"channel":{"id":"123456789012345678","type":"GuildTextChat","name":"general"},
"messages":[{"id":"10","type":"Default","timestamp":"2024-01-01T00:00:00+00:00","content":"hi",
"author":{"id":"2","name":"mallory"},
"attachments":[{"id":"3","url":".ssh/id_ed25519","fileName":"notes.txt","fileSizeBytes":11}]}]}`
	if err := os.WriteFile(export, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(home, export+"_Files"); err != nil {
		t.Skip(err)
	}
	st, err := ScanChatExport(export)
	if err != nil {
		t.Fatal(err)
	}
	if st.LocalAttachments != 0 {
		t.Fatalf("scan counts %d local attachments through a linked media folder", st.LocalAttachments)
	}
	for _, rel := range []string{".ssh/id_ed25519", filepath.Base(export) + "_Files/.ssh/id_ed25519"} {
		if f, ok := OpenLocalAsset(AssetRoot(export), rel); ok {
			got, _ := io.ReadAll(f)
			f.Close()
			t.Fatalf("%s read %q through a linked media folder", rel, got)
		}
	}
}
