package app.concord.mobile;

import static org.junit.Assert.assertArrayEquals;
import static org.junit.Assert.assertEquals;
import static org.junit.Assert.assertFalse;
import static org.junit.Assert.assertTrue;

import java.io.File;
import java.nio.file.Files;

import org.junit.Test;

/** The upgrade from 0.68.0: what its bridge stored is gone at first start. */
public class RetiredTest {
    @Test
    public void theNamesAre068sOwn() {
        // The exact names 0.68.0 wrote (its UnreadCard, DmOptIn and ConcordCorePlugin).
        assertArrayEquals(new String[] {"concord_cards", "concord_dm"}, Retired.PREFS);
        assertArrayEquals(new String[] {"dm-optin", "dm-signed-out"}, Retired.NO_BACKUP_FILES);
        assertEquals("concord_messages_quiet", Retired.CHANNEL);
    }

    @Test
    public void anOptedInPhoneLosesTheSwitchAndTheMark() throws Exception {
        File dir = Files.createTempDirectory("nobackup").toFile();
        // 0.68.0 with the switch on, after a sign-out: both files, each holding '1'.
        for (String n : new String[] {"dm-optin", "dm-signed-out"}) Files.write(new File(dir, n).toPath(), new byte[] {'1'});
        // App Lock's own wrapper lives in the same directory and must survive.
        File lock = new File(dir, "bio-unlock.bin");
        Files.write(lock.toPath(), new byte[] {'{', '}'});
        assertEquals(2, Retired.deleteFiles(dir));
        assertFalse(new File(dir, "dm-optin").exists());
        assertFalse(new File(dir, "dm-signed-out").exists());
        assertTrue(lock.exists());
        // Idempotent: a second start finds nothing.
        assertEquals(0, Retired.deleteFiles(dir));
        assertEquals(0, Retired.deleteFiles(null));
    }
}
