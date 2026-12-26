package app.concord.mobile;

import static org.junit.Assert.assertEquals;
import static org.junit.Assert.assertFalse;
import static org.junit.Assert.assertTrue;

import android.content.ContentProvider;
import android.content.ContentValues;
import android.content.Context;
import android.database.Cursor;
import android.database.MatrixCursor;
import android.net.Uri;
import android.provider.OpenableColumns;

import com.getcapacitor.JSObject;

import java.io.File;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.util.LinkedHashMap;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicReference;

import org.json.JSONArray;
import org.junit.After;
import org.junit.Before;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.Robolectric;
import org.robolectric.RobolectricTestRunner;
import org.robolectric.RuntimeEnvironment;
import org.robolectric.annotation.Config;

/**
 * A share held for a tap outlives the process that took it: written to disk,
 * read back at the next load, offered to the page again while its URI still
 * reads, and reported once as expired when it does not.
 */
@RunWith(RobolectricTestRunner.class)
@Config(sdk = 35)
public class ShareHeldTest {
    /**
     * A gallery as this app sees it: trip.mp4 answers, quiet.mp4 answers no
     * query but opens (some providers do), and anything under /denied/ is
     * refused as a revoked grant is.
     */
    public static class Gallery extends ContentProvider {
        @Override public boolean onCreate() { return true; }
        @Override public Cursor query(Uri uri, String[] p, String s, String[] a, String o) {
            if (uri.getPath().contains("/denied/")) throw new SecurityException("no grant");
            MatrixCursor c = new MatrixCursor(new String[] {OpenableColumns.DISPLAY_NAME});
            if (uri.getPath().endsWith("trip.mp4")) c.addRow(new Object[] {"trip.mp4"});
            return c;
        }
        @Override public android.content.res.AssetFileDescriptor openAssetFile(Uri uri, String mode) throws java.io.FileNotFoundException {
            if (uri.getPath().contains("/denied/")) throw new SecurityException("no grant");
            if (!uri.getPath().endsWith("quiet.mp4")) throw new java.io.FileNotFoundException();
            try {
                File f = File.createTempFile("quiet", ".mp4");
                return new android.content.res.AssetFileDescriptor(android.os.ParcelFileDescriptor.open(f, android.os.ParcelFileDescriptor.MODE_READ_ONLY), 0, f.length());
            } catch (java.io.IOException e) {
                throw new java.io.FileNotFoundException();
            }
        }
        @Override public String getType(Uri uri) { return "video/mp4"; }
        @Override public Uri insert(Uri uri, ContentValues v) { return null; }
        @Override public int delete(Uri uri, String s, String[] a) { return 0; }
        @Override public int update(Uri uri, ContentValues v, String s, String[] a) { return 0; }
    }

    private java.util.function.Supplier<String> accountWas;

    /**
     * There is no core here; unless a test says otherwise, the device is one
     * the core says has no account yet.
     */
    @Before
    public void noAccountYet() {
        accountWas = ShareIntake.accountNow;
        ShareIntake.accountNow = () -> "";
    }

    @After
    public void restoreAccount() {
        ShareIntake.accountNow = accountWas;
    }

    private static final String KEPT = "0123456789abcdef0123456789abcdef";
    private static final String LOST = "fedcba9876543210fedcba9876543210";

