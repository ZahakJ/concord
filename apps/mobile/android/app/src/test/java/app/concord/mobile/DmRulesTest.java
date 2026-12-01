package app.concord.mobile;

import static org.junit.Assert.assertEquals;
import static org.junit.Assert.assertFalse;
import static org.junit.Assert.assertTrue;

import java.util.Arrays;

import org.junit.Test;

public class DmRulesTest {
    // optIn, signedOut, session, lease, forced, enrolled, window

    @Test
    public void helloOffWithoutTheSwitch() {
        assertEquals(DmRules.OFF, DmRules.helloState(false, false, true, true, false, true, 300));
        assertEquals(DmRules.OFF, DmRules.helloState(false, true, false, false, true, false, 0));
    }

    @Test
    public void helloSignedOutMarkWins() {
        assertEquals(DmRules.SIGNED_OUT, DmRules.helloState(true, true, true, true, false, true, 300));
    }

    @Test
    public void helloReadyOnlyWithSessionAndLease() {
        assertEquals(DmRules.READY, DmRules.helloState(true, false, true, true, false, true, 300));
        assertEquals(DmRules.OPENING, DmRules.helloState(true, false, true, false, false, true, 300));
        // A lease without a session (cannot happen in the core) is not READY.
        assertEquals(DmRules.OPENING, DmRules.helloState(true, false, false, true, false, true, 300));
    }

    @Test
    public void helloOpeningOnlyWhenASilentGrantIsPermitted() {
        assertEquals(DmRules.OPENING, DmRules.helloState(true, false, false, false, false, true, 60));
        // A LOCK (forced flag) or "every open": the touch.
        assertEquals(DmRules.LOCKED, DmRules.helloState(true, false, false, false, true, true, 300));
        assertEquals(DmRules.LOCKED, DmRules.helloState(true, false, true, false, false, true, 0));
    }

    @Test
    public void helloWithNoEnrolmentSaysSignIn() {
        assertEquals(DmRules.SIGNED_OUT, DmRules.helloState(true, false, true, false, false, false, 0));
        assertEquals(DmRules.SIGNED_OUT, DmRules.helloState(true, false, false, false, false, false, 300));
    }

    @Test
    public void presenceRoutes() {
        assertEquals(DmRules.Route.AS_TODAY, DmRules.route(null, "c1"));
        assertEquals(DmRules.Route.SILENT, DmRules.route("", "c1"));
        assertEquals(DmRules.Route.SILENT, DmRules.route("c2", "c1"));
        assertEquals(DmRules.Route.HOLD, DmRules.route("c1", "c1"));
    }

    @Test
    public void holdIsCoveredOnlyByALaterMarkThatReachesTheMessage() {
        long heldAt = 1_000_000, msgAt = 999_000;
        assertFalse("no mark", DmRules.covered(0, 0, heldAt, msgAt));
        assertFalse("a mark from before the message arrived", DmRules.covered(heldAt - 1, msgAt, heldAt, msgAt));
        assertFalse("a mark short of the message", DmRules.covered(heldAt + 5, msgAt - 1, heldAt, msgAt));
        assertTrue(DmRules.covered(heldAt + 5, msgAt, heldAt, msgAt));
        assertTrue("unknown message time: a later mark is enough", DmRules.covered(heldAt + 5, 0, heldAt, 0));
        assertEquals(10_000, DmRules.HOLD_MS);
    }

    @Test
    public void oneClientAtATime() {
        DmRules.Clients c = new DmRules.Clients();
        Object a = new Object(), b = new Object(), a2 = new Object();
        assertTrue("hello before attach", c.mayCall(10, false));
        assertFalse("data before attach", c.mayCall(10, true));
        assertTrue(c.attach(a, 10));
        assertTrue(c.mayCall(10, true));
        assertFalse("a second process", c.attach(b, 20));
        assertEquals(1, c.refusedCount());
        assertFalse(c.mayCall(20, false));
        assertTrue("the same process binds again", c.attach(a2, 10));
        assertFalse("the old binder's death no longer clears", c.detach(a));
        assertTrue(c.detach(a2));
        assertTrue("once gone, another may attach", c.attach(b, 20));
    }

    @Test
    public void capsHoldAndNeverGoNegative() {
        DmRules.Cap cap = new DmRules.Cap(DmRules.MAX_IN_FLIGHT);
        assertTrue(cap.acquire());
        assertTrue(cap.acquire());
        assertFalse(cap.acquire());
        cap.release();
        assertTrue(cap.acquire());
        cap.release();
        cap.release();
        cap.release();
        assertEquals(0, cap.inUse());
        assertEquals(2, DmRules.MAX_PIPES);
    }

    @Test
    public void signerOfEveryPackageOfTheUid() {
        String jayb = "90".repeat(32);
        String[] clients = {jayb, CardTrust.DEBUG_CERT};
        byte[] jd = CardTrust.digest(jayb), dd = CardTrust.digest(CardTrust.DEBUG_CERT);
        CardTrust.Signed signed = (pkg, d) -> pkg.startsWith("jayb") ? Arrays.equals(d, jd) : pkg.startsWith("dbg") && Arrays.equals(d, dd);
        assertTrue(DmRules.callerAllowed(new String[] {"jayb"}, clients, false, signed));
        assertFalse("a stranger in the UID", DmRules.callerAllowed(new String[] {"jayb", "evil"}, clients, false, signed));
        assertFalse("the debug key in a release", DmRules.callerAllowed(new String[] {"dbg"}, clients, false, signed));
        assertTrue("the debug key in a debug build", DmRules.callerAllowed(new String[] {"dbg"}, clients, true, signed));
        assertFalse(DmRules.callerAllowed(null, clients, true, signed));
        assertFalse(DmRules.callerAllowed(new String[0], clients, true, signed));
    }

