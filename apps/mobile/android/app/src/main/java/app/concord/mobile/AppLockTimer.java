package app.concord.mobile;

import android.content.BroadcastReceiver;
import android.content.Context;
import android.content.Intent;
import android.content.IntentFilter;
import android.os.Handler;
import android.os.Looper;

import androidx.core.content.ContextCompat;

import concord.Node;

/**
 * When the App Lock gate closes (LockWindow): at screen-off; after the window
 * in the background; on every stop with "every open"; and when Jayb asks
 * (LockReceiver). The core decides whether App Lock applies at all.
 */
final class AppLockTimer {
    private static final Handler MAIN = new Handler(Looper.getMainLooper());
    private static final Runnable ENGAGE = AppLockTimer::engage;
    private static boolean registered;

    private AppLockTimer() {}

    /** Once per process: the screen turning off closes the gate at once. */
    static synchronized void init(Context ctx) {
        if (registered) return;
        registered = true;
        BroadcastReceiver off = new BroadcastReceiver() {
            @Override
            public void onReceive(Context c, Intent i) {
                if (Intent.ACTION_SCREEN_OFF.equals(i.getAction())) {
                    MAIN.removeCallbacks(ENGAGE);
                    engage();
                }
            }
        };
        ContextCompat.registerReceiver(ctx.getApplicationContext(), off,
                new IntentFilter(Intent.ACTION_SCREEN_OFF), ContextCompat.RECEIVER_NOT_EXPORTED);
    }

    /** Concord left the screen. */
    static void stopped(Context ctx) {
        MAIN.removeCallbacks(ENGAGE);
        int w = LockWindow.get(ctx);
        if (LockWindow.engageOnStop(w)) engage();
        else MAIN.postDelayed(ENGAGE, LockWindow.backgroundDelayMs(w));
    }

    /**
     * Concord is on screen again: the timer stops, and a closed gate opens
     * with no prompt if the phone's unlock is recent enough (the Keystore
     * decides). Otherwise the page asks, as before.
     */
    static void started(Context ctx) {
        MAIN.removeCallbacks(ENGAGE);
        Node n = NodeHolder.get();
        if (n == null) return;
        Context app = ctx.getApplicationContext();
        new Thread(() -> {
            try {
                if (gated(n)) BioUnlock.openSilently(app, n);
            } catch (Exception ignored) {
                // the page's own unlock covers it
            }
        }, "concord-applock").start();
    }

    /** Closes the gate now. */
    static void engage() {
        PickerPlugin.lockNow();
        Node n = NodeHolder.get();
        if (n == null) return;
        try {
            n.engageAppLock();
        } catch (Exception ignored) {
        }
        // Again once the gate is shut: an open that passed the gate check
        // just before it closed is caught here.
        PickerPlugin.lockNow();
    }

    /**
     * Jayb's "lock everything now": the gate closes; where App Lock does not
     * apply (it is off, or there is no fingerprint enrolment), the session ends
     * instead, so the next open needs the passphrase. Never conditional.
     */
    static void panic() {
        MAIN.removeCallbacks(ENGAGE); // safe from any thread
        PickerPlugin.lockNow();
        Node n = NodeHolder.get();
        if (n == null) return;
        try {
            if (!n.engageAppLock() && unlocked(n)) {
                // A panic lock's Logout is not the owner's own sign-out: the DM
                // switch stays as it is and no signed-out mark is set (DM-SLICE
                // §6). The forced flag already blocks a silent grant.
                markPanicLogout();
                n.dispatchJSON("Logout", "[]");
            }
        } catch (Exception ignored) {
        }
        PickerPlugin.lockNow();
    }

    private static final java.util.concurrent.atomic.AtomicLong PANIC_LOGOUT_AT = new java.util.concurrent.atomic.AtomicLong();
    /** How long after panic()'s Logout its SessionEnded("logout") still counts as the panic's. */
    static final long PANIC_LOGOUT_MS = 10_000;

    static void markPanicLogout() {
        PANIC_LOGOUT_AT.set(android.os.SystemClock.elapsedRealtime());
    }

    /** SessionEnded("logout") asks once: was this panic()'s Logout? */
    static boolean takePanicLogout() {
        long at = PANIC_LOGOUT_AT.getAndSet(0);
        return at != 0 && android.os.SystemClock.elapsedRealtime() - at < PANIC_LOGOUT_MS;
    }

    private static boolean unlocked(Node n) {
        try {
            org.json.JSONObject r = new org.json.JSONObject(n.dispatchJSON("SessionState", "[]"));
            org.json.JSONObject st = r.optJSONObject("result");
            return st != null && st.optBoolean("unlocked", false);
        } catch (Exception e) {
            return false;
        }
    }

    private static boolean gated(Node n) {
        try {
            org.json.JSONObject r = new org.json.JSONObject(n.dispatchJSON("SessionState", "[]"));
            org.json.JSONObject st = r.optJSONObject("result");
            return st != null && st.optBoolean("gated", false);
        } catch (Exception e) {
            return false;
        }
    }
}
