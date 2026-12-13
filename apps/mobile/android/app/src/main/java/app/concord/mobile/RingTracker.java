package app.concord.mobile;

import java.util.ArrayList;
import java.util.HashMap;
import java.util.Iterator;
import java.util.List;
import java.util.Map;

/**
 * Whether a DM call is ringing on this phone, decided from the core's voice
 * presence alone, so a call rings with the page asleep or gone
 * (NativeRing). The rules are the page's (lib/state.svelte.js
 * dmRosterChanged, lib/callflow.js), cut to what a ring needs:
 *
 *  - it rings when somebody else is in a DM's room and no device of ours is;
 *  - it stops when one of our devices joins (answered elsewhere, or here),
 *    when the others are all gone (the caller hung up or gave up), after
 *    RING_MS (missed), or on Answer / Decline;
 *  - a call that one of our devices has been in is ours until the room
 *    empties: the other person still sitting there is not a new ring;
 *  - one ring per call: a call answered, declined or missed does not ring
 *    again until its room has emptied.
 *
 * Presence is a heartbeat; a node not heard for TTL_MS has gone without a
 * goodbye. Pure: no Android, no clock of its own, so it is unit-tested
 * (RingTrackerTest).
 */
final class RingTracker {
    static final long RING_MS = 30_000;
    static final long TTL_MS = 9_000;
    // The cool-down (review R2): two rings in a DM that ended unanswered
    // within COOL_WINDOW_MS of each other make that DM's rings silent for
    // COOL_MS, so one caller cannot keep a phone ringing on a loop.
    static final long COOL_WINDOW_MS = 120_000;
    static final long COOL_MS = 300_000;

    interface Out {
        /** Start ringing for channel; caller is the fingerprint who rang; quiet: show it, make no sound. */
        void ring(String channelId, String callerFpr, boolean quiet);

        /** Stop ringing for channel. why: elsewhere | gone | missed | answered | declined */
        void stop(String channelId, String why);
    }

    private static final class Peer {
        final String fpr;
        final long since;
        long heard;

        Peer(String fpr, long heard) {
            this.fpr = fpr;
            this.since = heard;
            this.heard = heard;
        }
    }

    private static final class Room {
        final Map<String, Peer> peers = new HashMap<>();
        boolean ours;
        boolean done;
        boolean ringing;
        long ringSince;
        String caller = "";
    }

    private final Out out;
    private final Map<String, Room> rooms = new HashMap<>();
    // Per DM, outliving its room: when its last unanswered ring ended, and
    // until when its rings are quiet.
    private final Map<String, long[]> cool = new HashMap<>();
    private String self = "";

    RingTracker(Out out) {
        this.out = out;
    }

    synchronized void setSelf(String fpr) {
        self = fpr == null ? "" : fpr;
    }

    synchronized boolean ringing(String channelId) {
        Room r = rooms.get(channelId);
        return r != null && r.ringing;
    }

    /** One presence: action join (also every heartbeat) or leave. */
    synchronized void presence(String channelId, String from, String fpr, String action, long now) {
        if (channelId == null || channelId.isEmpty() || from == null || from.isEmpty() || self.isEmpty()) return;
        Room r = rooms.get(channelId);
        if ("join".equals(action)) {
            if (r == null) {
                if (rooms.size() >= 256) return; // bounded against a flood of rooms
                r = new Room();
                rooms.put(channelId, r);
            }
            Peer p = r.peers.get(from);
            if (p == null) {
                if (r.peers.size() >= 64) return;
                r.peers.put(from, new Peer(fpr == null ? "" : fpr, now));
            } else {
                p.heard = now;
            }
        } else if ("leave".equals(action)) {
            if (r == null) return;
            r.peers.remove(from);
        } else {
            return;
        }
        decide(channelId, r, now);
    }

    /** The clock: drops the silent, and rings out. Call every second or so. */
    synchronized void tick(long now) {
        List<String> chans = new ArrayList<>(rooms.keySet());
        for (String ch : chans) {
            Room r = rooms.get(ch);
            boolean dropped = false;
            for (Iterator<Peer> it = r.peers.values().iterator(); it.hasNext(); ) {
                if (now - it.next().heard >= TTL_MS) {
                    it.remove();
                    dropped = true;
                }
            }
            if (r.ringing && now - r.ringSince >= RING_MS) {
                r.ringing = false;
                r.done = true;
                stopped(ch, "missed", now);
            }
            if (dropped) decide(ch, r, now);
        }
    }

    /** Answered or declined on this phone: stop, and do not ring this call again. */
    synchronized void settle(String channelId, String why, long now) {
        Room r = rooms.get(channelId);
        if (r == null) return;
        r.done = true;
        if (r.ringing) {
            r.ringing = false;
            stopped(channelId, why, now);
        }
    }

    /** Whether anything is left to watch the clock for. */
    synchronized boolean idle() {
        return rooms.isEmpty();
    }

    private void stopped(String ch, String why, long now) {
        if ("missed".equals(why) || "gone".equals(why) || "declined".equals(why)) {
            long[] c = cool.get(ch);
            if (c == null) {
                if (cool.size() >= 256) cool.clear();
                c = new long[] {Long.MIN_VALUE / 2, 0};
                cool.put(ch, c);
            }
            if (now - c[0] <= COOL_WINDOW_MS) c[1] = now + COOL_MS;
            c[0] = now;
        }
        out.stop(ch, why);
    }

    /** Whether channelId's rings are in their cool-down now. */
    synchronized boolean cooling(String channelId, long now) {
        long[] c = cool.get(channelId);
        return c != null && now < c[1];
    }

    private void decide(String ch, Room r, long now) {
        boolean selfIn = false;
        String caller = "";
        long first = Long.MAX_VALUE;
        int others = 0;
        for (Peer p : r.peers.values()) {
            if (self.equals(p.fpr)) {
                selfIn = true;
            } else {
                others++;
                // The caller: whoever of the others was in the room first.
                if (p.since < first) {
                    first = p.since;
                    caller = p.fpr;
                }
            }
        }
        if (others == 0) {
            if (r.ringing) {
                r.ringing = false;
                stopped(ch, "gone", now);
            }
            if (r.peers.isEmpty()) rooms.remove(ch); // an empty room forgets the call
            else {
                r.done = false;
                r.ours = selfIn;
            }
            return;
        }
        if (selfIn) {
            r.ours = true;
            if (r.ringing) {
                r.ringing = false;
                stopped(ch, "elsewhere", now);
            }
            return;
        }
        if (r.ringing || r.ours || r.done) return;
        r.ringing = true;
        r.ringSince = now;
        r.caller = caller;
        out.ring(ch, caller, cooling(ch, now));
    }
}
