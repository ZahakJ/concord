package app.concord.mobile;

import static org.junit.Assert.assertEquals;
import static org.junit.Assert.assertFalse;
import static org.junit.Assert.assertTrue;

import org.junit.Test;

/**
 * What a live call does when Concord leaves the screen (0.69): it keeps going
 * with "Keep calls going in the background" on, and ends with it off. The mic
 * service starts only where Android 14+ lets it, so it can never crash the app.
 */
public class CallPolicyTest {
    @Test
    public void leavingTheScreenKeepsOrEndsTheCall() {
        assertEquals(CallPolicy.KEEP, CallPolicy.onAppStopped(true, true));
        assertEquals(CallPolicy.END, CallPolicy.onAppStopped(true, false));
        // No call: nothing to keep or end, whatever the setting.
        assertEquals(CallPolicy.NONE, CallPolicy.onAppStopped(false, true));
        assertEquals(CallPolicy.NONE, CallPolicy.onAppStopped(false, false));
    }

    @Test
    public void theRendererStaysImportantOnlyForABackgroundCall() {
        assertTrue(CallPolicy.holdRendererImportant(true, true));
        assertFalse(CallPolicy.holdRendererImportant(true, false));
        assertFalse(CallPolicy.holdRendererImportant(false, true));
        assertFalse(CallPolicy.holdRendererImportant(false, false));
    }

    @Test
    public void theMicServiceStartsOnlyOnScreenWithTheMicAllowed() {
        // Android 14+: a microphone FGS from the background, or without
        // RECORD_AUDIO, throws, and a startForegroundService that never reaches
        // startForeground kills the app. Both are refused before the start.
        assertTrue(CallPolicy.canStartMicService(true, true));
        assertFalse(CallPolicy.canStartMicService(false, true));
        assertFalse(CallPolicy.canStartMicService(true, false));
        assertFalse(CallPolicy.canStartMicService(false, false));
    }

    @Test
    public void theNotificationSaysNothingAboutWhoOrWhat() {
        // Title and text name no person and quote no message: the tray is
        // readable on the lock screen.
        assertEquals("Concord call", CallPolicy.title());
        assertEquals("Ongoing call · tap to return", CallPolicy.text(false));
        assertEquals("Muted · tap to return", CallPolicy.text(true));
        assertEquals("Mute", CallPolicy.muteLabel(false));
        assertEquals("Unmute", CallPolicy.muteLabel(true));
    }

    @Test
    public void onlyTheTwoCallActionsAreAccepted() {
        assertTrue(CallPolicy.isAction(CallPolicy.ACTION_HANGUP));
        assertTrue(CallPolicy.isAction(CallPolicy.ACTION_MUTE));
        assertFalse(CallPolicy.isAction(null));
        assertFalse(CallPolicy.isAction("app.concord.mobile.SOMETHING"));
    }
}
