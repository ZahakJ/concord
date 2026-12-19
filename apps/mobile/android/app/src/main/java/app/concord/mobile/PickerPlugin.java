package app.concord.mobile;

import android.annotation.SuppressLint;
import android.content.Context;
import android.app.Activity;
import android.content.res.Configuration;
import android.graphics.Bitmap;
import android.media.MediaMetadataRetriever;
import android.net.Uri;
import android.os.Build;
import android.os.Handler;
import android.os.IBinder;
import android.os.Looper;
import android.os.SystemClock;
import android.os.ext.SdkExtensions;
import android.util.Base64;
import android.view.Gravity;
import android.view.SurfaceView;
import android.view.View;
import android.view.ViewGroup;
import android.webkit.WebView;
import android.widget.FrameLayout;
import android.widget.photopicker.EmbeddedPhotoPickerClient;
import android.widget.photopicker.EmbeddedPhotoPickerFeatureInfo;
import android.widget.photopicker.EmbeddedPhotoPickerProvider;
import android.widget.photopicker.EmbeddedPhotoPickerProviderFactory;
import android.widget.photopicker.EmbeddedPhotoPickerSession;
import androidx.core.view.ViewCompat;
import androidx.core.view.WindowInsetsCompat;
import com.getcapacitor.JSArray;
import com.getcapacitor.JSObject;
import com.getcapacitor.Plugin;
import com.getcapacitor.PluginCall;
import com.getcapacitor.PluginMethod;
import com.getcapacitor.annotation.CapacitorPlugin;
import java.io.ByteArrayOutputStream;
import java.security.SecureRandom;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.List;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.concurrent.atomic.AtomicBoolean;

/**
 * ConcordPicker: Android's embedded photo picker, drawn in the "+" panel.
 *
 * The picker runs in the system's photo picker process and draws into a
 * SurfaceView this plugin lays over the WebView, exactly where the page's
 * panel leaves room for it. Concord asks for no permission: the system shows
 * the library, and the app is granted read access to each item only when the
 * person taps it, and loses it when they untap it. Page script cannot tap
 * inside the picker (its input goes to the other process), so every grant is
 * a human's tap.
 *
 * The whole surface the page gets:
 *   available()               whether this phone has the embedded picker
 *   open({x,y,w,h,night,keep?})  a session sized to the panel; keep: keys still staged
 *   show({x,y,w,h,expanded?}) the surface over that rectangle (CSS px); resolves once drawn
 *   prime({x,y,w,h}?)         a hidden picker told it is seen again; with a rect, put back there
 *   cover({idle?,expanded?})  the surface off screen; resolves once drawn
 *   deselect({keys}) / reset()  untick some or all picks in the picker
 *   close()                   ends the session and removes the surface
 *   events: picking {key, kind}, picked {key, files, skipped?, thumb?, durMs?},
 *           unpicked {keys}, closed {reason}, covered {}, done {}
 *
 * What never crosses the bridge: a URI, a file name from the library, a path
 * anywhere but share-in. A pick is named by an opaque key (PickerState.Keys).
 * Each grant is copied through ShareIntake (neutral name, UUID file, its caps
 * and skip reasons, and no copy while share-in is full); the page fetches the
 * copy through the file route FrameGuard serves and releases it.
 *
 * Refused while App Lock is up, while the activity is not resumed, and past
 * the call rates. Pause, lock (AppLockTimer, the core's gate and sign-out
 * through NativeNotifier, and a check each second while a session exists), a
 * session error, and three minutes after it was first hidden (PickerState.Idle;
 * later covers or primes do not push that back) close the session and remove the
 * surface; a copy that finishes after that is deleted, and so are the copies
 * delivered to the page and not yet released, on lock and close.
 *
 * Taps. Page script cannot tap inside the picker, but it can move the
 * picker: put it under a spot the person is about to tap for something
 * else, and the tap lands on a photo. So show() places it only where the
 * dock's photo area is (PickerState.toShowPx: full width, a panel's height,
 * docked above the row), and a grant is staged only if the surface was on
 * screen and had not been placed, resized or made visible in the 500 ms
 * before it arrived (PickerState.grantAllowed); any other is revoked at once.
 * The rect is checked again at the moment the surface is put on screen, after
 * it has laid out (a WebView resize meanwhile leaves it parked), and nothing
 * is put there before the last resize or expand change has settled. Taller
 * than a panel only as the dock grows (PickerState.heightAllowed), and told
 * it is expanded only then (expandedFor).
 *
 * Placement. The surface sits above the window (setZOrderOnTop), so nothing
 * of the page can be drawn over the picker and an empty surface shows the
 * page's own panel through it. The page never moves the panel while the
 * picker is on it: it covers first (cover() resolves once the frame without
 * the surface has been committed), runs its own motion over its own
 * placeholder, and shows the picker again when the panel is at rest. A
 * change of the WebView's size (rotation, a split screen) covers it here, in
 * the same layout pass, before the page has drawn its new layout.
 */
