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

    enum Action {
        /** Rebuild the page in a fresh WebView now. */
        RELOAD,
        /** Restart the process (AppRestart). */
        RESTART,
        /**
         * Concord is off screen: take the dead WebView away and rebuild at the next onStart. Android does not let a
         * background app start an activity, so a restart from here could leave Concord with no process and no
         * "Stay connected" service; and Android kills background renderers for memory, which is no sign of a loop.
         * Not counted.
         */
        DEFER
    }

    private final long[] deaths = new long[LIMIT];
    private int count;

    /** A renderer died at {@code now} (ms, monotonic) with Concord on screen or not; says what to do about it. */
    synchronized Action died(long now, boolean visible) {
        return visible ? died(now) : Action.DEFER;
    }

    /** A renderer died at {@code now} (ms, monotonic) with Concord on screen; says what to do about it. */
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
