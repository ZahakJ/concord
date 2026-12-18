package app.concord.mobile;

/**
 * The decisions behind a call that outlives the screen (0.69), kept free of
 * Android types so they are unit-tested (CallPolicyTest).
 *
 * "Keep calls going in the background" is a page setting the page pushes here
 * with every call (ConcordCorePlugin.startCallService / updateCallService).
 * On, a call keeps both directions of audio with Concord in the background or
 * the screen off; the ongoing notification says so and carries Mute and Hang
 * up. Off, leaving Concord ends the call, so it never runs where nobody can
 * see it.
 */
final class CallPolicy {
    static final String ACTION_HANGUP = "app.concord.mobile.CALL_HANGUP";
    static final String ACTION_MUTE = "app.concord.mobile.CALL_MUTE";

    static final int NONE = 0;
    static final int KEEP = 1;
    static final int END = 2;

    private CallPolicy() {}

    /** Concord left the screen (onStop: another app, Home, or screen off). */
    static int onAppStopped(boolean callActive, boolean background) {
        if (!callActive) return NONE;
        return background ? KEEP : END;
    }

    /**
     * The WebView's renderer runs WebRTC. By default its priority is waived
     * while the WebView is not visible, which lets Android freeze or kill it
     * in the background, mic service or not. A call the user chose to keep
     * holds it at "important" until the call ends.
     */
    static boolean holdRendererImportant(boolean callActive, boolean background) {
        return callActive && background;
    }

    /**
     * Android 14+ throws on a microphone foreground service started from the
     * background or without RECORD_AUDIO, and a startForegroundService that
     * never reaches startForeground kills the app. Concord starts the service
     * only where it is allowed (a listen-only call without the mic permission
     * goes without it).
     */
    static boolean canStartMicService(boolean visible, boolean micGranted) {
        return visible && micGranted;
    }

    static boolean isAction(String action) {
        return ACTION_HANGUP.equals(action) || ACTION_MUTE.equals(action);
    }

    // The tray shows on the lock screen: no name, no message, just the call.
    static String title() {
        return "Concord call";
    }

    static String text(boolean muted) {
        return muted ? "Muted · tap to return" : "Ongoing call · tap to return";
    }

    static String muteLabel(boolean muted) {
        return muted ? "Unmute" : "Mute";
    }
}
