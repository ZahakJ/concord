package app.concord.mobile;

import static org.junit.Assert.assertEquals;
import static org.junit.Assert.assertFalse;
import static org.junit.Assert.assertTrue;

import java.util.ArrayList;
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
            public void ring(String ch, String caller) {
                said.add("ring " + ch + " " + caller);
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
        t.settle("dm", "declined");
        assertEquals("stop dm declined", last());
        t.presence("dm", "bob-phone", "bob", "join", 3000);
        assertEquals(2, said.size());
        // Settling twice says nothing more.
        t.settle("dm", "declined");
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
}
