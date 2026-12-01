package app.concord.mobile;

import android.os.Bundle;

import org.json.JSONArray;
import org.json.JSONObject;

import java.util.ArrayList;
import java.util.List;

/**
 * The core's JSON rows (dmclient.go builds them, one function each) carried
 * into Bundles with the types DmKeys v1 fixes. Only the listed keys cross;
 * anything else in the JSON is dropped. A key the JSON lacks is left out,
 * which Jayb reads as its default.
 */
final class DmBundles {
    private DmBundles() {}

    static final int MAX_CONVERSATIONS = 200, MAX_ROWS = 50;

    private static final String[] CONV_STR = {"id", "kind", "title", "last"};
    private static final String[] CONV_BOOL = {"pinned", "quiet", "timer"};

    private static final String[] ROW_STR = {"id", "sender", "text", "state", "dir", "replyId", "replyLine"};
    private static final String[] ROW_BOOL = {"mine", "edited", "deleted", "expired", "unverified"};
    private static final String[] ROW_LONG = {"at", "expires"};

    /** quiet: the conversation's level, which lives in NotifyPolicy, not in the core's row. */
    static List<Bundle> conversations(String json, java.util.function.Predicate<String> quiet) throws Exception {
        JSONArray a = new JSONArray(json == null || json.isEmpty() ? "[]" : json);
        List<Bundle> out = new ArrayList<>();
        for (int i = 0; i < a.length() && out.size() < MAX_CONVERSATIONS; i++) {
            JSONObject o = a.optJSONObject(i);
            if (o == null) continue;
            Bundle b = new Bundle();
            str(o, b, CONV_STR);
            bool(o, b, CONV_BOOL);
            if (o.has("lastAt")) b.putLong("lastAt", o.optLong("lastAt", 0));
            if (o.has("unread")) b.putInt("unread", o.optInt("unread", 0));
            b.putBoolean("quiet", quiet.test(o.optString("id", "")));
            out.add(b);
        }
        return out;
    }

    static Bundle page(String json) throws Exception {
        JSONObject o = new JSONObject(json == null || json.isEmpty() ? "{}" : json);
        Bundle b = new Bundle();
        ArrayList<Bundle> rows = new ArrayList<>();
        JSONArray a = o.optJSONArray("rows");
        if (a != null) {
            for (int i = 0; i < a.length() && rows.size() < MAX_ROWS; i++) {
                JSONObject r = a.optJSONObject(i);
                if (r != null) rows.add(row(r));
            }
        }
        b.putParcelableArrayList("rows", rows);
        b.putString("next", o.optString("next", ""));
        return b;
    }

    static Bundle row(JSONObject r) {
        Bundle b = new Bundle();
        str(r, b, ROW_STR);
        bool(r, b, ROW_BOOL);
        for (String k : ROW_LONG) if (r.has(k)) b.putLong(k, r.optLong(k, 0));
        ArrayList<Bundle> reactions = new ArrayList<>();
        JSONArray ra = r.optJSONArray("reactions");
        if (ra != null) {
            for (int i = 0; i < ra.length(); i++) {
                JSONObject x = ra.optJSONObject(i);
                if (x == null) continue;
                Bundle e = new Bundle();
                e.putString("emoji", x.optString("emoji", ""));
                e.putInt("count", x.optInt("count", 0));
                reactions.add(e);
            }
        }
        b.putParcelableArrayList("reactions", reactions);
        ArrayList<Bundle> atts = new ArrayList<>();
        JSONArray aa = r.optJSONArray("attachments");
        if (aa != null) {
            for (int i = 0; i < aa.length(); i++) {
                JSONObject x = aa.optJSONObject(i);
                if (x == null) continue;
                Bundle e = new Bundle();
                e.putString("kind", x.optString("kind", "file"));
                e.putString("label", x.optString("label", ""));
                e.putInt("index", x.optInt("index", -1));
                e.putInt("w", x.optInt("w", 0));
                e.putInt("h", x.optInt("h", 0));
                atts.add(e);
            }
        }
        b.putParcelableArrayList("attachments", atts);
        return b;
    }

    static Bundle sent(String json) throws Exception {
        JSONObject o = new JSONObject(json == null || json.isEmpty() ? "{}" : json);
        Bundle b = new Bundle();
        b.putBoolean("queued", o.optBoolean("queued", false));
        b.putString("id", o.optString("id", ""));
        return b;
    }

    private static void str(JSONObject o, Bundle b, String[] keys) {
        for (String k : keys) if (o.has(k)) b.putString(k, o.optString(k, ""));
    }

    private static void bool(JSONObject o, Bundle b, String[] keys) {
        for (String k : keys) if (o.has(k)) b.putBoolean(k, o.optBoolean(k, false));
    }
}
