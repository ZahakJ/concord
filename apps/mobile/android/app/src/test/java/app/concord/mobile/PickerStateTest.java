package app.concord.mobile;

import static org.junit.Assert.assertArrayEquals;
import static org.junit.Assert.assertEquals;
import static org.junit.Assert.assertFalse;
import static org.junit.Assert.assertNotEquals;
import static org.junit.Assert.assertNotNull;
import static org.junit.Assert.assertNull;
import static org.junit.Assert.assertTrue;

import java.security.SecureRandom;
import java.util.Arrays;
import java.util.Collections;
import java.util.List;
import org.junit.Test;

/** The embedded picker's pure parts: keys for URIs, call rates, and the panel's rectangle in pixels. */
public class PickerStateTest {
    private static PickerState.Keys<String> keys(int cap) {
        return new PickerState.Keys<>(new SecureRandom(), cap);
    }

    @Test
    public void aKeyIsOpaqueAndNamesItsUri() {
        PickerState.Keys<String> k = keys(10);
        String a = k.add("content://media/picker/0/1");
        String b = k.add("content://media/picker/0/2");
        assertNotNull(a);
        assertNotEquals(a, b);
        assertEquals(22, a.length()); // 128 bits, base64url, unpadded
        assertTrue(a.matches("[A-Za-z0-9_-]+"));
        assertFalse(a.contains("media"));
        assertEquals("content://media/picker/0/1", k.uriOf(a));
        assertNull(k.uriOf("nope"));
        assertNull(k.uriOf(null));
    }

    @Test
    public void aUriIsHeldOnceAndTheMapNeverEvicts() {
        PickerState.Keys<String> k = keys(2);
        String a = k.add("u1");
        assertNull("a re-grant of a held URI makes no second key", k.add("u1"));
        assertEquals(a, k.keyOf("u1"));
        assertNotNull(k.add("u2"));
        assertNull("full: refused, nothing dropped", k.add("u3"));
        assertEquals("u1", k.uriOf(a));
        assertEquals(2, k.size());
    }

    @Test
    public void revokesDropByUriAndAnswerTheirKeys() {
        PickerState.Keys<String> k = keys(10);
        String a = k.add("u1");
        String b = k.add("u2");
        String c = k.add("u3");
        assertEquals(Arrays.asList(a, c), k.dropUris(Arrays.asList("u1", "u3", "u9")));
        assertNull(k.uriOf(a));
        assertEquals("u2", k.uriOf(b));
        assertEquals(Collections.emptyList(), k.dropUris(null));
    }

    @Test
    public void keysToUrisSkipsTheUnknownAndRetainKeepsOnlyTheNamed() {
        PickerState.Keys<String> k = keys(10);
        String a = k.add("u1");
        String b = k.add("u2");
        k.add("u3");
        assertEquals(Arrays.asList("u2", "u1"), k.urisOf(Arrays.asList(b, "forged", a, b)));
        k.retain(Arrays.asList(b));
        assertEquals(Arrays.asList("u2"), k.uris());
        k.retain(null);
        assertEquals(0, k.size());
    }

    @Test
    public void b64urlMatchesTheStandardAlphabet() {
        assertEquals("", PickerState.Keys.b64url(new byte[0]));
        assertEquals("_-8", PickerState.Keys.b64url(new byte[] { (byte) 0xff, (byte) 0xef }));
        assertEquals("AAAA", PickerState.Keys.b64url(new byte[3]));
        assertEquals("AA", PickerState.Keys.b64url(new byte[1]));
    }

    @Test
    public void rateWindowSlidesOnTheMonotonicClock() {
        PickerState.Rate r = new PickerState.Rate(3, 1000);
        assertTrue(r.take(0));
        assertTrue(r.take(10));
        assertTrue(r.take(20));
        assertFalse(r.take(999));
        assertTrue("the first has left the window", r.take(1000));
        assertFalse(r.take(1001));
        assertTrue(r.take(1020));
    }

    // Pixel 7: 1080 x 2400 px at 2.625, so 411.43 x 914.29 CSS px.
    private static final double D = 2.625;

