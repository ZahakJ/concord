package app.concord.mobile;

import java.security.SecureRandom;
import java.util.ArrayDeque;
import java.util.ArrayList;
import java.util.Base64;
import java.util.Collections;
import java.util.Iterator;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;

/**
 * The photo grid's bookkeeping, with no Android in it (MediaGridPlugin does the
 * MediaStore and the bridge; this is what its JUnit tests can reach).
 *
 * The page never sees a MediaStore id, a URI, a path or a name. It sees
 * handles: 128 random bits each, minted per session, mapped here to
 * (kind, id); the same row keeps its handle for the session, so a refreshed
 * page still matches what was chosen. A session ends on close, on pause, on
 * lock and on a new open;
 * its handles and cursors end with it. The table holds at most MAX_HANDLES,
 * oldest first out; an evicted handle is simply unknown ("gone").
 *
 * Caps, all enforced here and refused rather than trimmed, so a caller that
 * asks for more learns it at once:
 *   list   at most LIST_MAX items a call
 *   thumbs at most THUMBS_MAX handles a call, and THUMBS_PER_MIN a minute
 *   stage  at most STAGE_MAX handles a call
 *   calls  at most CALLS_PER_MIN list/thumbs/stage calls a minute
 *
 * Not thread-safe by itself: MediaGridPlugin calls it under one lock.
 */
final class MediaGridState {
    static final int LIST_MAX = 60;
    static final int THUMBS_MAX = 24;
    static final int STAGE_MAX = 10;
    static final int MAX_HANDLES = 5000;
    static final int MAX_CURSORS = 64;
    static final int THUMBS_PER_MIN = 600;
    static final int CALLS_PER_MIN = 240;
    static final long MINUTE_MS = 60_000L;

    static final int IMAGE = 1;
    static final int VIDEO = 3; // MediaStore.Files.FileColumns.MEDIA_TYPE_VIDEO

    /** One row of the library, as MediaStore gave it. */
    static final class Row {
        final int kind; // IMAGE or VIDEO
        final long id;
        final long added; // DATE_ADDED, seconds
        final int w, h;
        final long durMs;
        final long taken; // DATE_TAKEN, ms, 0 when unknown

        Row(int kind, long id, long added, int w, int h, long durMs, long taken) {
            this.kind = kind;
            this.id = id;
            this.added = added;
            this.w = w;
            this.h = h;
            this.durMs = durMs;
            this.taken = taken;
        }
    }

    /** Where a page ends: everything strictly older than (added, id). */
    static final class Keyset {
        final long added, id;

        Keyset(long added, long id) {
            this.added = added;
            this.id = id;
        }
    }

    /** What a handle stands for. */
    static final class Ref {
        final int kind;
        final long id;

        Ref(int kind, long id) {
            this.kind = kind;
            this.id = id;
        }
    }

    private final SecureRandom rng;
    private String session; // null: none open
    private final LinkedHashMap<String, Ref> handles = new LinkedHashMap<>();
    private final java.util.HashMap<String, String> byRow = new java.util.HashMap<>(); // "kind:id" -> handle
    private final LinkedHashMap<String, Keyset> cursors = new LinkedHashMap<>();
    private final RateWindow thumbRate = new RateWindow(THUMBS_PER_MIN, MINUTE_MS);
    private final RateWindow callRate = new RateWindow(CALLS_PER_MIN, MINUTE_MS);

    MediaGridState(SecureRandom rng) {
        this.rng = rng;
    }

    // ---- sessions ----

    /** A new session; the previous one's handles and cursors are gone. */
    String open() {
        close();
        session = token();
        return session;
    }

    void close() {
        session = null;
        handles.clear();
        byRow.clear();
        cursors.clear();
    }

    /** Closes the session only when s is the current one; true when it did. */
    boolean closeIf(String s) {
        if (!isCurrent(s)) return false;
        close();
        return true;
    }

    boolean isCurrent(String s) {
        return session != null && s != null && session.equals(s);
    }

    int size() {
        return handles.size();
    }

    // ---- handles ----

    /**
     * The handle for (kind, id) in the current session: the one it already
     * has, else a fresh one, evicting the oldest past the cap.
     */
    String mint(int kind, long id) {
        if (session == null) throw new IllegalStateException("no session");
        String key = kind + ":" + id;
        String h = byRow.get(key);
        if (h != null && handles.containsKey(h)) return h;
        h = token();
        handles.put(h, new Ref(kind, id));
        byRow.put(key, h);
        Iterator<Map.Entry<String, Ref>> it = handles.entrySet().iterator();
        while (handles.size() > MAX_HANDLES && it.hasNext()) {
            Map.Entry<String, Ref> old = it.next();
            byRow.remove(old.getValue().kind + ":" + old.getValue().id);
            it.remove();
        }
        return h;
    }

