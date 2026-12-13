package app.concord.mobile;

import android.Manifest;
import android.app.Notification;
import android.app.NotificationChannel;
import android.app.NotificationManager;
import android.app.PendingIntent;
import android.app.Person;
import android.graphics.drawable.Icon;
import android.app.Service;
import android.content.Context;
import android.content.Intent;
import android.content.pm.PackageManager;
import android.content.pm.ServiceInfo;
import android.net.wifi.WifiManager;
import android.os.Build;
import android.os.IBinder;
import android.os.PowerManager;
import android.util.Log;

import concord.Node;

/**
 * Call-scoped foreground service of type "microphone". Android 14+ hard-blocks
 * microphone capture for backgrounded apps unless exactly this is running, so
 * without it, switching apps or turning the screen off mid-call silently
 * delivered dead air to the room. Runs only for the duration of a call
 * (started on join, stopped on leave, both from the voice lifecycle in
 * App.svelte via the plugin), with an ongoing notification that carries Mute
 * and Hang up and names no person and no message (CallPolicy).
 *
 * The state is static because the page owns the call: it pushes the mute state
 * and the "Keep calls going in the background" setting here, and MainActivity
 * reads them when Concord leaves the screen (CallPolicy.onAppStopped).
 */
public class ConcordCallService extends Service {
    private static final String TAG = "ConcordCall";
    private static final String CHANNEL_ID = "concord_call";
    private static final int NOTIF_ID = 3;
    static final String ACTION_HANGUP = CallPolicy.ACTION_HANGUP;
    static final String ACTION_MUTE = CallPolicy.ACTION_MUTE;
    /** MainActivity's action for the notification's tap: open the call. */
    static final String ACTION_OPEN_CALL = "app.concord.mobile.OPEN_CALL";

    private static volatile boolean active;
    private static volatile boolean muted;
    private static volatile boolean background = true;
    private static volatile long startedAt;
    private static volatile ConcordCallService self;

    private PowerManager.WakeLock cpu;
    private WifiManager.WifiLock wifi;

    static boolean isActive() {
        return active;
    }

    static boolean keepsInBackground() {
        return background;
    }

    @Override
    public void onCreate() {
        super.onCreate();
        self = this;
    }

