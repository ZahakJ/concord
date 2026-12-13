package chronimport

import (
	"io"
	"os"
	"path/filepath"
	"testing"
)

// Review 13, S1. A single exported file used to make the folder it sits in
// the root its attachment paths resolve against, so a channel file saved to
// the home could name .ssh/id_ed25519 as an attachment. Its assets resolve
// only beneath its own "<file>_Files" media folder now.
func TestReview13SingleFileReachesItsWholeFolder(t *testing.T) {
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".ssh"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".ssh", "id_ed25519"), []byte("PRIVATE KEY"), 0o600); err != nil {
		t.Fatal(err)
	}
	export := filepath.Join(home, "friends - general [123456789012345678].json")
	body := `{"guild":{"id":"1","name":"friends"},
"channel":{"id":"123456789012345678","type":"GuildTextChat","name":"general"},
"messages":[{"id":"10","type":"Default","timestamp":"2024-01-01T00:00:00+00:00","content":"hi",
"author":{"id":"2","name":"mallory"},
"attachments":[{"id":"3","url":".ssh/id_ed25519","fileName":"notes.txt","fileSizeBytes":11}]}]}`
	if err := os.WriteFile(export, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := ScanChatExport(export)
	if err != nil {
		t.Fatal(err)
	}
	if st.LocalAttachments != 0 {
		t.Fatalf("the scan counts %d local attachment(s) outside the file's media folder", st.LocalAttachments)
	}
	if f, ok := OpenLocalAsset(AssetRoot(export), ".ssh/id_ed25519"); ok {
		got, _ := io.ReadAll(f)
		f.Close()
		t.Fatalf("a single file's attachment read %q from outside its media folder", got)
	}

	// Its own media folder, as DiscordChatExporter writes it, is read.
	media := export + "_Files"
	if err := os.MkdirAll(media, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(media, "pic.png"), []byte("png"), 0o644); err != nil {
		t.Fatal(err)
	}
	rel := filepath.Base(export) + "_Files/pic.png"
	f, ok := OpenLocalAsset(AssetRoot(export), rel)
	if !ok {
		t.Fatalf("%s did not resolve inside the media folder", rel)
	}
	f.Close()
	// Climbing out of the media folder through its own name is still a miss.
	for _, bad := range []string{filepath.Base(export) + "_Files/../.ssh/id_ed25519", ".ssh/id_ed25519", "../.ssh/id_ed25519"} {
		if f, ok := OpenLocalAsset(AssetRoot(export), bad); ok {
			f.Close()
			t.Fatalf("%s resolved", bad)
		}
	}
}
