package app.concord.mobile;

import android.content.Context;
import android.content.SharedPreferences;

import java.io.File;
import java.io.FileOutputStream;
import java.io.IOException;

/**
 * "Direct messages in Jayb", as this phone keeps it (DM-SLICE §6, H3). The
 * switch and the signed-out mark are files in noBackupFilesDir: nothing the
 * page can write, and nothing a backup or a transfer carries. Off is the
 * default and the answer to any doubt (a file that cannot be read is off).
 * Beside them, the counts the settings row shows.
 */
final class DmOptIn {
    private static final String ON_FILE = "dm-optin";
    private static final String SIGNED_OUT_FILE = "dm-signed-out";
    private static final String PREFS = "concord_dm";

    static final String READS = "reads", SENDS = "sends", IMAGES = "images", REFUSED = "refusedClients";

    private DmOptIn() {}

    static boolean on(Context ctx) {
        return new File(ctx.getNoBackupFilesDir(), ON_FILE).exists();
    }

    /** Only DmHub.setOptIn calls this: it also tells the core and Jayb. */
    static void set(Context ctx, boolean on) {
        flag(ctx, ON_FILE, on);
    }

    /**
     * The owner signed out himself (not a panic lock's Logout): no silent grant
     * and no session opened from a bind until his own sign-in clears it (§6, M7).
     */
    static boolean signedOut(Context ctx) {
        return new File(ctx.getNoBackupFilesDir(), SIGNED_OUT_FILE).exists();
    }

    /** False when the mark could not be written. */
    static boolean setSignedOut(Context ctx, boolean on) {
        return flag(ctx, SIGNED_OUT_FILE, on);
    }

    private static synchronized boolean flag(Context ctx, String name, boolean on) {
        File f = new File(ctx.getNoBackupFilesDir(), name);
        if (!on) {
            //noinspection ResultOfMethodCallIgnored
            f.delete();
            return true;
        }
        try (FileOutputStream out = new FileOutputStream(f)) {
            out.write('1');
            out.getFD().sync();
            return true;
        } catch (IOException ignored) {
            // Not written: it stays off (or the mark absent), which for the
            // switch is the safe side. The signed-out mark failing to land
            // leaves silent grants to the forced flag and the window.
            return false;
        }
    }

    // ---- counts for the settings row ----------------------------------------

    private static SharedPreferences prefs(Context ctx) {
        return ctx.getApplicationContext().getSharedPreferences(PREFS, Context.MODE_PRIVATE);
    }

    static synchronized void count(Context ctx, String what) {
        SharedPreferences p = prefs(ctx);
        p.edit().putLong(what, p.getLong(what, 0) + 1).apply();
    }

    static long counted(Context ctx, String what) {
        return prefs(ctx).getLong(what, 0);
    }
}
