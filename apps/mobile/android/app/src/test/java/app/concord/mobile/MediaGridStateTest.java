package app.concord.mobile;

import static org.junit.Assert.assertEquals;
import static org.junit.Assert.assertFalse;
import static org.junit.Assert.assertNotEquals;
import static org.junit.Assert.assertNotNull;
import static org.junit.Assert.assertNull;
import static org.junit.Assert.assertTrue;
import static org.junit.Assert.fail;

import java.security.SecureRandom;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.Collections;
import java.util.List;
import org.junit.Test;

/** The photo grid's caps, handles, cursors and paging (MediaGridState). */
public class MediaGridStateTest {
    private static MediaGridState fresh() {
        return new MediaGridState(new SecureRandom());
    }

    private static MediaGridState.Row img(long id, long added) {
        return new MediaGridState.Row(MediaGridState.IMAGE, id, added, 100, 100, 0, 0);
    }

    private static MediaGridState.Row vid(long id, long added) {
        return new MediaGridState.Row(MediaGridState.VIDEO, id, added, 100, 100, 1000, 0);
    }

    @Test
    public void aLateCloseLeavesTheNewerSessionOpen() {
        MediaGridState s = fresh();
        String a = s.open();
        String h = s.mint(MediaGridState.IMAGE, 7);
        String b = s.open(); // a superseded panel's session is gone...
        String hb = s.mint(MediaGridState.IMAGE, 7);
        assertFalse(s.closeIf(a)); // ...and its late close is a no-op
        assertTrue(s.isCurrent(b));
        assertNotNull(s.resolve(hb));
        assertNull(s.resolve(h));
        assertFalse(s.closeIf(null));
        assertTrue(s.closeIf(b));
        assertFalse(s.isCurrent(b));
    }

    @Test
    public void capsAreTheDesignedOnes() {
        assertEquals(60, MediaGridState.LIST_MAX);
        assertEquals(24, MediaGridState.THUMBS_MAX);
        assertEquals(10, MediaGridState.STAGE_MAX);
        assertEquals(ShareIntake.MAX_ITEMS, MediaGridState.STAGE_MAX);
        assertEquals(5000, MediaGridState.MAX_HANDLES);
        assertEquals(600, MediaGridState.THUMBS_PER_MIN);
    }

    @Test
    public void handlesAreOpaqueAndDieWithTheSession() {
        MediaGridState s = fresh();
        String a = s.open();
        String h = s.mint(MediaGridState.IMAGE, 42);
        assertEquals(22, h.length()); // 128 bits, base64url, unpadded
        assertTrue(h.matches("[A-Za-z0-9_-]+"));
        assertFalse(h.contains("42"));
        assertEquals(42, s.resolve(h).id);
        assertTrue(s.isCurrent(a));

        String b = s.open();
        assertNotEquals(a, b);
        assertFalse(s.isCurrent(a));
        assertNull("a handle from the last session is unknown", s.resolve(h));

        s.close();
        assertFalse(s.isCurrent(b));
        assertFalse(s.isCurrent(null));
        try {
            s.mint(MediaGridState.IMAGE, 1);
            fail("minting with no session");
        } catch (IllegalStateException expected) {
        }
    }

    @Test
    public void sameRowKeepsItsHandleForTheSession() {
        MediaGridState s = fresh();
        s.open();
        String h = s.mint(MediaGridState.IMAGE, 7);
        assertEquals(h, s.mint(MediaGridState.IMAGE, 7));
        assertNotEquals("a video with the same id is another row", h, s.mint(MediaGridState.VIDEO, 7));
        s.open();
        assertNotEquals("but not across sessions", h, s.mint(MediaGridState.IMAGE, 7));
    }

    @Test
    public void tableEvictsOldestPastTheCap() {
        MediaGridState s = fresh();
        s.open();
        String first = s.mint(MediaGridState.IMAGE, 0);
        String second = s.mint(MediaGridState.IMAGE, 1);
        for (int i = 2; i < MediaGridState.MAX_HANDLES; i++) s.mint(MediaGridState.IMAGE, i);
        assertEquals(MediaGridState.MAX_HANDLES, s.size());
        assertNotNull(s.resolve(first));
        String last = s.mint(MediaGridState.IMAGE, 99999);
        assertEquals(MediaGridState.MAX_HANDLES, s.size());
        assertNull("the oldest is gone", s.resolve(first));
        assertNotNull(s.resolve(second));
        assertNotNull(s.resolve(last));
        String again = s.mint(MediaGridState.IMAGE, 0);
        assertNotEquals("an evicted row gets a new handle", first, again);
        assertNotNull(s.resolve(again));
        assertNull("which pushed out the next oldest", s.resolve(second));
    }

    @Test
    public void cursorsAreOpaqueAndSessionBound() {
        MediaGridState s = fresh();
        s.open();
        assertNull(s.cursor(null));
        assertNull(s.cursor(""));
        String c = s.cursorFor(new MediaGridState.Keyset(1000, 5));
        assertEquals(1000, s.cursor(c).added);
        try {
            s.cursor("made-up");
            fail("unknown cursor");
        } catch (IllegalArgumentException expected) {
        }
        s.open();
        try {
            s.cursor(c);
            fail("a cursor from the last session");
        } catch (IllegalArgumentException expected) {
        }
    }

