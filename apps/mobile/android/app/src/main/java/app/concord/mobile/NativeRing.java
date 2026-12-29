package app.concord.mobile;

import android.app.Notification;
import android.app.NotificationChannel;
import android.app.NotificationManager;
import android.app.PendingIntent;
import android.app.Person;
import android.content.Context;
import android.content.Intent;
import android.media.AudioAttributes;
import android.media.RingtoneManager;
import android.os.Build;
import android.os.Handler;
import android.os.Looper;

import java.util.HashMap;
import java.util.Map;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;

import concord.Node;

/**
 * The phone rings for a DM call with the page asleep or gone.
 *
 * RingTracker decides from the core's voice presence (NativeNotifier feeds it
 * every voice-presence event, whatever is on screen). This class shows the
 * decision: an incoming-call notification (CallStyle on Android 12+) with
 * Answer and Decline, a full-screen IncomingCallActivity on the lock screen,
 * and the ringtone and vibration of a calls channel, which the system's Do
 * Not Disturb governs. The page's own Do Not Disturb and a DM set to
 * "Nothing" (NotifyPolicy) keep it silent too; one at "Only @mentions" rings.
 *
 * One ring, never two: while Concord is on screen the page rings (App.svelte)
 * and this stands down; when it leaves the screen mid-ring this takes over,
 * and the page stops its ringtone while hidden in the shell.
 */
final class NativeRing implements RingTracker.Out {
    static final String CHANNEL_ID = "concord_ring";
    static final String EXTRA_CHANNEL = "app.concord.mobile.extra.RING_CHANNEL";
    private static final int NOTIF_BASE = 0x52494e47; // "RING"

    private static volatile NativeRing instance;

    private final Context app;
    private final Node node;
    private final RingTracker tracker = new RingTracker(this);
    private final Handler main = new Handler(Looper.getMainLooper());
    private final ExecutorService exec = Executors.newSingleThreadExecutor();
    // channelId -> who is calling, while it rings
    private final Map<String, String> ringing = new HashMap<>();
    // Rings in their cool-down (RingTracker.cooling): shown, never sounded.
    private final java.util.Set<String> quietRings = new java.util.HashSet<>();
    static final String QUIET_CHANNEL_ID = "concord_ring_quiet";
    private volatile Map<String, String> names = new HashMap<>();
    private boolean ticking;

    private NativeRing(Context app, Node node) {
        this.app = app.getApplicationContext();
        this.node = node;
    }

    static synchronized NativeRing attach(Context app, Node node) {
        if (instance == null) instance = new NativeRing(app, node);
        return instance;
    }

    static NativeRing get() {
        return instance;
    }

    // ---- fed by NativeNotifier (its executor) ----

    void learn(String selfFpr, Map<String, String> dmNames) {
        tracker.setSelf(selfFpr);
        if (dmNames != null) names = dmNames;
    }

    void presence(String channelId, String from, String fpr, String action) {
        tracker.presence(channelId, from, fpr, action, System.currentTimeMillis());
        main.post(this::keepTicking);
    }

    private void keepTicking() {
        if (ticking) return;
        ticking = true;
        main.postDelayed(new Runnable() {
            @Override
            public void run() {
                tracker.tick(System.currentTimeMillis());
                if (tracker.idle()) {
                    ticking = false;
                    return;
                }
                main.postDelayed(this, 1000);
            }
        }, 1000);
    }

    // ---- RingTracker.Out ----

    @Override
    public void ring(String channelId, String callerFpr, boolean quiet) {
        synchronized (ringing) {
            ringing.put(channelId, callerFpr);
            if (quiet) quietRings.add(channelId);
            else quietRings.remove(channelId);
        }
        main.post(() -> present(channelId));
    }

    @Override
    public void stop(String channelId, String why) {
        synchronized (ringing) {
            ringing.remove(channelId);
        }
        main.post(() -> {
            nm().cancel(channelId, NOTIF_BASE);
            IncomingCallActivity.dismiss(channelId);
        });
    }

    // ---- the screen ----

    /** Concord came on screen: the page rings now. */
    static void onVisible() {
        NativeRing r = instance;
        if (r == null) return;
        synchronized (r.ringing) {
            for (String ch : r.ringing.keySet()) r.nm().cancel(ch, NOTIF_BASE);
        }
    }

