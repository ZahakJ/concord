package app.concord.mobile;

import android.Manifest;
import android.app.Activity;
import android.app.Notification;
import android.app.NotificationChannel;
import android.app.NotificationManager;
import android.app.PendingIntent;
import android.app.Person;
import android.content.Context;
import android.content.SharedPreferences;
import android.content.Intent;
import android.net.Uri;
import android.content.ContentValues;
import android.os.Build;
import android.os.Environment;
import android.provider.MediaStore;
import android.provider.Settings;
import android.util.Base64;
import android.view.WindowManager;

import androidx.activity.OnBackPressedCallback;
import androidx.activity.result.ActivityResult;
import androidx.activity.result.PickVisualMediaRequest;
import androidx.activity.result.contract.ActivityResultContracts;
import androidx.core.app.NotificationManagerCompat;

import java.io.OutputStream;
import java.util.ArrayDeque;
import java.util.HashMap;
import java.util.HashSet;
import java.util.Map;
import java.util.Set;

import com.getcapacitor.JSArray;
import com.getcapacitor.JSObject;
import com.getcapacitor.PermissionState;
import com.getcapacitor.Plugin;
import com.getcapacitor.PluginCall;
import com.getcapacitor.PluginMethod;
import com.getcapacitor.annotation.ActivityCallback;
import com.getcapacitor.annotation.CapacitorPlugin;
import com.getcapacitor.annotation.Permission;
import com.getcapacitor.annotation.PermissionCallback;

import concord.Node;

/**
 * ConcordCore boots the Go core (from concord.aar, built by `make
 * android-core`) inside this process and hands the webview the loopback
 * port + bearer token it needs to reach /rpc and /events. The frontend calls
 * start() once from main.js before mounting.
 *
 * The data dir lives under getFilesDir() and MUST stay out of OS backups
 * (allowBackup=false in the manifest): restoring MLS ratchet state onto
 * another install forks the group state irrecoverably.
 */
@CapacitorPlugin(
    name = "ConcordCore",
    permissions = {
        @Permission(alias = ConcordCorePlugin.NOTIF_ALIAS, strings = { Manifest.permission.POST_NOTIFICATIONS })
    }
)
public class ConcordCorePlugin extends Plugin {
    static final String NOTIF_ALIAS = "notifications";

    // The live plugin, so native code (the call service's Hang up action) can
    // hand an event to JS. Null when no bridge exists — callers must tolerate.
    private static volatile ConcordCorePlugin instance;

    @Override
    public void load() {
        instance = this;
        installBackCallback();
        // Copies of shared pictures a previous run staged and never released.
        // This runs before MainActivity takes this launch's share (onCreate
        // processes the intent after super.onCreate has loaded the plugins),
        // so it can only ever clear leftovers.
        ShareIntake.clearAll(getContext());
        // Shares an earlier process held for a tap (the page asks for them
        // with heldShares once it has loaded).
        ShareIntake.loadHeld(getContext());
        // A copied chat export a previous run did not get to delete (the app
        // was killed mid-import). Only on this process's first load: a reload
        // after the renderer died may find an import of ours reading the copy.
        if (ImportPick.firstStart()) {
            final Context ctx0 = getContext();
            new Thread(() -> ImportPick.release(ctx0), "concord-import-clear").start();
        }
        // A share that arrived before the bridge existed (cold start straight
        // from another app's share sheet) waits here for the first listener.
        java.util.List<JSObject> stashed;
        synchronized (PENDING_SHARES) {
            stashed = new java.util.ArrayList<>(PENDING_SHARES);
            PENDING_SHARES.clear();
        }
        for (JSObject s : stashed) emitShare(s);
        java.util.List<Object[]> rings;
        synchronized (PENDING_RINGS) {
            rings = new java.util.ArrayList<>(PENDING_RINGS);
            PENDING_RINGS.clear();
        }
        for (Object[] r : rings) emitRingEvent((String) r[0], (String) r[1], (Long) r[2]);
    }

    // ---- the native ring's Answer and Decline (NativeRing) ----
    // "answercall" / "declinedcall" {channelId}. Retained: Answer from a locked
    // phone may start the app cold, long before App.svelte listens.
    private static final java.util.List<Object[]> PENDING_RINGS = new java.util.ArrayList<>();

    /** at: when the user tapped, epoch ms; the page drops an answer that arrives late. */
    static void emitRingEvent(String name, String channelId, long at) {
        ConcordCorePlugin p = instance;
        if (p == null) {
            synchronized (PENDING_RINGS) {
                PENDING_RINGS.add(new Object[] {name, channelId, at});
            }
            return;
        }
        JSObject d = new JSObject();
        d.put("channelId", channelId);
        d.put("at", at);
        p.notifyListeners(name, d, true);
    }

    // ---- back, and who owns it ----
    //
    // Android 13 replaced "the activity is told a press happened" with "the app
    // registers ahead of time for the presses it wants". The difference is not
    // cosmetic: knowing in advance that the app will NOT handle a press is what
    // lets the system draw the home screen sliding in under the user's thumb
    // while the gesture is still in progress, and finish it as a real task
    // exit. An app that intercepts every press can never show that, which is
    // why the launcher logged "OnBackInvokedCallback is not enabled" on every
    // launch and the predictive animation never appeared.
    //
    // So the callback here is enabled exactly while the web side has somewhere
    // to go — a sheet to close, a conversation to leave, a question to ask —
    // and disabled the moment it does not. See reportBackDepth in App.svelte
    // for what counts. androidx's OnBackPressedDispatcher is the right level to
    // do this at: with android:enableOnBackInvokedCallback set it registers a
    // real OnBackInvokedCallback with the system on API 33+, and keeps working
    // through the old path below that, so there is one implementation and not
    // two. Capacitor's own back handler is switched off in capacitor.config.json
    // — it intercepted unconditionally, which is precisely the thing that has
    // to stop.
    private OnBackPressedCallback backCallback;

    private void installBackCallback() {
        final androidx.activity.ComponentActivity act =
            (getActivity() instanceof androidx.activity.ComponentActivity)
                ? (androidx.activity.ComponentActivity) getActivity()
                : null;
        if (act == null) return;
        // Starts enabled: the web side reports its real depth within a frame of
        // mounting, and a press in that window belongs to the app, not the
        // launcher.
        backCallback = new OnBackPressedCallback(true) {
            @Override
            public void handleOnBackPressed() {
                notifyListeners("backPressed", new JSObject());
            }
        };
        act.runOnUiThread(() -> act.getOnBackPressedDispatcher().addCallback(act, backCallback));
    }

    /** How many more presses the web side has an answer for. 0 hands back to the OS. */
    @PluginMethod
    public void setBackDepth(PluginCall call) {
        final int depth = call.getInt("depth", 0);
        final OnBackPressedCallback cb = backCallback;
        android.app.Activity act = getActivity();
        if (cb != null && act != null) act.runOnUiThread(() -> cb.setEnabled(depth > 0));
        call.resolve();
    }

    // ---- share-sheet intake ----
    // MainActivity hands shared text here, and ShareIntake the copies of
    // shared pictures/videos; JS (App.svelte) listens for "shareIn".
    // retainUntilConsumed=true because on a cold start the intent is processed
    // long before App.svelte's onMount attaches the listener.
    private static final java.util.List<JSObject> PENDING_SHARES = new java.util.ArrayList<>();

    static void emitShareIn(String text) {
        JSObject data = new JSObject();
        data.put("text", text);
        emitShare(data);
    }

    /** { text?, files?: [{path, name, type, size}], skipped?: [{name?, reason}] } */
    static void emitShare(JSObject data) {
        ConcordCorePlugin p = instance;
        if (p == null) {
            synchronized (PENDING_SHARES) {
                PENDING_SHARES.add(data);
            }
            return;
        }
        p.notifyListeners("shareIn", data, true);
    }

