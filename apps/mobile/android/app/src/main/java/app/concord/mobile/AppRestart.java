package app.concord.mobile;

import android.app.Activity;
import android.content.Context;
import android.content.Intent;
import android.util.Log;

/**
 * Restarts Concord in a new process: the only cure for a core or renderer that is stuck in this one. Swiping the
 * app away does not do it while "Stay connected" holds the process, and a page reload leaves the core as it was.
 *
 * The connection service and any call stop first (so nothing restarts the old process or leaves a mic
 * notification behind), the core is closed with a deadline (a wedged core must not hold the restart), then Concord
 * is opened again as a new task and this process exits. Android starts the new task in a new process.
 */
final class AppRestart {
    private static final String TAG = "ConcordRestart";
    static final long CORE_CLOSE_DEADLINE_MS = 3000;
    private static volatile boolean underway;

    private AppRestart() {}

    /** False if a restart is already under way or the launch intent cannot be found. Any thread. */
    static boolean restart(Activity a) {
        if (a == null || underway) return false;
        Context app = a.getApplicationContext();
        Intent launch = app.getPackageManager().getLaunchIntentForPackage(app.getPackageName());
        if (launch == null || launch.getComponent() == null) return false;
        underway = true;
        Intent fresh = Intent.makeRestartActivityTask(launch.getComponent());
        new Thread(() -> {
            try {
                ConcordCallService.endNow(app);
                ConcordForegroundService.stop(app);
                Thread close = new Thread(NodeHolder::stop, "concord-restart-close");
                close.setDaemon(true);
                close.start();
                close.join(CORE_CLOSE_DEADLINE_MS);
                if (close.isAlive()) Log.w(TAG, "the core did not close in time; restarting anyway");
            } catch (Throwable e) {
                Log.w(TAG, "before restart", e);
            }
            a.runOnUiThread(() -> {
                try {
                    a.startActivity(fresh);
                    a.finishAndRemoveTask();
                } catch (Throwable e) {
                    Log.w(TAG, "relaunch", e);
                }
                // The new task's start is with the system now; it gets a new process once this one is gone.
                android.os.Process.killProcess(android.os.Process.myPid());
                System.exit(0);
            });
        }, "concord-restart").start();
        return true;
    }
}