    @Test
    public void aHeldShareComesBackAfterARestartOrIsSaidToHaveExpired() throws Exception {
        Robolectric.setupContentProvider(Gallery.class, "test.gallery");
        Context ctx = RuntimeEnvironment.getApplication();
        ShareIntake.forgetForTest();
        // What the last process wrote: one share whose URI still reads, one
        // from a provider that no longer answers this app (its grant went
        // with the process).
        LinkedHashMap<String, ShareIntake.Held> before = new LinkedHashMap<>();
        before.put(KEPT, new ShareIntake.Held(Uri.parse("content://test.gallery/video/trip.mp4"), "video/*", "trip.mp4", "video/mp4", 3L << 30));
        before.put(LOST, new ShareIntake.Held(Uri.parse("content://test.gallery/denied/clip.mp4"), "video/*", "clip.mp4", "video/mp4", 2L << 30));
        File f = new File(ctx.getNoBackupFilesDir(), ShareIntake.HELD_FILE);
        Files.write(f.toPath(), ShareIntake.encodeHeld(before).getBytes(StandardCharsets.UTF_8));

        ShareIntake.loadHeld(ctx);
        JSObject first = held(ctx);
        JSONArray files = first.getJSONArray("files");
        JSONArray expired = first.getJSONArray("expired");
        assertEquals(1, files.length());
        assertEquals(KEPT, files.getJSONObject(0).getString("deferred"));
        assertEquals("trip.mp4", files.getJSONObject(0).getString("name"));
        assertEquals(3L << 30, files.getJSONObject(0).getLong("size"));
        assertEquals(1, expired.length());
        assertEquals("clip.mp4", expired.getJSONObject(0).getString("name"));

        // Said once: the expired share is forgotten, on disk too.
        JSObject second = held(ctx);
        assertEquals(1, second.getJSONArray("files").length());
        assertEquals(0, second.getJSONArray("expired").length());
        String disk = new String(Files.readAllBytes(f.toPath()), StandardCharsets.UTF_8);
        assertTrue(disk.contains(KEPT));
        assertFalse(disk.contains(LOST));

        // Removing the chip forgets the URI; with nothing held the file goes.
        ShareIntake.dropDeferred(KEPT);
        assertEquals(0, held(ctx).getJSONArray("files").length());
        assertFalse(f.exists());
    }

    @Test
    public void whatIsHeldIsWrittenAsItIsHeldAndReadByTheNextProcess() throws Exception {
        Robolectric.setupContentProvider(Gallery.class, "test.gallery");
        Context ctx = RuntimeEnvironment.getApplication();
        ShareIntake.forgetForTest();
        ShareIntake.loadHeld(ctx);
        // A provider that answers no query but opens the file still reads.
        String token = ShareIntake.deferred(Uri.parse("content://test.gallery/video/quiet.mp4"), "video/mp4", "quiet.mp4", "video/mp4", -1).getString("deferred");
        File f = new File(ctx.getNoBackupFilesDir(), ShareIntake.HELD_FILE);
        assertTrue(new String(Files.readAllBytes(f.toPath()), StandardCharsets.UTF_8).contains(token));

        // The next process: an empty map, the file read back at load.
        ShareIntake.forgetForTest();
        ShareIntake.loadHeld(ctx);
        JSObject r = held(ctx);
        assertEquals(1, r.getJSONArray("files").length());
        assertEquals(token, r.getJSONArray("files").getJSONObject(0).getString("deferred"));
        assertEquals(0, r.getJSONArray("expired").length());

        // A second load in the same process (the renderer died) reads nothing
        // back: a share dropped since stays dropped.
        ShareIntake.dropDeferred(token);
        ShareIntake.loadHeld(ctx);
        assertEquals(0, held(ctx).getJSONArray("files").length());

        // Signing out forgets everything, on disk too.
        ShareIntake.deferred(Uri.parse("content://test.gallery/video/trip.mp4"), "video/mp4", "trip.mp4", "video/mp4", 1L << 30);
        assertTrue(f.exists());
        ShareIntake.clearHeld();
        assertFalse(f.exists());
        ShareIntake.forgetForTest();
        ShareIntake.loadHeld(ctx);
        assertEquals(0, held(ctx).getJSONArray("files").length());
    }

    /**
     * A held share's chip goes back to the conversation it was in, not the
     * one open after the restart: the native side keeps which, and says so.
     */
    @Test
    public void aHeldShareKeepsTheConversationItsChipWasIn() throws Exception {
        Robolectric.setupContentProvider(Gallery.class, "test.gallery");
        Context ctx = RuntimeEnvironment.getApplication();
        ShareIntake.forgetForTest();
        File f = new File(ctx.getNoBackupFilesDir(), ShareIntake.HELD_FILE);
        // What a process wrote after the page placed the chip.
        String raw = "[{\"token\":\"" + KEPT + "\",\"uri\":\"content://test.gallery/video/trip.mp4\","
            + "\"intentType\":\"video/*\",\"name\":\"trip.mp4\",\"type\":\"video/mp4\",\"size\":1,"
            + "\"channel\":\"c-family\"}]";
        Files.write(f.toPath(), raw.getBytes(StandardCharsets.UTF_8));
        ShareIntake.loadHeld(ctx);
        JSONArray files = held(ctx).getJSONArray("files");
        assertEquals(1, files.length());
        assertEquals("c-family", files.getJSONObject(0).optString("channel"));
        ShareIntake.clearHeld();
    }

