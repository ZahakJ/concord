package app.concord.mobile;

import static org.junit.Assert.assertEquals;
import static org.junit.Assert.assertNull;

import java.util.Arrays;
import java.util.List;

import org.junit.Test;

/**
 * A headset connected during a call takes the call; the one carrying it
 * leaving puts the call back where it was. The owner plugged a headset into a
 * call and Concord kept talking through the phone.
 */
public class AudioRoutePolicyTest {
    private static List<String> l(String... s) {
        return Arrays.asList(s);
    }

    @Test
    public void aCallStartsOnAConnectedHeadset() {
        assertEquals("bluetooth", AudioRoutePolicy.initial(l("earpiece", "speaker", "headset", "bluetooth")));
        assertEquals("headset", AudioRoutePolicy.initial(l("earpiece", "speaker", "headset")));
        assertEquals("earpiece", AudioRoutePolicy.initial(l("earpiece", "speaker")));
        // A tablet: no earpiece at all.
        assertEquals("speaker", AudioRoutePolicy.initial(l("speaker")));
    }

    @Test
    public void aHeadsetConnectingMidCallTakesIt() {
        assertEquals("headset", AudioRoutePolicy.onAdded("earpiece", "headset"));
        assertEquals("headset", AudioRoutePolicy.onAdded("speaker", "headset"));
        assertEquals("bluetooth", AudioRoutePolicy.onAdded("earpiece", "bluetooth"));
        // The newest headset wins, as on a phone's own dialer.
        assertEquals("bluetooth", AudioRoutePolicy.onAdded("headset", "bluetooth"));
        // Already there, or not something you wear: stay.
        assertNull(AudioRoutePolicy.onAdded("headset", "headset"));
        assertNull(AudioRoutePolicy.onAdded("earpiece", "speaker"));
    }

    @Test
    public void theHeadsetLeavingPutsTheCallBack() {
        assertEquals("earpiece", AudioRoutePolicy.onRemoved("headset", "headset", l("earpiece", "speaker"), "earpiece"));
        // On the loudspeaker before the headset: back on the loudspeaker.
        assertEquals("speaker", AudioRoutePolicy.onRemoved("headset", "headset", l("earpiece", "speaker"), "speaker"));
        // Another headset still connected carries on.
        assertEquals("bluetooth",
            AudioRoutePolicy.onRemoved("headset", "headset", l("earpiece", "speaker", "bluetooth"), "earpiece"));
        // Something not carrying the call left: stay.
        assertNull(AudioRoutePolicy.onRemoved("earpiece", "bluetooth", l("earpiece", "speaker"), null));
        // No earpiece to go back to.
        assertEquals("speaker", AudioRoutePolicy.onRemoved("bluetooth", "bluetooth", l("speaker"), "earpiece"));
    }
}
