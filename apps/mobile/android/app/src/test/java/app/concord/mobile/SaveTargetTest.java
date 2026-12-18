package app.concord.mobile;

import static org.junit.Assert.assertEquals;
import static org.junit.Assert.assertFalse;
import static org.junit.Assert.assertNull;
import static org.junit.Assert.assertTrue;

import org.junit.Test;

// RC review L3: saveStream reads only the core's own read endpoint, on the
// core's own port, and files into a media collection only the exact types
// the core renders inline (internal/app/largefile.go inlineTypes).
public class SaveTargetTest {
    @Test public void onlyTheCoresReadEndpointOnItsPort() {
        assertTrue(SaveTarget.isCoreRead("http://127.0.0.1:41234/files/read?t=abc", 41234));
        assertFalse("another port", SaveTarget.isCoreRead("http://127.0.0.1:8080/files/read?t=abc", 41234));
        assertFalse("no port", SaveTarget.isCoreRead("http://127.0.0.1/files/read?t=abc", 41234));
        assertFalse("core not running", SaveTarget.isCoreRead("http://127.0.0.1:41234/files/read?t=abc", 0));
        assertFalse("https", SaveTarget.isCoreRead("https://127.0.0.1:41234/files/read?t=abc", 41234));
        assertFalse("another host", SaveTarget.isCoreRead("http://localhost:41234/files/read?t=abc", 41234));
        assertFalse("user info", SaveTarget.isCoreRead("http://x@127.0.0.1:41234/files/read?t=abc", 41234));
        assertFalse("another path", SaveTarget.isCoreRead("http://127.0.0.1:41234/files/readx", 41234));
        assertFalse("traversal", SaveTarget.isCoreRead("http://127.0.0.1:41234/files/../api/x", 41234));
        assertFalse("garbage", SaveTarget.isCoreRead("http://[::1", 41234));
        assertFalse(SaveTarget.isCoreRead(null, 41234));
    }

    @Test public void collectionsByExactType() {
        assertEquals("video", SaveTarget.collection("video/mp4"));
        assertEquals("video", SaveTarget.collection("VIDEO/WEBM"));
        assertEquals("audio", SaveTarget.collection("audio/flac"));
        assertEquals("image", SaveTarget.collection("image/avif"));
        assertNull("playlist", SaveTarget.collection("audio/mpegurl"));
        assertNull("svg", SaveTarget.collection("image/svg+xml"));
        assertNull("prefix only", SaveTarget.collection("video/"));
        assertNull(SaveTarget.collection("application/octet-stream"));
        assertNull(SaveTarget.collection(null));
    }
}