    @Test
    public void rectRoundsEachEdgeAsChromiumSnapsThem() {
        // The grid area of a 336-high panel: from y = 578 to 858, full width.
        int[] px = PickerState.toPx(0, 578.2857, 411.4286, 280, D, 0, 0, 1080, 2400);
        assertArrayEquals(new int[] { 0, 1518, 1080, 735 }, px);
        // Edges rounded separately: 10.2..20.2 is 26.775..53.025 -> 27..53.
        int[] q = PickerState.toPx(10.2, 600, 300, 200, D, 0, 0, 1080, 2400);
        assertEquals(27, q[0]);
        assertEquals(Math.round((10.2 + 300) * D) - 27, q[2]);
    }

    @Test
    public void rectIsOffsetByTheWebViewsPlace() {
        int[] px = PickerState.toPx(0, 600, 400, 200, D, 0, 63, 1080, 2337);
        assertEquals(63 + 1575, px[1]);
    }

    @Test
    public void rectOutsideTheWebViewOrTooTallOrTinyIsRefused() {
        assertNull(PickerState.toPx(-10, 600, 300, 200, D, 0, 0, 1080, 2400));
        assertNull(PickerState.toPx(0, 800, 411, 200, D, 0, 0, 1080, 2400)); // past the bottom
        assertNull("covering the conversation", PickerState.toPx(0, 0, 411, 700, D, 0, 0, 1080, 2400));
        assertNull("smaller than a row", PickerState.toPx(0, 600, 411, 40, D, 0, 0, 1080, 2400));
        assertNull(PickerState.toPx(Double.NaN, 600, 411, 200, D, 0, 0, 1080, 2400));
        assertNull(PickerState.toPx(0, 600, 411, Double.POSITIVE_INFINITY, D, 0, 0, 1080, 2400));
        assertNull(PickerState.toPx(0, 600, 411, 200, 0, 0, 0, 1080, 2400));
        // A pixel of rounding slack at the edges is clamped, not refused.
        int[] px = PickerState.toPx(-0.2, 600, 411.6, 200, D, 0, 0, 1080, 2400);
        assertEquals(0, px[0]);
        assertEquals(1080, px[2]);
    }

    // The dock's photo area on that phone: full width, a 56-dp row and a
    // 24-dp gesture bar (63 px) under it. WebView 2400 px = 914.29 dp, so the
    // area ends at 914.29 - 56 - 24 = 834.29 dp.
    private static final int NAV = 63;

    private static int[] show(double x, double y, double w, double h) {
        return PickerState.toShowPx(x, y, w, h, D, 0, 0, 1080, 2400, NAV);
    }

    @Test
    public void showTakesTheDocksPhotoArea() {
        int[] px = show(0, 834.2857 - 280, 411.4286, 280);
        assertNotNull(px);
        assertEquals(1080, px[2]);
        assertEquals(2400 - 147 - NAV, px[1] + px[3]);
        // Grown to its most: 62% of the WebView, still docked.
        assertNotNull(show(0, 834.2857 - 560, 411.4286, 560));
        // A keyboard still leaving: the panel pays no gesture bar yet.
        assertNotNull(show(0, 858.2857 - 280, 411.4286, 280));
    }

    @Test
    public void showRefusesARectNotShapedOrPlacedLikeTheDock() {
        assertNull("one button wide", show(150, 500, 100, 200));
        assertNull("under 90% of the width", show(0, 834.2857 - 280, 360, 280));
        assertNull("shorter than 160 dp", show(0, 834.2857 - 150, 411.4286, 150));
        assertNull("floating mid-screen", show(0, 300, 411.4286, 280));
        assertNull("just above the dock's place", show(0, 834.2857 - 280 - 12, 411.4286, 280));
        assertNull("over the row", show(0, 914.2857 - 280, 411.4286, 280));
        assertNull("taller than 62%", show(0, 834.2857 - 600, 411.4286, 600));
        // Within a few dp of the place: rounding, not a move.
        assertNotNull(show(0, 834.2857 - 280 + 3, 411.4286, 280));
    }

