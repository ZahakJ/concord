package app.concord.mobile;

import android.Manifest;
import android.content.ContentResolver;
import android.content.ContentUris;
import android.content.Context;
import android.content.Intent;
import android.content.SharedPreferences;
import android.content.pm.PackageManager;
import android.database.ContentObserver;
import android.database.Cursor;
import android.graphics.Bitmap;
import android.graphics.ImageDecoder;
import android.net.Uri;
import android.os.Build;
import android.os.Bundle;
import android.os.CancellationSignal;
import android.os.Handler;
import android.os.Looper;
import android.provider.MediaStore;
import android.provider.Settings;
import android.util.Base64;
import android.util.Size;
import androidx.core.app.ActivityCompat;
import androidx.core.content.ContextCompat;
import com.getcapacitor.JSArray;
import com.getcapacitor.JSObject;
import com.getcapacitor.Plugin;
import com.getcapacitor.PluginCall;
import com.getcapacitor.PluginMethod;
import com.getcapacitor.annotation.CapacitorPlugin;
import com.getcapacitor.annotation.Permission;
import com.getcapacitor.annotation.PermissionCallback;
import java.io.ByteArrayOutputStream;
import java.security.SecureRandom;
import java.util.ArrayList;
import java.util.List;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;

/**
 * ConcordMedia: the "+" panel's photo grid, and nothing else.
 *
 * The whole surface the page gets, every call capped (MediaGridState):
 *   access()         what Android allows: full, partial, none or unsupported
 *   requestAccess()  asks, in one request; only from a tap in the panel
 *   openSettings()   the app's settings page, for "don't ask again"
 *   open()           a new session; the last one's handles are gone
 *   list(session, cursor?, limit<=60)    newest first: {h, kind, w, hgt, durMs, taken}
 *   thumbs(session, handles<=24)         256-px JPEGs re-encoded here; 600 a minute
 *   stage(session, handles<=10)          private copies, neutral names, via ShareIntake
 *   close(session)   that session only; any other is left open
 *   event mediaChanged, debounced 1 s, only while a session is open
 *
 * What never crosses the bridge: a MediaStore id, a URI, a path in the
 * library, a file or album name, a location. A handle is 128 random bits
 * mapped here; a thumbnail is a fresh bitmap, so no EXIF. stage's copies
 * are the one path that does cross (the private cache copy ShareIntake makes
 * for the system picker too), released by the page once read.
 *
 * Refused: while the app is locked or has no session, while the activity is
 * not resumed, and for any session but the current one. Pause ends the
 * session. A SecurityException (a partial grant expired, access revoked in
 * Settings) ends it too, and the page re-reads access() rather than retry.
 */
@CapacitorPlugin(
    name = "ConcordMedia",
    permissions = {
        @Permission(alias = "images", strings = { Manifest.permission.READ_MEDIA_IMAGES }),
        @Permission(alias = "videos", strings = { Manifest.permission.READ_MEDIA_VIDEO }),
        @Permission(alias = "selected", strings = { Manifest.permission.READ_MEDIA_VISUAL_USER_SELECTED }),
    }
)
public class MediaGridPlugin extends Plugin {
    private static final String PREFS = "concord.media";
    private static final String KEY_ASKED = "asked";
    private static final int THUMB_PX = 256;
    private static final int THUMB_QUALITY = 72;
    private static final long CHANGE_DEBOUNCE_MS = 1000;

    private final MediaGridState state = new MediaGridState(new SecureRandom());
    private final ExecutorService exec = Executors.newSingleThreadExecutor();
    private final Handler main = new Handler(Looper.getMainLooper());
    private volatile boolean resumed = true;
    private ContentObserver observer;
    private volatile boolean sessionOpen;
    private final Runnable changed = () -> {
        if (sessionOpen) notifyListeners("mediaChanged", new JSObject());
    };

    // ---- access ----

    @PluginMethod
    public void access(PluginCall call) {
        call.resolve(accessShape());
    }

