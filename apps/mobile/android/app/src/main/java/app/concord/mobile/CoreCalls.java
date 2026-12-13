package app.concord.mobile;

import android.util.Log;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;

/**
 * One background thread for the lifecycle's calls into the Go core (visibility, the App Lock gate).
 *
 * They used to run on the main thread, from onStart/onStop and the screen-off receiver, and each takes the
 * bridge's lock. A core busy under that lock, or one the OS had just thawed, held the main thread with it: past
 * five seconds that is an ANR, and Samsung's Freecess answers a ServiceANR by freezing the whole process, core
 * included. The main thread must never wait on the core. One thread, so the calls still land in the order the
 * lifecycle made them (a gate closed at screen-off is closed before the next start opens it).
 */
final class CoreCalls {
    private static final ExecutorService EXEC = Executors.newSingleThreadExecutor(r -> {
        Thread t = new Thread(r, "concord-core-calls");
        t.setDaemon(true);
        return t;
    });

    private CoreCalls() {}

    static void run(String what, Runnable r) {
        EXEC.execute(() -> {
            try {
                r.run();
            } catch (Throwable e) {
                Log.w("ConcordCore", what + " failed", e);
            }
        });
    }
}
