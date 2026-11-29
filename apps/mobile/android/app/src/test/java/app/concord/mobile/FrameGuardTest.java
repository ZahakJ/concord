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
        String id = "5b3c1f0e-8a2d-4c6b-9e7f-0123456789ab";
        org.junit.Assert.assertFalse(FrameGuard.namesRoute("/index.html"));
        org.junit.Assert.assertFalse(FrameGuard.namesRoute("/assets/app.js"));
        org.junit.Assert.assertTrue(FrameGuard.namesRoute("/_capacitor_content_/media/external/images/media/1000000016"));
        org.junit.Assert.assertTrue(FrameGuard.namesRoute("/_CAPACITOR_FILE_/x"));
        org.junit.Assert.assertTrue(FrameGuard.namesRoute("/x/_capacitor_file_../y"));
        org.junit.Assert.assertEquals(share + "/" + id, FrameGuard.stagedFile("/_capacitor_file_" + share + "/" + id, share).getPath());
        org.junit.Assert.assertNull(FrameGuard.stagedFile("/_capacitor_file_" + share + "/5b3c-uuid", share));
        org.junit.Assert.assertNull(FrameGuard.stagedFile("/_capacitor_file_" + share, share));
        org.junit.Assert.assertNull(FrameGuard.stagedFile("/_capacitor_file_" + share + "/../../shared_prefs/concord.bio.xml", share));
        org.junit.Assert.assertNull(FrameGuard.stagedFile("/_capacitor_file_" + share + "-evil/" + id, share));
        org.junit.Assert.assertNull(FrameGuard.stagedFile("/_capacitor_file_" + share + "/sub/" + id, share));
        org.junit.Assert.assertNull(FrameGuard.stagedFile("/_capacitor_file_/data/user/0/app.concord.mobile/files/" + id, share));
        // Capacitor strips the route from the whole path, so these became ../ there (review, 0.66.1).
        org.junit.Assert.assertNull(FrameGuard.stagedFile("/_capacitor_file_" + share + "//_capacitor_file_..//_capacitor_file_../shared_prefs/concord_notify.xml", share));
        org.junit.Assert.assertNull(FrameGuard.stagedFile("/_capacitor_file_" + share + "/./_capacitor_file_./" + id, share));
        org.junit.Assert.assertNull(FrameGuard.stagedFile("/_capacitor_content_" + share + "/" + id, share));
        org.junit.Assert.assertNull(FrameGuard.stagedFile("/_capacitor_file_/sdcard/" + id, null));
    }
}
