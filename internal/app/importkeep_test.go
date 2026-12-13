package app

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/ZahakJ/concord/internal/chronimport"
	"github.com/ZahakJ/concord/internal/store"
)

// An import keeps every file it writes, however far past the attachment
// cache. A real import of 20,000 files kept 742: once the cache's gigabyte
// was full, each sealed file was evicted on insert, before the import pinned
// it, and the pin quietly found nothing.
func TestAnImportKeepsEveryFilePastTheCache(t *testing.T) {
	svc := importTestService(t)
	defer store.SetAttachmentCapForTest(64 << 10)()
	dir := t.TempDir()
	var ids []string
	for i := 0; i < 40; i++ {
		path := filepath.Join(dir, fmt.Sprintf("notes-%d.bin", i))
		body := make([]byte, 16<<10)
		body[0] = byte(i) // distinct files
		if err := os.WriteFile(path, body, 0o600); err != nil {
			t.Fatal(err)
		}
		fh, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		tok, _, ok := svc.sealImportedFile("g1", fh, chronimport.Attachment{FileName: filepath.Base(path)}, int64(len(body)))
		fh.Close()
		if !ok {
			t.Fatalf("file %d not sealed", i)
		}
		ids = append(ids, tokenBlobID(tok))
	}
	n, err := svc.store.BlobsStored(ids)
	if err != nil || n != len(ids) {
		t.Fatalf("the store holds %d of the %d files the import wrote (%v)", n, len(ids), err)
	}
}
