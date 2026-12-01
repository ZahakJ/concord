package app.concord.mobile;

import android.content.BroadcastReceiver;
import android.content.Context;
import android.content.Intent;

/**
 * The owner's Jayb's "lock everything now" (jaybos CONTRACTS.md §6). Only an
 * app holding app.concord.mobile.permission.LOCK reaches it (signature or a
 * known signer: Jayb's release key). It closes the App Lock gate and marks a
 * panic lock, so the next unlock prompts even inside the phone's unlock
 * window. It carries no data and returns nothing.
 */
public class LockReceiver extends BroadcastReceiver {
    static final String ACTION = "app.concord.mobile.action.LOCK";

    @Override
    public void onReceive(Context ctx, Intent i) {
        if (i == null || !ACTION.equals(i.getAction())) return;
        LockWindow.panic(ctx);
        // Jayb's DM lease and presence end with it; no silent grant follows (DM-SLICE §6).
        DmHub.onLock(ctx);
        // Ending a session closes the core, which may take a moment: off the
        // main thread, with the broadcast held open until it is done.
        PendingResult pr = goAsync();
        new Thread(() -> {
            try {
                AppLockTimer.panic();
            } finally {
                pr.finish();
            }
        }, "concord-panic").start();
    }
}