@CapacitorPlugin(name = "ConcordPicker")
public class PickerPlugin extends Plugin {
    /** Concord teal, opaque. */
    static final long ACCENT = 0xFF14A394L;
    static final int MAX_PICKS = ShareIntake.MAX_ITEMS;
    /** The picker needs a moment to lay out again at a new size before it is shown. */
    private static final long RESIZE_SETTLE_MS = 140;
    /** ... and to draw again after being told it is visible. */
    private static final long VISIBLE_SETTLE_MS = 48;
    private static final long FRAME_TIMEOUT_MS = 100;
    private static final long LOCK_CHECK_MS = 1000;
    /** Hidden this long, the session is let go; the next show opens another. */
    private static final long IDLE_CLOSE_MS = 3 * 60 * 1000;
    private static final int THUMB_PX = 192;
    /** Copies handed to the page and not yet released, at most (share-in holds no more). */
    private static final int MAX_DELIVERED = ShareIntake.MAX_ITEMS;
    private static final ExecutorService checks = Executors.newSingleThreadExecutor();
    /** Parked: this far left of the window, whatever size the surface is or is about to be. */
    private static final float PARK_X = -100_000f;

    private static volatile PickerPlugin live;

    // resumed and gen are read and written under `lock` only: an open cannot
    // slip in between a pause and the session it ends.
    private final Object lock = new Object();
    private boolean resumed = true;
    private int gen;

    private final Handler main = new Handler(Looper.getMainLooper());
    private final PickerState.Keys<Uri> keys = new PickerState.Keys<>(new SecureRandom(), 64);
    private final PickerState.Rate opens = new PickerState.Rate(8, 60_000);
    private final PickerState.Rate moves = new PickerState.Rate(120, 10_000);

    // Main thread only.
    private SurfaceView view;
    // Not private: the client class below writes it, and a private field
    // makes the compiler add accessors to this class whose signatures name
    // an Android 16 type. Capacitor lists this class's methods at startup,
    // and on Android 15 and older resolving those signatures threw
    // NoClassDefFoundError: the app closed at launch. (PickerOnOldAndroidTest)
    EmbeddedPhotoPickerSession session;
    private boolean opening;
    private int sessionNight = -1;
    private boolean pickerVisible;
    private boolean onScreen;
    private int viewW, viewH;
    private int placeOp;
    private int place; // neutral-name counter for this session
    private boolean expanded;
    /** elapsedRealtime of the last placement, resize or visibility change. */
    private long lastMove;
    /** elapsedRealtime of the last notifyVisibilityChanged(true). */
    private long visibleAt;
    /** One lock-check chain at a time: a chain whose number is not this one stops. */
    private int lockGen;
    /** elapsedRealtime before which a resize or expand change is still being laid out. */
    private long settleUntil;
    /** The height of the last unexpanded photo area shown; 0 before any. */
    private int baseH;
    private final PickerState.Idle idle = new PickerState.Idle(IDLE_CLOSE_MS);

    // The paths of copies handed to the page, until it releases them.
    private final List<String> delivered = new ArrayList<>();

    // ---- availability ----