    @Test
    public void gatePromptsAtMostOncePerTenSeconds() {
        assertTrue(DmRules.gateMayPrompt(0, 5));
        assertFalse(DmRules.gateMayPrompt(1_000, 10_999));
        assertTrue(DmRules.gateMayPrompt(1_000, 11_000));
    }

    @Test
    public void theSwitchTakesOnlyABiometricThePromptSaw() {
        assertEquals(BioUnlock.OK, BioUnlock.strongResult(androidx.biometric.BiometricPrompt.AUTHENTICATION_RESULT_TYPE_BIOMETRIC));
        assertEquals(BioUnlock.FAILED, BioUnlock.strongResult(androidx.biometric.BiometricPrompt.AUTHENTICATION_RESULT_TYPE_DEVICE_CREDENTIAL));
        assertEquals(BioUnlock.FAILED, BioUnlock.strongResult(androidx.biometric.BiometricPrompt.AUTHENTICATION_RESULT_TYPE_UNKNOWN));
    }

    /** A fake pipe: room for `room` bytes; the reader takes `drains` bytes each time a writer waits. */
    private static final class FakePipe implements DmRules.PipeOut {
        int room, drains, written;
        long[] now;

        FakePipe(int room, int drains, long[] now) {
            this.room = room;
            this.drains = drains;
            this.now = now;
        }

        @Override
        public boolean waitWritable(long ms) {
            room += drains;
            if (room > 0) return true;
            now[0] += ms; // poll timed out
            return false;
        }

        @Override
        public int write(byte[] b, int off, int len) {
            int n = Math.min(room, len);
            room -= n;
            written += n;
            return n;
        }
    }

    @Test
    public void aPipeTheReaderDrainsIsWrittenWhole() throws Exception {
        long[] now = {0};
        FakePipe p = new FakePipe(65536, 4096, now);
        assertTrue(DmRules.drain(new byte[200_000], p, DmRules.PIPE_DEADLINE_MS, () -> now[0]));
        assertEquals(200_000, p.written);
    }

    @Test
    public void aPipeNobodyReadsIsGivenUpAtTheDeadline() throws Exception {
        long[] now = {0};
        FakePipe p = new FakePipe(65536, 0, now);
        assertFalse(DmRules.drain(new byte[200_000], p, DmRules.PIPE_DEADLINE_MS, () -> now[0]));
        assertEquals(65536, p.written);
        assertEquals(DmRules.PIPE_DEADLINE_MS, now[0]);
        assertEquals(10_000, DmRules.PIPE_DEADLINE_MS);
        assertTrue("a piece never outgrows PIPE_BUF", DmRules.PIPE_CHUNK <= 4096);
    }

    @Test
    public void presenceCountsOnlyWithTheSwitchTheLeaseAndTheScreen() {
        assertEquals("c1", DmRules.effectivePresence("c1", true, true, true));
        assertEquals(null, DmRules.effectivePresence("c1", false, true, true));
        assertEquals(null, DmRules.effectivePresence("c1", true, false, true));
        assertEquals(null, DmRules.effectivePresence("c1", true, true, false));
        assertEquals(null, DmRules.effectivePresence(null, true, true, true));
        // With presence void, a new message routes as today (audible).
        assertEquals(DmRules.Route.AS_TODAY, DmRules.route(DmRules.effectivePresence("c1", false, true, true), "c1"));
    }

    @Test
    public void aHeldLineEndsSilentOnlyIfJaybStillShowsIt() {
        assertEquals(DmRules.Held.DROP, DmRules.holdEnds(true, "c1", "c1"));
        assertEquals(DmRules.Held.SILENT, DmRules.holdEnds(false, "c1", "c1"));
        assertEquals(DmRules.Held.AUDIBLE, DmRules.holdEnds(false, "c2", "c1"));
        assertEquals(DmRules.Held.AUDIBLE, DmRules.holdEnds(false, "", "c1"));
        assertEquals(DmRules.Held.AUDIBLE, DmRules.holdEnds(false, null, "c1"));
    }

    @Test
    public void heldLinesFlushWhenPresenceLeavesTheirConversation() {
        assertFalse("still in front", DmRules.flushNow("c1", "c1"));
        assertTrue("another conversation", DmRules.flushNow("c2", "c1"));
        assertTrue("Messages but no conversation", DmRules.flushNow("", "c1"));
        assertTrue("lease, client, screen or LOCK gone", DmRules.flushNow(null, "c1"));
    }

    @Test
    public void aMarkClearsTheTrayOnlyThroughItsNewestLine() {
        assertTrue("nothing posted", DmRules.markClears(0, 5));
        assertTrue(DmRules.markClears(1_000, 1_000));
        assertTrue(DmRules.markClears(1_000, 2_000));
        assertFalse("a newer line arrived after the mark", DmRules.markClears(1_000, 999));
    }

    @Test
    public void ids() {
        assertTrue(DmRules.validId("a_b-C9"));
        assertFalse(DmRules.validId(""));
        assertFalse(DmRules.validId("a/b"));
        assertFalse(DmRules.validId("a".repeat(65)));
        assertFalse(DmRules.validId(null));
    }
}
