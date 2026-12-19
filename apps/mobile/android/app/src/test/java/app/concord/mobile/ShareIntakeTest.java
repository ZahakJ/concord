package app.concord.mobile;

import static org.junit.Assert.assertEquals;
import static org.junit.Assert.assertFalse;
import static org.junit.Assert.assertTrue;

import org.junit.Test;

/**
 * The photo picker and the share sheet stage through ShareIntake: pictures
 * and videos only, ten at a time (the owner's limit for both).
 */
public class ShareIntakeTest {
    @Test
    public void takesPicturesAndVideosOnly() {
        assertTrue(ShareIntake.isMedia("image/jpeg"));
        assertTrue(ShareIntake.isMedia("image/heic"));
        assertTrue(ShareIntake.isMedia("video/mp4"));
        assertFalse(ShareIntake.isMedia("application/pdf"));
        assertFalse(ShareIntake.isMedia("text/plain"));
        assertFalse(ShareIntake.isMedia(""));
        assertFalse(ShareIntake.isMedia(null));
    }

    @Test
    public void tenItemsAtMost() {
        assertEquals(10, ShareIntake.MAX_ITEMS);
    }

    @Test
    public void gridCopiesGetNeutralNames() {
        assertEquals("photo-1.jpg", ShareIntake.neutralName("image/jpeg", 1, "jpg"));
        assertEquals("video-3.mp4", ShareIntake.neutralName("video/mp4", 3, "mp4"));
        assertEquals("photo-2", ShareIntake.neutralName("image/x-odd", 2, null));
        assertEquals("photo-2", ShareIntake.neutralName("image/x-odd", 2, "../../x"));
    }

    /** A phone video is commonly hundreds of MB: copies stop at 25 MB, files at 8 GiB. */
    @Test
    public void largeFilesGoUpToTheCoresLimit() {
        assertEquals(25L * 1024 * 1024, ShareIntake.MAX_BYTES);
        assertEquals(8L * 1024 * 1024 * 1024, ShareIntake.LARGE_MAX);
    }

    @Test
    public void theNameSealedWithAFileIsNeverAPath() {
        assertEquals("passwd", ShareIntake.coreName("../../etc/passwd"));
        assertEquals("evil.exe", ShareIntake.coreName("C:\\x\\evil.exe"));
        assertEquals("txt.exe", ShareIntake.coreName("\u202etxt.exe"));
        assertEquals("hidden", ShareIntake.coreName("...hidden"));
        assertEquals("shared", ShareIntake.coreName(".."));
        assertEquals("shared", ShareIntake.coreName(null));
        assertEquals("a\u00e9.mp4", ShareIntake.coreName("a\u00e9.mp4"));
        StringBuilder long_ = new StringBuilder();
        for (int i = 0; i < 150; i++) long_.append('\u00e9');
        String cut = ShareIntake.coreName(long_.toString());
        assertTrue(cut.getBytes(java.nio.charset.StandardCharsets.UTF_8).length <= 200);
    }

    @Test
    public void typesTheCoreWouldRefuseBecomeGeneric() {
        assertEquals("video/mp4", ShareIntake.coreMime("video/mp4"));
        assertEquals("application/octet-stream", ShareIntake.coreMime("video/mp4; codecs=x"));
        assertEquals("application/octet-stream", ShareIntake.coreMime(null));
    }

    @Test
    public void noRoomIsSaidAsSuch() {
        assertEquals("room", ShareIntake.refusal("app: not enough room for this file: 2.1 GB free"));
        assertEquals("unreadable", ShareIntake.refusal("app: locked"));
        // Past what another app may stage with no tap: held for the tap.
        assertEquals("tap", ShareIntake.refusal("app: this shared file needs a tap to be added"));
    }
}
