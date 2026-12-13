package app.concord.mobile;

import android.app.Activity;
import android.content.Context;
import android.content.Intent;
import android.util.Log;

/**
 * Restarts Concord in a new process: the only cure for a core or renderer that is stuck in this one. Swiping the
 * app away does not do it while "Stay connected" holds the process, and a page reload leaves the core as it was.
 *
 * Only while Concord is on screen: Android does not let a background app start an activity, so a restart from the
 * background would end this process and start nothing (FrameGuard defers instead).
 *
 * The call and the connection service stop first (so nothing restarts the old process or leaves a mic notification
 * behind), the core is closed with a deadline (a wedged core must not hold the restart), Concord is opened again as
 * a new task, and the restart's own thread ends the process at once, so the system starts that task in a new
 * process rather than this one (it has not yet scheduled the start when this process goes). Nothing waits on the
 * main thread, which may be the thing that is stuck. If the relaunch is refused, the process is left running and a later
 * restart may try again.
 */
final class AppRestart {
    private static final String TAG = "ConcordRestart";
    static final long CORE_CLOSE_DEADLINE_MS = 3000;

    /** The restart's steps, apart so a test can run the sequence without Android. */
    interface Steps {
        void stopServices();

        /** Closes the core, waiting at most {@code ms}. */
        void closeCore(long ms) throws InterruptedException;

        /** Starts Concord as a new task. Throws if the system refuses. */
        void relaunch() throws Exception;

        void exit();
    }

    private static volatile boolean underway;

    private AppRestart() {}

    static boolean underway() {
        return underway;
    }

    /** False if a restart is already under way or the launch intent cannot be found. Any thread. */
    static boolean restart(Activity a) {
        if (a == null) return false;
        Context app = a.getApplicationContext();
        Intent launch = app.getPackageManager().getLaunchIntentForPackage(app.getPackageName());
        if (launch == null || launch.getComponent() == null) return false;
        Intent fresh = Intent.makeRestartActivityTask(launch.getComponent()); // NEW_TASK | CLEAR_TASK
        Steps steps = new Steps() {
            @Override public void stopServices() {
                ConcordCallService.endNow(app);
                ConcordForegroundService.stop(app);
            }

            @Override public void closeCore(long ms) throws InterruptedException {
                Thread close = new Thread(NodeHolder::stop, "concord-restart-close");
                close.setDaemon(true);
                close.start();
                close.join(ms);
                if (close.isAlive()) Log.w(TAG, "the core did not close in time; restarting anyway");
            }

            @Override public void relaunch() {
                // The application context and NEW_TASK: no main thread needed.
                app.startActivity(fresh);
            }

            @Override public void exit() {
                android.os.Process.killProcess(android.os.Process.myPid());
                System.exit(0);
            }
        };
        if (!begin()) return false;
        new Thread(() -> run(steps), "concord-restart").start();
        return true;
    }

    // Android's Log is a stub in a JVM test; the sequence must not depend on it.
    private static void warn(String what, Throwable e) {
        try {
            Log.w(TAG, what, e);
        } catch (RuntimeException ignored) {
        }
    }

    /** Claims the restart; false if one is under way. */
    static synchronized boolean begin() {
        if (underway) return false;
        underway = true;
        return true;
    }

    /** The sequence, on the restart's own thread. Returns true if it ended the process. */
    static boolean run(Steps s) {
        try {
            s.stopServices();
        } catch (Throwable e) {
            warn("stopping services", e);
        }
        try {
            s.closeCore(CORE_CLOSE_DEADLINE_MS);
        } catch (Throwable e) {
            warn("closing the core", e);
        }
        try {
            s.relaunch();
        } catch (Throwable e) {
            // Refused: ending the process now would leave Concord closed with nothing to bring it back.
            warn("relaunch refused", e);
            underway = false;
            return false;
        }
        // CLEAR_TASK replaces the old task's activities; nothing here waits on the main thread.
        s.exit();
        return true;
    }
}
