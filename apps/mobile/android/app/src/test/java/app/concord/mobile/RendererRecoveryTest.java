package app.concord.mobile;

import static org.junit.Assert.assertEquals;

import org.junit.Test;

public class RendererRecoveryTest {
    private static final RendererRecovery.Action RELOAD = RendererRecovery.Action.RELOAD;
    private static final RendererRecovery.Action RESTART = RendererRecovery.Action.RESTART;

    @Test
    public void oneDeathReloadsThePage() {
        RendererRecovery r = new RendererRecovery();
        assertEquals(RELOAD, r.died(1_000));
    }

    @Test
    public void theThirdDeathInAMinuteRestartsTheProcess() {
        // The phone: dead at :14, :17 and :19.
        RendererRecovery r = new RendererRecovery();
        assertEquals(RELOAD, r.died(14_000));
        assertEquals(RELOAD, r.died(17_000));
        assertEquals(RESTART, r.died(19_000));
    }

    @Test
    public void deathsFarApartOnlyEverReload() {
        RendererRecovery r = new RendererRecovery();
        for (long t = 0; t < 10 * 61_000; t += 31_000) {
            assertEquals("at " + t, RELOAD, r.died(t));
        }
    }

    @Test
    public void theCountStartsAgainAfterARestart() {
        RendererRecovery r = new RendererRecovery();
        r.died(0);
        r.died(1);
        assertEquals(RESTART, r.died(2));
        assertEquals(RELOAD, r.died(3));
        assertEquals(RELOAD, r.died(4));
        assertEquals(RESTART, r.died(5));
    }

    @Test
    public void onlyTheLastThreeCount() {
        RendererRecovery r = new RendererRecovery();
        assertEquals(RELOAD, r.died(0));
        assertEquals(RELOAD, r.died(50_000));
        assertEquals(RELOAD, r.died(70_000)); // 0 is more than a minute before
        assertEquals(RESTART, r.died(80_000)); // 50, 70, 80 s
    }

    @Test
    public void deathsOffScreenAreDeferredAndNotCounted() {
        // Android kills background renderers for memory, and a background app may not start an activity.
        RendererRecovery r = new RendererRecovery();
        assertEquals(RendererRecovery.Action.DEFER, r.died(0, false));
        assertEquals(RendererRecovery.Action.DEFER, r.died(1_000, false));
        assertEquals(RendererRecovery.Action.DEFER, r.died(2_000, false));
        assertEquals(RendererRecovery.Action.DEFER, r.died(3_000, false));
        assertEquals(RELOAD, r.died(4_000, true));
        assertEquals(RELOAD, r.died(5_000, true));
        assertEquals(RESTART, r.died(6_000, true));
    }
}
