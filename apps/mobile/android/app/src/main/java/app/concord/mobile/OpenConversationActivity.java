package app.concord.mobile;

import android.app.Activity;
import android.content.Intent;
import android.net.Uri;
import android.os.Bundle;

/**
 * The owner's Jayb opens a conversation here (jaybos CONTRACTS.md §5): an
 * explicit start of this activity with concord://open?c=<id>. Exported, but
 * Android lets only an app holding OPEN_CONVERSATION (signature|knownSigner,
 * @array/card_readers) start it, and it has no BROWSABLE filter, so no web
 * page reaches it. It checks the link strictly, hands MainActivity a gated
 * concord://channel?id=<id> (OpenGate), and shows nothing itself. Anything
 * malformed just opens nothing. Whether the id is one of the owner's
 * conversations is the page's to decide; an unknown one opens nothing, quietly.
 * One more link, concord://settings?s=dm, opens the "Direct messages in Jayb"
 * switch (DM-SLICE §6) and does nothing else.
 */
public class OpenConversationActivity extends Activity {
    @Override
    protected void onCreate(Bundle savedInstanceState) {
        super.onCreate(savedInstanceState);
        Intent in = getIntent();
        Uri data = in != null ? in.getData() : null;
        boolean view = data != null && Intent.ACTION_VIEW.equals(in.getAction());
        String id = view ? OpenGate.openId(data.toString()) : null;
        if (view && OpenGate.settingsLink(data.toString())) {
            // Jayb's "Turn on in Concord" (DM-SLICE §6): opens the settings
            // screen with the switch, and nothing more. The switch needs the
            // owner's finger there.
            Intent go = new Intent(this, MainActivity.class)
                .setAction(Intent.ACTION_VIEW)
                .setData(Uri.parse(OpenGate.DM_SETTINGS))
                .addFlags(Intent.FLAG_ACTIVITY_SINGLE_TOP | Intent.FLAG_ACTIVITY_CLEAR_TOP);
            startActivity(OpenGate.stamp(this, go));
        } else if (id != null) {
            Intent go = new Intent(this, MainActivity.class)
                .setAction(Intent.ACTION_VIEW)
                .setData(Uri.parse("concord://channel?id=" + id))
                .addFlags(Intent.FLAG_ACTIVITY_SINGLE_TOP | Intent.FLAG_ACTIVITY_CLEAR_TOP);
            startActivity(OpenGate.stamp(this, go));
        }
        finish();
    }
}