    /** The row a handle stands for, or null when it is unknown in this session. */
    Ref resolve(String h) {
        return h == null ? null : handles.get(h);
    }

    // ---- cursors ----

    String cursorFor(Keyset k) {
        String c = token();
        cursors.put(c, k);
        evict(cursors, MAX_CURSORS);
        return c;
    }

    /** null cursor: the first page. Unknown cursor: IllegalArgumentException. */
    Keyset cursor(String c) {
        if (c == null || c.isEmpty()) return null;
        Keyset k = cursors.get(c);
        if (k == null) throw new IllegalArgumentException("unknown cursor");
        return k;
    }

    // ---- caps ----

    /** The limit a list call may use: 1..LIST_MAX, default LIST_MAX; over it is refused. */
    static int listLimit(Integer asked) {
        if (asked == null) return LIST_MAX;
        if (asked < 1 || asked > LIST_MAX) throw new IllegalArgumentException("limit must be 1.." + LIST_MAX);
        return asked;
    }

    /** Refuses a batch of more than max handles, or none. Duplicates are dropped. */
    static List<String> batch(List<String> hs, int max) {
        if (hs == null || hs.isEmpty()) throw new IllegalArgumentException("no handles");
        if (hs.size() > max) throw new IllegalArgumentException("at most " + max + " handles a call");
        List<String> out = new ArrayList<>();
        for (String h : hs) if (h != null && !out.contains(h)) out.add(h);
        return out;
    }

    /** One list/thumbs/stage call; false when over CALLS_PER_MIN. */
    boolean takeCall(long now) {
        return callRate.take(1, now);
    }

    /** n thumbnails; false when that would pass THUMBS_PER_MIN. */
    boolean takeThumbs(int n, long now) {
        return thumbRate.take(n, now);
    }

    // ---- paging ----

    /**
     * Images and videos, queried apart (each already sorted newest first and
     * past the keyset), merged into one page: DATE_ADDED descending, then id
     * descending. MediaStore ids are unique across images and videos (one
     * files table), so (added, id) orders the whole library.
     */
    static List<Row> merge(List<Row> a, List<Row> b, int limit) {
        List<Row> out = new ArrayList<>(Math.min(limit, a.size() + b.size()));
        int i = 0, j = 0;
        while (out.size() < limit && (i < a.size() || j < b.size())) {
            if (j >= b.size() || (i < a.size() && newer(a.get(i), b.get(j)))) out.add(a.get(i++));
            else out.add(b.get(j++));
        }
        return out;
    }

    static boolean newer(Row x, Row y) {
        return x.added != y.added ? x.added > y.added : x.id > y.id;
    }

    /** The keyset after a page, or null when it was the last (fewer than asked). */
    static Keyset after(List<Row> page, int limit) {
        if (page.size() < limit || page.isEmpty()) return null;
        Row last = page.get(page.size() - 1);
        return new Keyset(last.added, last.id);
    }

    // ---- helpers ----

    private String token() {
        byte[] b = new byte[16];
        rng.nextBytes(b);
        return Base64.getUrlEncoder().withoutPadding().encodeToString(b);
    }

    private static <V> void evict(LinkedHashMap<String, V> m, int cap) {
        Iterator<Map.Entry<String, V>> it = m.entrySet().iterator();
        while (m.size() > cap && it.hasNext()) {
            it.next();
            it.remove();
        }
    }

    /** A sliding window: at most `limit` units in any `windowMs`. */
    static final class RateWindow {
        private final int limit;
        private final long windowMs;
        private final ArrayDeque<long[]> spent = new ArrayDeque<>(); // {time, n}
        private int total;

        RateWindow(int limit, long windowMs) {
            this.limit = limit;
            this.windowMs = windowMs;
        }

        boolean take(int n, long now) {
            while (!spent.isEmpty() && now - spent.peekFirst()[0] >= windowMs) total -= (int) spent.pollFirst()[1];
            if (n <= 0) return true;
            if (total + n > limit) return false;
            spent.addLast(new long[] { now, n });
            total += n;
            return true;
        }
    }

    /** For tests. */
    List<String> handlesInOrder() {
        return Collections.unmodifiableList(new ArrayList<>(handles.keySet()));
    }
}