    // ---- the "+" sheet's photo picker ----
    //
    // androidx's PickMultipleVisualMedia: the system photo picker where the
    // device has one (Android 13+, and 11-12 through Google system updates),
    // the Files picker filtered to pictures and videos where it does not. No
    // permission is involved either way: the system draws the library and the
    // app receives read access to the items picked, and nothing else. The
    // picks are copied like a share (ShareIntake) and the call resolves with
    // the same {files, skipped} shape the page already stages from.

    @PluginMethod
    public void pickMedia(PluginCall call) {
        try {
            Intent i = new ActivityResultContracts.PickMultipleVisualMedia(ShareIntake.MAX_ITEMS)
                .createIntent(getContext(), new PickVisualMediaRequest.Builder()
                    .setMediaType(ActivityResultContracts.PickVisualMedia.ImageAndVideo.INSTANCE)
                    .build());
            startActivityForResult(call, i, "pickMediaResult");
        } catch (Exception e) {
            call.reject("this device has no photo picker", e);
        }
    }

    @ActivityCallback
    private void pickMediaResult(PluginCall call, ActivityResult result) {
        if (call == null) return;
        java.util.List<Uri> uris = new java.util.ArrayList<>();
        if (result != null && result.getResultCode() == Activity.RESULT_OK) {
            uris.addAll(new ActivityResultContracts.PickMultipleVisualMedia(ShareIntake.MAX_ITEMS)
                .parseResult(result.getResultCode(), result.getData()));
        }
        if (uris.isEmpty()) {
            JSObject none = new JSObject();
            none.put("files", new JSArray());
            call.resolve(none);
            return;
        }
        ShareIntake.takePicked(getContext(), uris, call::resolve);
    }

    // ---- the import wizard's document picker ----
    //
    // The Storage Access Framework: a folder (a whole chat export) or one
    // file, chosen in the system's own picker, read access to exactly that
    // and nothing else, no storage permission. ImportPick copies it where the
    // core can read it by path and the call resolves with {path}; "" when
    // the picker was dismissed.

    @PluginMethod
    public void pickImport(PluginCall call) {
        boolean folder = call.getBoolean("folder", true);
        Intent i;
        if (folder) {
            i = new Intent(Intent.ACTION_OPEN_DOCUMENT_TREE);
        } else {
            i = new Intent(Intent.ACTION_OPEN_DOCUMENT);
            i.addCategory(Intent.CATEGORY_OPENABLE);
            i.setType("*/*");
            i.putExtra(Intent.EXTRA_MIME_TYPES, new String[] {"application/json", "text/plain", "application/octet-stream"});
        }
        try {
            startActivityForResult(call, i, "pickImportResult");
        } catch (Exception e) {
            call.reject("this device has no document picker", e);
        }
    }

    @ActivityCallback
    private void pickImportResult(PluginCall call, ActivityResult result) {
        if (call == null) return;
        Uri uri = result != null && result.getResultCode() == Activity.RESULT_OK && result.getData() != null
            ? result.getData().getData() : null;
        if (uri == null) {
            JSObject none = new JSObject();
            none.put("path", "");
            call.resolve(none);
            return;
        }
        final boolean folder = call.getBoolean("folder", true);
        final Context ctx = getContext();
        new Thread(() -> {
            try {
                JSObject r = new JSObject();
                r.put("path", ImportPick.copy(ctx, uri, folder));
                call.resolve(r);
            } catch (Exception e) {
                call.reject(e.getMessage() != null ? e.getMessage() : "could not copy the export", e);
            }
        }, "concord-import-copy").start();
    }

    /** The copied export has been read, or is no longer wanted: delete it. */
    @PluginMethod
    public void releaseImport(PluginCall call) {
        final Context ctx = getContext();
        new Thread(() -> {
            ImportPick.release(ctx);
            call.resolve();
        }, "concord-import-release").start();
    }

    /**
     * The person tapped the chip of a share held for a tap: read it into the
     * store now, as their own file. Resolves {files, skipped?} like a share.
     */
    @PluginMethod
    public void takeDeferredShare(PluginCall call) {
        ShareIntake.takeDeferred(getContext(), call.getString("token"), call::resolve);
    }

    /**
     * The page has just loaded: what is held for a tap, {files} still
     * readable and {expired} not (ShareIntake.heldShares).
     */
    @PluginMethod
    public void heldShares(PluginCall call) {
        ShareIntake.heldShares(getContext(), call.getString("account"), call::resolve);
    }

    /** The account was signed out of or erased: forget every held share. */
    @PluginMethod
    public void clearHeldShares(PluginCall call) {
        ShareIntake.clearHeld();
        call.resolve();
    }

    /** The page put a held share's chip into a conversation's tray. */
    @PluginMethod
    public void placeDeferredShare(PluginCall call) {
        ShareIntake.placeDeferred(call.getString("token"), call.getString("channel"), call.getString("account"));
        call.resolve();
    }

    /** The person removed the chip of a share held for a tap. */
    @PluginMethod
    public void dropDeferredShare(PluginCall call) {
        ShareIntake.dropDeferred(call.getString("token"));
        call.resolve();
    }

    /**
     * Whether Concord may use the camera now. The attach row's Camera and
     * Record video hand off to the camera app through the WebView, which
     * asks for the permission and, refused, answers with no file and no
     * word; the page asks this when that happens and says what to do.
     */
    @PluginMethod
    public void cameraStatus(PluginCall call) {
        JSObject r = new JSObject();
        r.put("granted", androidx.core.content.ContextCompat.checkSelfPermission(getContext(), Manifest.permission.CAMERA)
            == android.content.pm.PackageManager.PERMISSION_GRANTED);
        call.resolve(r);
    }

    /** The page has staged (or given up on) these shared copies: delete them. */
    @PluginMethod
    public void releaseShared(PluginCall call) {
        java.util.List<String> paths = new java.util.ArrayList<>();
        com.getcapacitor.JSArray arr = call.getArray("paths");
        if (arr != null) {
            for (int i = 0; i < arr.length(); i++) paths.add(arr.optString(i, null));
        }
        PickerPlugin.forget(paths);
        ShareIntake.release(getContext(), paths);
        call.resolve();
    }

    @PluginMethod
    public void start(PluginCall call) {
        try {
            Node node = NodeHolder.ensureStarted(getContext());
            if (app.concord.mobile.BuildConfig.DEBUG) {
                // Debug builds only: lets a USB-connected dev drive the loopback
                // API (e.g. to orchestrate/verify a link). Never in release.
                android.util.Log.i("ConcordCore",
                    "loopback API 127.0.0.1:" + node.port() + " token=" + node.token());
            }
            JSObject ret = new JSObject();
            ret.put("port", node.port());
            ret.put("token", node.token());
            call.resolve(ret);
        } catch (Exception e) {
            call.reject("failed to start core: " + e.getMessage(), e);
        }
    }

    @PluginMethod
    public void stop(PluginCall call) {
        NodeHolder.stop();
        call.resolve();
    }

    @PluginMethod
    public void nudge(PluginCall call) {
        Node n = NodeHolder.get();
        if (n != null) n.nudge();
        call.resolve();
    }

    /**
     * Restart Concord in a new process: the page's "Restart Concord", offered when the core has stopped answering.
     * Resolves just before the process goes (AppRestart).
     */
    @PluginMethod
    public void restartApp(PluginCall call) {
        if (AppRestart.restart(getActivity())) call.resolve();
        else call.reject("Concord could not restart itself");
    }

