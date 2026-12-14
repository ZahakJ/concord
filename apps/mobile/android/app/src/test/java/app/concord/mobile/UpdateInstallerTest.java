package app.concord.mobile;

import static org.junit.Assert.assertArrayEquals;
import static org.junit.Assert.assertEquals;
import static org.junit.Assert.assertNotNull;
import static org.junit.Assert.assertNull;
import static org.junit.Assert.assertTrue;

import java.io.ByteArrayInputStream;
import java.io.ByteArrayOutputStream;
import java.nio.charset.StandardCharsets;
import java.util.Arrays;
import java.util.Set;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.RobolectricTestRunner;
import org.robolectric.annotation.Config;

// Robolectric for org.json (Staged.parse); everything else here is plain Java.
@RunWith(RobolectricTestRunner.class)
@Config(sdk = 35)
public class UpdateInstallerTest {
    private static final String SELF = "app.concord.mobile";
    private static final String RELEASE = UpdateInstaller.RELEASE_CERT_SHA256;
    private static final String OTHER = UpdateInstaller.sha256("someone else's certificate".getBytes(StandardCharsets.UTF_8));

    private static final byte[] APK = "PK\u0003\u0004 the verified build ".repeat(5000).getBytes(StandardCharsets.UTF_8);
    private static final String APK_SHA = UpdateInstaller.sha256(APK);

    private static String copy(byte[] served, ByteArrayOutputStream out) throws Exception {
        return UpdateInstaller.copyVerified(new ByteArrayInputStream(served), out, APK_SHA, APK.length);
    }

    @Test
    public void theVerifiedBytesGoThroughUnchanged() throws Exception {
        ByteArrayOutputStream out = new ByteArrayOutputStream();
        assertNull(copy(APK, out));
        assertArrayEquals(APK, out.toByteArray());
    }

    @Test
    public void aTamperedApkIsRefused() throws Exception {
        byte[] bad = APK.clone();
        bad[4096] ^= 1;
        assertEquals("The download changed after it was verified.", copy(bad, new ByteArrayOutputStream()));
    }

    @Test
    public void aTruncatedApkIsRefused() throws Exception {
        assertEquals("The download is shorter than the verified build.",
            copy(Arrays.copyOf(APK, APK.length / 2), new ByteArrayOutputStream()));
    }

    @Test
    public void aLongerApkIsRefusedNotCutToFit() throws Exception {
        byte[] longer = Arrays.copyOf(APK, APK.length + 10);
        ByteArrayOutputStream out = new ByteArrayOutputStream();
        assertEquals("The download is larger than the verified build.", copy(longer, out));
        assertTrue("never wrote past the verified size", out.size() <= APK.length);
    }

    @Test
    public void theReleaseBuildPasses() {
        assertNull(UpdateInstaller.vet(SELF, 6913, Set.of(RELEASE), SELF, 6914, Set.of(RELEASE)));
    }

    @Test
    public void aWrongSignerIsRefused() {
        assertNotNull(UpdateInstaller.vet(SELF, 6913, Set.of(RELEASE), SELF, 6914, Set.of(OTHER)));
        // Signed by the release key and another: not the release signer set.
        assertNotNull(UpdateInstaller.vet(SELF, 6913, Set.of(RELEASE), SELF, 6914, Set.of(RELEASE, OTHER)));
        assertNotNull(UpdateInstaller.vet(SELF, 6913, Set.of(RELEASE), SELF, 6914, Set.of()));
    }

    @Test
    public void anInstallSignedByAnotherKeyIsNotUpdated() {
        // A debug build, or a rebuilt copy: the release APK is genuine, but the install is not ours to replace.
        assertNotNull(UpdateInstaller.vet(SELF, 6913, Set.of(OTHER), SELF, 6914, Set.of(RELEASE)));
    }

    @Test
    public void aDowngradeIsRefused() {
        assertNotNull(UpdateInstaller.vet(SELF, 6914, Set.of(RELEASE), SELF, 6913, Set.of(RELEASE)));
        assertNotNull(UpdateInstaller.vet(SELF, 6914, Set.of(RELEASE), SELF, 6914, Set.of(RELEASE)));
    }

    @Test
    public void anotherPackageIsRefused() {
        assertNotNull(UpdateInstaller.vet(SELF, 6913, Set.of(RELEASE), "app.concord.evil", 6914, Set.of(RELEASE)));
    }

    @Test
    public void theStagedRecordIsReadStrictly() {
        String good = "{\"path\":\"/data/x.apk\",\"sha256\":\"" + APK_SHA.toUpperCase() + "\",\"version\":\"v1.3.0\",\"size\":10}";
        UpdateInstaller.Staged s = UpdateInstaller.Staged.parse(good);
        assertNotNull(s);
        assertEquals(APK_SHA, s.sha256);
        assertNull(UpdateInstaller.Staged.parse(""));
        assertNull(UpdateInstaller.Staged.parse("{\"path\":\"/x\",\"sha256\":\"abc\",\"size\":10}"));
        assertNull(UpdateInstaller.Staged.parse("{\"path\":\"/x\",\"sha256\":\"" + APK_SHA + "\",\"size\":0}"));
    }

    @Test
    public void installerStatusesReachThePageAsWords() {
        assertEquals("confirm", UpdateResultReceiver.outcome(android.content.pm.PackageInstaller.STATUS_PENDING_USER_ACTION));
        assertEquals("installed", UpdateResultReceiver.outcome(android.content.pm.PackageInstaller.STATUS_SUCCESS));
        assertEquals("cancelled", UpdateResultReceiver.outcome(android.content.pm.PackageInstaller.STATUS_FAILURE_ABORTED));
        assertEquals("failed", UpdateResultReceiver.outcome(android.content.pm.PackageInstaller.STATUS_FAILURE_STORAGE));
    }
}
