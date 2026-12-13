package app.concord.mobile;

import static org.junit.Assert.assertEquals;
import static org.junit.Assert.assertNotNull;
import static org.junit.Assert.assertNull;
import static org.junit.Assert.assertTrue;

import android.app.Instrumentation;
import android.app.Notification;
import android.app.NotificationManager;
import android.app.UiAutomation;
import android.content.Context;
import android.content.Intent;
import android.graphics.Bitmap;
import android.os.Build;
import android.os.ParcelFileDescriptor;
import android.service.notification.StatusBarNotification;

import androidx.test.ext.junit.runners.AndroidJUnit4;
import androidx.test.platform.app.InstrumentationRegistry;

import java.io.File;
import java.io.FileOutputStream;
import java.io.InputStream;
import java.util.HashMap;
import java.util.Map;

import org.junit.Test;
import org.junit.runner.RunWith;

/**
 * On a device: the native ring and the ongoing call, as Android draws them.
 * A presence from somebody else in a DM's room, with Concord off screen,
 * posts a CallStyle incoming-call notification; the caller leaving takes it
 * away; on a locked phone the full-screen call screen comes up. The ongoing
 * call's notification is CallStyle too. Screenshots go to the app's external
 * files dir (ring-*.png) for a person to look at.
 */
@RunWith(AndroidJUnit4.class)
public class RingOnDeviceTest {
    private final Instrumentation ins = InstrumentationRegistry.getInstrumentation();
    private final Context ctx = ins.getTargetContext();
    private final UiAutomation ui = ins.getUiAutomation();

    private void sh(String cmd) throws Exception {
        ParcelFileDescriptor pfd = ui.executeShellCommand(cmd);
        try (InputStream in = new ParcelFileDescriptor.AutoCloseInputStream(pfd)) {
            byte[] b = new byte[4096];
            while (in.read(b) > 0) { /* drain */ }
        }
    }

    private void shot(String name) throws Exception {
        Thread.sleep(1200);
        Bitmap bm = ui.takeScreenshot();
        File f = new File(ctx.getExternalFilesDir(null), "ring-" + name + ".png");
        try (FileOutputStream out = new FileOutputStream(f)) {
            bm.compress(Bitmap.CompressFormat.PNG, 100, out);
        }
    }

    private StatusBarNotification ringOf(String ch) {
        NotificationManager nm = (NotificationManager) ctx.getSystemService(Context.NOTIFICATION_SERVICE);
        for (StatusBarNotification s : nm.getActiveNotifications()) {
            if (ch.equals(s.getTag())) return s;
        }
        return null;
    }

    private StatusBarNotification waitRing(String ch, boolean present) throws Exception {
        for (int i = 0; i < 40; i++) {
            StatusBarNotification s = ringOf(ch);
            if ((s != null) == present) return s;
            Thread.sleep(250);
        }
        return ringOf(ch);
    }

    @Test
    public void ringsOffScreenStopsWhenTheCallerGoesAndTakesTheLockScreen() throws Exception {
        String pkg = ctx.getPackageName();
        sh("pm grant " + pkg + " android.permission.POST_NOTIFICATIONS");
        sh("pm grant " + pkg + " android.permission.RECORD_AUDIO");
        sh("input keyevent KEYCODE_WAKEUP");
        sh("wm dismiss-keyguard");
        // The app, then home: Concord is off screen, the native side rings.
        Intent launch = new Intent(ctx, MainActivity.class).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK);
        ctx.startActivity(launch);
        for (int i = 0; i < 40 && NativeRing.get() == null; i++) Thread.sleep(250);
        NativeRing ring = NativeRing.get();
        assertNotNull("the native ring was never attached", ring);

        // The ongoing call, while Concord is on screen (the mic service needs it).
        Thread.sleep(1500);
        ins.runOnMainSync(() -> ConcordCallService.start(ctx, true));
        Thread.sleep(1500);
        sh("cmd statusbar expand-notifications");
        shot("ongoing");
        sh("cmd statusbar collapse");
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
            NotificationManager nm = (NotificationManager) ctx.getSystemService(Context.NOTIFICATION_SERVICE);
            String template = "";
            for (StatusBarNotification s : nm.getActiveNotifications()) {
                if (Notification.CATEGORY_CALL.equals(s.getNotification().category) && s.isOngoing()) {
                    template = s.getNotification().extras.getString(Notification.EXTRA_TEMPLATE, "");
                }
            }
            assertEquals("android.app.Notification$CallStyle", template);
        }
        ins.runOnMainSync(() -> ConcordCallService.stop(ctx));

        sh("input keyevent KEYCODE_HOME");
        Thread.sleep(1500);
        Map<String, String> dms = new HashMap<>();
        dms.put("dm-bob", "Bob");
        ring.learn("me-fpr", dms);

        // Bob calls.
        ring.presence("dm-bob", "bob-phone", "bob-fpr", "join");
        StatusBarNotification s = waitRing("dm-bob", true);
        assertNotNull("no ring was posted", s);
        assertEquals(Notification.CATEGORY_CALL, s.getNotification().category);
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
            assertEquals("android.app.Notification$CallStyle", s.getNotification().extras.getString(Notification.EXTRA_TEMPLATE));
        }
        assertTrue("not insistent", (s.getNotification().flags & Notification.FLAG_INSISTENT) != 0);
        shot("incoming-unlocked");
        sh("cmd statusbar expand-notifications");
        shot("incoming-shade");
        sh("cmd statusbar collapse");

        // Bob hangs up: the ring goes.
        ring.presence("dm-bob", "bob-phone", "bob-fpr", "leave");
        assertNull("the ring outlived the caller", waitRing("dm-bob", false));

        // Locked phone: Bob calls again; the call screen takes the lock screen.
        sh("input keyevent KEYCODE_SLEEP");
        Thread.sleep(1500);
        ring.presence("dm-bob", "bob-phone2", "bob-fpr", "join");
        assertNotNull(waitRing("dm-bob", true));
        Thread.sleep(2500);
        shot("incoming-locked");
        // Answered on another of our devices: the ring stops everywhere here.
        ring.presence("dm-bob", "my-laptop", "me-fpr", "join");
        assertNull("the ring outlived an answer elsewhere", waitRing("dm-bob", false));
        shot("after-elsewhere");
        sh("input keyevent KEYCODE_WAKEUP");
    }
}