    @Override
    public int onStartCommand(Intent intent, int flags, int startId) {
        String action = intent != null ? intent.getAction() : null;
        if (ACTION_HANGUP.equals(action)) {
            // The notification's Hang up. The mic goes now, not when the page
            // gets round to it; the page then tears the call down (mesh,
            // signalling) and its own stop() finds nothing left to stop.
            endNow(this);
            return START_NOT_STICKY;
        }
        if (ACTION_MUTE.equals(action)) {
            // The page owns the track: it toggles and pushes the new state back
            // (update), which redraws this notification.
            if (active) ConcordCorePlugin.emitCallEvent("callmute");
            else stopSelf();
            return START_NOT_STICKY;
        }
        if (!active) {
            // A start that lost the race with a hang-up: there is no call.
            stopSelf();
            return START_NOT_STICKY;
        }
        try {
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
                startForeground(NOTIF_ID, buildNotification(), ServiceInfo.FOREGROUND_SERVICE_TYPE_MICROPHONE);
            } else {
                startForeground(NOTIF_ID, buildNotification());
            }
        } catch (RuntimeException e) {
            // Android 14+ refuses a microphone FGS it does not consider
            // while-in-use. start() checks first; this is the backstop, and it
            // must not take the app down with it.
            Log.w(TAG, "microphone service refused: " + e);
            active = false;
            stopSelf();
            return START_NOT_STICKY;
        }
        holdLocks();
        // NOT sticky: a call that died with the process is over; resurrecting
        // the notification for it would announce a call nobody is on.
        return START_NOT_STICKY;
    }

    // The user swiped Concord out of Recents. The WebView, and the call in it,
    // goes with the activity: the notification and the mic must not outlive it.
    @Override
    public void onTaskRemoved(Intent rootIntent) {
        endNow(this);
        super.onTaskRemoved(rootIntent);
    }

    @Override
    public void onDestroy() {
        releaseLocks();
        if (self == this) self = null;
        super.onDestroy();
    }

    // A CPU lock so the renderer keeps encoding with the screen off, and a
    // Wi-Fi lock so the radio does not nap between packets. Both live exactly
    // as long as the service.
    @SuppressWarnings({"WakelockTimeout", "deprecation"})
    private void holdLocks() {
        try {
            if (cpu == null) {
                PowerManager pm = (PowerManager) getSystemService(Context.POWER_SERVICE);
                cpu = pm.newWakeLock(PowerManager.PARTIAL_WAKE_LOCK, "concord:call-cpu");
                cpu.setReferenceCounted(false);
            }
            if (!cpu.isHeld()) cpu.acquire();
            if (wifi == null) {
                WifiManager wm = (WifiManager) getApplicationContext().getSystemService(Context.WIFI_SERVICE);
                if (wm != null) {
                    wifi = wm.createWifiLock(WifiManager.WIFI_MODE_FULL_HIGH_PERF, "concord:call-wifi");
                    wifi.setReferenceCounted(false);
                }
            }
            if (wifi != null && !wifi.isHeld()) wifi.acquire();
        } catch (RuntimeException e) {
            Log.w(TAG, "call locks: " + e);
        }
    }

    private void releaseLocks() {
        try {
            if (cpu != null && cpu.isHeld()) cpu.release();
            if (wifi != null && wifi.isHeld()) wifi.release();
        } catch (RuntimeException ignored) {
            // already gone
        }
    }

    private Notification buildNotification() {
        NotificationManager nm = (NotificationManager) getSystemService(Context.NOTIFICATION_SERVICE);
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
            NotificationChannel ch = new NotificationChannel(
                CHANNEL_ID, "Calls", NotificationManager.IMPORTANCE_LOW);
            ch.setDescription("Shown during a voice call, with Mute and Hang up, while the call runs.");
            ch.setShowBadge(false);
            nm.createNotificationChannel(ch);
        }

        int piFlags = PendingIntent.FLAG_UPDATE_CURRENT;
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.M) {
            piFlags |= PendingIntent.FLAG_IMMUTABLE;
        }

        // Back into the app through its front door: App Lock's gate is the
        // core's and closes on its own schedule, so this reaches the call only
        // through the same unlock as any other open.
        Intent launch = new Intent(this, MainActivity.class).setAction(ACTION_OPEN_CALL);
        launch.setFlags(Intent.FLAG_ACTIVITY_SINGLE_TOP | Intent.FLAG_ACTIVITY_CLEAR_TOP);
        PendingIntent open = PendingIntent.getActivity(this, 0, launch, piFlags);

        // Explicit intents to this unexported service: nothing outside the app
        // can send them, and the PendingIntents are immutable.
        PendingIntent hangupPi = PendingIntent.getService(this, 1,
            new Intent(this, ConcordCallService.class).setAction(ACTION_HANGUP), piFlags);
        PendingIntent mutePi = PendingIntent.getService(this, 2,
            new Intent(this, ConcordCallService.class).setAction(ACTION_MUTE), piFlags);

        Notification.Builder b = Build.VERSION.SDK_INT >= Build.VERSION_CODES.O
            ? new Notification.Builder(this, CHANNEL_ID)
            : new Notification.Builder(this);
        b.setContentTitle(CallPolicy.title())
            .setContentText(CallPolicy.text(muted))
            .setSmallIcon(R.drawable.ic_stat_concord)
            .setColor(ConcordCorePlugin.BRAND_TEAL)
            .setContentIntent(open);
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
            // Android 12 and up draw a call as a call: the system's own call
            // chip in the status bar, a red Hang up that is always the last
            // button, and the call kept at the top of the shade. The person is
            // the call itself, not who is in it (CallPolicy: nothing private on
            // the lock screen).
            Person who = new Person.Builder()
                .setName(CallPolicy.title())
                .setIcon(Icon.createWithResource(this, R.drawable.ic_stat_concord))
                .setImportant(true)
                .build();
            b.setStyle(Notification.CallStyle.forOngoingCall(who, hangupPi))
                .addAction(new Notification.Action.Builder(
                    Icon.createWithResource(this, R.drawable.ic_stat_concord),
                    CallPolicy.muteLabel(muted), mutePi).build())
                .setColorized(true);
        } else {
            b.addAction(new Notification.Action.Builder(null, CallPolicy.muteLabel(muted), mutePi).build())
                .addAction(new Notification.Action.Builder(null, "Hang up", hangupPi).build());
        }
        b.setOngoing(true)
            .setOnlyAlertOnce(true)
            .setShowWhen(true)
            .setUsesChronometer(true)
            .setWhen(startedAt)
            // Nothing private in it (CallPolicy), so the lock screen may show
            // it whole: Mute and Hang up without unlocking, as a phone call.
            .setVisibility(Notification.VISIBILITY_PUBLIC)
            .setCategory(Notification.CATEGORY_CALL);
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
            b.setForegroundServiceBehavior(Notification.FOREGROUND_SERVICE_IMMEDIATE);
        }
        return b.build();
    }

    @Override
    public IBinder onBind(Intent intent) {
        return null;
    }

    /**
     * A call began. Returns whether the mic service is running: not when
     * Concord is off screen or the mic permission is missing (CallPolicy), and
     * the call then goes on without it, as a listen-only call must.
     *
     * startService, not startForegroundService: Concord is on screen, so it is
     * allowed, and a refused startForeground then cannot crash the app with
     * "did not then call startForeground".
     */
    static boolean start(Context ctx, boolean keepInBackground) {
        background = keepInBackground;
        boolean mic = ctx.checkSelfPermission(Manifest.permission.RECORD_AUDIO) == PackageManager.PERMISSION_GRANTED;
        if (!CallPolicy.canStartMicService(MainActivity.isVisible(), mic)) {
            Log.i(TAG, "call without the mic service (visible=" + MainActivity.isVisible() + ", mic=" + mic + ")");
            return false;
        }
        if (!active) {
            startedAt = System.currentTimeMillis();
            muted = false;
        }
        active = true;
        try {
            ctx.startService(new Intent(ctx, ConcordCallService.class));
        } catch (RuntimeException e) {
            Log.w(TAG, "call service: " + e);
            active = false;
            return false;
        }
        MainActivity.callRenderer(CallPolicy.holdRendererImportant(true, background));
        return true;
    }

    /** The page's mute state or background setting changed mid-call. */
    static void update(Context ctx, Boolean nowMuted, Boolean keepInBackground) {
        if (nowMuted != null) muted = nowMuted;
        if (keepInBackground != null) background = keepInBackground;
        if (!active) return;
        MainActivity.callRenderer(CallPolicy.holdRendererImportant(true, background));
        // Redraw the notification only: startForeground again from the
        // background would be refused.
        ConcordCallService s = self;
        NotificationManager nm = (NotificationManager) ctx.getSystemService(Context.NOTIFICATION_SERVICE);
        if (s != null && nm != null) nm.notify(NOTIF_ID, s.buildNotification());
    }

    /** The call is over: the mic service and its notification go now. */
    static void stop(Context ctx) {
        active = false;
        muted = false;
        MainActivity.callRenderer(false);
        ctx.stopService(new Intent(ctx, ConcordCallService.class));
    }

    /**
     * Hang up from outside the page (the notification, Recents, or leaving
     * Concord with background calls off): the mic service stops first, then
     * the page is told, so nothing waits on JavaScript to end the service.
     */
    static void endNow(Context ctx) {
        endNow(ctx, null);
    }

    static void endNow(Context ctx, String reason) {
        boolean was = active;
        stop(ctx);
        if (was) ConcordCorePlugin.emitCallEvent("hangup", reason);
        // The page may not be there to leave (Recents, the activity finishing):
        // the core leaves every room itself, so it stops announcing us and the
        // App Lock gate closes behind the call.
        leaveAllVoice();
    }

    /** Leaves every voice room in the core, off the main thread. Safe with no node. */
    static void leaveAllVoice() {
        Node n = NodeHolder.get();
        if (n == null) return;
        new Thread(() -> {
            try {
                n.leaveAllVoice();
            } catch (Exception e) {
                Log.w(TAG, "leaveAllVoice", e);
            }
        }, "concord-leavevoice").start();
    }
}
