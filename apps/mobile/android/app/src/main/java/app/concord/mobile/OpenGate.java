package app.concord.mobile;

import android.content.Context;
import android.content.Intent;
import android.content.SharedPreferences;
import android.net.Uri;

import java.security.MessageDigest;
import java.security.SecureRandom;
import java.util.regex.Pattern;

/**
 * Which conversation links reach the page (review D1). Opening a conversation
 * marks it read once it is shown, so a link arriving at MainActivity's
 * BROWSABLE filter is checked before Capacitor sees it:
 *
 *   concord://channel?id=<id>  only with this install's gate secret: random,
 *       kept in private prefs, and put there by Concord's own notification
 *       taps. Without it the link loses its data.
 *   concord://open?c=<id>      a plain deep link anyone may use (a launcher, a
 *       shortcut). Only the exact shape is kept; the id is untrusted, and the
 *       page opens it only behind App Lock and only if it names one of the
 *       owner's own conversations.
 *
 * Any other conversation-shaped link loses its data.
 */
final class OpenGate {
    static final String EXTRA = "app.concord.mobile.extra.OPEN_GATE";
    private static final String PREFS = "concord_open_gate";
    private static final Pattern ID = Pattern.compile("[A-Za-z0-9_-]{1,64}");

    private OpenGate() {}

    /** The id of a well-formed concord://open?c=<id>, or null. The same rule as the page's lib/openlink.js. */
    static String openId(String url) {
        if (url == null || url.length() > 200 || !url.startsWith("concord://open?c=")) return null;
        String id = url.substring("concord://open?c=".length());
        return ID.matcher(id).matches() ? id : null;
    }

    /** concord://open or concord://channel in any case or shape. */
    static boolean isConversationLink(String url) {
        if (url == null) return false;
        String u = url.trim().toLowerCase(java.util.Locale.ROOT);
        return u.startsWith("concord://open") || u.startsWith("concord://channel") || u.startsWith("concord:open") || u.startsWith("concord:channel");
    }

    /** Whether MainActivity keeps [url], given the intent's gate extra and this install's secret. */
    static boolean keeps(String url, String given, String secret) {
        if (!isConversationLink(url)) return true;
        if (openId(url) != null) return true;
        return matches(given, secret);
    }

    static synchronized String secret(Context ctx) {
        SharedPreferences p = ctx.getApplicationContext().getSharedPreferences(PREFS, Context.MODE_PRIVATE);
        String s = p.getString("s", null);
        if (s == null || s.length() != 64) {
            byte[] b = new byte[32];
            new SecureRandom().nextBytes(b);
            StringBuilder h = new StringBuilder();
            for (byte x : b) h.append(String.format("%02x", x));
            s = h.toString();
            p.edit().putString("s", s).commit();
        }
        return s;
    }

    static Intent stamp(Context ctx, Intent i) {
        return i.putExtra(EXTRA, secret(ctx));
    }

    /** Constant-time: [given] is this install's secret. */
    static boolean matches(String given, String secret) {
        if (given == null || secret == null) return false;
        return MessageDigest.isEqual(given.getBytes(java.nio.charset.StandardCharsets.UTF_8), secret.getBytes(java.nio.charset.StandardCharsets.UTF_8));
    }

    /** Strips a conversation link MainActivity must not keep (keeps). Returns true when it stripped one. */
    static boolean sanitize(Context ctx, Intent i) {
        if (i == null) return false;
        Uri d = i.getData();
        if (d == null) return false;
        String url = d.toString();
        if (!isConversationLink(url)) return false;
        String given = null;
        try {
            given = i.getStringExtra(EXTRA);
        } catch (RuntimeException ignored) {
            // A malformed extras bundle from a stranger: not ours.
        }
        if (keeps(url, given, secret(ctx))) return false;
        i.setData(null);
        return true;
    }
}
