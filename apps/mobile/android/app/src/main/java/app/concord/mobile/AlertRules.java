package app.concord.mobile;

import java.util.Collections;
import java.util.Set;

/**
 * The two decisions behind a message notification, kept free of Android types
 * so a plain JVM unit test can hold them to their word.
 */
final class AlertRules {
    private AlertRules() {}

    /**
     * How long a conversation's tray entry stays quiet after it last sounded.
     * Inside it, a new message updates the entry without a sound or a second
     * heads-up, so a burst in one conversation is one sound, not one per line.
     * The same pace the app gives a busy channel in the foreground
     * (lib/notifs.js CHATTER_GAP_MS).
     */
    static final long ALERT_GAP_MS = 10_000;

    /** Should this post sound, given when the conversation last sounded (null: never)? */
    static boolean shouldAlert(Long lastAlertAt, long now) {
        return lastAlertAt == null || now - lastAlertAt >= ALERT_GAP_MS;
    }

    /**
     * The levels of direct messages, as the page last sent them
     * (ConcordCorePlugin.setNotifyPolicy): the default, and the channels at
     * another level. A channel in no set is at the default, which is how a DM
     * opened since then gets its level.
     */
    static final class Levels {
        private final String dmDefault;
        private final Set<String> loud;
        private final Set<String> quiet;
        private final Set<String> silent;

        Levels(String dmDefault, Set<String> loud, Set<String> quiet, Set<String> silent) {
            this.dmDefault = dmDefault;
            this.loud = loud;
            this.quiet = quiet;
            this.silent = silent;
        }

        /**
         * What NotifyPolicy has stored. With no default there, it was saved by a
         * version that kept "Nothing" and "Only @mentions" in one `quiet` set:
         * until the page sends its levels, all of those stay fully silent, as
         * they were. Nothing stored at all is "all".
         */
        static Levels stored(String dmDefault, Set<String> loud, Set<String> quiet, Set<String> silent) {
            if (dmDefault == null) return new Levels("all", loud, Collections.emptySet(), quiet);
            return new Levels(dmDefault, loud, quiet, silent);
        }

        /** "all", "mentions" or "none", the ids of lib/notifs.js. */
        String of(String channelId) {
            if (silent.contains(channelId)) return "none";
            if (quiet.contains(channelId)) return "mentions";
            if (loud.contains(channelId)) return "all";
            return dmDefault;
        }
    }

    /**
     * May the native side post a message in a DM at this level? Not at
     * "mentions" either: a mention is something this side cannot judge, so
     * those are left to the page.
     */
    static boolean mayPost(boolean dnd, String level) {
        return !dnd && !"none".equals(level) && !"mentions".equals(level);
    }

    /**
     * May the native side ring for a call in a DM at this level? Only "none"
     * silences a call: "mentions" is about messages.
     */
    static boolean mayRing(boolean dnd, String level) {
        return !dnd && !"none".equals(level);
    }
}
