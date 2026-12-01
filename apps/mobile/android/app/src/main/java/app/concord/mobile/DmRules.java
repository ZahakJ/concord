package app.concord.mobile;

/**
 * The decisions of the DM slice (DM-SLICE-2026-12-01 §2, §4.4, §6) kept free
 * of Android so they are unit tested: hello's state, how presence quiets a
 * notification, the 10 s hold, the one-client rule, the calls in flight, and
 * the caller's signer. DmService, DmHub and NativeNotifier only apply them.
 */
final class DmRules {
    // hello's "state" (DmKeys v1). Jayb reads any other value as LOCKED.
    static final int OFF = 0, SIGNED_OUT = 1, LOCKED = 2, OPENING = 3, READY = 4;

    // Refusal reasons (DmKeys v1). The core's errors carry the same words.
    static final String R_OFF = "off", R_SIGNED_OUT = "signed_out", R_LOCKED = "locked", R_LIMIT = "limit",
            R_CLIENT = "client", R_ERROR = "error", R_NOT_FOUND = "not_found";

    /** At most this many calls in flight per client, and this many image pipes (§2, M8). */
    static final int MAX_IN_FLIGHT = 2, MAX_PIPES = 2;
    /** The conversation in front: Concord holds a notification this long for Jayb's read mark (§4.4, M4). */
    static final long HOLD_MS = 10_000;
    /** OPENING ends with a state event within this (§2): a fallback LOCKED a little before it. */
    static final long OPENING_DEADLINE_MS = 2_800;
    /** DmGateActivity shows at most one prompt in this long (§6). */
    static final long GATE_GAP_MS = 10_000;

    /** An image pipe the reader has not drained in this long is closed, and its slot freed. */
    static final long PIPE_DEADLINE_MS = 10_000;
    /** Written in PIPE_BUF pieces: once poll says the pipe takes more, a piece never blocks. */
    static final int PIPE_CHUNK = 4096;

    private DmRules() {}

    /**
     * The presence that may quiet Concord (Fable F1): Jayb's claim counts
     * only with the owner's switch on, a lease held and the screen on.
     */
    static String effectivePresence(String stored, boolean optIn, boolean lease, boolean interactive) {
        return optIn && lease && interactive ? stored : null;
    }

    /** What happens to a held notification. */
    enum Held { DROP, SILENT, AUDIBLE }

    /**
     * When the hold's 10 s end (F2): covered by Jayb's mark, nothing; still in
     * front in Jayb (effective presence), the shade silently; else as today.
     */
    static Held holdEnds(boolean covered, String effective, String conv) {
        if (covered) return Held.DROP;
        return conv.equals(effective) ? Held.SILENT : Held.AUDIBLE;
    }

    /**
     * Before the 10 s are up (F2): presence moved to [now] (null when the
     * lease, the client, the screen or a LOCK ended it). A held line whose
     * conversation is no longer in front goes out at once, audibly, unless
     * covered.
     */
    static boolean flushNow(String now, String conv) {
        return !conv.equals(now);
    }

    /**
     * Jayb's mark through atMs clears the tray and Jayb's tile only when it
     * reaches the newest line Concord posted there (L1); newest 0 is none.
     */
    static boolean markClears(long newestPosted, long atMs) {
        return newestPosted <= 0 || atMs >= newestPosted;
    }

    /** The write end of a pipe as drain() sees it. */
    interface PipeOut {
        /** Waits up to ms for room; false when there was none. */
        boolean waitWritable(long ms) throws java.io.IOException;

        /** Writes up to len bytes, returning how many went. */
        int write(byte[] b, int off, int len) throws java.io.IOException;
    }

    /**
     * Writes all of data before deadline (on clock's time), else stops: false
     * means the reader never drained the pipe in time, and the caller closes it.
     */
    static boolean drain(byte[] data, PipeOut out, long deadline, java.util.function.LongSupplier clock) throws java.io.IOException {
        int off = 0;
        while (off < data.length) {
            long left = deadline - clock.getAsLong();
            if (left <= 0 || !out.waitWritable(left)) return false;
            int n = out.write(data, off, Math.min(PIPE_CHUNK, data.length - off));
            if (n <= 0) return false;
            off += n;
        }
        return true;
    }

