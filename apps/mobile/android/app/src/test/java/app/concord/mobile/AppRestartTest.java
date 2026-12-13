package app.concord.mobile;

import static org.junit.Assert.assertEquals;
import static org.junit.Assert.assertFalse;
import static org.junit.Assert.assertTrue;

import java.util.ArrayList;
import java.util.List;
import org.junit.Test;

public class AppRestartTest {
    private static final class Fake implements AppRestart.Steps {
        final List<String> did = new ArrayList<>();
        boolean refuse;
        long closeWait = -1;

        @Override public void stopServices() { did.add("services"); }
        @Override public void closeCore(long ms) { closeWait = ms; did.add("core"); }
        @Override public void relaunch() throws Exception {
            did.add("relaunch");
            if (refuse) throw new SecurityException("background activity start blocked");
        }
        @Override public void exit() { did.add("exit"); }
    }

    /** Clears the process-wide flag the way the code does: a refused relaunch. */
    private static void release() {
        Fake f = new Fake();
        f.refuse = true;
        AppRestart.run(f);
    }

    @Test
    public void theRestartEndsTheProcessFromItsOwnThreadAfterTheRelaunch() {
        release();
        assertTrue(AppRestart.begin());
        Fake f = new Fake();
        // Nothing in the sequence runs on, or waits for, the main thread: a stuck one cannot hold it.
        assertTrue(AppRestart.run(f));
        assertEquals(List.of("services", "core", "relaunch", "exit"), f.did);
        assertEquals(AppRestart.CORE_CLOSE_DEADLINE_MS, f.closeWait);
        release();
    }

    @Test
    public void aRefusedRelaunchKeepsTheProcessAndAllowsAnotherTry() {
        release();
        assertTrue(AppRestart.begin());
        Fake f = new Fake();
        f.refuse = true;
        assertFalse(AppRestart.run(f));
        assertFalse("exit after a refused relaunch", f.did.contains("exit"));
        assertFalse("still marked under way", AppRestart.underway());
        assertTrue("a later restart is refused", AppRestart.begin());
        release();
    }

    @Test
    public void onlyOneRestartAtATime() {
        release();
        assertTrue(AppRestart.begin());
        assertFalse(AppRestart.begin());
        release();
    }
}
