package app.concord.mobile;

import java.security.SecureRandom;
import java.util.ArrayDeque;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;

/**
 * The parts of the embedded photo picker (PickerPlugin) that need no Android:
 * the opaque keys the page holds instead of URIs, the call-rate windows, and
 * the conversion of the page's rectangle into the surface's pixels. Tested in
 * PickerStateTest.
 */
final class PickerState {
    private PickerState() {}

    /**
     * Opaque key to URI, for the items the person has picked in this session.
     * The page names a pick only by its key: 128 random bits, base64url, that
     * mean nothing outside this map. A URI is held once (a re-grant of one
     * already held answers its old key), and the map holds at most
     * {@code cap} entries; past that a grant is refused, never an old one
     * dropped, so a key the page holds always still means the same item.
     * Generic in the URI type so it can be tested without android.net.Uri.
     */
    static final class Keys<U> {
        private final SecureRandom rng;
        private final int cap;
        private final Map<String, U> byKey = new LinkedHashMap<>();

        Keys(SecureRandom rng, int cap) {
            this.rng = rng;
            this.cap = cap;
        }

        /** The key held for {@code uri}, or null. */
        synchronized String keyOf(U uri) {
            for (Map.Entry<String, U> e : byKey.entrySet()) {
                if (e.getValue().equals(uri)) return e.getKey();
            }
            return null;
        }

        /** A fresh key for {@code uri}; null if it is already held or the map is full. */
        synchronized String add(U uri) {
            if (uri == null || keyOf(uri) != null || byKey.size() >= cap) return null;
            String k;
            do {
                byte[] b = new byte[16];
                rng.nextBytes(b);
                k = b64url(b);
            } while (byKey.containsKey(k));
            byKey.put(k, uri);
            return k;
        }

        /** The URI a key names, or null for one this map never made or has let go. */
        synchronized U uriOf(String key) {
            return key == null ? null : byKey.get(key);
        }

        /** Forgets the given URIs; returns the keys they had, in the map's order. */
        synchronized List<String> dropUris(List<U> uris) {
            List<String> out = new ArrayList<>();
            if (uris == null) return out;
            for (U u : uris) {
                String k = keyOf(u);
                if (k != null) {
                    byKey.remove(k);
                    out.add(k);
                }
            }
            return out;
        }

        /** Forgets a key. */
        synchronized void dropKey(String key) {
            if (key != null) byKey.remove(key);
        }

        /** Every URI held, oldest first. */
        synchronized List<U> uris() {
            return new ArrayList<>(byKey.values());
        }

        /** Every URI held for the given keys; unknown keys are skipped. */
        synchronized List<U> urisOf(List<String> keys) {
            List<U> out = new ArrayList<>();
            if (keys == null) return out;
            for (String k : keys) {
                U u = uriOf(k);
                if (u != null && !out.contains(u)) out.add(u);
            }
            return out;
        }

        /** Keeps only the given keys. */
        synchronized void retain(List<String> keys) {
            byKey.keySet().retainAll(keys == null ? new ArrayList<String>() : keys);
        }

        synchronized void clear() {
            byKey.clear();
        }

        synchronized int size() {
            return byKey.size();
        }

        private static final char[] B64 =
            "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_".toCharArray();

        static String b64url(byte[] b) {
            StringBuilder s = new StringBuilder();
            int i = 0;
            for (; i + 2 < b.length; i += 3) {
                int v = ((b[i] & 0xff) << 16) | ((b[i + 1] & 0xff) << 8) | (b[i + 2] & 0xff);
                s.append(B64[(v >> 18) & 63]).append(B64[(v >> 12) & 63]).append(B64[(v >> 6) & 63]).append(B64[v & 63]);
            }
            int left = b.length - i;
            if (left == 1) {
                int v = (b[i] & 0xff) << 16;
                s.append(B64[(v >> 18) & 63]).append(B64[(v >> 12) & 63]);
            } else if (left == 2) {
                int v = ((b[i] & 0xff) << 16) | ((b[i + 1] & 0xff) << 8);
                s.append(B64[(v >> 18) & 63]).append(B64[(v >> 12) & 63]).append(B64[(v >> 6) & 63]);
            }
            return s.toString();
        }
    }

    /**
     * At most {@code max} events in any {@code windowMs}, on a monotonic clock
     * (SystemClock.elapsedRealtime in the plugin), so a change of the wall
     * clock neither opens nor shuts the window.
     */
    static final class Rate {
        private final int max;
        private final long windowMs;
        private final ArrayDeque<Long> times = new ArrayDeque<>();

        Rate(int max, long windowMs) {
            this.max = max;
            this.windowMs = windowMs;
        }