    /**
     * What hello answers, at once and without the Keystore (§2, §6, SPEC).
     * enrolled: a fingerprint enrolment's wrapper is on this phone; window: its
     * key's window in seconds (0, every open).
     */
    static int helloState(boolean optIn, boolean signedOutMark, boolean session, boolean lease,
                          boolean forced, boolean enrolled, int window) {
        if (!optIn) return OFF;
        if (signedOutMark) return SIGNED_OUT;
        if (session && lease) return READY;
        // With no enrolment there is no proof Concord could take for a lease:
        // the row reads "Sign in to Concord" and opens Concord.
        if (!enrolled) return SIGNED_OUT;
        if (silentGrant(forced, window)) return OPENING;
        return LOCKED;
    }

    /** A silent grant is permitted: no panic lock pending, not "every open" (§6, M7). */
    static boolean silentGrant(boolean forced, int window) {
        return !forced && window != 0;
    }

    /** How Concord posts a message notification, given Jayb's presence (§4.4). */
    enum Route {
        /** presence null: as today. */
        AS_TODAY,
        /** Jayb shows the Sessions place (or another conversation): a silent shade entry, never dropped. */
        SILENT,
        /** This conversation is in front: hold it HOLD_MS for Jayb's read mark. */
        HOLD
    }

    static Route route(String presence, String conversation) {
        if (presence == null) return Route.AS_TODAY;
        if (!presence.isEmpty() && presence.equals(conversation)) return Route.HOLD;
        return Route.SILENT;
    }

    /**
     * After the hold: a read mark covers the message when Jayb made it after
     * the message arrived (markedAt, heldAt: this phone's clock) and it reaches
     * the message's own time (msgAt 0: unknown, the arrival is enough).
     * Otherwise the message goes to the shade silently.
     */
    static boolean covered(long markedAt, long markAtMs, long heldAt, long msgAt) {
        if (markedAt <= 0 || markedAt < heldAt) return false;
        return msgAt <= 0 || markAtMs >= msgAt;
    }

    /**
     * One client at a time (§3, M5). The client is the process that attached:
     * an attach from the same process replaces its events binder (Jayb bound
     * again); one from another process while the first lives is refused.
     */
    static final class Clients {
        private Object token;
        private int pid;
        private long refused;

        /** True when [token] from [pid] is now the client. */
        synchronized boolean attach(Object token, int pid) {
            if (this.token != null && this.pid != pid) {
                refused++;
                return false;
            }
            this.token = token;
            this.pid = pid;
            return true;
        }

        /** A call from [pid] may be served: it is the client's, or there is none yet (hello only). */
        synchronized boolean mayCall(int pid, boolean needsClient) {
            if (token == null) return !needsClient;
            return this.pid == pid;
        }

        /** A call from another process while a client lives: refused "client" and counted. */
        synchronized void countRefused() {
            refused++;
        }

        /** The client's binder died or it unbound; only the binder that is the client clears it. */
        synchronized boolean detach(Object token) {
            if (token == null || token != this.token) return false;
            this.token = null;
            this.pid = 0;
            return true;
        }

        synchronized void clear() {
            token = null;
            pid = 0;
        }

        synchronized Object token() {
            return token;
        }

        synchronized long refusedCount() {
            return refused;
        }
    }

    /** A counter of things in flight with a cap: acquire refuses past it, release never goes below 0. */
    static final class Cap {
        private final int max;
        private int n;

        Cap(int max) {
            this.max = max;
        }

        synchronized boolean acquire() {
            if (n >= max) return false;
            n++;
            return true;
        }

        synchronized void release() {
            if (n > 0) n--;
        }

        synchronized int inUse() {
            return n;
        }
    }

    /**
     * The caller passes when every package of its UID is signed by a listed
     * client (CardTrust.allowedUid, review D2); a bound service is not told
     * which package bound it, so the first stands for the UID.
     */
    static boolean callerAllowed(String[] uidPackages, String[] clients, boolean debugBuild, CardTrust.Signed signed) {
        if (uidPackages == null || uidPackages.length == 0) return false;
        return CardTrust.allowedUid(uidPackages[0], uidPackages, clients, debugBuild, signed);
    }

    /** The rate DmGateActivity keeps: one prompt per GATE_GAP_MS. */
    static boolean gateMayPrompt(long lastPromptAt, long now) {
        return lastPromptAt <= 0 || now - lastPromptAt >= GATE_GAP_MS || now < lastPromptAt;
    }

    /** A conversation or message id as DmKeys has them. */
    static boolean validId(String id) {
        if (id == null || id.isEmpty() || id.length() > 64) return false;
        for (int i = 0; i < id.length(); i++) {
            char c = id.charAt(i);
            if (!(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_' || c == '-')) return false;
        }
        return true;
    }
}
