package app

import (
	"bytes"
	"fmt"
	goimage "image"
	"image/color"
	"image/png"
	"testing"
)

// L1. A look record outlives a link the owner removed, and still counts
// against the account's 16.
func TestReview19RemovedLinksKeepTheirLooks(t *testing.T) {
	c := newLinkCast(t)
	for i := 0; i < maxLinkLooksPerAccount+2; i++ {
		r := c.claim(t, c.a, 0, "")
		if err := c.o.ChronicleLinkConfirm("g1", c.alice.Fingerprint(), r.ClaimID, basisWord, "", ""); err != nil {
			t.Fatalf("round %d confirm: %v", i, err)
		}
		relayTable(t, c)
		err := c.a.ChronicleLinkSetLook("g1", 0, true)
		rows, _ := c.a.store.LinkLooks("g1")
		if err != nil {
			t.Logf("reproduced: after %d links the owner removed, Alice holds %d look records, none of them living, and cannot choose her look: %v", i, len(rows), err)
			return
		}
		relayLooks(c.a, c.b, c.o)
		if err := c.o.ChronicleLinkRemove("g1", 0); err != nil {
			t.Fatalf("round %d remove: %v", i, err)
		}
		relayTable(t, c)
		if i == 0 {
			rb, _ := c.b.store.LinkLooks("g1")
			t.Logf("after one removed link: Alice holds %d look records, Bob %d", len(rows), len(rb))
		}
	}
	t.Skip("fixed: look records for removed links do not hold the account under its cap")
}

// L2. The owner swaps the attached picture between the preview and Apply;
// Apply takes whatever the table names then.
func TestReview19ThePictureAppliedIsNotThePicturePreviewed(t *testing.T) {
	c, _ := pictureCast(t)
	seen, err := c.a.ChronicleLinkLookPreview("g1", 0)
	if err != nil || seen.Source != "owner" {
		t.Fatalf("preview: %v %q", err, seen.Source)
	}
	img := goimage.NewRGBA(goimage.Rect(0, 0, 300, 300))
	for i := range img.Pix {
		img.Pix[i] = 255
	}
	img.Set(3, 3, color.RGBA{200, 0, 0, 255})
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	pic, err := redrawLinkPicture(buf.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	blobID, keys, err := c.o.sealImportedBlob("g1", pic)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.o.publishNextTable("g1", func(tb *linkTable, _ chronicleManifest) error {
		tb.Links[0].Picture = fmt.Sprintf("concord://attach/v1/%s/%s/jpeg/256x256", blobID, keys)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	ct, _, _ := c.o.store.GetAttachment(blobID)
	_ = c.a.store.SaveAttachment(blobID, ct)
	relayTable(t, c)
	if err := c.a.ChronicleLinkUseLook("g1", 0, "", true, seen.PictureHash); err != nil {
		t.Skipf("fixed: Apply refused a picture other than the one previewed: %v", err)
	}
	got := c.a.selfProfileFields().Avatar
	if got == seen.Picture {
		t.Skip("fixed: Apply set the picture that was previewed")
	}
	t.Logf("reproduced: Apply set a picture (%d bytes) that is not the one previewed (%d bytes)", len(got), len(seen.Picture))
}

// L3. n is a uint64 on the wire and a signed integer in the table.
func TestReview19ALookCountedPastTheSignedRange(t *testing.T) {
	c, claimID := lookCast(t)
	if !c.b.ingestLinkLook("g1", signLook(t, c.alice, claimID, true, 1<<63)) {
		t.Skip("fixed: n past the signed range is refused")
	}
	if c.b.ingestLinkLook("g1", signLook(t, c.alice, claimID, false, 1)) {
		t.Log("reproduced: after n = 2^63, a record with n = 1 replaced it")
	} else {
		t.Log("n = 2^63 was taken and n = 1 did not replace it")
	}
}
