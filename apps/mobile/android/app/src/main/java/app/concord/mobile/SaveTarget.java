package app.concord.mobile;

import java.net.URI;
import java.util.Arrays;
import java.util.HashSet;
import java.util.Locale;
import java.util.Set;

/**
 * Where saveStream may read from, and which media collection a type goes to.
 * The page names both, so neither is taken on trust: the URL must be the
 * core's read endpoint on the core's own port, and only the exact types the
 * core lets a page render (internal/app/largefile.go inlineTypes) go to
 * Movies, Music or Pictures. Everything else goes through the save sheet.
 */
final class SaveTarget {
    private SaveTarget() {}

    private static final Set<String> VIDEO = new HashSet<>(Arrays.asList("video/mp4", "video/webm", "video/quicktime"));
    private static final Set<String> AUDIO = new HashSet<>(Arrays.asList(
            "audio/mpeg", "audio/mp4", "audio/ogg", "audio/webm", "audio/wav", "audio/flac", "audio/aac"));
    private static final Set<String> IMAGE = new HashSet<>(Arrays.asList(
            "image/png", "image/jpeg", "image/gif", "image/webp", "image/avif"));

    static boolean isCoreRead(String url, long corePort) {
        if (url == null || corePort <= 0) return false;
        URI u;
        try {
            u = new URI(url);
        } catch (Exception e) {
            return false;
        }
        return "http".equals(u.getScheme()) && u.getRawUserInfo() == null && "127.0.0.1".equals(u.getHost())
                && u.getPort() == corePort && "/files/read".equals(u.getRawPath());
    }

    /** "video", "audio", "image", or null for the save sheet. */
    static String collection(String mime) {
        if (mime == null) return null;
        String m = mime.toLowerCase(Locale.ROOT);
        if (VIDEO.contains(m)) return "video";
        if (AUDIO.contains(m)) return "audio";
        if (IMAGE.contains(m)) return "image";
        return null;
    }
}