    @Test
    public void listLimitIsCappedNotTrimmed() {
        assertEquals(60, MediaGridState.listLimit(null));
        assertEquals(1, MediaGridState.listLimit(1));
        assertEquals(60, MediaGridState.listLimit(60));
        for (int bad : new int[] { 0, -1, 61, 100000 }) {
            try {
                MediaGridState.listLimit(bad);
                fail("limit " + bad);
            } catch (IllegalArgumentException expected) {
            }
        }
    }

    @Test
    public void batchesAreCapped() {
        List<String> ten = new ArrayList<>();
        for (int i = 0; i < 10; i++) ten.add("h" + i);
        assertEquals(10, MediaGridState.batch(ten, MediaGridState.STAGE_MAX).size());
        List<String> eleven = new ArrayList<>(ten);
        eleven.add("h10");
        try {
            MediaGridState.batch(eleven, MediaGridState.STAGE_MAX);
            fail("eleven to stage");
        } catch (IllegalArgumentException expected) {
        }
        try {
            MediaGridState.batch(Collections.emptyList(), 24);
            fail("none");
        } catch (IllegalArgumentException expected) {
        }
        assertEquals(Arrays.asList("a", "b"), MediaGridState.batch(Arrays.asList("a", "b", "a", null), 24));
    }

    @Test
    public void thumbnailRateIsSixHundredAMinute() {
        MediaGridState s = fresh();
        long t = 1_000_000;
        for (int i = 0; i < 25; i++) assertTrue(s.takeThumbs(24, t + i)); // 600
        assertFalse("the 601st", s.takeThumbs(1, t + 30));
        assertFalse(s.takeThumbs(1, t + 59_999));
        assertTrue("a minute later the first batch has expired", s.takeThumbs(24, t + 60_000));
        assertFalse(s.takeThumbs(1, t + 60_000));
    }

    @Test
    public void callRateIsCapped() {
        MediaGridState s = fresh();
        for (int i = 0; i < MediaGridState.CALLS_PER_MIN; i++) assertTrue(s.takeCall(5));
        assertFalse(s.takeCall(6));
        assertTrue(s.takeCall(5 + MediaGridState.MINUTE_MS));
    }

    @Test
    public void mergeOrdersNewestFirstThenById() {
        List<MediaGridState.Row> images = Arrays.asList(img(9, 300), img(4, 200), img(3, 200), img(1, 100));
        List<MediaGridState.Row> videos = Arrays.asList(vid(8, 300), vid(5, 200), vid(2, 50));
        List<MediaGridState.Row> page = MediaGridState.merge(images, videos, 5);
        long[] want = { 9, 8, 5, 4, 3 };
        assertEquals(5, page.size());
        for (int i = 0; i < want.length; i++) assertEquals(want[i], page.get(i).id);
        assertEquals(MediaGridState.VIDEO, page.get(1).kind);

        MediaGridState.Keyset k = MediaGridState.after(page, 5);
        assertNotNull(k);
        assertEquals(200, k.added);
        assertEquals(3, k.id);
    }

    @Test
    public void lastPageHasNoCursor() {
        List<MediaGridState.Row> page = MediaGridState.merge(Arrays.asList(img(2, 10)), Arrays.asList(vid(1, 5)), 60);
        assertEquals(2, page.size());
        assertNull(MediaGridState.after(page, 60));
        assertNull(MediaGridState.after(new ArrayList<>(), 60));
    }

    @Test
    public void pagingThroughVisitsEveryRowOnce() {
        // A library of 157 rows, many sharing a DATE_ADDED second, split
        // between images and videos; page it 60 at a time by keyset.
        List<MediaGridState.Row> all = new ArrayList<>();
        for (int id = 1; id <= 157; id++) all.add(id % 3 == 0 ? vid(id, id / 4) : img(id, id / 4));
        List<Long> seen = new ArrayList<>();
        MediaGridState.Keyset k = null;
        int pages = 0;
        do {
            List<MediaGridState.Row> imgs = new ArrayList<>(), vids = new ArrayList<>();
            for (int i = all.size() - 1; i >= 0; i--) {
                MediaGridState.Row r = all.get(i);
                if (k != null && !(r.added < k.added || (r.added == k.added && r.id < k.id))) continue;
                (r.kind == MediaGridState.VIDEO ? vids : imgs).add(r);
            }
            imgs.sort((x, y) -> MediaGridState.newer(x, y) ? -1 : 1);
            vids.sort((x, y) -> MediaGridState.newer(x, y) ? -1 : 1);
            List<MediaGridState.Row> page = MediaGridState.merge(imgs.subList(0, Math.min(60, imgs.size())), vids.subList(0, Math.min(60, vids.size())), 60);
            for (MediaGridState.Row r : page) seen.add(r.id);
            k = MediaGridState.after(page, 60);
            pages++;
        } while (k != null && pages < 10);
        assertEquals(157, seen.size());
        assertEquals(157, seen.stream().distinct().count());
        assertEquals(Long.valueOf(157), seen.get(0));
        assertEquals(3, pages);
    }
}
