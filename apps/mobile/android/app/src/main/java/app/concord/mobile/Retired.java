package app.concord.mobile;

import android.app.NotificationManager;
import android.content.Context;
import android.os.Build;

import java.io.File;

/**
 * What 0.68.0's phone-launcher bridge left on a phone, removed at the first
 * start of a later version: the unread-count prefs, the bridge's switch and
 * signed-out mark (files in noBackupFilesDir), its counts, and its quiet
 * notification channel. Each step is idempotent and cheap, so it runs at every
 * core start rather than keeping a "done" mark of its own.
 */
final class Retired {
    /** SharedPreferences files 0.68.0 wrote and nothing reads any more. */
    static final String[] PREFS = {"concord_cards", "concord_dm"};
    /** Files 0.68.0 wrote in noBackupFilesDir. */
    static final String[] NO_BACKUP_FILES = {"dm-optin", "dm-signed-out"};
    /** The notification channel 0.68.0 created for quieted messages. */
    static final String CHANNEL = "concord_messages_quiet";

    private Retired() {}

    /** Never throws: a failure here must not keep the core from starting. */
    static void sweep(Context ctx) {
        try {
            Context app = ctx.getApplicationContext();
            for (String p : PREFS) app.deleteSharedPreferences(p);
            deleteFiles(app.getNoBackupFilesDir());
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
                NotificationManager nm = (NotificationManager) app.getSystemService(Context.NOTIFICATION_SERVICE);
                if (nm != null && nm.getNotificationChannel(CHANNEL) != null) nm.deleteNotificationChannel(CHANNEL);
            }
        } catch (RuntimeException ignored) {
            // Left for the next start; nothing reads any of it.
        }
    }

    /** Deletes NO_BACKUP_FILES in [dir]; returns how many were there and went. */
    static int deleteFiles(File dir) {
        if (dir == null) return 0;
        int n = 0;
        for (String name : NO_BACKUP_FILES) {
            File f = new File(dir, name);
            if (f.isFile() && f.delete()) n++;
        }
        return n;
    }
}
