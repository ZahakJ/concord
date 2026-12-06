package app.concord.mobile;

import static org.junit.Assert.assertEquals;
import static org.junit.Assert.assertFalse;
import static org.junit.Assert.assertNotNull;
import static org.junit.Assert.assertNull;
import static org.junit.Assert.assertTrue;

import android.app.NotificationChannel;
import android.app.NotificationManager;
import android.content.Context;

import java.io.File;
import java.nio.file.Files;

import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.RobolectricTestRunner;
import org.robolectric.RuntimeEnvironment;
import org.robolectric.annotation.Config;

/** Retired.sweep on a phone that ran 0.68.0 with the bridge switched on: the bridge's state goes, App Lock's stays. */
@RunWith(RobolectricTestRunner.class)
@Config(sdk = 35)
public class RetiredSweepTest {
    @Test
    public void anOptedInPhoneIsSweptAndAppLockSurvives() throws Exception {
        Context ctx = RuntimeEnvironment.getApplication();
        // What 0.68.0 wrote: UnreadCard's and DmOptIn's prefs, the switch and the mark, the quiet channel.
        ctx.getSharedPreferences("concord_cards", Context.MODE_PRIVATE).edit().putString("unread", "{\"c\":{\"a\":1}}").commit();
        ctx.getSharedPreferences("concord_dm", Context.MODE_PRIVATE).edit().putLong("reads", 3).commit();
        File nb = ctx.getNoBackupFilesDir();
        Files.write(new File(nb, "dm-optin").toPath(), new byte[] {'1'});
        Files.write(new File(nb, "dm-signed-out").toPath(), new byte[] {'1'});
        NotificationManager nm = (NotificationManager) ctx.getSystemService(Context.NOTIFICATION_SERVICE);
        nm.createNotificationChannel(new NotificationChannel("concord_messages_quiet", "quiet", NotificationManager.IMPORTANCE_LOW));
        // App Lock and Concord's own: must survive.
        ctx.getSharedPreferences("concord.bio", Context.MODE_PRIVATE).edit().putInt("lockWindow", 60).commit();
        File wrapper = new File(nb, "bio-unlock.bin");
        Files.write(wrapper.toPath(), new byte[] {1, 2, 3});
        nm.createNotificationChannel(new NotificationChannel("concord_messages", "Messages", NotificationManager.IMPORTANCE_HIGH));

        Retired.sweep(ctx);

        assertFalse(ctx.getSharedPreferences("concord_cards", Context.MODE_PRIVATE).contains("unread"));
        assertFalse(ctx.getSharedPreferences("concord_dm", Context.MODE_PRIVATE).contains("reads"));
        assertFalse(new File(nb, "dm-optin").exists());
        assertFalse(new File(nb, "dm-signed-out").exists());
        assertNull(nm.getNotificationChannel("concord_messages_quiet"));
        assertEquals(60, ctx.getSharedPreferences("concord.bio", Context.MODE_PRIVATE).getInt("lockWindow", 0));
        assertTrue(wrapper.exists());
        assertNotNull(nm.getNotificationChannel("concord_messages"));

        // A second start, and a fresh install, find nothing and do not throw.
        Retired.sweep(ctx);
        assertTrue(wrapper.exists());
    }
}
