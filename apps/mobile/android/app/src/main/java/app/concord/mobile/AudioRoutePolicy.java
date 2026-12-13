package app.concord.mobile;

import java.util.Collection;

/**
 * Where a call's sound goes when hardware comes and goes, kept free of the
 * Android framework so it is unit tested on the JVM (AudioRoutePolicyTest).
 *
 * Routes are the strings lib/devices.js knows: "earpiece", "speaker",
 * "headset" (wired or USB) and "bluetooth" (SCO or LE audio). The rules are a
 * phone app's:
 *
 *   - A call starts on a connected headset if there is one (Bluetooth first,
 *     as Android's own dialer does), else on the earpiece.
 *   - A headset that connects mid-call takes the call over.
 *   - The headset carrying the call leaving puts the call back where it was
 *     before that headset took it, or on another headset still connected.
 */
final class AudioRoutePolicy {
    private AudioRoutePolicy() {}

    static final String EARPIECE = "earpiece";
    static final String SPEAKER = "speaker";
    static final String HEADSET = "headset";
    static final String BLUETOOTH = "bluetooth";

    static boolean worn(String route) {
        return HEADSET.equals(route) || BLUETOOTH.equals(route);
    }

    /** The route a call starts on, given what is connected. */
    static String initial(Collection<String> available) {
        if (available.contains(BLUETOOTH)) return BLUETOOTH;
        if (available.contains(HEADSET)) return HEADSET;
        return available.contains(EARPIECE) ? EARPIECE : SPEAKER;
    }

    /** A device of kind `added` connected: the route to move to, or null to stay. */
    static String onAdded(String current, String added) {
        if (!worn(added) || added.equals(current)) return null;
        return added;
    }

    /**
     * A device of kind `removed` disconnected. `remaining` is what is still
     * connected; `before` is where the call was before a headset took it.
     * Returns the route to move to, or null to stay.
     */
    static String onRemoved(String current, String removed, Collection<String> remaining, String before) {
        if (!removed.equals(current) || remaining.contains(removed)) return null;
        for (String r : new String[] {BLUETOOTH, HEADSET}) {
            if (remaining.contains(r)) return r;
        }
        if (before != null && !worn(before) && (remaining.contains(before) || SPEAKER.equals(before))) return before;
        return remaining.contains(EARPIECE) ? EARPIECE : SPEAKER;
    }
}