    @Test
    public void placingAChipIsWrittenForTheNextProcess() throws Exception {
        Robolectric.setupContentProvider(Gallery.class, "test.gallery");
        Context ctx = RuntimeEnvironment.getApplication();
        ShareIntake.forgetForTest();
        ShareIntake.loadHeld(ctx);
        String token = ShareIntake.deferred(Uri.parse("content://test.gallery/video/trip.mp4"), "video/*", "trip.mp4", "video/mp4", 1).getString("deferred");
        String other = ShareIntake.deferred(Uri.parse("content://test.gallery/video/quiet.mp4"), "video/*", "quiet.mp4", "video/mp4", 1).getString("deferred");
        ShareIntake.placeDeferred(token, "c-family", ALICE);
        ShareIntake.placeDeferred(other, "../not an id", ALICE);
        ShareIntake.placeDeferred("ffffffffffffffffffffffffffffffff", "c-family", ALICE);

        ShareIntake.forgetForTest();
        ShareIntake.loadHeld(ctx);
        JSONArray files = held(ctx).getJSONArray("files");
        assertEquals(2, files.length());
        // Placing keeps the order (the oldest still goes first when full).
        assertEquals(token, files.getJSONObject(0).getString("deferred"));
        assertEquals("c-family", files.getJSONObject(0).optString("channel"));
        assertFalse(files.getJSONObject(1).has("channel"));
        ShareIntake.clearHeld();
    }

    private static final String ALICE = "XKK7 7JDA MNJY SE2O";
    private static final String BOB = "NWBS WDNO 7TEC 3X6X";

    /**
     * A device unlinked or erased while the page was not there to hear it
     * keeps its held file; the next account on the phone must not be shown
     * the last one's shares, not even by name as expired.
     */
    @Test
    public void anotherAccountIsNeverOfferedTheLastOnesShares() throws Exception {
        Robolectric.setupContentProvider(Gallery.class, "test.gallery");
        Context ctx = RuntimeEnvironment.getApplication();
        ShareIntake.forgetForTest();
        ShareIntake.loadHeld(ctx);
        String token = ShareIntake.deferred(Uri.parse("content://test.gallery/video/trip.mp4"), "video/*", "trip.mp4", "video/mp4", 1).getString("deferred");
        ShareIntake.placeDeferred(token, "c-family", ALICE);

        ShareIntake.forgetForTest();
        ShareIntake.loadHeld(ctx);
        JSObject r = held(ctx, BOB);
        assertEquals(0, r.getJSONArray("files").length());
        assertEquals(0, r.getJSONArray("expired").length());
        File f = new File(ctx.getNoBackupFilesDir(), ShareIntake.HELD_FILE);
        assertFalse(f.exists());
        assertEquals(0, held(ctx, ALICE).getJSONArray("files").length());
    }