    /** API 34+ with SDK extension 15: the platform's embedded picker. */
    @SuppressLint("NewApi")
    static boolean supported() {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.UPSIDE_DOWN_CAKE) return false;
        try {
            return SdkExtensions.getExtensionVersion(Build.VERSION_CODES.UPSIDE_DOWN_CAKE) >= 15;
        } catch (Throwable t) {
            return false;
        }
    }

    @Override
    public void load() {
        live = this;
        WebView wv = getBridge().getWebView();
        if (wv != null) {
            wv.addOnLayoutChangeListener((v, l, t, r, b, ol, ot, or, ob) -> {
                if (r - l == or - ol && b - t == ob - ot) return;
                // Any placement under way was checked against the old size:
                // it is dropped, and the page asks again at the new one.
                placeOp++;
                if (onScreen) park();
                if (session != null) notifyListeners("covered", new JSObject());
            });
        }
    }

    @PluginMethod
    public void available(PluginCall call) {
        JSObject o = new JSObject();
        o.put("embedded", supported());
        call.resolve(o);
    }

    // ---- the session ----

    /** Why a call is refused now, or null. resumed is read under the lock. */
    private String refusal(PluginCall call, PickerState.Rate rate) {
        if (!supported()) return "unsupported";
        synchronized (lock) {
            if (!resumed) return "not in the foreground";
        }
        if (!sessionUnlocked()) return "locked";
        if (rate != null && !rate.take(SystemClock.elapsedRealtime())) return "too many calls";
        return null;
    }

    /** The app has a session open and the App Lock gate is not up. */
    private static boolean sessionUnlocked() {
        concord.Node n = NodeHolder.get();
        if (n == null) return false;
        try {
            org.json.JSONObject st = new org.json.JSONObject(n.dispatchJSON("SessionState", "[]")).optJSONObject("result");
            return st != null && st.optBoolean("unlocked", false) && !st.optBoolean("gated", false);
        } catch (Exception e) {
            return false;
        }
    }

    @PluginMethod
    public void open(PluginCall call) {
        String no = refusal(call, opens);
        if (no != null) {
            call.reject(no);
            return;
        }
        final int night = Boolean.TRUE.equals(call.getBoolean("night", false))
            ? Configuration.UI_MODE_NIGHT_YES : Configuration.UI_MODE_NIGHT_NO;
        final List<String> keep = strings(call.getArray("keep"));
        final double x = num(call, "x"), y = num(call, "y"), w = num(call, "w"), h = num(call, "h");
        main.post(() -> {
            if (session != null && sessionNight == night) {
                call.resolve(state("open"));
                return;
            }
            if (opening) {
                call.reject("opening");
                return;
            }
            // Only the size matters here: the panel may still be sliding in,
            // partly below the screen. Where it goes is show()'s business.
            int[] px = toPx(0, 0, w, h);
            if (px == null) {
                call.reject("bad rect");
                return;
            }
            endSession(false);
            final int g;
            synchronized (lock) {
                if (!resumed) {
                    call.reject("not in the foreground");
                    return;
                }
                g = ++gen;
            }
            if (!ensureView(px[2], px[3])) {
                call.reject("no window");
                return;
            }
            keys.retain(keep);
            openSession(g, night, px[2], px[3], keys.uris(), call);
        });
    }

    @SuppressLint("NewApi")
    private void openSession(int g, int night, int w, int h, List<Uri> pre, PluginCall call) {
        IBinder token = view.getHostToken();
        if (token == null || view.getDisplay() == null) {
            call.reject("no window");
            return;
        }
        EmbeddedPhotoPickerFeatureInfo.Builder b = new EmbeddedPhotoPickerFeatureInfo.Builder()
            .setAccentColor(ACCENT)
            .setMaxSelectionLimit(MAX_PICKS)
            .setMimeTypes(Arrays.asList("image/*", "video/*"))
            .setOrderedSelection(true)
            .setThemeNightMode(night);
        if (!pre.isEmpty()) b.setPreSelectedUris(pre);
        opening = true;
        try {
            EmbeddedPhotoPickerProvider p = EmbeddedPhotoPickerProviderFactory.create(getContext());
            p.openSession(token, view.getDisplay().getDisplayId(), w, h, b.build(), getContext().getMainExecutor(),
                new Client(g, night, w, h, pre, call));
        } catch (Throwable t) {
            opening = false;
            android.util.Log.w("ConcordPicker", "open: " + t.getClass().getSimpleName());
            call.reject("picker failed");
        }
    }

    @SuppressLint("NewApi")
    private final class Client implements EmbeddedPhotoPickerClient {
        private final int g;
        private final int night;
        private final int w, h;
        private final List<Uri> pre;
        private PluginCall call;

        Client(int g, int night, int w, int h, List<Uri> pre, PluginCall call) {
            this.g = g;
            this.night = night;
            this.w = w;
            this.h = h;
            this.pre = pre;
            this.call = call;
        }

        private boolean current() {
            synchronized (lock) {
                return g == gen && resumed;
            }
        }

        @Override
        public void onSessionOpened(EmbeddedPhotoPickerSession s) {
            opening = false;
            if (!current() || view == null) {
                try {
                    s.close();
                } catch (Throwable ignored) {
                }
                answer(false, "closed");
                return;
            }
            session = s;
            sessionNight = night;
            pickerVisible = true;
            visibleAt = SystemClock.elapsedRealtime();
            place = 0;
            expanded = false;
            baseH = 0;
            settleUntil = 0;
            watchLock();
            // Opened while the panel slides in: hidden until shown, so the
            // idle close applies from the start.
            armIdle();
            try {
                view.setChildSurfacePackage(s.getSurfacePackage());
                s.notifyPhotoPickerExpanded(false);
            } catch (Throwable t) {
                endSession(true);
                answer(false, "picker failed");
                return;
            }
            answer(true, null);
        }

        @Override
        public void onSessionError(Throwable t) {
            opening = false;
            android.util.Log.w("ConcordPicker", "session error: " + (t == null ? "?" : t.getClass().getSimpleName()));
            if (!current()) return;
            boolean wasOpen = session != null;
            if (!wasOpen && !pre.isEmpty() && call != null && view != null) {
                // The picks kept from before a pause could not be pre-selected
                // (their grants may have gone with the old session): open bare.
                PluginCall c = call;
                call = null;
                keys.clear();
                openSession(g, night, w, h, new ArrayList<>(), c);
                return;
            }
            endSession(false);
            // Picks staged before the error may not be pre-selectable any
            // more; the page gets the fallback and nothing of the session.
            if (call == null && wasOpen) notifyListeners("closed", reason("error"));
            answer(false, "picker failed");
        }

        @Override
        public void onUriPermissionGranted(List<Uri> uris) {
            if (!current() || uris == null) return;
            for (Uri u : uris) granted(g, u);
        }

        @Override
        public void onUriPermissionRevoked(List<Uri> uris) {
            List<String> gone = keys.dropUris(uris);
            if (gone.isEmpty()) return;
            JSObject o = new JSObject();
            o.put("keys", new JSArray(gone));
            notifyListeners("unpicked", o);
        }

        @Override
        public void onSelectionComplete() {
            // The expanded picker's Done: the page lets the panel down again.
            if (current()) notifyListeners("done", new JSObject());
        }

        private void answer(boolean ok, String why) {
            PluginCall c = call;
            call = null;
            if (c == null) return;
            if (ok) c.resolve(state("open"));
            else c.reject(why);
        }
    }

    /** One tap in the picker: a key at once, then the copy, then the chip. */
    private void granted(int g, Uri uri) {
        if (keys.keyOf(uri) != null) return; // a pre-selected item, already staged
        if (!PickerState.grantAllowed(onScreen, lastMove, SystemClock.elapsedRealtime())) {
            // Not on screen, or only just put there: not a tap on a picker
            // the person could see where it was. Untick it, stage nothing.
            revoke(Arrays.asList(uri));
            return;
        }
        String key = keys.add(uri);
        if (key == null) {
            revoke(Arrays.asList(uri));
            return;
        }
        String type = null;
        try {
            type = getContext().getContentResolver().getType(uri);
        } catch (Exception ignored) {
        }
        JSObject start = new JSObject();
        start.put("key", key);
        start.put("kind", type != null && type.startsWith("video/") ? "video" : "image");
        notifyListeners("picking", start);
        final int n = ++place;
        ShareIntake.takeGranted(getContext(), uri, n, data -> copied(g, key, uri, data));
    }

    /** On ShareIntake's worker: the copy is made, or was refused. */
    private void copied(int g, String key, Uri uri, JSObject data) {
        List<String> paths = new ArrayList<>();
        // Over 25 MB a pick is not copied but sealed into the core's store,
        // where it waits under an id until it is sent or discarded.
        List<String> staged = new ArrayList<>();
        org.json.JSONArray files = data.optJSONArray("files");
        if (files == null) files = new org.json.JSONArray();
        for (int i = 0; i < files.length(); i++) {
            org.json.JSONObject f = files.optJSONObject(i);
            if (f == null) continue;
            if (f.has("path")) paths.add(f.optString("path", null));
            else if (f.has("staged")) staged.add(f.optString("staged", ""));
        }
        if (stale(g, key) || !sessionUnlocked()) {
            ShareIntake.release(getContext(), paths);
            ShareIntake.discardStaged(staged);
            return;
        }
        org.json.JSONObject first = files.optJSONObject(0);
        if (first != null && first.optString("type", "").startsWith("video/")) {
            if (!paths.isEmpty()) still(first.optString("path", ""), data);
            else if (!staged.isEmpty()) still(getContext(), uri, data);
        }
        data.put("key", key);
        // Recorded and handed over on the main thread, where a lock, a pause
        // or an untick is handled: checked again there, so nothing reaches
        // the page after the session it belonged to has ended.
        main.post(() -> {
            if (stale(g, key)) {
                ShareIntake.release(getContext(), paths);
                ShareIntake.discardStaged(staged);
                return;
            }
            if (paths.isEmpty() && staged.isEmpty()) {
                // Refused (size, type, unreadable, share-in full): untick it
                // so the picker and the chips agree, and say why.
                keys.dropKey(key);
                revoke(Arrays.asList(uri));
            }
            deliver(paths);
            notifyListeners("picked", data);
        });
    }

    /**
     * The session this tap belonged to has ended, or the pick was unticked
     * while it was being copied: its copy goes too.
     */
    private boolean stale(int g, String key) {
        synchronized (lock) {
            if (g != gen || !resumed) return true;
        }
        return keys.uriOf(key) == null;
    }

    /** Remembers copies handed to the page; past MAX_DELIVERED the oldest are deleted. */
    private void deliver(List<String> paths) {
        List<String> drop = new ArrayList<>();
        synchronized (delivered) {
            for (String p : paths) if (p != null) delivered.add(p);
            while (delivered.size() > MAX_DELIVERED) drop.add(delivered.remove(0));
        }
        if (!drop.isEmpty()) ShareIntake.release(getContext(), drop);
    }

    /** Deletes every copy handed to the page and not yet released. */
    private void releaseDelivered() {
        List<String> all;
        synchronized (delivered) {
            all = new ArrayList<>(delivered);
            delivered.clear();
        }
        if (!all.isEmpty()) ShareIntake.release(getContext(), all);
    }

    /** ConcordCore.releaseShared: the page has these copies, or gave up on them. */
    static void forget(List<String> paths) {
        PickerPlugin p = live;
        if (p == null || paths == null) return;
        synchronized (p.delivered) {
            p.delivered.removeAll(paths);
        }
    }

    /** A video's chip has no picture of its own: one frame, re-encoded, and its length. */
    private static void still(String path, JSObject data) {
        still(r -> r.setDataSource(path), data);
    }

    /** The same, read from the picked item itself (a large video has no copy). */
    private static void still(Context ctx, Uri uri, JSObject data) {
        still(r -> r.setDataSource(ctx, uri), data);
    }

    private interface Source {
        void set(MediaMetadataRetriever r) throws Exception;
    }

    private static void still(Source src, JSObject data) {
        MediaMetadataRetriever r = new MediaMetadataRetriever();
        try {
            src.set(r);
            String d = r.extractMetadata(MediaMetadataRetriever.METADATA_KEY_DURATION);
            if (d != null) data.put("durMs", Long.parseLong(d));
            Bitmap b = r.getScaledFrameAtTime(0, MediaMetadataRetriever.OPTION_CLOSEST_SYNC, THUMB_PX, THUMB_PX);
            if (b != null) {
                ByteArrayOutputStream out = new ByteArrayOutputStream();
                b.compress(Bitmap.CompressFormat.JPEG, 72, out);
                b.recycle();
                data.put("thumb", "data:image/jpeg;base64," + Base64.encodeToString(out.toByteArray(), Base64.NO_WRAP));
            }
        } catch (Throwable ignored) {
            // the chip shows the video glyph instead
        } finally {
            try {
                r.release();
            } catch (Throwable ignored) {
            }
        }
    }

    @SuppressLint("NewApi")
    private void revoke(List<Uri> uris) {
        if (session == null || uris.isEmpty()) return;
        try {
            session.requestRevokeUriPermission(uris);
        } catch (Throwable ignored) {
        }
    }

    @PluginMethod
    public void deselect(PluginCall call) {
        List<Uri> uris = keys.urisOf(strings(call.getArray("keys")));
        main.post(() -> revoke(uris));
        call.resolve();
    }

    /** After Send: nothing is ticked in the picker any more. */
    @PluginMethod
    public void reset(PluginCall call) {
        List<Uri> uris = keys.uris();
        main.post(() -> {
            revoke(uris);
            place = 0;
        });
        call.resolve();
    }

    @PluginMethod
    public void close(PluginCall call) {
        main.post(() -> {
            endSession(false);
            keys.clear();
            releaseDelivered();
        });
        call.resolve();
    }

    // ---- placement ----

    @PluginMethod
    public void show(PluginCall call) {
        String no = refusal(call, moves);
        if (no != null) {
            call.reject(no);
            return;
        }
        final double x = num(call, "x"), y = num(call, "y"), w = num(call, "w"), h = num(call, "h");
        final boolean grow = Boolean.TRUE.equals(call.getBoolean("expanded", false));
        main.post(() -> {
            if (session == null || view == null) {
                call.reject("no session");
                return;
            }
            int[] px = toShowPx(x, y, w, h);
            if (px == null || !PickerState.heightAllowed(px[3], webH(), density())) {
                call.reject("bad rect");
                return;
            }
            final int op = ++placeOp;
            // Told it is expanded only when the area is taller than the
            // panel's own: the expanded picker's controls want the room.
            boolean exp = PickerState.expandedFor(grow, px[3], baseH);
            // Park, resize, let it lay out, then show: a picker half laid out
            // at its new size is never on screen, so never touchable.
            if (px[2] != viewW || px[3] != viewH || exp != expanded) {
                park();
                if (exp != expanded) setExpanded(exp);
                if (px[2] != viewW || px[3] != viewH) {
                    size(px[2], px[3]);
                    notifyResized(px[2], px[3]);
                }
                settle();
            }
            if (!pickerVisible) setVisible(true);
            final boolean base = !grow;
            Runnable put = () -> {
                if (op != placeOp || view == null || session == null) {
                    call.resolve(shown(false));
                    return;
                }
                // Checked again now: the WebView may have moved or changed
                // size while the picker laid out.
                if (!placeAgain(x, y, w, h, px)) {
                    call.resolve(shown(false));
                    return;
                }
                if (base) baseH = px[3];
                afterFrame(() -> call.resolve(shown(op == placeOp)));
            };
            whenSettled(op, put);
        });
    }

    /**
     * Puts the parked picker at {@code px} if the page's rect still maps to
     * exactly that, in the dock's place; otherwise leaves it parked and asks
     * the page to place it again. Main thread.
     */
    private boolean placeAgain(double x, double y, double w, double h, int[] px) {
        int[] now = toShowPx(x, y, w, h);
        if (now == null || !Arrays.equals(now, px) || now[2] != viewW || now[3] != viewH
                || !PickerState.heightAllowed(now[3], webH(), density())) {
            park();
            notifyListeners("covered", new JSObject());
            return false;
        }
        boolean moved = view.getTranslationX() != px[0] || view.getTranslationY() != px[1] || !onScreen;
        view.setTranslationX(px[0]);
        view.setTranslationY(px[1]);
        if (moved) lastMove = SystemClock.elapsedRealtime();
        onScreen = true;
        idleClear();
        return true;
    }

    /** A resize or expand change: nothing goes on screen until it has been laid out. */
    private void settle() {
        long now = SystemClock.elapsedRealtime();
        lastMove = now;
        settleUntil = Math.max(settleUntil, now + RESIZE_SETTLE_MS);
    }

    /** Runs r once the latest resize, expand change and visibility change have settled, if op is still current. */
    private void whenSettled(int op, Runnable r) {
        long wait = PickerState.settleWait(SystemClock.elapsedRealtime(), settleUntil, visibleAt, VISIBLE_SETTLE_MS);
        if (wait <= 0) {
            r.run();
            return;
        }
        main.postDelayed(() -> {
            // A change made meanwhile (cover with expanded) pushes it on.
            if (op == placeOp && PickerState.settleWait(SystemClock.elapsedRealtime(), settleUntil, visibleAt, VISIBLE_SETTLE_MS) > 0) {
                whenSettled(op, r);
            } else {
                r.run();
            }
        }, wait);
    }

    /**
     * The panel is about to show the photos again (back from Express, the
     * More page or the keyboard): the hidden picker is told it is seen,
     * while still off screen, so it has drawn by the time it is put back.
     * With the rectangle it was last shown at, and the surface still that
     * size, it is put back there once drawn, a frame before the page draws
     * its panel, so no frame shows the panel without it. The same checks as
     * show() (the dock's place, the moves rate, the tap guard re-armed).
     * Resolves {placed} once that has happened, or the settle has passed.
     */
    @PluginMethod
    public void prime(PluginCall call) {
        String no = refusal(call, moves);
        if (no != null) {
            call.reject(no);
            return;
        }
        final double x = num(call, "x"), y = num(call, "y"), w = num(call, "w"), h = num(call, "h");
        main.post(() -> {
            if (session == null || view == null) {
                call.resolve(state("none"));
                return;
            }
            // The idle close is not touched: priming without being put back
            // keeps nothing alive past IDLE_CLOSE_MS.
            final int op = ++placeOp;
            int[] px = Double.isNaN(x) ? null : toShowPx(x, y, w, h);
            // Only back where it was, unexpanded and the same size: anything
            // else is show()'s, with its resize.
            final int[] at = px != null && !expanded && px[2] == viewW && px[3] == viewH && px[3] == baseH ? px : null;
            if (!pickerVisible) setVisible(true);
            whenSettled(op, () -> {
                JSObject o = state("open");
                if (at != null && op == placeOp && view != null && session != null && placeAgain(x, y, w, h, at)) {
                    o.put("placed", true);
                    afterFrame(() -> call.resolve(o));
                    return;
                }
                call.resolve(o);
            });
        });
    }

    /**
     * Off screen, and with idle the picker is told it is not seen. Never
     * refused. The session stays (the dock may come back to the photos at
     * once) and closes after IDLE_CLOSE_MS off screen.
     */
    @PluginMethod
    public void cover(PluginCall call) {
        final boolean idle = Boolean.TRUE.equals(call.getBoolean("idle", false));
        final Boolean grow = call.getBoolean("expanded", null);
        main.post(() -> {
            placeOp++;
            boolean moved = park();
            // About to grow or come down: the picker changes its layout
            // while hidden, not on screen after the panel has settled.
            // Only to grow from a panel already shown at its own height; show()
            // corrects it to the height it is then given.
            boolean exp = grow != null && grow && baseH > 0;
            if (grow != null && exp != expanded && session != null) {
                setExpanded(exp);
                settle();
            }
            if (idle && pickerVisible) setVisible(false);
            armIdle();
            if (moved) afterFrame(call::resolve);
            else call.resolve();
        });
    }

    /**
     * Main thread: hidden, the session closes IDLE_CLOSE_MS after it was first
     * hidden unless it is put on screen meanwhile. Arming again while armed
     * changes nothing, so repeated covers and primes cannot hold it open.
     */
    private void armIdle() {
        if (session == null) return;
        long d = idle.arm(SystemClock.elapsedRealtime());
        if (d >= 0) main.postDelayed(idleClose, d);
    }

    /** On screen again: the idle close is off until it is hidden again. */
    private void idleClear() {
        idle.clear();
        main.removeCallbacks(idleClose);
    }

    private final Runnable idleClose = this::idleTick;

    private void idleTick() {
        if (session == null || onScreen || !idle.armed()) return;
        if (!idle.due(SystemClock.elapsedRealtime())) {
            main.postDelayed(idleClose, 1000);
            return;
        }
        idle.clear();
        shut("idle");
    }

    private int webH() {
        WebView wv = getBridge().getWebView();
        return wv == null ? 0 : wv.getHeight();
    }

    private float density() {
        return getContext().getResources().getDisplayMetrics().density;
    }

    /** toPx with show()'s shape and place (PickerState.toShowPx). */
    private int[] toShowPx(double x, double y, double w, double h) {
        WebView wv = getBridge().getWebView();
        Activity a = getActivity();
        if (wv == null || a == null) return null;
        View content = a.findViewById(android.R.id.content);
        if (content == null) return null;
        int[] wl = new int[2], cl = new int[2];
        wv.getLocationInWindow(wl);
        content.getLocationInWindow(cl);
        float density = wv.getResources().getDisplayMetrics().density;
        // The gesture bar's inset as the page pays it: the part of the
        // navigation bar that lies over the WebView.
        int inset = 0;
        WindowInsetsCompat wi = ViewCompat.getRootWindowInsets(wv);
        View root = wv.getRootView();
        if (wi != null && root != null) {
            int bars = wi.getInsets(WindowInsetsCompat.Type.navigationBars()).bottom;
            inset = Math.max(0, bars - Math.max(0, root.getHeight() - (wl[1] + wv.getHeight())));
        }
        return PickerState.toShowPx(x, y, w, h, density, wl[0] - cl[0], wl[1] - cl[1], wv.getWidth(), wv.getHeight(), inset);
    }

    private int[] toPx(double x, double y, double w, double h) {
        WebView wv = getBridge().getWebView();
        Activity a = getActivity();
        if (wv == null || a == null) return null;
        View content = a.findViewById(android.R.id.content);
        if (content == null) return null;
        int[] wl = new int[2], cl = new int[2];
        wv.getLocationInWindow(wl);
        content.getLocationInWindow(cl);
        float density = wv.getResources().getDisplayMetrics().density;
        return PickerState.toPx(x, y, w, h, density, wl[0] - cl[0], wl[1] - cl[1], wv.getWidth(), wv.getHeight());
    }

    private boolean ensureView(int w, int h) {
        if (view != null) {
            size(w, h);
            return true;
        }
        Activity a = getActivity();
        if (a == null) return false;
        ViewGroup content = a.findViewById(android.R.id.content);
        if (content == null) return false;
        SurfaceView v = new SurfaceView(a);
        // Above the window: the page cannot draw over the picker, and until
        // the picker has drawn, the page's own panel shows through.
        v.setZOrderOnTop(true);
        v.setFocusable(false);
        v.setImportantForAccessibility(View.IMPORTANT_FOR_ACCESSIBILITY_AUTO);
        FrameLayout.LayoutParams lp = new FrameLayout.LayoutParams(w, h, Gravity.TOP | Gravity.START);
        v.setLayoutParams(lp);
        viewW = w;
        viewH = h;
        view = v;
        park();
        content.addView(v);
        return v.isAttachedToWindow();
    }

    private void size(int w, int h) {
        if (view == null || (w == viewW && h == viewH)) return;
        ViewGroup.LayoutParams lp = view.getLayoutParams();
        lp.width = w;
        lp.height = h;
        view.setLayoutParams(lp);
        viewW = w;
        viewH = h;
    }

    /**
     * Far off the left edge, whatever size it is or is about to be; true if
     * that moved it. Hidden from now: the idle close is armed if it is not.
     */
    private boolean park() {
        if (view == null) return false;
        if (onScreen) lastMove = SystemClock.elapsedRealtime();
        onScreen = false;
        armIdle();
        if (view.getTranslationX() == PARK_X) return false;
        view.setTranslationX(PARK_X);
        return true;
    }

    @SuppressLint("NewApi")
    private void notifyResized(int w, int h) {
        try {
            if (session != null) session.notifyResized(w, h);
        } catch (Throwable ignored) {
        }
    }

    @SuppressLint("NewApi")
    private void setVisible(boolean on) {
        pickerVisible = on;
        lastMove = SystemClock.elapsedRealtime();
        if (on) visibleAt = lastMove;
        try {
            if (session != null) session.notifyVisibilityChanged(on);
        } catch (Throwable ignored) {
        }
    }

    @SuppressLint("NewApi")
    private void setExpanded(boolean on) {
        expanded = on;
        try {
            if (session != null) session.notifyPhotoPickerExpanded(on);
        } catch (Throwable ignored) {
        }
    }

    /** Runs r once the frame with the latest change is on its way to the display. */
    private void afterFrame(Runnable r) {
        AtomicBoolean once = new AtomicBoolean();
        Runnable go = () -> {
            if (once.compareAndSet(false, true)) r.run();
        };
        if (view == null || !view.isAttachedToWindow()) {
            go.run();
            return;
        }
        view.getViewTreeObserver().registerFrameCommitCallback(go);
        view.invalidate();
        main.postDelayed(go, FRAME_TIMEOUT_MS);
    }

    /**
     * While a session exists, on screen or not, App Lock closing the gate or
     * the session ending takes it down within a second. The gate's own event
     * (NativeNotifier) and AppLockTimer are quicker; this is the floor. One
     * chain at a time: a chain started before the newest stops at its next
     * tick, so watchLock() never stacks a second one.
     */
    private void watchLock() {
        final int lg = ++lockGen;
        main.postDelayed(() -> lockTick(lg), LOCK_CHECK_MS);
    }

    private void lockTick(int lg) {
        if (lg != lockGen || session == null) return;
        checks.execute(() -> {
            boolean ok = sessionUnlocked();
            main.post(() -> {
                if (lg != lockGen || session == null) return;
                if (!ok) shut("lock");
                else main.postDelayed(() -> lockTick(lg), LOCK_CHECK_MS);
            });
        });
    }

    // ---- ending ----

    /** Main thread. Closes the session and removes the surface; keys are kept for a reopen unless cleared. */
    @SuppressLint("NewApi")
    private void endSession(boolean emit) {
        synchronized (lock) {
            gen++;
        }
        placeOp++;
        lockGen++;
        idleClear();
        opening = false;
        boolean had = session != null || view != null;
        if (session != null) {
            try {
                session.close();
            } catch (Throwable ignored) {
            }
        }
        session = null;
        sessionNight = -1;
        pickerVisible = false;
        expanded = false;
        baseH = 0;
        settleUntil = 0;
        onScreen = false;
        if (view != null) {
            ViewGroup p = (ViewGroup) view.getParent();
            if (p != null) p.removeView(view);
            view = null;
        }
        viewW = viewH = 0;
        if (emit && had) notifyListeners("closed", reason("closed"));
    }

    private void shut(String why) {
        boolean had = session != null || view != null;
        endSession(false);
        if (!"pause".equals(why) && !"idle".equals(why)) keys.clear();
        if ("lock".equals(why)) releaseDelivered();
        if (had) notifyListeners("closed", reason(why));
    }

    /**
     * The gate closed (AppLockTimer: screen off, the timer;
     * NativeNotifier: the core's own gate event), or the session ended (sign
     * out). Safe from any thread.
     */
    static void lockNow() {
        PickerPlugin p = live;
        if (p != null) p.main.post(() -> p.shut("lock"));
    }

    @Override
    protected void handleOnPause() {
        synchronized (lock) {
            resumed = false;
            gen++;
        }
        shut("pause");
    }

    @Override
    protected void handleOnResume() {
        synchronized (lock) {
            resumed = true;
        }
        // Back in front: the session ended at the pause, and an open the page
        // asked for meanwhile was refused. "covered" makes the page ask again
        // if the panel is still showing the photos (refused while locked).
        notifyListeners("covered", new JSObject());
    }

    @SuppressLint("NewApi")
    @Override
    protected void handleOnConfigurationChanged(Configuration c) {
        placeOp++;
        if (onScreen) park();
        if (session != null) notifyListeners("covered", new JSObject());
        try {
            if (session != null) session.notifyConfigurationChanged(c);
        } catch (Throwable ignored) {
        }
    }

    @Override
    protected void handleOnDestroy() {
        if (live == this) live = null;
        endSession(false);
        keys.clear();
        releaseDelivered();
    }

    // ---- small things ----

    private static JSObject state(String s) {
        JSObject o = new JSObject();
        o.put("state", s);
        return o;
    }

    private static JSObject shown(boolean on) {
        JSObject o = new JSObject();
        o.put("shown", on);
        return o;
    }

    private static JSObject reason(String r) {
        JSObject o = new JSObject();
        o.put("reason", r);
        return o;
    }

    private static double num(PluginCall call, String k) {
        Double d = call.getDouble(k);
        return d == null ? Double.NaN : d;
    }

    private static List<String> strings(JSArray a) {
        List<String> out = new ArrayList<>();
        if (a == null) return out;
        for (int i = 0; i < a.length() && i < 64; i++) {
            String s = a.optString(i, null);
            if (s != null && s.length() <= 32) out.add(s);
        }
        return out;
    }
}
