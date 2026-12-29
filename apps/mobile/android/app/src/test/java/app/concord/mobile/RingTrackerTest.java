package app.concord.mobile;

import static org.junit.Assert.assertEquals;
import static org.junit.Assert.assertFalse;
import static org.junit.Assert.assertTrue;

import java.util.ArrayList;
import java.util.Collections;
import java.util.List;

import org.junit.Before;
import org.junit.Test;

/**
 * When the phone rings natively for a DM call, and when it stops: one ring
 * per call, never for a call of our own, and every way a ring ends.
 */
public class RingTrackerTest {
    private final List<String> said = new ArrayList<>();
    private RingTracker t;

    @Before
    public void setUp() {
        t = new RingTracker(new RingTracker.Out() {
            @Override
            public void ring(String ch, String caller, boolean quiet) {
                said.add((quiet ? "quiet " : "ring ") + ch + " " + caller);
            }

            @Override
            public void stop(String ch, String why) {
                said.add("stop " + ch + " " + why);
            }
        });
        t.setSelf("me");
    }

    private String last() {
        return said.isEmpty() ? "" : said.get(said.size() - 1);
    }

    @Test
    public void somebodyInTheRoomRingsOnceForAllTheirHeartbeats() {
        t.presence("dm", "bob-phone", "bob", "join", 0);
        assertEquals("ring dm bob", last());
        t.presence("dm", "bob-phone", "bob", "join", 3000);
        t.presence("dm", "bob-phone", "bob", "join", 6000);
        assertEquals(1, said.size());
        assertTrue(t.ringing("dm"));
    }

    @Test
    public void theCallerHangingUpStopsTheRing() {
        t.presence("dm", "bob-phone", "bob", "join", 0);
        t.presence("dm", "bob-phone", "bob", "leave", 2000);
        assertEquals("stop dm gone", last());
        assertFalse(t.ringing("dm"));
        // …and a call placed again is a new ring.
        t.presence("dm", "bob-phone", "bob", "join", 5000);
        assertEquals("ring dm bob", last());
    }

    @Test
    public void aCallerWhoseHeartbeatStopsHasHungUp() {
        t.presence("dm", "bob-phone", "bob", "join", 0);
        t.tick(RingTracker.TTL_MS - 1);
        assertTrue(t.ringing("dm"));
        t.tick(RingTracker.TTL_MS);
        assertEquals("stop dm gone", last());
        assertTrue(t.idle());
    }

    @Test
    public void answeredOnAnotherOfOurDevicesStopsTheRingAndTheCallIsOurs() {
        t.presence("dm", "bob-phone", "bob", "join", 0);
        t.presence("dm", "my-laptop", "me", "join", 2000);
        assertEquals("stop dm elsewhere", last());
        // The laptop hangs up and Bob is still there: not a new ring.
        t.presence("dm", "my-laptop", "me", "leave", 9000);
        t.presence("dm", "bob-phone", "bob", "join", 9500);
        assertEquals(2, said.size());
        assertFalse(t.ringing("dm"));
    }

    @Test
    public void aCallOneOfOurDevicesPlacedNeverRingsHere() {
        t.presence("dm", "my-laptop", "me", "join", 0);
        t.presence("dm", "bob-phone", "bob", "join", 1000);
        assertTrue(said.isEmpty());
    }

    @Test
    public void unansweredItRingsOutOnceAndNotAgainForTheSameCall() {
        t.presence("dm", "bob-phone", "bob", "join", 0);
        for (long now = 0; now < RingTracker.RING_MS; now += 3000) {
            t.presence("dm", "bob-phone", "bob", "join", now);
            t.tick(now);
        }
        t.presence("dm", "bob-phone", "bob", "join", RingTracker.RING_MS);
        t.tick(RingTracker.RING_MS);
        assertEquals("stop dm missed", last());
        t.presence("dm", "bob-phone", "bob", "join", RingTracker.RING_MS + 3000);
        t.tick(RingTracker.RING_MS + 3000);
        assertEquals(2, said.size());
    }

    @Test
    public void declinedOrAnsweredHereStopsWithoutRingingAgain() {
        t.presence("dm", "bob-phone", "bob", "join", 0);
        t.settle("dm", "declined", 0);
        assertEquals("stop dm declined", last());
        t.presence("dm", "bob-phone", "bob", "join", 3000);
        assertEquals(2, said.size());
        // Settling twice says nothing more.
        t.settle("dm", "declined", 0);
        assertEquals(2, said.size());
    }

    @Test
    public void theCallerIsWhoeverWasThereFirst() {
        t.presence("g", "carol-phone", "carol", "join", 0);
        assertEquals("ring g carol", last());
        t.presence("g", "bob-phone", "bob", "join", 500);
        t.presence("g", "carol-phone", "carol", "join", 3000);
        // Still one ring, still carol's.
        assertEquals(1, said.size());
    }