    /**
     * A share that arrived and was never put into a tray (the app was closed
     * before the page took it) is the account's that was on the phone when
     * it came: an unlink or erase before the next start must not hand it to
     * the next account, which it did when only placing a chip recorded one.
     */
    @Test
    public void aShareNeverPlacedIsStillTheAccountsItWasSharedTo() throws Exception {
        Robolectric.setupContentProvider(Gallery.class, "test.gallery");
        Context ctx = RuntimeEnvironment.getApplication();
        ShareIntake.forgetForTest();
        ShareIntake.loadHeld(ctx);
        java.util.function.Supplier<String> was = ShareIntake.accountNow;
        try {
            ShareIntake.accountNow = () -> ALICE;
            ShareIntake.deferred(Uri.parse("content://test.gallery/video/trip.mp4"), "video/*", "trip.mp4", "video/mp4", 1);
            ShareIntake.accountNow = () -> "";
            ShareIntake.deferred(Uri.parse("content://test.gallery/video/quiet.mp4"), "video/*", "quiet.mp4", "video/mp4", 1);
        } finally {
            ShareIntake.accountNow = was;
        }

        ShareIntake.forgetForTest();
        ShareIntake.loadHeld(ctx);
        JSONArray files = held(ctx, BOB).getJSONArray("files");
        // Shared with no account on the phone: whoever sets one up may have it.
        assertEquals(1, files.length());
        assertEquals("quiet.mp4", files.getJSONObject(0).getString("name"));
        // And Alice's is forgotten, not kept for her.
        JSONArray left = held(ctx, ALICE).getJSONArray("files");
        assertEquals(1, left.length());
        assertEquals("quiet.mp4", left.getJSONObject(0).getString("name"));
        ShareIntake.clearHeld();
    }

    /**
     * A share that arrives while no core is running cannot be told whose it
     * is. It was recorded as nobody's, which any account set up next could
     * take; now it waits, offered to nobody, until a core names the account
     * on the device, and is that account's from then on, across a restart.
     */
    @Test
    public void aShareThatArrivesWithNoCoreIsTheAccountsTheCoreNames() throws Exception {
        Robolectric.setupContentProvider(Gallery.class, "test.gallery");
        Context ctx = RuntimeEnvironment.getApplication();
        ShareIntake.forgetForTest();
        ShareIntake.loadHeld(ctx);
        ShareIntake.accountNow = () -> null; // no core
        ShareIntake.deferred(Uri.parse("content://test.gallery/video/trip.mp4"), "video/*", "trip.mp4", "video/mp4", 1);

        // A fresh process that still cannot name the account: offered to
        // nobody, not even by name as expired, and kept.
        ShareIntake.forgetForTest();
        ShareIntake.loadHeld(ctx);
        JSObject r = held(ctx, BOB);
        assertEquals(0, r.getJSONArray("files").length());
        assertEquals(0, r.getJSONArray("expired").length());
        assertEquals(0, held(ctx, null).getJSONArray("files").length());
        assertTrue(new File(ctx.getNoBackupFilesDir(), ShareIntake.HELD_FILE).exists());

        // The core starts, with no page (the service), and names Alice: the
        // held file is read for it.
        ShareIntake.forgetForTest();
        ShareIntake.accountNow = () -> ALICE;
        ShareIntake.coreStarted(ctx);
        // From then on it is hers, whoever the core names later.
        ShareIntake.accountNow = () -> BOB;
        ShareIntake.forgetForTest();
        ShareIntake.loadHeld(ctx);
        assertEquals(1, held(ctx, ALICE).getJSONArray("files").length());
        assertEquals(0, held(ctx, BOB).getJSONArray("files").length());
        assertFalse(new File(ctx.getNoBackupFilesDir(), ShareIntake.HELD_FILE).exists());
    }

    /**
     * Read back by a process whose core is already up, a share from a
     * process that had none is given the account then; and a core that says
     * the device has no account makes it whoever's sets one up, as before.
     */
    @Test
    public void aShareReadBackIsGivenTheAccountOfTheRunningCore() throws Exception {
        Robolectric.setupContentProvider(Gallery.class, "test.gallery");
        Context ctx = RuntimeEnvironment.getApplication();
        ShareIntake.forgetForTest();
        ShareIntake.loadHeld(ctx);
        ShareIntake.accountNow = () -> null;
        ShareIntake.deferred(Uri.parse("content://test.gallery/video/trip.mp4"), "video/*", "trip.mp4", "video/mp4", 1);

        ShareIntake.forgetForTest();
        ShareIntake.accountNow = () -> ALICE;
        ShareIntake.loadHeld(ctx);
        // Named at load: the core naming someone else later changes nothing.
        assertEquals(1, held(ctx, ALICE).getJSONArray("files").length());
        ShareIntake.accountNow = () -> BOB;
        assertEquals(0, held(ctx, BOB).getJSONArray("files").length());

        ShareIntake.accountNow = () -> null;
        ShareIntake.deferred(Uri.parse("content://test.gallery/video/quiet.mp4"), "video/*", "quiet.mp4", "video/mp4", 1);
        ShareIntake.forgetForTest();
        ShareIntake.accountNow = () -> "";
        ShareIntake.loadHeld(ctx);
        JSONArray files = held(ctx, BOB).getJSONArray("files");
        assertEquals(1, files.length());
        assertEquals("quiet.mp4", files.getJSONObject(0).getString("name"));
        ShareIntake.clearHeld();
    }

