package app.concord.mobile;

/**
 * Which keyboard height the inset bridge publishes while the IME animates.
 *
 * The bridge used to read the root view's insets whenever anything nudged
 * it: the insets listener, a post() after it, and every global layout. While
 * the keyboard slides, those root insets are the ANIMATING ones, so each
 * nudge sampled a different point of the slide (and, on a show, the very
 * first ones still said 0). Every sample crossed into the page as a new --kb,
 * the shell re-padded the conversation by it, and the composer stepped up and
 * down for as long as the slide and its stray layouts lasted: the jitter on
 * opening the keyboard to reply. The bottom inset is the gesture bar minus
 * the keyboard, which is why the log showed it flipping 0 and 48.
 *
 * The fix is one value per slide. From the moment an IME animation is
 * prepared until it ends, the published height is the END state the platform
 * dispatched to the insets listener (it dispatches the end state once, up
 * front, to every view, when an animation callback is installed); live
 * readings are ignored. Outside an animation the live reading stands, which
 * covers rotation, a floating keyboard and OEMs that never animate.
 */
final class ImeGate {
    /**
     * The longest a slide is believed. A slide whose end never reaches us (its
     * callback replaced mid-slide, the activity stopped under it) would
     * otherwise hold the gate shut for good, and every keyboard after it would
     * publish the height from before: 0, the composer under the keyboard.
     */
    static final long MAX_SLIDE_MS = 1500;

    private boolean animating;
    private int target = -1; // px; -1 until the end state is known
    private long preparedAt;

    /** An IME animation is about to run: stop trusting live readings. */
    void prepare() {
        prepare(System.nanoTime() / 1_000_000L);
    }

    void prepare(long now) {
        animating = true;
        target = -1;
        preparedAt = now;
    }

    /** The end state of the running animation (the insets listener's value). */
    void endState(int imePx) {
        if (animating) target = Math.max(0, imePx);
    }

    /** The animation finished: live readings are the settled truth again. */
    void end() {
        animating = false;
        target = -1;
    }

    boolean animating() {
        return animating;
    }

    /** A slide is running and young enough to still be believed. */
    boolean sliding(long now) {
        return animating && now - preparedAt <= MAX_SLIDE_MS;
    }

    /**
     * The IME height to publish, given a live reading and what was published
     * last. While animating it is the end state, or, before that is known, the
     * value already on the page: a sample of the slide is never published.
     */
    int publish(int livePx, int lastPx) {
        return publish(livePx, lastPx, System.nanoTime() / 1_000_000L);
    }

    int publish(int livePx, int lastPx, long now) {
        if (animating && now - preparedAt > MAX_SLIDE_MS) end();
        if (!animating) return Math.max(0, livePx);
        return target >= 0 ? target : Math.max(0, lastPx);
    }
}