    @Test
    public void nothingRingsBeforeWeKnowWhoWeAre() {
        t.setSelf("");
        t.presence("dm", "bob-phone", "bob", "join", 0);
        assertTrue(said.isEmpty());
    }

    @Test
    public void otherActionsAreNotPresence() {
        t.presence("dm", "bob-phone", "bob", "sfx", 0);
        t.presence("dm", "bob-phone", "bob", "peek", 0);
        assertTrue(said.isEmpty());
    }

    // Rings and hangs up, n times, starting at t0 and 20 s apart.
    private long hammer(String ch, long t0, int n) {
        long now = t0;
        for (int i = 0; i < n; i++) {
            t.presence(ch, "bob-phone", "bob-fpr", "join", now);
            t.presence(ch, "bob-phone", "bob-fpr", "leave", now + 5_000);
            now += 20_000;
        }
        return now;
    }

    @Test
    public void twoUnansweredRingsInTwoMinutesSilenceTheNextForFiveMinutes() {
        long now = hammer("dm", 0, 2);
        assertEquals("ring dm bob-fpr", said.get(0));
        assertEquals("ring dm bob-fpr", said.get(2));
        // The third, within five minutes of the second ending: shown, silent.
        t.presence("dm", "bob-phone", "bob-fpr", "join", now);
        assertEquals("quiet dm bob-fpr", last());
        t.presence("dm", "bob-phone", "bob-fpr", "leave", now + 1_000);
        // Five minutes after the cool-down began, a ring sounds again.
        // (the quiet ring that ended at now + 1 s carried the cool-down on)
        long later = now + 1_000 + RingTracker.COOL_MS + 1;
        t.presence("dm", "bob-phone", "bob-fpr", "join", later);
        assertEquals("ring dm bob-fpr", last());
    }

    @Test
    public void ringsFarApartDoNotCoolAndOtherDmsAreUntouched() {
        t.presence("dm", "bob-phone", "bob-fpr", "join", 0);
        t.presence("dm", "bob-phone", "bob-fpr", "leave", 5_000);
        long far = 5_000 + RingTracker.COOL_WINDOW_MS + 10_000;
        t.presence("dm", "bob-phone", "bob-fpr", "join", far);
        t.presence("dm", "bob-phone", "bob-fpr", "leave", far + 5_000);
        t.presence("dm", "bob-phone", "bob-fpr", "join", far + 20_000);
        // Only the second and third ended close together: the fourth would be quiet, the third is not.
        assertEquals("ring dm bob-fpr", last());
        hammer("dm2", 0, 2);
        t.presence("other", "carol-phone", "carol-fpr", "join", 50_000);
        assertEquals("ring other carol-fpr", last());
    }

    @Test
    public void anAnsweredRingDoesNotCountTowardsTheCoolDown() {
        t.presence("dm", "bob-phone", "bob-fpr", "join", 0);
        t.settle("dm", "answered", 2_000);
        t.presence("dm", "bob-phone", "bob-fpr", "leave", 60_000);
        t.presence("dm", "bob-phone", "bob-fpr", "join", 70_000);
        t.presence("dm", "bob-phone", "bob-fpr", "leave", 75_000);
        t.presence("dm", "bob-phone", "bob-fpr", "join", 80_000);
        assertEquals("ring dm bob-fpr", last());
    }

    /** The rings NativeRing would let sound: the tracker's, through the DM levels. */
    private List<String> heard(String dmDefault, String silentDm) {
        AlertRules.Levels levels = new AlertRules.Levels(dmDefault, Collections.emptySet(), Collections.emptySet(),
            Collections.singleton(silentDm));
        List<String> rang = new ArrayList<>();
        RingTracker rt = new RingTracker(new RingTracker.Out() {
            @Override
            public void ring(String ch, String caller, boolean quiet) {
                if (AlertRules.mayRing(false, levels.of(ch))) rang.add(ch);
            }

            @Override
            public void stop(String ch, String why) {}
        });
        rt.setSelf("me");
        rt.presence("dm", "bob-phone", "bob", "join", 0);
        rt.presence("silent-dm", "carol-phone", "carol", "join", 0);
        return rang;
    }

    @Test
    public void aDefaultOfOnlyMentionsStillRingsAndNothingDoesNot() {
        assertEquals(Collections.singletonList("dm"), heard("all", "silent-dm"));
        assertEquals(Collections.singletonList("dm"), heard("mentions", "silent-dm"));
        assertEquals(Collections.emptyList(), heard("none", "silent-dm"));
    }
}
