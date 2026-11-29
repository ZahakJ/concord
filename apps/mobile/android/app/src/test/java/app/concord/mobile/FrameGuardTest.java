package app.concord.mobile;

import static org.junit.Assert.assertFalse;
import static org.junit.Assert.assertTrue;

import org.junit.Test;

public class FrameGuardTest {
    @Test public void aFrameCantFireAnIntent() {
        for (String s : new String[] {"tel", "market", "intent", "sms", "mailto", "geo", "concord", "file", "content", "javascript", "data", "blob", "about", ""}) {
            assertTrue(s, FrameGuard.refuse(false, s));
        }
        assertTrue(FrameGuard.refuse(false, null));
    }

    @Test public void aFrameMayNavigateOverTheWeb() {
        assertFalse(FrameGuard.refuse(false, "https"));
        assertFalse(FrameGuard.refuse(false, "http"));
        assertFalse(FrameGuard.refuse(false, "HTTPS"));
    }

    @Test public void theMainFrameIsLeftToCapacitor() {
        assertFalse(FrameGuard.refuse(true, "tel"));
        assertFalse(FrameGuard.refuse(true, "https"));
    }

    @org.junit.Test
    public void localRoutes() {
        String share = "/data/user/0/app.concord.mobile/cache/share-in";
        org.junit.Assert.assertTrue(FrameGuard.allowLocal("/index.html", share));
        org.junit.Assert.assertTrue(FrameGuard.allowLocal("/assets/app.js", share));
        org.junit.Assert.assertFalse(FrameGuard.allowLocal("/_capacitor_content_/media/external/images/media/1000000016", share));
        org.junit.Assert.assertFalse(FrameGuard.allowLocal("/_capacitor_content_", share));
        org.junit.Assert.assertTrue(FrameGuard.allowLocal("/_capacitor_file_" + share + "/5b3c-uuid", share));
        org.junit.Assert.assertFalse(FrameGuard.allowLocal("/_capacitor_file_" + share, share));
        org.junit.Assert.assertFalse(FrameGuard.allowLocal("/_capacitor_file_" + share + "/../../shared_prefs/concord.bio.xml", share));
        org.junit.Assert.assertFalse(FrameGuard.allowLocal("/_capacitor_file_" + share + "-evil/x", share));
        org.junit.Assert.assertFalse(FrameGuard.allowLocal("/_capacitor_file_/data/user/0/app.concord.mobile/files/x", share));
        org.junit.Assert.assertFalse(FrameGuard.allowLocal("/_capacitor_file_/sdcard/x", null));
    }
}
