package app.concord.mobile;

import static org.junit.Assert.assertEquals;

import java.util.ArrayList;
import java.util.List;
import org.junit.Test;

/**
 * One keyboard height per IME slide. The sequence is what a show looks like
 * from the bridge: the animation is prepared, global layouts and posts sample
 * the root insets mid-slide, the insets listener gets the end state once, and
 * the animation ends. Every distinct value the bridge would publish is a
 * re-pad of the page; there must be exactly one.
 */
public class ImeGateTest {
    // What the bridge publishes for a run of readings, de-duplicated the way
    // pushInsets() de-duplicates on the script it sends.
    private static List<Integer> pushes(ImeGate g, int[][] events) {
        List<Integer> out = new ArrayList<>();
        int last = 0;
        for (int[] e : events) {
            switch (e[0]) {
                case 0: g.prepare(); continue;
                case 1: g.endState(e[1]); break; // the insets listener
                case 2: break; // a live sample: global layout, post
                case 3: g.end(); break;
            }
            int v = g.publish(e[0] == 1 ? e[1] : e.length > 1 ? e[1] : last, last);
            if (v != last) {
                out.add(v);
                last = v;
            }
        }
        return out;
    }

    private static final int[][] SHOW = {
        {0},           // prepare
        {2, 0},        // a layout before the slide moved
        {1, 900},      // the listener: the end state
        {2, 120},      // samples of the slide
        {2, 0},
        {2, 480},
        {2, 48},
        {2, 860},
        {3, 900},      // end: the settled reading
    };

    @Test
    public void aShowPublishesTheEndStateOnce() {
        assertEquals(List.of(900), pushes(new ImeGate(), SHOW));
    }

    @Test
    public void withoutTheGateEverySampleIsAPush() {
        // The old bridge: every reading straight through. This is the jitter.
        List<Integer> out = new ArrayList<>();
        int last = 0;
        for (int[] e : SHOW) {
            if (e.length < 2 || e[1] == last) continue;
            out.add(e[1]);
            last = e[1];
        }
        assertEquals(List.of(900, 120, 0, 480, 48, 860, 900), out);
    }

    @Test
    public void aHideAndALaterShow() {
        ImeGate g = new ImeGate();
        assertEquals(List.of(900), pushes(g, SHOW));
        // Hide: the end state is 0; samples on the way down are ignored.
        int[][] hide = {{0}, {2, 900}, {2, 700}, {1, 0}, {2, 300}, {2, 0}, {3, 0}};
        List<Integer> out = new ArrayList<>();
        int last = 900;
        for (int[] e : hide) {
            if (e[0] == 0) { g.prepare(); continue; }
            if (e[0] == 1) g.endState(e[1]);
            if (e[0] == 3) g.end();
            int v = g.publish(e[1], last);
            if (v != last) { out.add(v); last = v; }
        }
        assertEquals(List.of(0), out);
    }

    @Test
    public void outsideAnAnimationTheLiveReadingStands() {
        ImeGate g = new ImeGate();
        assertEquals(640, g.publish(640, 0)); // a floating keyboard, rotation
        g.endState(300); // no animation running: ignored
        assertEquals(0, g.publish(0, 640));
    }

    @Test
    public void anAnimationWhoseEndStateNeverArrivesHoldsTheLastValue() {
        ImeGate g = new ImeGate();
        g.prepare();
        assertEquals(900, g.publish(10, 900));
        g.end();
        assertEquals(0, g.publish(0, 900));
    }

    // A slide whose end never arrives (its callback replaced mid-slide, the
    // activity stopped under it) must not hold the gate shut: every keyboard
    // after it published the height from before it, 0, and the composer sat
    // under the keyboard (owner's Pixel and Samsung, 0.69.37).
    @Test
    public void aSlideWithNoEndStopsHoldingTheGate() {
        ImeGate g = new ImeGate();
        g.prepare(1000);
        // Mid-slide, nothing known: what is on the page stays.
        assertEquals(0, g.publish(500, 0, 1100));
        // The end never came; long after, the live reading stands.
        assertEquals(900, g.publish(900, 0, 1000 + ImeGate.MAX_SLIDE_MS + 1));
        assertEquals(false, g.animating());
        // And the next slide is gated again as usual.
        g.prepare(5000);
        g.endState(0);
        assertEquals(0, g.publish(400, 900, 5050));
    }
}
