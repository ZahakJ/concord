package app.concord.mobile;

import static org.junit.Assert.assertEquals;
import static org.junit.Assert.assertFalse;
import static org.junit.Assert.assertTrue;

import java.util.Arrays;
import java.util.HashSet;
import java.util.Set;

import org.junit.Test;

public class AlertRulesTest {
    @Test
    public void aBurstInOneConversationSoundsOnce() {
        assertTrue("the first message sounds", AlertRules.shouldAlert(null, 1000));
        assertFalse("one a second later does not", AlertRules.shouldAlert(1000L, 2000));
        assertFalse("nor one just inside the gap", AlertRules.shouldAlert(1000L, 1000 + AlertRules.ALERT_GAP_MS - 1));
        assertTrue("after the gap it sounds again", AlertRules.shouldAlert(1000L, 1000 + AlertRules.ALERT_GAP_MS));
    }

    private static Set<String> ids(String... ids) {
        return new HashSet<>(Arrays.asList(ids));
    }

    @Test
    public void mayPostOnlyForADmAtAllMessages() {
        assertTrue("an ordinary DM posts", AlertRules.mayPost(false, "all"));
        assertFalse("a mention is the page's to judge", AlertRules.mayPost(false, "mentions"));
        assertFalse("a DM set to Nothing does not", AlertRules.mayPost(false, "none"));
        assertFalse("nothing posts under Do Not Disturb", AlertRules.mayPost(true, "all"));
    }

    @Test
    public void mayRingUnlessTheDmIsAtNothing() {
        assertTrue("an ordinary DM rings", AlertRules.mayRing(false, "all"));
        assertTrue("Only @mentions is about messages: a call rings", AlertRules.mayRing(false, "mentions"));
        assertFalse("a DM set to Nothing does not", AlertRules.mayRing(false, "none"));
        assertFalse("nothing rings under Do Not Disturb", AlertRules.mayRing(true, "all"));
    }

    @Test
    public void aDmThePageDidNotListIsAtTheDefault() {
        for (String def : new String[] {"all", "mentions", "none"}) {
            AlertRules.Levels levels = new AlertRules.Levels(def, ids("loud"), ids("quiet"), ids("silent"));
            assertEquals(def, levels.of("opened-later"));
            assertEquals("all", levels.of("loud"));
            assertEquals("mentions", levels.of("quiet"));
            assertEquals("none", levels.of("silent"));
        }
    }

    @Test
    public void storedLevelsFromAnOlderVersionStaySilent() {
        AlertRules.Levels old = AlertRules.Levels.stored(null, ids(), ids("muted"), ids());
        assertEquals("one set held both levels: neither posts nor rings", "none", old.of("muted"));
        assertEquals("all", old.of("dm"));
        assertEquals("nothing stored yet", "all", AlertRules.Levels.stored(null, ids(), ids(), ids()).of("dm"));
        assertEquals("mentions", AlertRules.Levels.stored("none", ids(), ids("quiet"), ids()).of("quiet"));
        assertEquals("none", AlertRules.Levels.stored("none", ids(), ids("quiet"), ids()).of("dm"));
    }
}
