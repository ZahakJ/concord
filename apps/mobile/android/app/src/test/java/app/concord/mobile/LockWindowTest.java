package app.concord.mobile;

import static org.junit.Assert.assertArrayEquals;
import static org.junit.Assert.assertEquals;
import static org.junit.Assert.assertFalse;
import static org.junit.Assert.assertNotEquals;
import static org.junit.Assert.assertNotNull;
import static org.junit.Assert.assertNull;
import static org.junit.Assert.assertTrue;

import org.junit.Test;

/**
 * Concord's lock as an auth window tied to the phone's unlock (0.66): one
 * phone unlock opens Concord with no prompt for the window; past it, or with
 * "every open", the prompt comes back.
 */
public class LockWindowTest {
    private static byte[] seq(int n, int start) {
        byte[] b = new byte[n];
        for (int i = 0; i < n; i++) b[i] = (byte) (start + i);
        return b;
    }

    @Test
    public void theChoicesAndTheDefault() {
        assertEquals(300, LockWindow.DEFAULT);
        assertArrayEquals(new int[] {0, 60, 300, 900}, LockWindow.CHOICES);
        for (int w : LockWindow.CHOICES) assertTrue(LockWindow.valid(w));
        assertFalse(LockWindow.valid(-1));
        assertFalse(LockWindow.valid(301));
        assertFalse(LockWindow.valid(86400));
        assertEquals("an unknown stored value is the default", 300, LockWindow.orDefault(42));
        assertEquals(0, LockWindow.orDefault(0));
    }

    @Test
    public void insideTheWindowThereIsNoPrompt() {
        assertFalse(LockWindow.promptFirst(300, false));
        assertFalse(LockWindow.promptFirst(60, false));
        assertFalse(LockWindow.promptFirst(900, false));
    }

    @Test
    public void everyOpenAlwaysPrompts() {
        assertTrue(LockWindow.promptFirst(0, false));
        assertTrue(LockWindow.engageOnStop(0));
        assertEquals(0L, LockWindow.backgroundDelayMs(0));
    }

    @Test
    public void aPanicLockPromptsEvenInsideTheWindow() {
        assertTrue(LockWindow.promptFirst(300, true));
        assertTrue(LockWindow.promptFirst(900, true));
    }

    @Test
    public void theBackgroundTimerIsTheWindow() {
        assertFalse(LockWindow.engageOnStop(300));
        assertEquals(300_000L, LockWindow.backgroundDelayMs(300));
        assertEquals(60_000L, LockWindow.backgroundDelayMs(60));
        assertEquals("an unknown value locks at the default", 300_000L, LockWindow.backgroundDelayMs(7));
    }

    @Test
    public void theWrapperCarriesItsWindow() {
        BioUnlock.Wrapper w = new BioUnlock.Wrapper(seq(16, 1), 300, seq(12, 40), seq(48, 90));
        byte[] f = BioUnlock.format(w);
        assertEquals("a windowed wrapper is version 2", 2, f[0]);
        BioUnlock.Wrapper back = BioUnlock.parse(f);
        assertNotNull(back);
        assertEquals(300, back.window);
        assertArrayEquals(w.id, back.id);
        assertArrayEquals(w.iv, back.iv);
        assertArrayEquals(w.ct, back.ct);

        BioUnlock.Wrapper old = BioUnlock.parse(BioUnlock.format(new BioUnlock.Wrapper(seq(16, 1), seq(12, 40), seq(48, 90))));
        assertNotNull(old);
        assertEquals("a 0.64 wrapper is every-open", 0, old.window);
        assertEquals("every-open keeps the 0.64 format", 1, BioUnlock.format(old)[0]);

        byte[] bad = f.clone();
        bad[17] = 7; // not a window this build writes
        assertNull(BioUnlock.parse(bad));
    }

    @Test
    public void eachWindowHasItsOwnKeyAndAad() {
        byte[] id = seq(16, 0);
        assertEquals("every-open keeps the 0.64 alias", BioUnlock.alias(id), BioUnlock.alias(id, 0));
        assertNotEquals(BioUnlock.alias(id, 0), BioUnlock.alias(id, 300));
        assertNotEquals(BioUnlock.alias(id, 60), BioUnlock.alias(id, 300));
        assertTrue(BioUnlock.alias(id, 300).startsWith(BioUnlock.ALIAS_PREFIX));
        assertArrayEquals("every-open keeps the 0.64 AAD", BioUnlock.aad(id), BioUnlock.aad(id, 0));
        assertFalse(java.util.Arrays.equals(BioUnlock.aad(id, 60), BioUnlock.aad(id, 300)));
    }

    @Test
    public void theSweepSparesARewrapInProgress() {
        byte[] id = seq(16, 1);
        String keep = BioUnlock.alias(id, 0);
        String fresh = BioUnlock.alias(id, 300);
        assertFalse(BioUnlock.sweeps(fresh, keep, fresh));
        assertTrue(BioUnlock.sweeps(fresh, keep, null));
    }
}
