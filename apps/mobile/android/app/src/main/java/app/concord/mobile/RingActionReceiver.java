package app.concord.mobile;

import android.content.BroadcastReceiver;
import android.content.Context;
import android.content.Intent;

/**
 * The incoming-call notification's Decline. Unexported: only Concord's own
 * PendingIntent reaches it.
 */
public final class RingActionReceiver extends BroadcastReceiver {
    static final String ACTION_DECLINE = "app.concord.mobile.RING_DECLINE";

    @Override
    public void onReceive(Context ctx, Intent intent) {
        if (intent == null || !ACTION_DECLINE.equals(intent.getAction())) return;
        String ch = intent.getStringExtra(NativeRing.EXTRA_CHANNEL);
        NativeRing r = NativeRing.get();
        if (ch == null || r == null) return;
        r.decline(ch);
    }
}
