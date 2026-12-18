package app.concord.mobile;

import static org.junit.Assert.assertNotNull;

import androidx.test.ext.junit.runners.AndroidJUnit4;

import org.junit.Test;
import org.junit.runner.RunWith;

/**
 * Capacitor lists every plugin's methods when the bridge starts. A method of
 * PickerPlugin whose signature names an Android 16 class (the embedded photo
 * picker) made that listing throw on Android 15 and older, and the app
 * closed at launch. Run on an API 35 device or emulator.
 */
@RunWith(AndroidJUnit4.class)
public class PickerOnOldAndroidTest {
    @Test
    public void thePluginsMethodsCanBeListedOnThisAndroid() {
        assertNotNull(PickerPlugin.class.getDeclaredMethods());
        assertNotNull(ConcordCorePlugin.class.getDeclaredMethods());
        assertNotNull(CallAudioPlugin.class.getDeclaredMethods());
    }
}
