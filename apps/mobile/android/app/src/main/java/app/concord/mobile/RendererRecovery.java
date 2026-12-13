package app.concord.mobile;

/**
 * What to do when the WebView's renderer dies. The page is rebuilt in a fresh WebView (the old one cannot be used
 * again), and the core, which lives in this process, carries on. Renderers that keep dying are not cured by another
 * reload: seen on a phone, every three seconds for minutes after Samsung's Freecess had frozen and thawed the
 * process, until a force stop gave it a new process. So the third death within a minute restarts the process.
 * Pure, for tests.
 */
final class RendererRecovery {
    static final int LIMIT = 3;
    static final long WINDOW_MS = 60_000;

    enum Action { RELOAD, RESTART }

    private final long[] deaths = new long[LIMIT];
    private int count;

    /** A renderer died at {@code now} (ms, monotonic); says what to do about it. */
    synchronized Action died(long now) {
        if (count < LIMIT) {
            deaths[count++] = now;
        } else {
            System.arraycopy(deaths, 1, deaths, 0, LIMIT - 1);
            deaths[LIMIT - 1] = now;
        }
        if (count == LIMIT && now - deaths[0] <= WINDOW_MS) {
            count = 0;
            return Action.RESTART;
        }
        return Action.RELOAD;
    }
}