    /**
     * Placing a share whose account is not known, by a page that names no
     * account, does not make it anyone's; placing it by a page signed in as
     * Alice makes it hers.
     */
    @Test
    public void placingWithNoAccountLeavesItUnknown() throws Exception {
        Robolectric.setupContentProvider(Gallery.class, "test.gallery");
        Context ctx = RuntimeEnvironment.getApplication();
        ShareIntake.forgetForTest();
        ShareIntake.loadHeld(ctx);
        ShareIntake.accountNow = () -> null;
        String token = ShareIntake.deferred(Uri.parse("content://test.gallery/video/trip.mp4"), "video/*", "trip.mp4", "video/mp4", 1).getString("deferred");
        ShareIntake.placeDeferred(token, "c-family", null);
        ShareIntake.forgetForTest();
        ShareIntake.loadHeld(ctx);
        assertEquals(0, held(ctx, BOB).getJSONArray("files").length());

        ShareIntake.placeDeferred(token, "c-family", ALICE);
        ShareIntake.forgetForTest();
        ShareIntake.loadHeld(ctx);
        assertEquals(1, held(ctx, ALICE).getJSONArray("files").length());
        assertEquals(0, held(ctx, BOB).getJSONArray("files").length());
        ShareIntake.clearHeld();
    }

    @Test
    public void theSameAccountGetsItsSharesBack() throws Exception {
        Robolectric.setupContentProvider(Gallery.class, "test.gallery");
        Context ctx = RuntimeEnvironment.getApplication();
        ShareIntake.forgetForTest();
        ShareIntake.loadHeld(ctx);
        String token = ShareIntake.deferred(Uri.parse("content://test.gallery/video/trip.mp4"), "video/*", "trip.mp4", "video/mp4", 1).getString("deferred");
        ShareIntake.placeDeferred(token, "c-family", ALICE);
        ShareIntake.forgetForTest();
        ShareIntake.loadHeld(ctx);
        JSONArray files = held(ctx, ALICE).getJSONArray("files");
        assertEquals(1, files.length());
        assertEquals("c-family", files.getJSONObject(0).optString("channel"));
        ShareIntake.clearHeld();
    }

    @Test
    public void aDamagedFileIsDroppedNotThrown() {
        assertTrue(ShareIntake.decodeHeld("not json").isEmpty());
        // Not a token deferred() makes, not content://, not a picture or video.
        String raw = "[{\"token\":\"../x\",\"uri\":\"content://a/b\",\"type\":\"video/mp4\"},"
            + "{\"token\":\"" + KEPT + "\",\"uri\":\"file:///data/data/app.concord.mobile/x\",\"type\":\"video/mp4\"},"
            + "{\"token\":\"" + LOST + "\",\"uri\":\"content://a/b\",\"type\":\"application/pdf\"}]";
        assertTrue(ShareIntake.decodeHeld(raw).isEmpty());
    }

    private static JSObject held(Context ctx) throws InterruptedException {
        return held(ctx, null);
    }

    private static JSObject held(Context ctx, String account) throws InterruptedException {
        CountDownLatch done = new CountDownLatch(1);
        AtomicReference<JSObject> out = new AtomicReference<>();
        ShareIntake.heldShares(ctx, account, r -> {
            out.set(r);
            done.countDown();
        });
        assertTrue(done.await(10, TimeUnit.SECONDS));
        return out.get();
    }
}
