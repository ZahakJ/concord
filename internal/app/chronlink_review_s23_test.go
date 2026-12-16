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
		// An older build of Alice's signs its look record.
		if !c.a.ingestLinkLook("g1", signLook(t, c.alice, r.ClaimID, true, uint64(i+1))) {
			rows, _ := c.a.store.LinkLooks("g1")
			t.Fatalf("round %d: after %d links the owner removed, Alice holds %d look records and cannot keep another", i, i, len(rows))
		}
		relayLooks(c.a, c.b, c.o)
		if err := c.o.ChronicleLinkRemove("g1", 0); err != nil {
			t.Fatalf("round %d remove: %v", i, err)
		}
		relayTable(t, c)
		for name, s := range map[string]*Service{"Alice": c.a, "Bob": c.b} {
			if rows, _ := s.store.LinkLooks("g1"); len(rows) != 0 {
				t.Fatalf("round %d: %s still holds %d look records for a removed link", i, name, len(rows))
			}
		}
	}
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
	before := c.a.selfProfileFields().Avatar
	if err := c.a.ChronicleLinkUseLook("g1", 0, "", true, seen.PictureHash); err == nil {
		t.Fatal("Apply took a picture other than the one previewed")
	}
	if got := c.a.selfProfileFields().Avatar; got != before {
		t.Fatalf("a refused Apply changed the picture (%d bytes, was %d)", len(got), len(before))
	}
}

// L3. n is a uint64 on the wire and a signed integer in the table.
func TestReview19ALookCountedPastTheSignedRange(t *testing.T) {
	c, claimID := lookCast(t)
	if c.b.ingestLinkLook("g1", signLook(t, c.alice, claimID, true, 1<<63)) {
		t.Fatal("a look record with n = 2^63 was stored")
	}
	if !c.b.ingestLinkLook("g1", signLook(t, c.alice, claimID, true, 1<<63-1)) {
		t.Fatal("a look record with n = 2^63-1 was refused")
	}
	if c.b.ingestLinkLook("g1", signLook(t, c.alice, claimID, false, 1)) {
		t.Fatal("after n = 2^63-1, a record with n = 1 replaced it")
	}
}
