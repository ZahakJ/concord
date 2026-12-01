package app.concord.mobile;

import android.app.Activity;
import android.content.Context;
import android.content.Intent;
import android.net.Uri;
import android.os.Bundle;

/**
 * A message notification's tap (DM-SLICE §4.4, M10). Unexported: only
 * Concord's own immutable PendingIntent reaches it. While Jayb shows Messages
 * (presence set, binder alive) the conversation is handed to Jayb over the
 * binding (IDmEvents.open) and nothing else opens; otherwise Concord opens the
 * conversation as it always did. No intent enters Jayb.
 */
public class DmTapActivity extends Activity {
    static final String EXTRA_TAG = "tag";

    static Intent intent(Context ctx, String tag) {
        return new Intent(ctx, DmTapActivity.class)
            .setAction(Intent.ACTION_VIEW)
            .setData(Uri.parse("concord-tap://" + Uri.encode(tag))) // one PendingIntent per conversation
            .putExtra(EXTRA_TAG, tag);
    }

    @Override
    protected void onCreate(Bundle savedInstanceState) {
        super.onCreate(savedInstanceState);
        Intent in = getIntent();
        String tag = in == null ? null : in.getStringExtra(EXTRA_TAG);
        if (tag != null && !tag.isEmpty()) {
            if (!(DmRules.validId(tag) && DmHub.open(tag))) {
                // As before 0.68: Concord, in the conversation it announced, through the gate.
                Intent launch = new Intent(this, MainActivity.class)
                    .setAction(Intent.ACTION_VIEW)
                    .setData(Uri.parse("concord://channel?id=" + Uri.encode(tag)))
                    .setFlags(Intent.FLAG_ACTIVITY_NEW_TASK | Intent.FLAG_ACTIVITY_SINGLE_TOP | Intent.FLAG_ACTIVITY_CLEAR_TOP);
                startActivity(OpenGate.stamp(this, launch));
            }
        }
        finish();
    }
}