    @Test
    public void openStillTakesAnySizeInsideTheCap() {
        // open() is sized while the panel slides in: no place yet.
        assertNotNull(PickerState.toPx(0, 0, 411.4286, 280, D, 0, 0, 1080, 2400));
    }

    @Test
    public void grantsWaitOutTheGuardWindowAndNeedTheScreen() {
        long moved = 10_000;
        assertFalse("off screen", PickerState.grantAllowed(false, moved, moved + 5_000));
        assertFalse("just placed", PickerState.grantAllowed(true, moved, moved));
        assertFalse(PickerState.grantAllowed(true, moved, moved + PickerState.GUARD_MS - 1));
        assertTrue(PickerState.grantAllowed(true, moved, moved + PickerState.GUARD_MS));
        assertTrue(PickerState.grantAllowed(true, moved, moved + 60_000));
    }

    @Test
    public void shareInRefusesPastTenFilesOr250MB() {
        assertTrue(ShareIntake.hasRoom(0, 0));
        assertTrue(ShareIntake.hasRoom(9, 249L * 1024 * 1024));
        assertFalse(ShareIntake.hasRoom(10, 0));
        assertFalse(ShareIntake.hasRoom(3, 250L * 1024 * 1024));
    }

    @Test
    public void reValidationCatchesAWebViewThatMovedOrShrank() {
        // The same CSS rect, mapped again after the WebView changed: a
        // keyboard arriving (adjustResize) leaves it mid-screen, so refused.
        int[] before = show(0, 834.2857 - 280, 411.4286, 280);
        assertNotNull(before);
        int[] after = PickerState.toShowPx(0, 834.2857 - 280, 411.4286, 280, D, 0, 0, 1080, 1400, NAV);
        assertNull(after);
        // Unchanged, it maps to exactly the same pixels.
        assertArrayEquals(before, show(0, 834.2857 - 280, 411.4286, 280));
    }

    @Test
    public void growthStaysWithinThePagesBounds() {
        double d = 2.625;
        int webH = 2400;
        assertTrue("a panel's height", PickerState.heightAllowed(1100, webH, d));
        assertTrue("grown to 60%", PickerState.heightAllowed(1440, webH, d));
        assertFalse("past 62%", PickerState.heightAllowed(1500, webH, d));
        // A short screen: 300 dp of conversation stay above.
        int shortH = 1700;
        assertFalse(PickerState.heightAllowed((int) (shortH * 0.6), shortH, d));
        assertTrue(PickerState.heightAllowed(shortH - (int) (300 * d) - 10, shortH, d));
        // Expanded only above the last unexpanded height, and never before one.
        assertFalse(PickerState.expandedFor(true, 1100, 0));
        assertFalse(PickerState.expandedFor(true, 700, 735));
        assertTrue(PickerState.expandedFor(true, 1110, 735));
        assertFalse(PickerState.expandedFor(false, 1110, 735));
    }

    @Test
    public void settleWaitsForTheLaterOfResizeAndVisibility() {
        assertEquals(140, PickerState.settleWait(1000, 1140, 0, 48));
        assertEquals(30, PickerState.settleWait(1000, 900, 982, 48));
        assertEquals(0, PickerState.settleWait(1000, 900, 900, 48));
        // A later expand change pushes it on.
        assertEquals(140, PickerState.settleWait(1100, 1240, 1000, 48));
    }

    @Test
    public void idleCloseIsArmedOnceAndNotPushedBack() {
        PickerState.Idle idle = new PickerState.Idle(180_000);
        assertFalse(idle.armed());
        assertEquals(180_000, idle.arm(1000));
        // Covers and primes meanwhile do not re-arm it.
        assertEquals(-1, idle.arm(60_000));
        assertEquals(-1, idle.arm(170_000));
        assertFalse(idle.due(180_999));
        assertTrue(idle.due(181_000));
        // On screen again clears it; hidden again starts a fresh three minutes.
        idle.clear();
        assertFalse(idle.due(400_000));
        assertEquals(180_000, idle.arm(400_000));
        assertTrue(idle.due(580_000));
    }
}