    // App visibility → core cadence. Called from MainActivity.onStart/onStop
    // (NOT from JS: the WebView's own timers are throttled precisely when this
    // matters, so the native lifecycle is the only reliable messenger). Off
    // screen — including screen-off — the Go core slows its periodic
    // discovery/sync loops so the radio can sleep; connections and message
    // delivery stay up. See Node.SetForeground.
    static void setForeground(boolean fg) {
        // Off the main thread: it takes the bridge's lock (CoreCalls).
        CoreCalls.run("setForeground", () -> {
            Node n = NodeHolder.get();
            if (n != null) n.setForeground(fg);
        });
    }

    // "Stay connected": run a foreground service so Android keeps this process
    // (and the in-process libp2p node) alive while backgrounded.
    @PluginMethod
    public void startBackground(PluginCall call) {
        if (ConcordForegroundService.start(getContext())) call.resolve();
        else call.reject("Android did not let Concord stay connected from the background");
    }

    @PluginMethod
    public void stopBackground(PluginCall call) {
        ConcordForegroundService.stop(getContext());
        call.resolve();
    }

    /**
     * Whether this build can actually talk to Firebase Cloud Messaging.
     *
     * The frontend must know, because registering for push without a
     * configuration is not a recoverable error: PushNotifications.register()
     * reaches FirebaseMessaging, which throws on a handler thread where no JS
     * try/catch can reach it, and the app dies. That is why the registration
     * path was gated behind a hand-set window.__CONCORD_PUSH global — a switch
     * somebody had to remember to flip, in a second place, at build time.
     *
     * This asks the build itself instead. The google-services Gradle plugin is
     * applied only when app/google-services.json exists (see app/build.gradle)
     * and its whole job is to turn that file into string resources, of which
     * google_app_id is the one FirebaseApp's own default initialisation looks
     * for. Present and non-empty means Firebase can start; absent means the
     * plugin never ran. Reading the resource rather than calling into Firebase
     * keeps this free of a compile-time dependency on a library that is only
     * present transitively, and cannot itself be the thing that throws.
     *
     * Fail-safe in both directions: any doubt resolves to false, which is
     * precisely today's behaviour — no registration, no crash, and delivery
     * still working over live sockets and drain-on-open.
     *
     * See docs/PUSH.md for what dropping the file in switches on.
     */
    @PluginMethod
    public void pushAvailable(PluginCall call) {
        JSObject ret = new JSObject();
        ret.put("available", firebaseConfigured());
        call.resolve(ret);
    }

    /**
     * Who installed this copy of the app.
     *
     * Concord can update itself: it downloads a signed APK from a peer or from
     * the release feed and hands it to the package installer. That is the whole
     * point of a build somebody sideloaded — there is no other way for them to
     * get a fix. It is also, word for word, what Play's Device and Network
     * Abuse policy forbids an app distributed through Play from doing, and the
     * penalty is suspension rather than a rejected upload.
     *
     * The two cases are the same binary, so the build cannot decide this; only
     * the running install knows where it came from. "com.android.vending" is
     * Play. Anything else — a file manager, adb, F-Droid, or null for a plain
     * sideload — is a copy whose user has no store to update them, and they
     * keep the feature.
     *
     * Resolves {installer: string|null}. Any failure resolves null, which the
     * frontend reads as "not Play" and therefore leaves self-update on. That
     * fail-open direction is deliberate: the alternative fails a sideloaded
     * user into having no update path at all, and a Play install that somehow
     * threw here would still be caught by the store's own review.
     */
    @PluginMethod
    public void installerSource(PluginCall call) {
        JSObject ret = new JSObject();
        ret.put("installer", installerPackage());
        call.resolve(ret);
    }

    // ---- in-app update (UpdateInstaller) ----
    //
    // The core downloads and verifies the APK; these hand it to the system. The page can ask for an install but
    // cannot name the file: UpdateInstaller reads the staged path and hash from the core.

    private static final java.util.concurrent.ExecutorService UPDATE_EXEC =
        java.util.concurrent.Executors.newSingleThreadExecutor(r -> {
            Thread t = new Thread(r, "concord-update-install");
            t.setDaemon(true);
            return t;
        });

    /** Resolves {canInstall}: whether "Install unknown apps" is on for Concord. */
    @PluginMethod
    public void updateInstallState(PluginCall call) {
        JSObject ret = new JSObject();
        ret.put("canInstall", UpdateInstaller.canInstall(getContext()));
        call.resolve(ret);
    }

    /** Opens Concord's own "Install unknown apps" switch in system settings. */
    @PluginMethod
    public void openInstallPermission(PluginCall call) {
        try {
            Intent i = new Intent(Settings.ACTION_MANAGE_UNKNOWN_APP_SOURCES,
                Uri.parse("package:" + getContext().getPackageName()));
            getActivity().startActivity(i);
            call.resolve();
        } catch (Exception e) {
            call.reject("Could not open the setting");
        }
    }

    /**
     * Checks and commits the staged update. Resolves {status, message}: "started" (the system takes it from here;
     * the outcome arrives as an "updateInstall" event), "needs-permission", or "failed" with the reason. Refused on
     * a Play install, which must not update itself (installerSource).
     */
    @PluginMethod
    public void installUpdate(PluginCall call) {
        if ("com.android.vending".equals(installerPackage())) {
            call.reject("This copy of Concord updates through the store it came from.");
            return;
        }
        Context ctx = getContext().getApplicationContext();
        UPDATE_EXEC.execute(() -> {
            UpdateInstaller.Outcome o;
            try {
                o = UpdateInstaller.install(ctx);
            } catch (Throwable e) {
                o = new UpdateInstaller.Outcome("failed", "The install did not start.");
            }
            JSObject ret = new JSObject();
            ret.put("status", o.status);
            ret.put("message", o.message);
            call.resolve(ret);
        });
    }

    /** The system's answer to an update session, for the page (UpdateResultReceiver). */
    static void emitUpdateInstall(String status, String message) {
        ConcordCorePlugin p = instance;
        if (p == null) return;
        JSObject d = new JSObject();
        d.put("status", status);
        d.put("message", message == null ? "" : message);
        p.notifyListeners("updateInstall", d, true);
    }