        /** Counts one event at {@code now} if there is room; false if there is none. */
        synchronized boolean take(long now) {
            while (!times.isEmpty() && now - times.peekFirst() >= windowMs) times.pollFirst();
            if (times.size() >= max) return false;
            times.addLast(now);
            return true;
        }
    }

    /** The smallest panel the picker is placed in, in dp: a row of its cells. */
    static final double MIN_DP = 96;
    /** The tallest, as a share of the WebView's height: the dock grown to its most. */
    static final double MAX_HEIGHT_SHARE = 0.62;
    /** Where the picker may be shown: at least this share of the WebView's width ... */
    static final double SHOW_MIN_WIDTH_SHARE = 0.90;
    /** ... at least this tall, in dp ... */
    static final double SHOW_MIN_DP = 160;
    /**
     * ... and docked: its bottom edge this many dp, at most, from where the
     * dock's picker ends. The Attach panel puts its row of actions (56 dp,
     * AttachPanel.svelte .bar) and the gesture bar's inset under the picker;
     * native knows the inset, the row is this constant.
     */
    static final double DOCK_ROW_DP = 56;
    static final double DOCK_SLACK_DP = 6;
    /**
     * No grant is staged within this long of the surface last being placed,
     * resized or made visible: a tap meant for something else cannot land on
     * a picker that has just been put under it (PickerPlugin.granted).
     */
    static final long GUARD_MS = 500;

    /**
     * The page's rectangle (CSS px, relative to the WebView, from
     * getBoundingClientRect) as surface pixels {left, top, width, height}
     * relative to the WebView's parent, or null to refuse it.
     *
     * Each edge is rounded on its own, as Chromium snaps a layout box's edges
     * to device pixels, so the surface lands on the same pixel rows and
     * columns as the panel's own box rather than one off at either end. The
     * rectangle must lie inside the WebView (one pixel of rounding slack) and
     * be no taller than MAX_HEIGHT_SHARE of it: the page places the picker in
     * its panel and nowhere else, and cannot cover the conversation with it.
     * This is the check for open(), where only the size matters.
     */
    static int[] toPx(double x, double y, double w, double h, double density, int webLeft, int webTop, int webW, int webH) {
        if (!finite(x) || !finite(y) || !finite(w) || !finite(h) || !(density > 0) || webW <= 0 || webH <= 0) return null;
        int l = (int) Math.round(x * density);
        int t = (int) Math.round(y * density);
        int r = (int) Math.round((x + w) * density);
        int b = (int) Math.round((y + h) * density);
        if (l < -1 || t < -1 || r > webW + 1 || b > webH + 1) return null;
        l = Math.max(0, l);
        t = Math.max(0, t);
        r = Math.min(webW, r);
        b = Math.min(webH, b);
        int min = (int) Math.ceil(MIN_DP * density);
        if (r - l < min || b - t < min) return null;
        if (b - t > webH * MAX_HEIGHT_SHARE) return null;
        return new int[] { webLeft + l, webTop + t, r - l, b - t };
    }

    /**
     * toPx for show(): the same, and the rectangle must also be shaped and
     * placed like the dock's photo area. Nearly full width, at least
     * SHOW_MIN_DP tall, and its bottom edge where the dock's picker ends:
     * DOCK_ROW_DP above the WebView's bottom, plus at most {@code
     * bottomInsetPx} (the gesture bar, which the panel pays under its row
     * except while a keyboard is still leaving), give or take DOCK_SLACK_DP.
     * So a script in the page
     * cannot shrink the picker under one button, or float it anywhere else a
     * tap is expected: the only place it can be shown is the panel.
     */
    static int[] toShowPx(double x, double y, double w, double h, double density, int webLeft, int webTop, int webW, int webH, int bottomInsetPx) {
        int[] px = toPx(x, y, w, h, density, webLeft, webTop, webW, webH);
        if (px == null) return null;
        if (px[2] < webW * SHOW_MIN_WIDTH_SHARE) return null;
        if (px[3] < Math.ceil(SHOW_MIN_DP * density)) return null;
        int bottom = px[1] - webTop + px[3];
        double slack = DOCK_SLACK_DP * density;
        double highest = webH - DOCK_ROW_DP * density - Math.max(0, bottomInsetPx) - slack;
        double lowest = webH - DOCK_ROW_DP * density + slack;
        if (bottom < highest || bottom > lowest) return null;
        return px;
    }

    /**
     * Whether a grant arriving at {@code now} may be staged: the surface is on
     * screen and has been still (no placement, resize or visibility change)
     * for GUARD_MS. Anything else is revoked unstaged.
     */
    static boolean grantAllowed(boolean onScreen, long lastMove, long now) {
        return onScreen && now - lastMove >= GUARD_MS;
    }

    private static boolean finite(double v) {
        return !Double.isNaN(v) && !Double.isInfinite(v);
    }
}