    @PluginMethod
    public void requestAccess(PluginCall call) {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.TIRAMISU) {
            call.resolve(accessShape());
            return;
        }
        if (!resumed) {
            call.reject("not in the foreground");
            return;
        }
        prefs().edit().putBoolean(KEY_ASKED, true).apply();
        String[] aliases = Build.VERSION.SDK_INT >= Build.VERSION_CODES.UPSIDE_DOWN_CAKE
            ? new String[] { "images", "videos", "selected" }
            : new String[] { "images", "videos" };
        requestPermissionForAliases(aliases, call, "accessAnswered");
    }

    @PermissionCallback
    private void accessAnswered(PluginCall call) {
        // Whatever the answer, the old handles were minted under the old one.
        synchronized (state) {
            state.close();
        }
        call.resolve(accessShape());
    }

    @PluginMethod
    public void openSettings(PluginCall call) {
        Intent i = new Intent(Settings.ACTION_APPLICATION_DETAILS_SETTINGS, Uri.fromParts("package", getContext().getPackageName(), null));
        i.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK);
        getContext().startActivity(i);
        call.resolve();
    }

    private JSObject accessShape() {
        JSObject o = new JSObject();
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.TIRAMISU) {
            o.put("state", "unsupported");
            o.put("images", false);
            o.put("videos", false);
            o.put("canAsk", false);
            return o;
        }
        boolean images = granted(Manifest.permission.READ_MEDIA_IMAGES);
        boolean videos = granted(Manifest.permission.READ_MEDIA_VIDEO);
        boolean selected = Build.VERSION.SDK_INT >= Build.VERSION_CODES.UPSIDE_DOWN_CAKE
            && granted(Manifest.permission.READ_MEDIA_VISUAL_USER_SELECTED);
        String st = images || videos ? "full" : selected ? "partial" : "none";
        // Partial can always ask again (Android shows its "select more"
        // screen). Otherwise: never asked, or Android would still show the
        // dialog (it hides it after a second denial and says so only by
        // returning false here). A dialog dismissed without an answer also
        // reads as a denial; the page offers the system picker either way.
        boolean canAsk = selected || !prefs().getBoolean(KEY_ASKED, false) || rationale();
        o.put("state", st);
        // A partial grant covers the chosen photos and videos alike.
        o.put("images", images || selected);
        o.put("videos", videos || selected);
        o.put("canAsk", "full".equals(st) || canAsk);
        return o;
    }

    private boolean granted(String p) {
        return ContextCompat.checkSelfPermission(getContext(), p) == PackageManager.PERMISSION_GRANTED;
    }

    private boolean rationale() {
        if (getActivity() == null) return false;
        return ActivityCompat.shouldShowRequestPermissionRationale(getActivity(), Manifest.permission.READ_MEDIA_IMAGES)
            || ActivityCompat.shouldShowRequestPermissionRationale(getActivity(), Manifest.permission.READ_MEDIA_VIDEO);
    }

    private SharedPreferences prefs() {
        return getContext().getSharedPreferences(PREFS, Context.MODE_PRIVATE);
    }

    // ---- the session ----

    @PluginMethod
    public void open(PluginCall call) {
        String refusal = refusal();
        if (refusal != null) {
            call.reject(refusal);
            return;
        }
        String s;
        synchronized (state) {
            s = state.open();
        }
        watch(true);
        JSObject o = new JSObject();
        o.put("session", s);
        call.resolve(o);
    }

    /**
     * Ends the named session, and only that one: a late close from a page
     * that has since opened another must not end the newer session.
     */
    @PluginMethod
    public void close(PluginCall call) {
        boolean ended;
        synchronized (state) {
            ended = state.closeIf(call.getString("session"));
        }
        if (ended) watch(false);
        call.resolve();
    }

    private void endSession() {
        synchronized (state) {
            state.close();
        }
        watch(false);
    }

    @Override
    protected void handleOnPause() {
        resumed = false;
        endSession();
    }

    @Override
    protected void handleOnResume() {
        resumed = true;
    }

    @Override
    protected void handleOnDestroy() {
        endSession();
        exec.shutdownNow();
    }

    /** Why a call is refused now, or null. */
    private String refusal() {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.TIRAMISU) return "unsupported";
        if (!resumed) return "not in the foreground";
        if (!sessionUnlocked()) return "locked";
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

    /**
     * The common gate of list, thumbs and stage: the refusal rules, the
     * session, and the per-minute call cap. Returns false having rejected.
     */
    private boolean admit(PluginCall call) {
        String refusal = refusal();
        if (refusal != null) {
            call.reject(refusal);
            return false;
        }
        synchronized (state) {
            if (!state.isCurrent(call.getString("session"))) {
                call.reject("stale session");
                return false;
            }
            if (!state.takeCall(System.currentTimeMillis())) {
                call.reject("too many calls");
                return false;
            }
        }
        return true;
    }

    // ---- list ----

    @PluginMethod
    public void list(PluginCall call) {
        if (!admit(call)) return;
        final int limit;
        final MediaGridState.Keyset after;
        try {
            limit = MediaGridState.listLimit(call.getInt("limit"));
            synchronized (state) {
                after = state.cursor(call.getString("cursor"));
            }
        } catch (IllegalArgumentException e) {
            call.reject(e.getMessage());
            return;
        }
        final String session = call.getString("session");
        exec.execute(() -> {
            try {
                ContentResolver cr = getContext().getContentResolver();
                List<MediaGridState.Row> images = query(cr, MediaGridState.IMAGE, after, limit);
                List<MediaGridState.Row> videos = query(cr, MediaGridState.VIDEO, after, limit);
                List<MediaGridState.Row> page = MediaGridState.merge(images, videos, limit);
                JSArray items = new JSArray();
                JSObject out = new JSObject();
                synchronized (state) {
                    if (!state.isCurrent(session)) {
                        call.reject("stale session");
                        return;
                    }
                    for (MediaGridState.Row r : page) {
                        JSObject it = new JSObject();
                        it.put("h", state.mint(r.kind, r.id));
                        it.put("kind", r.kind == MediaGridState.VIDEO ? "video" : "image");
                        it.put("w", r.w);
                        it.put("hgt", r.h);
                        if (r.kind == MediaGridState.VIDEO) it.put("durMs", r.durMs);
                        // DATE_TAKEN when the file has one, else when it was added.
                        it.put("taken", r.taken > 0 ? r.taken : r.added * 1000);
                        items.put(it);
                    }
                    MediaGridState.Keyset next = MediaGridState.after(page, limit);
                    if (next != null) out.put("next", state.cursorFor(next));
                }
                out.put("items", items);
                call.resolve(out);
            } catch (SecurityException e) {
                lost(call);
            } catch (Exception e) {
                call.reject("could not read the library");
            }
        });
    }

    private static final String[] COLS = {
        MediaStore.MediaColumns._ID,
        MediaStore.MediaColumns.WIDTH,
        MediaStore.MediaColumns.HEIGHT,
        MediaStore.MediaColumns.DURATION,
        MediaStore.MediaColumns.DATE_TAKEN,
        MediaStore.MediaColumns.DATE_ADDED,
    };

    /**
     * One collection, newest first, past the keyset. IS_PENDING and
     * IS_TRASHED rows are left out by MediaStore's own defaults on API 30+.
     */
    private static List<MediaGridState.Row> query(ContentResolver cr, int kind, MediaGridState.Keyset after, int limit) {
        Uri coll = collection(kind);
        Bundle args = new Bundle();
        if (after != null) {
            args.putString(ContentResolver.QUERY_ARG_SQL_SELECTION,
                MediaStore.MediaColumns.DATE_ADDED + " < ? OR (" + MediaStore.MediaColumns.DATE_ADDED + " = ? AND " + MediaStore.MediaColumns._ID + " < ?)");
            String a = Long.toString(after.added);
            args.putStringArray(ContentResolver.QUERY_ARG_SQL_SELECTION_ARGS, new String[] { a, a, Long.toString(after.id) });
        }
        args.putString(ContentResolver.QUERY_ARG_SQL_SORT_ORDER,
            MediaStore.MediaColumns.DATE_ADDED + " DESC, " + MediaStore.MediaColumns._ID + " DESC");
        args.putInt(ContentResolver.QUERY_ARG_LIMIT, limit);
        List<MediaGridState.Row> rows = new ArrayList<>();
        try (Cursor c = cr.query(coll, COLS, args, null)) {
            if (c == null) return rows;
            while (c.moveToNext()) {
                rows.add(new MediaGridState.Row(kind, c.getLong(0), c.getLong(5), c.getInt(1), c.getInt(2),
                    kind == MediaGridState.VIDEO ? c.getLong(3) : 0, c.isNull(4) ? 0 : c.getLong(4)));
            }
        }
        return rows;
    }

    private static Uri collection(int kind) {
        return kind == MediaGridState.VIDEO
            ? MediaStore.Video.Media.getContentUri(MediaStore.VOLUME_EXTERNAL)
            : MediaStore.Images.Media.getContentUri(MediaStore.VOLUME_EXTERNAL);
    }

    // ---- thumbs ----

    @PluginMethod
    public void thumbs(PluginCall call) {
        if (!admit(call)) return;
        final List<MediaGridState.Ref> refs = new ArrayList<>();
        final List<String> hs;
        final JSArray gone = new JSArray();
        try {
            hs = MediaGridState.batch(strings(call.getArray("handles")), MediaGridState.THUMBS_MAX);
        } catch (IllegalArgumentException e) {
            call.reject(e.getMessage());
            return;
        }
        synchronized (state) {
            if (!state.takeThumbs(hs.size(), System.currentTimeMillis())) {
                call.reject("too many thumbnails");
                return;
            }
            for (String h : hs) refs.add(state.resolve(h));
        }
        final String session = call.getString("session");
        exec.execute(() -> {
            JSObject thumbs = new JSObject();
            ContentResolver cr = getContext().getContentResolver();
            try {
                for (int i = 0; i < hs.size(); i++) {
                    MediaGridState.Ref r = refs.get(i);
                    synchronized (state) {
                        if (!state.isCurrent(session)) {
                            call.reject("stale session");
                            return;
                        }
                    }
                    String b64 = r == null ? null : thumb(cr, r);
                    if (b64 == null) gone.put(hs.get(i));
                    else thumbs.put(hs.get(i), b64);
                }
            } catch (SecurityException e) {
                lost(call);
                return;
            }
            JSObject out = new JSObject();
            out.put("thumbs", thumbs);
            out.put("gone", gone);
            call.resolve(out);
        });
    }

    /** A 256-px JPEG, freshly encoded (so no EXIF), as base64; null when the item is gone. */
    private static String thumb(ContentResolver cr, MediaGridState.Ref r) {
        Bitmap bm = null;
        try {
            bm = small(cr, ContentUris.withAppendedId(collection(r.kind), r.id), r.kind != MediaGridState.VIDEO);
            if (bm == null) return null;
            ByteArrayOutputStream out = new ByteArrayOutputStream(16 * 1024);
            if (!bm.compress(Bitmap.CompressFormat.JPEG, THUMB_QUALITY, out)) return null;
            return Base64.encodeToString(out.toByteArray(), Base64.NO_WRAP);
        } catch (SecurityException e) {
            throw e;
        } catch (Exception e) {
            return null; // deleted, unreadable, or no thumbnail: "gone"
        } finally {
            if (bm != null) bm.recycle();
        }
    }

    /**
     * The system's thumbnail, or for a photo whose cached thumbnail is broken (MediaProvider keeps a zero-byte one
     * after a crash, and serves it until the file changes) the photo itself decoded small. Null when neither works.
     */
    private static Bitmap small(ContentResolver cr, Uri u, boolean image) throws Exception {
        try {
            return cr.loadThumbnail(u, new Size(THUMB_PX, THUMB_PX), new CancellationSignal());
        } catch (SecurityException e) {
            throw e;
        } catch (Exception e) {
            if (!image) return null;
        }
        return ImageDecoder.decodeBitmap(ImageDecoder.createSource(cr, u), (d, info, src) -> {
            int w = info.getSize().getWidth(), h = info.getSize().getHeight();
            float k = Math.min(1f, (float) THUMB_PX / Math.max(1, Math.min(w, h)));
            d.setTargetSize(Math.max(1, Math.round(w * k)), Math.max(1, Math.round(h * k)));
            d.setAllocator(ImageDecoder.ALLOCATOR_SOFTWARE);
        });
    }

    // ---- stage ----

    @PluginMethod
    public void stage(PluginCall call) {
        if (!admit(call)) return;
        final List<Uri> uris = new ArrayList<>();
        try {
            List<String> hs = MediaGridState.batch(strings(call.getArray("handles")), MediaGridState.STAGE_MAX);
            synchronized (state) {
                for (String h : hs) {
                    MediaGridState.Ref r = state.resolve(h);
                    if (r == null) throw new IllegalArgumentException("unknown handle");
                    uris.add(ContentUris.withAppendedId(collection(r.kind), r.id));
                }
            }
        } catch (IllegalArgumentException e) {
            call.reject(e.getMessage());
            return;
        }
        // The same copy, caps and skip reasons as the system picker's, with
        // names made from the type ("photo-1.jpg") instead of read.
        ShareIntake.takePicked(getContext(), uris, true, call::resolve);
    }

    // ---- changes ----

    /** Watches the library while a session is open, so a photo just taken appears. */
    private void watch(boolean on) {
        sessionOpen = on;
        main.post(() -> {
            ContentResolver cr = getContext().getContentResolver();
            if (on && observer == null && sessionOpen) {
                observer = new ContentObserver(main) {
                    @Override
                    public void onChange(boolean self) {
                        main.removeCallbacks(changed);
                        main.postDelayed(changed, CHANGE_DEBOUNCE_MS);
                    }
                };
                cr.registerContentObserver(collection(MediaGridState.IMAGE), true, observer);
                cr.registerContentObserver(collection(MediaGridState.VIDEO), true, observer);
            } else if (!on && observer != null) {
                cr.unregisterContentObserver(observer);
                observer = null;
                main.removeCallbacks(changed);
            }
        });
    }

    /** Access went away under us: end the session; the page re-reads access(). */
    private void lost(PluginCall call) {
        endSession();
        call.reject("access changed", "ACCESS_CHANGED");
    }

    private static List<String> strings(JSArray a) {
        List<String> out = new ArrayList<>();
        if (a == null) return out;
        for (int i = 0; i < a.length(); i++) out.add(a.optString(i, null));
        return out;
    }
}
