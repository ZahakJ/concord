package app.concord.mobile;

import static org.junit.Assert.assertEquals;
import static org.junit.Assert.assertFalse;
import static org.junit.Assert.assertNull;
import static org.junit.Assert.assertTrue;

import org.junit.Test;

/** Which conversation links reach the page (review D1). */
public class OpenGateTest {
    private static final String ID = "0123456789abcdef0123456789abcdef";

    @Test
    public void theOpenLinkIsStrict() {
        assertEquals(ID, OpenGate.openId("concord://open?c=" + ID));
        assertEquals("a_b-C9", OpenGate.openId("concord://open?c=a_b-C9"));
        String[] bad = {null, "", "concord://open?c=", "concord://open?c=" + ID + "&send=hi", "concord://open?c=a/b",
            "concord://open?c=a%2Fb", "concord://open?c=" + ID + "#x", "CONCORD://open?c=" + ID, "concord://open/?c=" + ID,
            "concord://open?c=" + new String(new char[65]).replace('\0', 'a'), "concord://channel?id=" + ID};
        for (String b : bad) assertNull(String.valueOf(b), OpenGate.openId(b));
    }

    @Test
    public void everyConversationShapeIsRecognised() {
        for (String u : new String[] {"concord://open?c=" + ID, "concord://channel?id=" + ID, "CONCORD://Channel?id=x",
                "concord:open?c=x", " concord://open", "concord://open/x"}) {
            assertTrue(u, OpenGate.isConversationLink(u));
        }
        assertFalse(OpenGate.isConversationLink("concord://link?c=CL1abc"));
        assertFalse(OpenGate.isConversationLink(null));
        assertFalse(OpenGate.isConversationLink("concord://settings?s=dm"));
    }

    @Test
    public void everyConversationLinkNeedsTheSecret() {
        String s = "ab".repeat(32);
        // Review D1 (0.65.0): opening marks read, so even a well-formed open link from a web page or another app is dropped.
        assertFalse(OpenGate.keeps("concord://open?c=" + ID, null, s));
        assertFalse(OpenGate.keeps("concord://open?c=" + ID, "wrong", s));
        for (String u : new String[] {"concord://open?c=" + ID, "concord://channel?id=" + ID, "CONCORD://Channel?id=x", "concord:open?c=x",
                "concord://open?c=" + ID + "&send=hi", "concord://open/x", "concord://open?c=a%2Fb"}) {
            assertFalse(u, OpenGate.keeps(u, null, s));
            assertFalse(u, OpenGate.keeps(u, "ab".repeat(31) + "ac", s));
            assertTrue(u, OpenGate.keeps(u, s, s));
        }
        assertTrue(OpenGate.keeps("concord://link?c=CL1abc", null, s));
    }

    @Test
    public void theSecretMatchesOnlyItself() {
        String s = "ab".repeat(32);
        assertTrue(OpenGate.matches(s, s));
        assertFalse(OpenGate.matches("ab".repeat(31) + "ac", s));
        assertFalse(OpenGate.matches(null, s));
        assertFalse(OpenGate.matches("", s));
        assertFalse(OpenGate.matches(s, null));
    }
}
