package app.concord.mobile;

import static org.junit.Assert.assertEquals;
import static org.junit.Assert.assertNull;

import org.junit.Test;

/** A name a document provider hands over is a file name, never a path. */
public class ImportPickTest {
    @Test
    public void providerNamesCannotClimbOutOfTheCopy() {
        assertEquals("_.._etc_passwd", ImportPick.safeName("/../etc/passwd", "x"));
        assertEquals("a_b", ImportPick.safeName("a\\b", "x"));
        assertEquals("a_b", ImportPick.safeName("a\0b", "x"));
        assertEquals("x", ImportPick.safeName("..", "x"));
        assertEquals("x", ImportPick.safeName(".", "x"));
        assertEquals("x", ImportPick.safeName("   ", "x"));
        assertNull(ImportPick.safeName(null, null));
        assertEquals("Guild - general [1].json", ImportPick.safeName("Guild - general [1].json", "x"));
        assertEquals(200, ImportPick.safeName(new String(new char[300]).replace('\0', 'a'), "x").length());
    }
}
