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

    @Test
    public void aCopyStopsNearTheSizeTheProviderReported() {
        long gb = 1L << 30, mb = 1L << 20;
        assertEquals(100 + mb, ImportPick.copyCap(100, 10 * gb));
        assertEquals(gb + gb / 64, ImportPick.copyCap(gb, 10 * gb));
        assertEquals(10 * gb - ImportPick.RESERVE, ImportPick.copyCap(-1, 10 * gb));
        assertEquals(gb - ImportPick.RESERVE, ImportPick.copyCap(4 * gb, gb));
        assertEquals(0, ImportPick.copyCap(5, 1));
    }

    @Test
    public void onlyTheFirstLoadOfAProcessClearsTheCopy() {
        // The first call in this JVM claims the start-up clear; a rebuilt
        // bridge (a second load) does not get it.
        boolean first = ImportPick.firstStart();
        assertEquals(false, ImportPick.firstStart());
        assertEquals(false, ImportPick.firstStart());
        assertEquals(true, first);
    }
}
