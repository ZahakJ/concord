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
 * in the background; and on every stop with "every open". The core decides
 * whether App Lock applies at all.
 */
final class AppLockTimer {
    private static final Handler MAIN = new Handler(Looper.getMainLooper());
    private static final Runnable ENGAGE = AppLockTimer::engage;
    private static boolean registered;
    private static volatile Context appCtx;

    private AppLockTimer() {}

    /** Once per process: the screen turning off closes the gate at once. */
    static synchronized void init(Context ctx) {
        appCtx = ctx.getApplicationContext();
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
        // On the core-call thread, behind any engage still queued there, so a
        // gate closed at screen-off is closed before this opens it.
        CoreCalls.run("applock-open", () -> {
            try {
                if (gated(n)) BioUnlock.openSilently(app, n);
            } catch (Exception ignored) {
                // the page's own unlock covers it
            }
        });
    }

    /**
     * Closes the gate now. Called on the main thread (the screen-off receiver,
     * the background timer, onStop), so the core is asked on the core-call
     * thread: EngageAppLock takes the bridge's lock, and a main thread waiting
     * on a busy core is an ANR (CoreCalls).
     */
    static void engage() {
        PickerPlugin.lockNow();
        // With App Lock on (the stored copy: no core call), the page is shut
        // now, not when the queued engage gets the bridge's lock: the core
        // stops answering it (HoldGate, lock-free) and the page covers what it
        // shows. A core wedged under its lock still gates. EngageAppLock below
        // decides, and releases the hold if App Lock does not apply after all.
        Context c = appCtx;
        if (c != null && ConcordCorePlugin.appLockStored(c)) {
            Node held = NodeHolder.get();
            if (held != null) {
                try {
                    held.holdGate();
                } catch (Exception ignored) {
                }
            }
            ConcordCorePlugin.emitGateCover();
        }
        CoreCalls.run("applock-engage", () -> {
            Node n = NodeHolder.get();
            if (n == null) return;
            try {
                n.engageAppLock();
            } catch (Exception ignored) {
            }
            // Again once the gate is shut: an open that passed the gate check
            // just before it closed is caught here.
            PickerPlugin.lockNow();
        });
    }

    /**
     * A panic lock (one that landed while an unlock was opening the gate,
     * BioUnlock.open): the gate closes; where App Lock does not
     * apply (it is off, or there is no fingerprint enrolment), the session ends
     * instead, so the next open needs the passphrase. Never conditional.
     */
    static void panic() {
        MAIN.removeCallbacks(ENGAGE); // safe from any thread
        PickerPlugin.lockNow();
        Node n = NodeHolder.get();
        if (n == null) return;
        try {
            n.holdGate();
            if (!n.engageAppLock() && unlocked(n)) n.dispatchJSON("Logout", "[]");
        } catch (Exception ignored) {
        }
        PickerPlugin.lockNow();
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
