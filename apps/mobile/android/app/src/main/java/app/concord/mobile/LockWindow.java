package app.concord.mobile;

import android.content.Context;
import android.content.SharedPreferences;

/**
 * Concord's lock as an auth window tied to the phone's unlock (0.66).
 *
 * The owner's rule: the phone's unlock is the gate. Inside the window after
 * the phone was unlocked (or after Concord's own prompt), Concord opens with
 * no prompt; a fingerprint is for things with consequences. The window is the
 * Keystore's, not ours: the key that wraps the device secret is made with
 * setUserAuthenticationParameters(window, BIOMETRIC_STRONG | DEVICE_CREDENTIAL)
 * and setUnlockedDeviceRequired, so secure hardware refuses to use it outside
 * the window or while the phone is locked, whatever this process believes.
 *
 * "Every open" (0) keeps the 0.64 behaviour: a key that a strong biometric
 * must release for each use.
 *
 * Re-lock: the App Lock gate closes at screen-off, after the window in the
 * background, on every stop with "every open", and when the owner's Jayb asks
 * (LockReceiver). Opening the gate again goes through the same key, so it is
 * silent only while the Keystore's window is open.
 */
final class LockWindow {
    /** Seconds. 0 is "every open". */
    static final int[] CHOICES = {0, 60, 300, 900};
    static final int DEFAULT = 300;

    private static final String PREFS = "concord.bio";
    private static final String KEY_WINDOW = "lockWindow";
    private static final String KEY_FORCED = "lockForced";

    private LockWindow() {}

    static boolean valid(int w) {
        for (int c : CHOICES) if (c == w) return true;
        return false;
    }

    static int orDefault(int w) {
        return valid(w) ? w : DEFAULT;
    }

    /**
     * Whether an unlock shows the prompt before it touches the key: always for
     * "every open" (the key needs it), and after a panic lock, which must not
     * be undone by a phone that is still inside its window.
     */
    static boolean promptFirst(int window, boolean forced) {
        return window == 0 || forced;
    }

    /** Whether the gate closes as soon as Concord leaves the screen. */
    static boolean engageOnStop(int window) {
        return window == 0;
    }

    /** How long Concord may sit in the background before the gate closes. */
    static long backgroundDelayMs(int window) {
        return orDefault(window) * 1000L;
    }

    // ---- stored on this phone ---------------------------------------------

    private static SharedPreferences prefs(Context ctx) {
        return ctx.getApplicationContext().getSharedPreferences(PREFS, Context.MODE_PRIVATE);
    }

    /** The setting, "Lock after the phone has been unlocked for". */
    /** Whether the owner (or the one-time 0.64 move) has stored a choice. */
    static boolean isSet(Context ctx) {
        return prefs(ctx).contains(KEY_WINDOW);
    }

    /**
     * Counts panic locks in this process. An open reads it before its Keystore
     * operation and gives up if it moved meanwhile, so a lock that lands during
     * an open is not undone by it.
     */
    private static final java.util.concurrent.atomic.AtomicLong PANICS = new java.util.concurrent.atomic.AtomicLong();

    static long panics() {
        return PANICS.get();
    }

    static void panic(Context ctx) {
        PANICS.incrementAndGet();
        force(ctx, true);
    }

    static int get(Context ctx) {
        return orDefault(prefs(ctx).getInt(KEY_WINDOW, DEFAULT));
    }

    static void set(Context ctx, int window) {
        prefs(ctx).edit().putInt(KEY_WINDOW, orDefault(window)).commit();
    }

    /** A panic lock is pending: the next unlock prompts, inside the window or not. */
    static boolean forced(Context ctx) {
        return prefs(ctx).getBoolean(KEY_FORCED, false);
    }

    static void force(Context ctx, boolean on) {
        prefs(ctx).edit().putBoolean(KEY_FORCED, on).commit();
    }
}