    /** Concord left the screen: a call still ringing rings here. */
    static void onHidden() {
        NativeRing r = instance;
        if (r == null) return;
        String[] chans;
        synchronized (r.ringing) {
            chans = r.ringing.keySet().toArray(new String[0]);
        }
        for (String ch : chans) r.present(ch);
    }

    // ---- Answer / Decline (IncomingCallActivity, RingActionReceiver) ----

    void answered(String channelId) {
        tracker.settle(channelId, "answered", System.currentTimeMillis());
    }

    void settledByPage(String channelId) {
        tracker.settle(channelId, "page", System.currentTimeMillis());
    }

    void decline(String channelId) {
        tracker.settle(channelId, "declined", System.currentTimeMillis());
        exec.execute(() -> {
            try {
                node.declineCall(channelId);
            } catch (Exception ignored) {
                // The caller rings out to a missed call instead.
            }
        });
        ConcordCorePlugin.emitRingEvent("declinedcall", channelId, System.currentTimeMillis());
    }

    boolean isRinging(String channelId) {
        synchronized (ringing) {
            return ringing.containsKey(channelId);
        }
    }

    String nameOf(String channelId) {
        String n = names.get(channelId);
        return n == null || n.isEmpty() ? "Someone" : n;
    }

    private void present(String channelId) {
        if (!isRinging(channelId)) return;
        if (MainActivity.isVisible()) return; // the page rings
        if (!NotifyPolicy.mayRing(app, channelId)) return; // the page's DND, or a DM set to "Nothing"
        ensureChannel();
        boolean quiet;
        synchronized (ringing) {
            quiet = quietRings.contains(channelId);
        }
        if (!quiet && !fullScreenAllowed(app)) wantFullScreen(app);
        // The channel in the intents' data: two DMs whose ids hash alike must
        // never share one PendingIntent (review note).
        android.net.Uri data = android.net.Uri.fromParts("concord-ring", channelId, null);
        String name = nameOf(channelId);
        Intent full = new Intent(app, IncomingCallActivity.class)
            .setAction(IncomingCallActivity.ACTION_SHOW)
            .setData(data)
            .putExtra(EXTRA_CHANNEL, channelId)
            .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK | Intent.FLAG_ACTIVITY_NO_USER_ACTION);
        Intent answer = new Intent(app, IncomingCallActivity.class)
            .setAction(IncomingCallActivity.ACTION_ANSWER)
            .setData(data)
            .putExtra(EXTRA_CHANNEL, channelId)
            .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK);
        Intent decline = new Intent(app, RingActionReceiver.class)
            .setAction(RingActionReceiver.ACTION_DECLINE)
            .setData(data)
            .putExtra(EXTRA_CHANNEL, channelId);
        int flags = PendingIntent.FLAG_UPDATE_CURRENT | PendingIntent.FLAG_IMMUTABLE;
        int code = channelId.hashCode();
        PendingIntent fullPi = PendingIntent.getActivity(app, code, full, flags);
        PendingIntent answerPi = PendingIntent.getActivity(app, code + 1, answer, flags);
        PendingIntent declinePi = PendingIntent.getBroadcast(app, code + 2, decline, flags);

        Notification.Builder b = Build.VERSION.SDK_INT >= Build.VERSION_CODES.O
            ? new Notification.Builder(app, quiet ? QUIET_CHANNEL_ID : CHANNEL_ID)
            : new Notification.Builder(app);
        b.setSmallIcon(R.drawable.ic_stat_concord)
            .setColor(ConcordCorePlugin.BRAND_TEAL)
            .setContentTitle(name)
            .setContentText(quiet ? "Calling again (rings are silenced for a few minutes)" : "Incoming call")
            .setCategory(Notification.CATEGORY_CALL)
            .setPriority(Notification.PRIORITY_MAX)
            .setOngoing(true)
            .setAutoCancel(false)
            .setTimeoutAfter(RingTracker.RING_MS + 5_000)
            .setContentIntent(fullPi)
            // The caller's name is who calls; on a secured lock screen the
            // full-screen activity says no more than this.
            .setVisibility(Notification.VISIBILITY_PUBLIC);
        if (!quiet) b.setFullScreenIntent(fullPi, true);
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
            Person caller = new Person.Builder().setName(name).setImportant(true).build();
            b.setStyle(Notification.CallStyle.forIncomingCall(caller, declinePi, answerPi));
        } else {
            b.addAction(new Notification.Action.Builder(null, "Decline", declinePi).build());
            b.addAction(new Notification.Action.Builder(null, "Answer", answerPi).build());
        }
        // Quiet: its channel has no sound or vibration; below Android 8,
        // where there are no channels, it simply sets none.
        if (!quiet && Build.VERSION.SDK_INT < Build.VERSION_CODES.O) {
            b.setSound(RingtoneManager.getDefaultUri(RingtoneManager.TYPE_RINGTONE), ringAttrs());
            b.setVibrate(VIBRATE);
        }
        Notification n = b.build();
        if (!quiet) n.flags |= Notification.FLAG_INSISTENT; // the ringtone repeats until it is answered
        try {
            nm().notify(channelId, NOTIF_BASE, n);
        } catch (SecurityException ignored) {
            // Notifications not allowed: nothing to ring with.
        }
    }

    private static final long[] VIBRATE = {0, 800, 800, 800, 800};

    private static AudioAttributes ringAttrs() {
        return new AudioAttributes.Builder()
            .setUsage(AudioAttributes.USAGE_NOTIFICATION_RINGTONE)
            .setContentType(AudioAttributes.CONTENT_TYPE_SONIFICATION)
            .build();
    }

    private void ensureChannel() {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.O) return;
        if (nm().getNotificationChannel(QUIET_CHANNEL_ID) == null) {
            NotificationChannel q = new NotificationChannel(QUIET_CHANNEL_ID, "Repeated calls", NotificationManager.IMPORTANCE_DEFAULT);
            q.setDescription("A call that keeps coming after two unanswered rings, shown without sound for a few minutes");
            q.setSound(null, null);
            q.enableVibration(false);
            nm().createNotificationChannel(q);
        }
        if (nm().getNotificationChannel(CHANNEL_ID) != null) return;
        NotificationChannel ch = new NotificationChannel(CHANNEL_ID, "Incoming calls", NotificationManager.IMPORTANCE_HIGH);
        ch.setDescription("Rings when someone calls you in a direct message");
        ch.setSound(RingtoneManager.getDefaultUri(RingtoneManager.TYPE_RINGTONE), ringAttrs());
        ch.enableVibration(true);
        ch.setVibrationPattern(VIBRATE);
        ch.setLockscreenVisibility(Notification.VISIBILITY_PUBLIC);
        nm().createNotificationChannel(ch);
    }

    private NotificationManager nm() {
        return (NotificationManager) app.getSystemService(Context.NOTIFICATION_SERVICE);
    }

    // ---- Android 14: the lock screen needs the user's yes ----
    //
    // From Android 14 a sideloaded app's full-screen intent is off until the
    // user allows it, and then a ring on a locked phone is only a
    // notification. Asked once, on screen, after a ring that needed it: not
    // at first launch, before anybody has called.
    private static final String PREFS = "concord_ring";

    private static void wantFullScreen(Context ctx) {
        ctx.getSharedPreferences(PREFS, Context.MODE_PRIVATE).edit().putBoolean("wanted", true).apply();
    }

    static void maybeAskFullScreen(android.app.Activity a) {
        if (Build.VERSION.SDK_INT < 34 || fullScreenAllowed(a)) return;
        android.content.SharedPreferences p = a.getSharedPreferences(PREFS, Context.MODE_PRIVATE);
        if (!p.getBoolean("wanted", false) || p.getBoolean("asked", false)) return;
        p.edit().putBoolean("asked", true).apply();
        new android.app.AlertDialog.Builder(a)
            .setTitle("Show calls on the lock screen?")
            .setMessage("A call rang while your phone was locked, and Android only showed a notification. "
                + "Allow Concord to show incoming calls full screen, like the phone app.")
            .setPositiveButton("Open settings", (d, w) -> {
                try {
                    a.startActivity(new Intent(android.provider.Settings.ACTION_MANAGE_APP_USE_FULL_SCREEN_INTENT,
                        android.net.Uri.parse("package:" + a.getPackageName())));
                } catch (Exception ignored) {
                }
            })
            .setNegativeButton("Not now", null)
            .show();
    }

    /** Android 14+: whether a ring may take the lock screen. */
    static boolean fullScreenAllowed(Context ctx) {
        if (Build.VERSION.SDK_INT < 34) return true;
        NotificationManager nm = (NotificationManager) ctx.getSystemService(Context.NOTIFICATION_SERVICE);
        return nm.canUseFullScreenIntent();
    }
}