    private String installerPackage() {
        try {
            Context ctx = getContext();
            String self = ctx.getPackageName();
            android.content.pm.PackageManager pm = ctx.getPackageManager();
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) {
                // getInstallerPackageName is deprecated from API 30 and returns
                // null for some installs it used to name.
                return pm.getInstallSourceInfo(self).getInstallingPackageName();
            }
            return pm.getInstallerPackageName(self);
        } catch (Exception e) {
            return null;
        }
    }

    private boolean firebaseConfigured() {
        try {
            Context ctx = getContext();
            int id = ctx.getResources().getIdentifier("google_app_id", "string", ctx.getPackageName());
            return id != 0 && !ctx.getString(id).trim().isEmpty();
        } catch (Exception e) {
            return false;
        }
    }

    // ---- call-scoped microphone service ----
    // Android 14+ blocks background mic capture without a microphone-type
    // foreground service; the voice lifecycle brackets every call with these.

    @PluginMethod
    public void startCallService(PluginCall call) {
        // background: the page's "Keep calls going in the background" (default
        // on). Resolves {running}: false where Android would refuse the mic
        // service (off screen, or no mic permission for a listen-only call).
        boolean running = ConcordCallService.start(getContext(), call.getBoolean("background", true));
        JSObject r = new JSObject();
        r.put("running", running);
        call.resolve(r);
    }

    /** Mid-call: the mute state (for the notification) or the background setting changed. */
    @PluginMethod
    public void updateCallService(PluginCall call) {
        ConcordCallService.update(getContext(), call.getBoolean("muted"), call.getBoolean("background"));
        call.resolve();
    }

    /** A fresh page holds no call: the core leaves any room the page before it was in. */
    @PluginMethod
    public void leaveAllVoice(PluginCall call) {
        ConcordCallService.leaveAllVoice();
        call.resolve();
    }

    /** The page's ring for channelId ended (answered, declined, over): the native one does not ring it again. */
    @PluginMethod
    public void settleRing(PluginCall call) {
        String ch = call.getString("channelId", "");
        NativeRing r = NativeRing.get();
        if (r != null && ch != null && !ch.isEmpty()) r.settledByPage(ch);
        call.resolve();
    }

    @PluginMethod
    public void stopCallService(PluginCall call) {
        ConcordCallService.stop(getContext());
        call.resolve();
    }

    /**
     * The call notification and the shell, to the page: "hangup" (Hang up,
     * Recents, or leaving Concord with background calls off), "callmute" (the
     * notification's Mute) and "opencall" (the notification's tap).
     */
    /** Tells the page to cover itself with the App Lock gate now (AppLockTimer.engage). */
    static void emitGateCover() {
        ConcordCorePlugin p = instance;
        if (p != null) p.notifyListeners("gateCover", new JSObject());
    }

    static void emitCallEvent(String name) {
        emitCallEvent(name, null);
    }

    /** reason "left": the call ended because Concord left the screen with background calls off. */
    static void emitCallEvent(String name, String reason) {
        ConcordCorePlugin p = instance;
        if (p == null) return;
        JSObject d = new JSObject();
        if (reason != null) d.put("reason", reason);
        p.notifyListeners(name, d);
    }

    // ---- local message notifications ----
    // Post a heads-up notification for a new message/mention. This is the mobile
    // counterpart to the web Notification API (which the Android WebView doesn't
    // surface to the tray): the JS gate in notify.js decides WHEN to call this;
    // here we just render it. No content leaves the device — it's already been
    // decrypted locally. Tapping opens the app. Needs no Firebase/push creds.
    private static final String MSG_CHANNEL_ID = "concord_messages";
    static final int MSG_NOTIF_ID = 2; // package-private: MarkReadReceiver cancels by it

    // The stacked lines behind each conversation's entry live in TrayHistory.

    /** Swiped away, tapped, or marked read: the stack is done with. */
    static void clearNotificationHistory(String tag) {
        TrayHistory.clear(tag);
        synchronized (LAST_ALERT) {
            LAST_ALERT.remove(tag); // dismissed: the next message may sound
        }
    }

    // When each conversation's tray entry last sounded (AlertRules.shouldAlert).
    private static final Map<String, Long> LAST_ALERT = new HashMap<>();

    /**
     * The page's notification decision for the native side: the user's Do Not
     * Disturb status in Concord, the default level for direct messages, and the
     * channel ids of those at another one ({dnd, dmDefault, loud, quiet, silent};
     * lib/notifs.js nativePolicy). Sent when any of it changes and each time the
     * page goes to the background; see NativeNotifier and NativeRing.
     */
    @PluginMethod
    public void setNotifyPolicy(PluginCall call) {
        NotifyPolicy.save(getContext(), Boolean.TRUE.equals(call.getBoolean("dnd", false)),
            call.getString("dmDefault", "all"), idSet(call, "loud"), idSet(call, "quiet"), idSet(call, "silent"));
        call.resolve();
    }

    private static Set<String> idSet(PluginCall call, String key) {
        Set<String> ids = new HashSet<>();
        JSArray arr = call.getArray(key);
        if (arr != null) {
            for (int i = 0; i < arr.length(); i++) {
                String id = arr.optString(i, "");
                if (!id.isEmpty()) ids.add(id);
            }
        }
        return ids;
    }

    @PluginMethod
    public void postNotification(PluginCall call) {
        postMessageNotification(
            getContext(),
            call.getString("title", "Concord"),
            call.getString("body", ""),
            // Per-conversation tag: a new message in a channel REPLACES the last
            // one for that channel instead of stacking a fresh alert each time.
            call.getString("tag", "concord"),
            call.getString("id", ""));
        call.resolve();
    }

    // Static so NativeNotifier can post through the exact same channel, intent
    // and tag scheme while the WebView is torn down — one path, one look, and
    // a JS-side and native-side post for the same conversation replace each
    // other instead of stacking. Both paths therefore carry the same actions,
    // Reply included, without either knowing about them.
    static void postMessageNotification(Context ctx, String title, String body, String tag, String id) {
        // The "Notification shows" setting, applied here as well as in JS: the
        // native DM path (NativeNotifier) posts with no JavaScript running, so
        // this is the one place both routes pass. Idempotent on text JS has
        // already redacted. Mirrors lib/notifprivacy.js.
        String mode = notifyMode(ctx);
        if (!MODE_FULL.equals(mode)) {
            if (MODE_NOTHING.equals(mode)) title = GENERIC_TITLE;
            body = GENERIC_BODY;
        }
        long now = System.currentTimeMillis();
        synchronized (TRAY_LOCK) {
            ArrayDeque<TrayHistory.Line> lines = TrayHistory.append(tag, new TrayHistory.Line(title, body, now, false, id));
            if (lines == null) return;
            // A burst in one conversation sounds once: inside the gap the entry is
            // updated with setOnlyAlertOnce, no sound and no second heads-up.
            boolean quiet;
            synchronized (LAST_ALERT) {
                quiet = !AlertRules.shouldAlert(LAST_ALERT.get(tag), now);
                if (!quiet) LAST_ALERT.put(tag, now);
            }
            render(ctx, tag, lines, quiet);
        }
    }

    /**
     * An inline reply from the tray, after the core has answered for it. The
     * line goes into the stack as the device owner's own ("You"), and the
     * notification is re-posted in place — Android leaves the reply field
     * spinning until the app updates the notification it came from, so this
     * must run on success AND on failure. A failed reply stays in the stack,
     * marked as not sent, with the Reply action still there to try again: the
     * words the user typed are never dropped without telling them.
     */
    static void postReplyResult(Context ctx, String tag, String text, boolean sent) {
        synchronized (TRAY_LOCK) {
            render(ctx, tag, TrayHistory.append(tag, new TrayHistory.Line(null, text, System.currentTimeMillis(), !sent)), true);
        }
    }

    /** An empty reply: nothing to add, but the spinner still needs an update. */
    static void repostQuietly(Context ctx, String tag) {
        synchronized (TRAY_LOCK) {
            render(ctx, tag, TrayHistory.snapshot(tag), true);
        }
    }

    /**
     * A message deleted or expired: its line leaves the conversation's tray
     * entry. The rest of the stack is re-posted quietly in place, or the entry
     * is removed when that was its only line. Nothing happens when no line
     * shows the message, or when the entry is no longer in the tray (swiped
     * away or tapped): a retraction never brings an entry back.
     */
    static void retractMessageNotification(Context ctx, String tag, String id) {
        if (tag == null || tag.isEmpty() || id == null || id.isEmpty()) return;
        NotificationManager nm =
            (NotificationManager) ctx.getSystemService(Context.NOTIFICATION_SERVICE);
        if (nm == null) return;
        synchronized (TRAY_LOCK) {
            ArrayDeque<TrayHistory.Line> rest = TrayHistory.remove(tag, id);
            boolean showing = false;
            String[] trayIds = null;
            for (android.service.notification.StatusBarNotification sb : nm.getActiveNotifications()) {
                if (sb.getId() == MSG_NOTIF_ID && tag.equals(sb.getTag())) {
                    showing = true;
                    trayIds = sb.getNotification().extras.getStringArray(EXTRA_IDS);
                }
            }
            switch (TrayHistory.decide(rest, showing, trayIds, id)) {
                case CANCEL:
                    clearNotificationHistory(tag);
                    nm.cancel(tag, MSG_NOTIF_ID);
                    break;
                case FORGET:
                    clearNotificationHistory(tag);
                    break;
                case REPOST:
                    render(ctx, tag, rest, true);
                    break;
                default:
                    break;
            }
        }
    }

    // The message ids an entry shows, kept in its extras: the tray outlives
    // this process and TrayHistory with it, and a retraction after a restart
    // still has to find the entry that shows the message.
    static final String EXTRA_IDS = "concord.ids";

    private static android.os.Bundle idsExtra(ArrayDeque<TrayHistory.Line> lines) {
        android.os.Bundle b = new android.os.Bundle();
        b.putStringArray(EXTRA_IDS, TrayHistory.ids(lines));
        return b;
    }

    // Changes to a stack and the post that shows it happen together, so a
    // retraction and a new line racing on two threads cannot post a stack the
    // other has already changed.
    private static final Object TRAY_LOCK = new Object();

    @PluginMethod
    public void retractNotification(PluginCall call) {
        String tag = call.getString("tag", "");
        String id = call.getString("id", "");
        if (!tag.isEmpty() && !id.isEmpty()) retractMessageNotification(getContext(), tag, id);
        call.resolve();
    }

    // quiet: re-render without sound, vibration or a second heads-up. Set for
    // an update the user is already looking at (the result of their own
    // reply), and for a message inside its conversation's alert gap
    // (AlertRules.ALERT_GAP_MS), so a burst sounds once.
    private static void render(Context ctx, String tag, ArrayDeque<TrayHistory.Line> lines, boolean quiet) {
        NotificationManager nm =
            (NotificationManager) ctx.getSystemService(Context.NOTIFICATION_SERVICE);

        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
            NotificationChannel ch = new NotificationChannel(
                MSG_CHANNEL_ID, "Messages", NotificationManager.IMPORTANCE_HIGH);
            ch.setDescription("New messages and mentions.");
            nm.createNotificationChannel(ch);
        }

        // ACTION_VIEW + concord://channel?id=<tag>: the tap has to land in the
        // conversation it announced. A bare launch intent dropped the user
        // wherever they last were, which on a phone — where the notification IS
        // the way into the app — cost a hamburger tap and a scroll every time.
        // Capacitor surfaces this to appUrlOpen (warm) and getLaunchUrl (cold);
        // lib/deeplink.js routes it.
        Intent launch = new Intent(ctx, MainActivity.class);
        launch.setAction(Intent.ACTION_VIEW);
        launch.setData(Uri.parse("concord://channel?id=" + Uri.encode(tag)));
        launch.setFlags(Intent.FLAG_ACTIVITY_SINGLE_TOP | Intent.FLAG_ACTIVITY_CLEAR_TOP);
        // Concord's own tap: gated, so MainActivity keeps the link (OpenGate).
        OpenGate.stamp(ctx, launch);
        int piFlags = PendingIntent.FLAG_UPDATE_CURRENT;
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.M) {
            piFlags |= PendingIntent.FLAG_IMMUTABLE;
        }
        PendingIntent pi = PendingIntent.getActivity(ctx, tag.hashCode(), launch, piFlags);

        // The newest line someone ELSE wrote titles the notification; an own
        // reply is never the headline. Absent one (the stack aged out, or the
        // process restarted under a stale tray), the app's name.
        final String mode = notifyMode(ctx);
        final boolean full = MODE_FULL.equals(mode);
        String title = "Concord";
        String text = "";
        boolean lastFailed = false;
        for (TrayHistory.Line l : lines) {
            if (l.sender != null) title = l.sender;
            text = l.shown(full);
            lastFailed = l.failed;
        }
        if (lastFailed) text = "Reply not sent. Open Concord to send it.";

        Notification.MessagingStyle style;
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.P) {
            // "You" is the device owner slot: a line with no sender Person is
            // the user's own, which is exactly what an inline reply appends.
            style = new Notification.MessagingStyle(new Person.Builder().setName("You").build());
            for (TrayHistory.Line l : lines) {
                style.addMessage(new Notification.MessagingStyle.Message(
                    l.shown(full), l.at,
                    l.sender == null ? null : new Person.Builder().setName(l.sender).build()));
            }
        } else {
            style = new Notification.MessagingStyle("You");
            for (TrayHistory.Line l : lines) style.addMessage(l.shown(full), l.at, l.sender);
        }

        // Swipe-away (and tap, via autoCancel) must clear the stacked history,
        // or a channel's next message resurrects lines the user already saw.
        Intent dismissed = new Intent(ctx, MarkReadReceiver.class)
            .setAction(MarkReadReceiver.ACTION_DISMISSED)
            .putExtra(MarkReadReceiver.EXTRA_TAG, tag);
        PendingIntent delPi = PendingIntent.getBroadcast(ctx, tag.hashCode(), dismissed, piFlags);
        // "Mark read" pushes the read cursor through the core (fans out to all
        // devices) without opening the app.
        Intent markRead = new Intent(ctx, MarkReadReceiver.class)
            .setAction(MarkReadReceiver.ACTION_MARK_READ)
            .putExtra(MarkReadReceiver.EXTRA_TAG, tag);
        PendingIntent mrPi = PendingIntent.getBroadcast(ctx, tag.hashCode(), markRead, piFlags);

        Notification.Builder b = Build.VERSION.SDK_INT >= Build.VERSION_CODES.O
            ? new Notification.Builder(ctx, MSG_CHANNEL_ID)
            : new Notification.Builder(ctx);
        b.setContentTitle(title)
            .setContentText(text)
            .setStyle(style)
            .addExtras(idsExtra(lines))
            .setSmallIcon(R.drawable.ic_stat_concord)
            .setColor(BRAND_TEAL)
            .setContentIntent(pi)
            .setDeleteIntent(delPi)
            .setOnlyAlertOnce(quiet)
            .setAutoCancel(true)
            .setPriority(Notification.PRIORITY_HIGH);
        // Lock screen. "Full" is VISIBILITY_PRIVATE: on a secured lock screen
        // the system swaps in the public version, which says what "Nothing"
        // says, so message text and names appear only once unlocked. "Name
        // only" and "Nothing" already carry no text, so they are PUBLIC — the
        // user chose to show what they show. The public version is a separate
        // Notification the system holds and shows only when it applies.
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.LOLLIPOP) {
            if (full) {
                Notification.Builder pub = Build.VERSION.SDK_INT >= Build.VERSION_CODES.O
                    ? new Notification.Builder(ctx, MSG_CHANNEL_ID)
                    : new Notification.Builder(ctx);
                pub.setContentTitle(GENERIC_TITLE)
                    .setContentText(GENERIC_BODY)
                    .setSmallIcon(R.drawable.ic_stat_concord)
                    .setColor(BRAND_TEAL);
                b.setVisibility(Notification.VISIBILITY_PRIVATE).setPublicVersion(pub.build());
            } else {
                b.setVisibility(Notification.VISIBILITY_PUBLIC);
            }
        }
        Notification.Action reply = replyAction(ctx, tag);
        if (reply != null) b.addAction(reply);
        b.addAction(new Notification.Action.Builder(
            (android.graphics.drawable.Icon) null, "Mark read", mrPi).build());

        try {
            nm.notify(tag, MSG_NOTIF_ID, b.build());
        } catch (SecurityException e) {
            // POST_NOTIFICATIONS not granted (Android 13+): silently no-op — the
            // in-app badge/chime still fired.
        }
    }

    static final String REPLY_KEY = "concord_reply";

    /**
     * The tray's Reply action, or null when it must not be offered.
     *
     * Its PendingIntent is the one MUTABLE intent on the notification: the
     * system writes the typed text into it as a RemoteInput result, which an
     * immutable intent cannot receive. That is safe only because the target is
     * an explicit, unexported component of this app — nothing else can be
     * substituted for it — and every other intent here stays immutable.
     *
     * Two privacy rules shape it. A reply sends a message as the user, so on
     * API 31+ it requires the device to be unlocked: an inline reply from the
     * lock screen is exactly what a stranger holding the phone would use. And
     * with App Lock on there is no Reply at all — App Lock means "nobody acts
     * as me in Concord without the biometric", and a tray action that sends
     * without ever showing the gate would be a way around it.
     */
    private static Notification.Action replyAction(Context ctx, String tag) {
        if (appLockOn(ctx)) return null;
        int flags = PendingIntent.FLAG_UPDATE_CURRENT;
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) flags |= PendingIntent.FLAG_MUTABLE;
        Intent replyIntent = new Intent(ctx, MarkReadReceiver.class)
            .setAction(MarkReadReceiver.ACTION_REPLY)
            .putExtra(MarkReadReceiver.EXTRA_TAG, tag);
        PendingIntent replyPi = PendingIntent.getBroadcast(ctx, tag.hashCode(), replyIntent, flags);
        android.app.RemoteInput input = new android.app.RemoteInput.Builder(REPLY_KEY)
            .setLabel("Reply")
            .build();
        Notification.Action.Builder ab = new Notification.Action.Builder(
            (android.graphics.drawable.Icon) null, "Reply", replyPi)
            .addRemoteInput(input)
            // No system-suggested replies: those are generated from the
            // conversation's decrypted text, which stays inside this app.
            .setAllowGeneratedReplies(false);
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.P) {
            ab.setSemanticAction(Notification.Action.SEMANTIC_ACTION_REPLY);
        }
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
            ab.setAuthenticationRequired(true);
        }
        return ab.build();
    }

    // App Lock's state, mirrored natively by setSecure. Persisted because the
    // native DM path posts while no JavaScript is running — after a process
    // restart there is no page to ask.
    private static final String PREFS = "concord_native";
    private static final String PREF_APP_LOCK = "appLock";

    /** The stored copy of App Lock (kept by appLockOn and setSecure): no core call, safe on the main thread. */
    static boolean appLockStored(Context ctx) {
        return ctx.getSharedPreferences(PREFS, Context.MODE_PRIVATE).getBoolean(PREF_APP_LOCK, false);
    }

    // "Notification shows": "nothing" (default) | "name" | "full". Persisted for
    // the same reason as App Lock; anything unrecognised reads as "nothing".
    private static final String PREF_NOTIFY = "notifyShows";
    static final String MODE_NOTHING = "nothing";
    static final String MODE_NAME = "name";
    static final String MODE_FULL = "full";
    static final String GENERIC_TITLE = "Concord";
    static final String GENERIC_BODY = "New message";

    static String notifyMode(Context ctx) {
        String v = ctx.getSharedPreferences(PREFS, Context.MODE_PRIVATE).getString(PREF_NOTIFY, MODE_NOTHING);
        return MODE_NAME.equals(v) || MODE_FULL.equals(v) ? v : MODE_NOTHING;
    }

    @PluginMethod
    public void setNotifyPrivacy(PluginCall call) {
        String v = call.getString("mode", MODE_NOTHING);
        if (!MODE_NAME.equals(v) && !MODE_FULL.equals(v)) v = MODE_NOTHING;
        Context ctx = getContext();
        boolean changed = !v.equals(notifyMode(ctx));
        ctx.getSharedPreferences(PREFS, Context.MODE_PRIVATE)
            .edit().putString(PREF_NOTIFY, v).apply();
        // What is already in the tray was built under the old setting. Take it
        // down, history and all, so nothing it showed outlives the change.
        if (changed) clearMessageNotifications(ctx);
        call.resolve();
    }

    static void clearMessageNotifications(Context ctx) {
        TrayHistory.clearAll();
        NotificationManager nm =
            (NotificationManager) ctx.getSystemService(Context.NOTIFICATION_SERVICE);
        if (nm == null) return;
        for (android.service.notification.StatusBarNotification sb : nm.getActiveNotifications()) {
            if (sb.getId() == MSG_NOTIF_ID) nm.cancel(sb.getTag(), MSG_NOTIF_ID);
        }
    }

    /**
     * App Lock as the core holds it, while there is a session to ask; the
     * persisted copy only when there is none (a process restart with the app
     * locked). The page's word is not what decides it.
     */
    private static boolean appLockOn(Context ctx) {
        SharedPreferences p = ctx.getSharedPreferences(PREFS, Context.MODE_PRIVATE);
        Node n = NodeHolder.get();
        if (n != null) {
            try {
                long st = n.appLockState();
                if (st >= 0) {
                    boolean on = st == 1;
                    if (p.getBoolean(PREF_APP_LOCK, false) != on) p.edit().putBoolean(PREF_APP_LOCK, on).apply();
                    return on;
                }
            } catch (Exception ignored) {
            }
        }
        return p.getBoolean(PREF_APP_LOCK, false);
    }

    /** Concord teal, for setColor on notifications. Mirrors --accent in app.css. */
    static final int BRAND_TEAL = 0xFF14A394;

    // ---- notification permission, asked at a moment that makes sense ----
    // This used to fire from MainActivity.onCreate, i.e. on top of the splash,
    // before the user had seen a single pixel. Android 13+ hard-denies after two
    // dismissals and there is no way back except system Settings, so a reflex
    // "no" there silently cost the user every message alert forever. The web
    // layer now asks once the account exists (lib/notify.js).

    @PluginMethod
    public void notificationStatus(PluginCall call) {
        JSObject r = new JSObject();
        boolean enabled = NotificationManagerCompat.from(getContext()).areNotificationsEnabled();
        r.put("enabled", enabled);
        // canRequest false + enabled false means the system dialog will no longer
        // appear — the only route left is Settings, which is what the UI must say.
        boolean canRequest = Build.VERSION.SDK_INT < Build.VERSION_CODES.TIRAMISU
            || getPermissionState(NOTIF_ALIAS) == PermissionState.PROMPT
            || getPermissionState(NOTIF_ALIAS) == PermissionState.PROMPT_WITH_RATIONALE;
        r.put("canRequest", !enabled && canRequest);
        call.resolve(r);
    }

    @PluginMethod
    public void requestNotifications(PluginCall call) {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.TIRAMISU
            || getPermissionState(NOTIF_ALIAS) == PermissionState.GRANTED) {
            notificationStatus(call);
            return;
        }
        requestPermissionForAlias(NOTIF_ALIAS, call, "notifPermissionResult");
    }

    @PermissionCallback
    private void notifPermissionResult(PluginCall call) {
        notificationStatus(call);
    }

    /** Opens this app's system settings page — the only recovery from a hard deny. */
    @PluginMethod
    public void openAppSettings(PluginCall call) {
        try {
            Intent i = new Intent(Settings.ACTION_APPLICATION_DETAILS_SETTINGS,
                Uri.fromParts("package", getContext().getPackageName(), null));
            i.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK);
            getContext().startActivity(i);
            call.resolve();
        } catch (Exception e) {
            call.reject("couldn't open settings", e);
        }
    }

    // ---- window-level bits the web layer owns the policy for ----

    // ---- fingerprint unlock (BioUnlock) -------------------------------------
    // The page asks and hears an outcome code. U, the key and the prompt's
    // words stay on this side.

    private static void bioResult(PluginCall call, String code, String detail) {
        JSObject r = new JSObject();
        r.put("code", code);
        if (detail != null && !detail.isEmpty() && !BioUnlock.OK.equals(code)) r.put("detail", detail);
        call.resolve(r);
    }

    /** {available, enrolled}: a strong biometric here, and both halves of an enrolment. */
    @PluginMethod
    public void bioState(PluginCall call) {
        Node n = NodeHolder.get();
        JSObject r = new JSObject();
        r.put("available", BioUnlock.available(getContext()));
        r.put("enrolled", n != null && BioUnlock.reconcile(getContext(), n));
        call.resolve(r);
    }

    /** Unlock, or open the App Lock gate. Resolves {code}. */
    @PluginMethod
    public void bioUnlock(PluginCall call) {
        Node n = NodeHolder.get();
        if (n == null || !(getActivity() instanceof androidx.fragment.app.FragmentActivity)) {
            bioResult(call, BioUnlock.UNAVAILABLE, "");
            return;
        }
        getActivity().runOnUiThread(() -> BioUnlock.unlock(getActivity(), n, (code, detail) -> bioResult(call, code, detail)));
    }

    /** Turn fingerprint unlock on. {passphrase}: typed in Settings, or absent right after a passphrase unlock. */
    @PluginMethod
    public void bioEnrol(PluginCall call) {
        Node n = NodeHolder.get();
        if (n == null || !(getActivity() instanceof androidx.fragment.app.FragmentActivity)) {
            bioResult(call, BioUnlock.UNAVAILABLE, "");
            return;
        }
        String pass = call.getString("passphrase", "");
        getActivity().runOnUiThread(() -> BioUnlock.enrol(getActivity(), n, pass == null ? "" : pass, (code, detail) -> bioResult(call, code, detail)));
    }

    @PluginMethod
    public void bioDisable(PluginCall call) {
        Node n = NodeHolder.get();
        if (n == null) {
            call.reject("Concord is not running");
            return;
        }
        try {
            BioUnlock.disable(getContext(), n);
            call.resolve();
        } catch (Exception e) {
            call.reject(e.getMessage() == null ? "Could not turn fingerprint unlock off" : e.getMessage());
        }
    }

    /** {window}: seconds Concord stays open after the phone's unlock; 0 is every open (LockWindow). */
    @PluginMethod
    public void bioWindow(PluginCall call) {
        JSObject r = new JSObject();
        r.put("window", LockWindow.get(getContext()));
        call.resolve(r);
    }

    /** {window}: one of LockWindow.CHOICES. Resolves {code}; enrolled, it goes through a prompt. */
    @PluginMethod
    public void setBioWindow(PluginCall call) {
        Node n = NodeHolder.get();
        Integer w = call.getInt("window");
        if (w == null || !LockWindow.valid(w) || !(getActivity() instanceof androidx.fragment.app.FragmentActivity)) {
            bioResult(call, BioUnlock.FAILED, "window");
            return;
        }
        getActivity().runOnUiThread(() -> BioUnlock.setWindow(getActivity(), n, w, (code, detail) -> bioResult(call, code, detail)));
    }

    /** App Lock on → the recents thumbnail is withheld (MainActivity.applySecureFlag); screenshots stay allowed. */
    @PluginMethod
    public void setSecure(PluginCall call) {
        // The page's call is the cue; the core's answer is the value
        // (appLockOn), and the page's only when the core has no session.
        boolean asked = Boolean.TRUE.equals(call.getBoolean("secure", false));
        Node n = NodeHolder.get();
        long st = -1;
        try {
            if (n != null) st = n.appLockState();
        } catch (Exception ignored) {
        }
        boolean on = st >= 0 ? st == 1 : asked;
        // The tray's Reply action follows App Lock too (see replyAction).
        getContext().getSharedPreferences(PREFS, Context.MODE_PRIVATE)
            .edit().putBoolean(PREF_APP_LOCK, on).apply();
        if (getActivity() instanceof MainActivity) ((MainActivity) getActivity()).applySecureFlag(on);
        call.resolve();
    }

    /** Match the system bar icons to Concord's own theme, not the phone's. */
    @PluginMethod
    public void setSystemBarStyle(PluginCall call) {
        boolean light = Boolean.TRUE.equals(call.getBoolean("light", false));
        if (getActivity() instanceof MainActivity) ((MainActivity) getActivity()).applySystemBarStyle(light);
        call.resolve();
    }

    /** First paint: lets the launch splash hand over instead of flashing blank. */
    // The PULL half of the inset bridge. The push half writes --sa-* onto the
    // document from the native side when the window's insets change; this is
    // the page asking for them, which needs no listener to have fired and no
    // earlier push to have survived a document swap. App.svelte asks on mount,
    // again shortly after, and on every orientation change, then applies the
    // same properties itself — so a device on which the push path is silent
    // still ends up with the real bar height under its header.
    @PluginMethod
    public void insets(PluginCall call) {
        if (!(getActivity() instanceof MainActivity)) {
            call.resolve(new JSObject());
            return;
        }
        MainActivity act = (MainActivity) getActivity();
        act.forcePushInsets();
        act.runOnUiThread(() -> {
            try {
                call.resolve(new JSObject(act.insetsJSON()));
            } catch (Exception e) {
                call.resolve(new JSObject());
            }
        });
    }

    // The device, WebView and display scaling for the in-app display
    // diagnostics (MainActivity.displayInfoJSON).
    @PluginMethod
    public void displayInfo(PluginCall call) {
        if (!(getActivity() instanceof MainActivity)) {
            call.resolve(new JSObject());
            return;
        }
        MainActivity act = (MainActivity) getActivity();
        act.runOnUiThread(() -> {
            try {
                call.resolve(new JSObject(act.displayInfoJSON()));
            } catch (Exception e) {
                call.resolve(new JSObject());
            }
        });
    }

    @PluginMethod
    public void appReady(PluginCall call) {
        MainActivity.markWebReady();
        call.resolve();
    }

    // ---- handing the user a file ----
    //
    // `<a download>` is a SILENT no-op in this WebView. Nothing registers a
    // DownloadListener, so a click on a blob: URL with a download attribute
    // produces no file, no error and no clue — which is what every export in
    // the app was doing on Android, and what "Save Image" still was.
    //
    // Two routes, because the two kinds of file want different homes. A
    // document (a report, a history export, an encrypted backup) goes through
    // the storage-access framework: the user picks where it lands, no
    // permission is involved, and it is the only way to reach the folder they
    // actually want. An image goes to the shared Pictures collection instead —
    // a picture saved out of a chat belongs in the gallery, and asking someone
    // to choose a directory for it is a worse answer than putting it where
    // every other app puts theirs. MediaStore has needed no permission for
    // that since API 29, and below that the app's own Pictures directory is
    // still visible to the user.

    /** Bytes from a base64 payload, tolerating a whole `data:` URL. */
    private static byte[] payload(String data) {
        if (data == null) return new byte[0];
        int comma = data.startsWith("data:") ? data.indexOf(',') : -1;
        return Base64.decode(comma >= 0 ? data.substring(comma + 1) : data, Base64.DEFAULT);
    }

    /**
     * Opens the system "save as" sheet for a document. Resolves
     * { saved: true, where } once the bytes are written, or { saved: false }
     * if the user backed out — a cancel is not a failure and must not be
     * reported as one.
     */
    @PluginMethod
    public void saveFile(PluginCall call) {
        String name = call.getString("filename", "concord-export");
        String mime = call.getString("mime", "application/octet-stream");
        try {
            Intent i = new Intent(Intent.ACTION_CREATE_DOCUMENT);
            i.addCategory(Intent.CATEGORY_OPENABLE);
            i.setType(mime);
            i.putExtra(Intent.EXTRA_TITLE, name);
            startActivityForResult(call, i, "saveFileResult");
        } catch (Exception e) {
            call.reject("no app on this device can save a file", e);
        }
    }

    @ActivityCallback
    private void saveFileResult(PluginCall call, ActivityResult result) {
        if (call == null) return;
        JSObject r = new JSObject();
        Uri target = result != null && result.getData() != null ? result.getData().getData() : null;
        if (result == null || result.getResultCode() != Activity.RESULT_OK || target == null) {
            r.put("saved", false);
            call.resolve(r);
            return;
        }
        try (OutputStream os = getContext().getContentResolver().openOutputStream(target)) {
            if (os == null) throw new java.io.IOException("no stream for " + target);
            os.write(payload(call.getString("data", "")));
            os.flush();
        } catch (Exception e) {
            call.reject("couldn't write the file", e);
            return;
        }
        r.put("saved", true);
        r.put("where", "file");
        call.resolve(r);
    }

    /**
     * Saves a large file by streaming it from the core's read endpoint
     * (internal/app/largefile.go) to its destination: Movies, Music or
     * Pictures under a Concord folder for the media types the core renders
     * (Android 10 and later), the system "save as" sheet for anything else.
     * The bytes never pass through the WebView, which could not hold a file
     * this size. Only the core's own loopback read endpoint, on the core's
     * own port, is fetched (SaveTarget). Resolves { saved, where } as saveFile.
     */
    @PluginMethod
    public void saveStream(PluginCall call) {
        String url = call.getString("url", "");
        String name = call.getString("filename", "file");
        String mime = call.getString("mime", "application/octet-stream");
        Node core = NodeHolder.get();
        if (!SaveTarget.isCoreRead(url, core == null ? 0 : core.port())) {
            call.reject("not the core's read endpoint");
            return;
        }
        Uri collection = null;
        String dir = null;
        String kind = SaveTarget.collection(mime);
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q && kind != null) {
            if (kind.equals("video")) {
                collection = MediaStore.Video.Media.EXTERNAL_CONTENT_URI;
                dir = Environment.DIRECTORY_MOVIES;
            } else if (kind.equals("audio")) {
                collection = MediaStore.Audio.Media.EXTERNAL_CONTENT_URI;
                dir = Environment.DIRECTORY_MUSIC;
            } else {
                collection = MediaStore.Images.Media.EXTERNAL_CONTENT_URI;
                dir = Environment.DIRECTORY_PICTURES;
            }
        }
        if (collection == null) {
            try {
                Intent i = new Intent(Intent.ACTION_CREATE_DOCUMENT);
                i.addCategory(Intent.CATEGORY_OPENABLE);
                i.setType(mime);
                i.putExtra(Intent.EXTRA_TITLE, name);
                startActivityForResult(call, i, "saveStreamResult");
            } catch (Exception e) {
                call.reject("no app on this device can save a file", e);
            }
            return;
        }
        final Uri coll = collection;
        final String rel = dir + "/Concord";
        new Thread(() -> {
            ContentValues v = new ContentValues();
            v.put(MediaStore.MediaColumns.DISPLAY_NAME, name);
            v.put(MediaStore.MediaColumns.MIME_TYPE, mime);
            v.put(MediaStore.MediaColumns.RELATIVE_PATH, rel);
            v.put(MediaStore.MediaColumns.IS_PENDING, 1);
            Uri target = null;
            try {
                target = getContext().getContentResolver().insert(coll, v);
                if (target == null) throw new java.io.IOException("MediaStore refused the insert");
                copyFromCore(url, target);
                v.clear();
                v.put(MediaStore.MediaColumns.IS_PENDING, 0);
                getContext().getContentResolver().update(target, v, null, null);
            } catch (Exception e) {
                if (target != null) {
                    try {
                        getContext().getContentResolver().delete(target, null, null);
                    } catch (Exception ignored) {
                    }
                }
                call.reject("couldn't save the file", e);
                return;
            }
            JSObject r = new JSObject();
            r.put("saved", true);
            r.put("where", "gallery");
            call.resolve(r);
        }, "concord-save").start();
    }

    @ActivityCallback
    private void saveStreamResult(PluginCall call, ActivityResult result) {
        if (call == null) return;
        Uri target = result != null && result.getData() != null ? result.getData().getData() : null;
        if (result == null || result.getResultCode() != Activity.RESULT_OK || target == null) {
            JSObject r = new JSObject();
            r.put("saved", false);
            call.resolve(r);
            return;
        }
        String url = call.getString("url", "");
        new Thread(() -> {
            try {
                copyFromCore(url, target);
            } catch (Exception e) {
                try {
                    android.provider.DocumentsContract.deleteDocument(getContext().getContentResolver(), target);
                } catch (Exception ignored) {
                }
                call.reject("couldn't write the file", e);
                return;
            }
            JSObject r = new JSObject();
            r.put("saved", true);
            r.put("where", "file");
            call.resolve(r);
        }, "concord-save").start();
    }

    /** Streams the core's answer for url into target, 256 KiB at a time. */
    private void copyFromCore(String url, Uri target) throws java.io.IOException {
        java.net.HttpURLConnection c = (java.net.HttpURLConnection) new java.net.URL(url).openConnection(java.net.Proxy.NO_PROXY);
        c.setConnectTimeout(10_000);
        // A chunk not on this device yet is fetched first: allow for it.
        c.setReadTimeout(120_000);
        try {
            int code = c.getResponseCode();
            if (code != 200) throw new java.io.IOException("the core answered " + code);
            try (java.io.InputStream in = c.getInputStream();
                 OutputStream os = getContext().getContentResolver().openOutputStream(target)) {
                if (os == null) throw new java.io.IOException("no stream for " + target);
                byte[] buf = new byte[256 * 1024];
                for (int n; (n = in.read(buf)) > 0; ) os.write(buf, 0, n);
                os.flush();
            }
        } finally {
            c.disconnect();
        }
    }

    /**
     * Writes an image into the shared Pictures collection, under a Concord
     * folder, and makes it visible to the gallery. No picker and no
     * permission: this is the one destination a saved picture is ever wanted
     * in, and IS_PENDING keeps a half-written file out of the gallery if the
     * write dies partway.
     */
    @PluginMethod
    public void saveImage(PluginCall call) {
        String name = call.getString("filename", "concord-image.png");
        String mime = call.getString("mime", "image/png");
        ContentValues v = new ContentValues();
        v.put(MediaStore.Images.Media.DISPLAY_NAME, name);
        v.put(MediaStore.Images.Media.MIME_TYPE, mime);
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
            v.put(MediaStore.Images.Media.RELATIVE_PATH, Environment.DIRECTORY_PICTURES + "/Concord");
            v.put(MediaStore.Images.Media.IS_PENDING, 1);
        }
        Uri target = null;
        try {
            target = getContext().getContentResolver().insert(MediaStore.Images.Media.EXTERNAL_CONTENT_URI, v);
            if (target == null) throw new java.io.IOException("MediaStore refused the insert");
            try (OutputStream os = getContext().getContentResolver().openOutputStream(target)) {
                if (os == null) throw new java.io.IOException("no stream for " + target);
                os.write(payload(call.getString("data", "")));
                os.flush();
            }
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
                v.clear();
                v.put(MediaStore.Images.Media.IS_PENDING, 0);
                getContext().getContentResolver().update(target, v, null, null);
            }
        } catch (Exception e) {
            // A pending row with nothing in it would sit in the gallery as a
            // broken thumbnail forever.
            if (target != null) {
                try {
                    getContext().getContentResolver().delete(target, null, null);
                } catch (Exception ignored) {
                }
            }
            call.reject("couldn't save the picture", e);
            return;
        }
        JSObject r = new JSObject();
        r.put("saved", true);
        r.put("where", "gallery");
        call.resolve(r);
    }

    /**
     * FLAG_KEEP_SCREEN_ON while something is worth watching hands-free (a video
     * tile, a screen share, the QR scanner held up to another screen). The web
     * navigator.wakeLock covers calls, but the WebView drops it silently on
     * visibility changes; the window flag has no such failure mode.
     */
    @PluginMethod
    public void setKeepAwake(PluginCall call) {
        boolean on = Boolean.TRUE.equals(call.getBoolean("on", false));
        android.app.Activity act = getActivity();
        if (act != null) {
            act.runOnUiThread(() -> {
                if (on) act.getWindow().addFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON);
                else act.getWindow().clearFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON);
            });
        }
        call.resolve();
    }
}

