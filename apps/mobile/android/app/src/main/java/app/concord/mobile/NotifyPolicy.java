package app.concord.mobile;

import android.content.Context;
import android.content.SharedPreferences;

import java.util.Collections;
import java.util.HashSet;
import java.util.Set;

/**
 * The page's notification decision, kept where the native side can read it
 * after the WebView is gone and across a process restart (AlertRules).
 */
final class NotifyPolicy {
    private static final String PREFS = "concord_notify";

    private NotifyPolicy() {}

    static void save(Context ctx, boolean dnd, String dmDefault, Set<String> loud, Set<String> quiet, Set<String> silent) {
        prefs(ctx).edit()
            .putBoolean("dnd", dnd)
            .putString("dmDefault", dmDefault)
            .putStringSet("loud", new HashSet<>(loud))
            .putStringSet("quiet", new HashSet<>(quiet))
            .putStringSet("silent", new HashSet<>(silent))
            .apply();
    }

    /** May a message in this DM be posted? */
    static boolean mayPost(Context ctx, String channelId) {
        SharedPreferences p = prefs(ctx);
        return AlertRules.mayPost(p.getBoolean("dnd", false), levels(p).of(channelId));
    }

    /** May a call in this DM ring? */
    static boolean mayRing(Context ctx, String channelId) {
        SharedPreferences p = prefs(ctx);
        return AlertRules.mayRing(p.getBoolean("dnd", false), levels(p).of(channelId));
    }

    private static AlertRules.Levels levels(SharedPreferences p) {
        Set<String> none = Collections.emptySet();
        return AlertRules.Levels.stored(p.getString("dmDefault", null),
            p.getStringSet("loud", none), p.getStringSet("quiet", none), p.getStringSet("silent", none));
    }

    private static SharedPreferences prefs(Context ctx) {
        return ctx.getApplicationContext().getSharedPreferences(PREFS, Context.MODE_PRIVATE);
    }
}
