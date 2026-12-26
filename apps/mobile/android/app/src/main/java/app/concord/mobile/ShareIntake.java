package app.concord.mobile;

import android.content.ContentResolver;
import android.content.Context;
import android.content.Intent;
import android.content.pm.ProviderInfo;
import android.database.Cursor;
import android.net.Uri;
import android.os.Build;
import android.provider.OpenableColumns;
import android.webkit.MimeTypeMap;

import com.getcapacitor.JSArray;
import com.getcapacitor.JSObject;

import org.json.JSONArray;
import org.json.JSONObject;

import concord.Node;

import java.io.File;
import java.io.FileInputStream;
import java.io.FileOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.net.HttpURLConnection;
import java.net.Proxy;
import java.net.URL;
import java.net.URLEncoder;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.List;
import java.util.UUID;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;

/**
 * Pictures and videos shared INTO Concord from another app's share sheet, or
 * picked in the system photo picker from the "+" sheet (takePicked).
 *
 * The bytes arrive as content:// URIs that only this activity has been granted
 * to read, and only for a while. The page cannot open them, so one up to the
 * composer's one-piece limit (25 MB) is copied here — off the main thread —
 * into a private cache directory, and the page is handed each copy's path. It
 * fetches the copy through Capacitor's local file route (convertFileSrc), turns
 * it into a File and stages it through the composer's ordinary attachFile, the
 * same door a picked or dropped file goes through; then it asks for the copies
 * to be deleted (releaseShared). Anything left behind by a page that never got
 * that far is cleared the next time the plugin loads.
 *
 * A larger one, up to the core's large-file limit (8 GiB), is not copied: it
 * is streamed from the URI into the core's large-file store through the same
 * ingest endpoint the composer's own large files use (BeginFileIngest, then
 * POST /files/ingest on the loopback API), in 64 KiB pieces, so no more of it
 * than that is ever in memory and no second copy of it is ever on disk. The
 * page is handed the staged file's id and holds it in the composer's tray like
 * a large file it staged itself. A provider that will not say how large the
 * file is gets the old copy first (the ingest needs the size up front), which
 * is streamed into the store and deleted at once when it turns out large.
 *
 * Nothing is sent: a shared picture lands as a staged attachment the user can
 * look at, caption, or remove before pressing Send.
 */
final class ShareIntake {
    /** Composer.svelte's MAX_FILE_BYTES — the largest file handed over as a copy. */
    static final long MAX_BYTES = 25L * 1024 * 1024;
    /** The core's MaxDirectFileSize (lib/largefile.js LARGE_MAX) — the largest file at all. */
    static final long LARGE_MAX = 8L * 1024 * 1024 * 1024;
    private static final long ROOM_STEP = 8L << 20;
    private static final long ROOM_SPARE = 256L << 20;
    /** A share sheet multi-select is a handful of pictures, not an album. */
    static final int MAX_ITEMS = 10;

    private static final String DIR = "share-in";
    private static final ExecutorService exec = Executors.newSingleThreadExecutor();

    private ShareIntake() {}

    static File dir(Context ctx) {
        return new File(ctx.getCacheDir(), DIR);
    }

    /**
     * True for an intent this class should take: a SEND or SEND_MULTIPLE of
     * pictures or videos. Text shares (text/*, even ones that also carry a
     * stream) stay on the text path in MainActivity.
     */
    static boolean wants(Intent intent) {
        if (intent == null) return false;
        String action = intent.getAction();
        if (!Intent.ACTION_SEND.equals(action) && !Intent.ACTION_SEND_MULTIPLE.equals(action)) return false;
        return isMedia(intent.getType());
    }

    /**
     * Reads the intent's streams on a worker thread and emits one "shareIn"
     * event with the staged copies. The stream extras are removed before
     * returning so a re-delivered intent cannot stage the same share twice.
     */
    static void take(Context ctx, Intent intent) {
        final List<Uri> uris = new ArrayList<>();
        if (Intent.ACTION_SEND_MULTIPLE.equals(intent.getAction())) {
            ArrayList<Uri> list = streamsOf(intent);
            if (list != null) uris.addAll(list);
        } else {
            Uri u = streamOf(intent);
            if (u != null) uris.add(u);
        }
        String text = intent.getStringExtra(Intent.EXTRA_TEXT);
        final String caption = text != null ? text.trim() : "";
        final String intentType = intent.getType();
        intent.removeExtra(Intent.EXTRA_STREAM);
        intent.removeExtra(Intent.EXTRA_TEXT);
        if (uris.isEmpty() && caption.isEmpty()) return;

        final Context app = ctx.getApplicationContext();
        exec.execute(() -> {
            JSObject data = copyAll(app, uris, intentType, false, true);
            if (!caption.isEmpty()) data.put("text", caption);
            ConcordCorePlugin.emitShare(data);
        });
    }

    /**
     * What the system photo picker returned (ConcordCorePlugin.pickMedia):
     * copied the same way as a share, under the same caps, off the main
     * thread, and handed to {@code done} as {files, skipped?}.
     */
    static void takePicked(Context ctx, List<Uri> uris, java.util.function.Consumer<JSObject> done) {
        takePicked(ctx, uris, false, done);
    }

    /**
     * As above; with {@code neutral}, the copies are named "photo-1.jpg",
     * "video-2.mp4" and so on from their type alone, and the provider's file
     * name is never read.
     */
    static void takePicked(Context ctx, List<Uri> uris, boolean neutral, java.util.function.Consumer<JSObject> done) {
        final Context app = ctx.getApplicationContext();
        final List<Uri> list = new ArrayList<>(uris);
        exec.execute(() -> done.accept(copyAll(app, list, null, neutral)));
    }

    /**
     * Most staged copies share-in may hold at once, and their total size. A
     * copy is refused (skipped as "count") while the folder is over either,
     * so nothing that hands Concord URIs, a human tapping the embedded picker
     * included, can fill the cache faster than the page reads and releases.
     */
    static final int MAX_HELD_FILES = 10;
    static final long MAX_HELD_BYTES = 250L * 1024 * 1024;

    /** Whether a folder holding {@code files} copies of {@code bytes} in all may take one more. Pure. */
    static boolean hasRoom(int files, long bytes) {
        return files < MAX_HELD_FILES && bytes < MAX_HELD_BYTES;
    }

    /** hasRoom for the folder as it is now. */
    static boolean hasRoom(Context ctx) {
        File[] held = dir(ctx).listFiles();
        if (held == null) return true;
        long bytes = 0;
        for (File f : held) bytes += f.length();
        return hasRoom(held.length, bytes);
    }

    /**
     * The embedded picker's grants (PickerPlugin), one at a time: the copy is
     * made on ShareIntake's own worker, under a neutral name ("photo-3.jpg"),
     * with the same caps and skip reasons as a pick, and handed to
     * {@code done} as {files, skipped?}. Refused as "count" while the folder
     * has no room (hasRoom).
     */
    static void takeGranted(Context ctx, Uri uri, int place, java.util.function.Consumer<JSObject> done) {
        final Context app = ctx.getApplicationContext();
        exec.execute(() -> {
            JSArray files = new JSArray();
            JSArray skipped = new JSArray();
            if (!hasRoom(app)) {
                skipped.put(skip(null, "count"));
            } else {
                openBy = System.currentTimeMillis() + OPEN_WAIT_MS;
                JSObject item = copy(app, uri, null, skipped, Math.max(1, place), false);
                if (item != null) files.put(item);
            }
            JSObject data = new JSObject();
            data.put("files", files);
            if (skipped.length() > 0) data.put("skipped", skipped);
            done.accept(data);
        });
    }

    private static JSObject copyAll(Context app, List<Uri> uris, String intentType, boolean neutral) {
        return copyAll(app, uris, intentType, neutral, false);
    }

    /**
     * Copies up to MAX_ITEMS of the streams; the rest are reported as
     * skipped. {@code shared}: the streams came from another app's share, with
     * no tap inside Concord, and are held to what the core lets in that way
     * (SharedIngestRoom); past it an item waits for the person's tap
     * ({deferred}, takeDeferred).
     */
    private static JSObject copyAll(Context app, List<Uri> uris, String intentType, boolean neutral, boolean shared) {
        JSArray files = new JSArray();
        JSArray skipped = new JSArray();
        int n = 0;
        // One wait for an unlock per share, not per item in it.
        openBy = System.currentTimeMillis() + OPEN_WAIT_MS;
        for (Uri uri : uris) {
            if (n >= MAX_ITEMS) {
                skipped.put(skip(null, "count"));
                continue;
            }
            JSObject item = copy(app, uri, intentType, skipped, neutral ? n + 1 : 0, shared);
            if (item != null) {
                files.put(item);
                n++;
            }
        }
        JSObject data = new JSObject();
        data.put("files", files);
        if (skipped.length() > 0) data.put("skipped", skipped);
        return data;
    }

    /**
     * Drops files sealed into the core's store that will never reach the page
     * (the pick went stale while it was being read). Best effort: the core
     * forgets them at its next start anyway.
     */
    static void discardStaged(List<String> ids) {
        if (ids == null || ids.isEmpty()) return;
        final List<String> copy = new java.util.ArrayList<>(ids);
        // On the worker, never the caller's thread (it may be the main one).
        exec.execute(() -> {
            Node n = NodeHolder.get();
            if (n == null) return;
            for (String id : copy) {
                if (id == null || id.isEmpty()) continue;
                try {
                    n.dispatchJSON("DiscardStagedFile", new JSONArray().put(id).toString());
                } catch (Exception ignored) {
                    // gone already
                }
            }
        });
    }

    /** Deletes staged copies the page has finished with. Only ever inside DIR. */
    static void release(Context ctx, List<String> paths) {
        File root;
        try {
            root = dir(ctx).getCanonicalFile();
        } catch (IOException e) {
            return;
        }
        for (String p : paths) {
            if (p == null) continue;
            try {
                File f = new File(p).getCanonicalFile();
                if (root.equals(f.getParentFile())) f.delete();
            } catch (IOException ignored) {
                // not ours to touch
            }
        }
    }

    /** Clears every copy — run at plugin load, before any share of this launch is taken. */
    static void clearAll(Context ctx) {
        File[] left = dir(ctx).listFiles();
        if (left == null) return;
        for (File f : left) f.delete();
    }

    @SuppressWarnings("deprecation")
    private static Uri streamOf(Intent intent) {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
            return intent.getParcelableExtra(Intent.EXTRA_STREAM, Uri.class);
        }
        return intent.getParcelableExtra(Intent.EXTRA_STREAM);
    }

    @SuppressWarnings("deprecation")
    private static ArrayList<Uri> streamsOf(Intent intent) {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
            return intent.getParcelableArrayListExtra(Intent.EXTRA_STREAM, Uri.class);
        }
        return intent.getParcelableArrayListExtra(Intent.EXTRA_STREAM);
    }

    private static JSObject skip(String name, String reason) {
        JSObject o = new JSObject();
        if (name != null) o.put("name", name);
        o.put("reason", reason);
        return o;
    }

    /** neutral: 0 to use the provider's name, else this item's 1-based place. */
    private static JSObject copy(Context ctx, Uri uri, String intentType, JSArray skipped, int neutral, boolean shared) {
        if (uri == null) return null;
        // content:// only. A file:// URI names a path, and a share sheet is a
        // door any installed app can knock on: "share" this app's own private
        // files (keys, the database) and they would be staged as an attachment
        // one tap from being sent. For the same reason a content URI served by
        // one of this app's OWN providers is refused — the FileProvider exposes
        // the cache directory, and nothing legitimate shares Concord's own
        // files back into Concord.
        if (!ContentResolver.SCHEME_CONTENT.equals(uri.getScheme()) || ownAuthority(ctx, uri.getAuthority())) {
            skipped.put(skip(null, "unreadable"));
            return null;
        }
        ContentResolver cr = ctx.getContentResolver();
        String name = null;
        long declared = -1;
        String[] cols = neutral > 0
            ? new String[] { OpenableColumns.SIZE }
            : new String[] { OpenableColumns.DISPLAY_NAME, OpenableColumns.SIZE };
        try (Cursor c = cr.query(uri, cols, null, null, null)) {
            if (c != null && c.moveToFirst()) {
                int ni = c.getColumnIndex(OpenableColumns.DISPLAY_NAME);
                int si = c.getColumnIndex(OpenableColumns.SIZE);
                if (ni >= 0 && !c.isNull(ni)) name = c.getString(ni);
                if (si >= 0 && !c.isNull(si)) declared = c.getLong(si);
            }
        } catch (Exception ignored) {
            // Metadata is a nicety; the stream is what matters.
        }
        String type = null;
        try {
            type = cr.getType(uri);
        } catch (Exception ignored) {
            // fall back to the intent's own type below
        }
        // The resolver's per-item answer first (a multi-select says only
        // "image/*" on the intent); the intent's type when it is specific and
        // the provider would not say.
        if (!isMedia(type) && isMedia(intentType) && !intentType.endsWith("/*")) type = intentType;
        if (!isMedia(type)) {
            skipped.put(skip(name, "type"));
            return null;
        }
        if (neutral > 0) {
            name = neutralName(type, neutral, MimeTypeMap.getSingleton().getExtensionFromMimeType(type));
        } else if (name == null || name.trim().isEmpty()) {
            String ext = MimeTypeMap.getSingleton().getExtensionFromMimeType(type);
            name = "shared" + (ext != null ? "." + ext : "");
        }
        if (declared > LARGE_MAX) {
            skipped.put(skip(name, "size"));
            return null;
        }
        final String fName = name, fType = type;
        final long fSize = declared;
        final Deferral later = shared ? () -> deferred(uri, intentType, fName, fType, fSize) : null;
        if (declared > MAX_BYTES) {
            // Shared with no tap: past what the core lets in that way, it
            // waits for the person's tap, unread.
            if (shared && declared > sharedRoom()) return later.make();
            return ingest(declared, type, name, skipped, () -> cr.openInputStream(uri), later);
        }
        // An unsized share is copied no further than that same room.
        long cap = LARGE_MAX;
        boolean capped = false;

        File dir = dir(ctx);
        if (!dir.isDirectory() && !dir.mkdirs()) {
            skipped.put(skip(name, "unreadable"));
            return null;
        }
        File out = new File(dir, UUID.randomUUID().toString());
        long total = 0;
        try (InputStream in = cr.openInputStream(uri); OutputStream os = new FileOutputStream(out)) {
            if (in == null) throw new IOException("no stream");
            byte[] buf = new byte[64 * 1024];
            int r;
            while ((r = in.read(buf)) != -1) {
                total += r;
                // The declared size is the provider's word; the count is ours.
                if (total > LARGE_MAX) throw new TooLarge();
                if (shared && total > MAX_BYTES && !capped) {
                    cap = Math.min(LARGE_MAX, Math.max(MAX_BYTES, sharedRoom()));
                    capped = true;
                }
                if (total > cap) throw new NeedsTap();
                // Past the old limit the copy is checked against the room
                // left every 8 MB: it is sealed into the store next, which
                // takes as much again, and an unsized share may not fill the
                // disk on the way.
                if (total > MAX_BYTES && total / ROOM_STEP != (total - r) / ROOM_STEP
                    && dir.getUsableSpace() < total + ROOM_SPARE) throw new NoRoom();
                os.write(buf, 0, r);
            }
        } catch (TooLarge e) {
            out.delete();
            skipped.put(skip(name, "size"));
            return null;
        } catch (NeedsTap e) {
            out.delete();
            return deferred(uri, intentType, name, type, -1);
        } catch (NoRoom e) {
            out.delete();
            skipped.put(skip(name, "room"));
            return null;
        } catch (Exception e) {
            out.delete();
            skipped.put(skip(name, "unreadable"));
            return null;
        }
        if (total == 0) {
            out.delete();
            skipped.put(skip(name, "unreadable"));
            return null;
        }
        if (total > MAX_BYTES) {
            // Larger than it said, or it said nothing: the copy goes into the
            // store and is deleted, whatever the ingest answers.
            try {
                return ingest(total, type, name, skipped, () -> new FileInputStream(out), later);
            } finally {
                out.delete();
            }
        }
        JSObject o = new JSObject();
        o.put("path", out.getAbsolutePath());
        o.put("name", name);
        o.put("type", type);
        o.put("size", total);
        return o;
    }

    interface Source {
        InputStream open() throws IOException;
    }

    /**
     * Streams exactly {@code size} bytes from {@code src} into the core's
     * large-file store and answers the page's entry for the staged file
     * ({staged, route, name, type, size}), or null with the reason in
     * {@code skipped}. The core refuses what it has no room for before a byte
     * is read (BeginFileIngest checks), and drops a partial file when the
     * stream ends early or runs long; nothing is written here.
     */
    interface Deferral {
        JSObject make();
    }

    /**
     * A share held for the person's tap: its URI is kept here (never handed
     * to the page) under a random token, and the page gets {deferred, name,
     * type, size}. At most MAX_DEFERRED are held; the oldest go first.
     *
     * The page's chip goes with the process, so what is held is also written
     * to HELD_FILE and read back when the plugin next loads (loadHeld). The
     * URI's read grant is Android's, not ours: it came with the share and
     * lasts as long as the activity that took it. A process the system
     * stopped in the background comes back to the same activity and the
     * grant still reads; a task that was closed or force-stopped has lost
     * it, and no flag can keep it (a persistable grant exists only for a
     * document the person opened through the system's file picker). So the
     * page asks once per load (heldShares): what still reads comes back as
     * its chip, and what does not is reported, once, as expired.
     */
    static final int MAX_DEFERRED = 16;

    static final String HELD_FILE = "share-held.json";

    static final class Held {
        final Uri uri;
        final String intentType;
        final String name;
        final String type;
        final long size;
        /**
         * The conversation whose tray its chip went into (placeDeferred), or
         * "" before the page placed it. A restart gives the chip back to that
         * conversation, not to whichever one happens to be open.
         */
        final String channel;
        /**
         * The account it was shared to, as its fingerprint: the account on
         * the device when it arrived (deferred), or the one whose tray its
         * chip went into (placeDeferred); "" when the device had none. A page
         * signed in as anyone else is never offered it (heldShares): the
         * device was unlinked or erased, or another account set up, without
         * the page hearing of it.
         */
        final String account;
        /**
         * Whose it is was not known when it arrived: no core was running to
         * ask, or the core could not say. It is given the account on the
         * device as soon as a core can name it (attributeHeld), before any
         * page can be offered it, and until then it is offered to nobody.
         */
        final boolean unknown;

        Held(Uri uri, String intentType, String name, String type, long size) {
            this(uri, intentType, name, type, size, "", "");
        }

        Held(Uri uri, String intentType, String name, String type, long size, String channel, String account) {
            this(uri, intentType, name, type, size, channel, account, false);
        }

        Held(Uri uri, String intentType, String name, String type, long size, String channel, String account, boolean unknown) {
            this.uri = uri;
            this.intentType = intentType;
            this.name = name;
            this.type = type;
            this.size = size;
            this.channel = channel == null ? "" : channel;
            this.account = account == null ? "" : account;
            this.unknown = unknown && this.account.isEmpty();
        }
    }

    /** An account fingerprint as the page names one; anything else is not kept. */
    static boolean accountId(String a) {
        return a != null && a.matches("[A-Z2-7 ]{8,128}");
    }

    /** A channel id as the page names one; anything else is not kept. */
    static boolean channelId(String c) {
        return c != null && c.matches("[A-Za-z0-9_-]{1,128}");
    }

    private static final java.util.LinkedHashMap<String, Held> held = new java.util.LinkedHashMap<>();
    private static volatile File heldFile;
    private static boolean heldLoaded;

    /**
     * The account on the device, as its fingerprint; "" when the core says
     * the device has none; null when that is not known: no core is running,
     * or the core holds an account it cannot name without the passphrase, or
     * did not answer. Replaced by tests, which have no core.
     */
    static java.util.function.Supplier<String> accountNow = ShareIntake::deviceAccount;

    private static String deviceAccount() {
        Node n = NodeHolder.get();
        if (n == null) return null;
        try {
            JSONObject r = new JSONObject(n.dispatchJSON("LockedAccount", "[]")).optJSONObject("result");
            if (r == null) return null;
            String fp = r.optString("fingerprint", "");
            if (accountId(fp)) return fp;
            if (!fp.isEmpty()) return null;
            // No fingerprint: either no account at all, or one whose keystore
            // names it only once unlocked. Only the first is nobody's.
            JSONObject st = new JSONObject(n.dispatchJSON("SessionState", "[]")).optJSONObject("result");
            if (st == null || !st.has("hasIdentity")) return null;
            return st.optBoolean("hasIdentity", true) ? null : "";
        } catch (Exception e) {
            return null;
        }
    }

    /**
     * Gives every held share whose account was not known when it arrived
     * (Held.unknown) the account on the device now, when that can be named.
     * Called when a core starts (coreStarted), when the held shares are read
     * back (loadHeld), after a share is held unknown (deferred), and before a
     * page is offered them (heldShares). An account changes only through a
     * running core, and coreStarted runs before anything can ask that core to
     * unlink or erase, so the account named is the one the share arrived to.
     * The exception is a keystore the core cannot name while locked: such a
     * share stays unknown past the start, and if the account is replaced from
     * the lock screen it is the page's clearHeld that keeps it from the new
     * one. Never while holding {@code held}: it asks the core.
     */
    static void attributeHeld() {
        synchronized (held) {
            boolean any = false;
            for (Held h : held.values()) {
                if (h.unknown) {
                    any = true;
                    break;
                }
            }
            if (!any) return;
        }
        String acct = accountNow.get();
        if (acct == null || !(acct.isEmpty() || accountId(acct))) return;
        synchronized (held) {
            boolean changed = false;
            for (java.util.Map.Entry<String, Held> e : held.entrySet()) {
                Held h = e.getValue();
                if (!h.unknown) continue;
                // Same key: the map keeps its order.
                e.setValue(new Held(h.uri, h.intentType, h.name, h.type, h.size, h.channel, acct, false));
                changed = true;
            }
            if (changed) saveHeld();
        }
    }

    static JSObject deferred(Uri uri, String intentType, String name, String type, long size) {
        String token = UUID.randomUUID().toString().replace("-", "");
        // Whose share it is from the start: one never placed in a tray would
        // otherwise carry no account, and an unlink or erase while no page
        // was open would hand it to the next account on the phone.
        // Not known (no core to ask): attributeHeld names it when one starts.
        String acct = accountNow.get();
        boolean unknown = acct == null || !(acct.isEmpty() || accountId(acct));
        synchronized (held) {
            held.put(token, new Held(uri, intentType, name, type, size, "", unknown ? "" : acct, unknown));
            while (held.size() > MAX_DEFERRED) {
                String oldest = held.keySet().iterator().next();
                held.remove(oldest);
            }
            saveHeld();
        }
        // A core that finished starting between the question and the put
        // found nothing to name; ask again now that the share is held.
        if (unknown) attributeHeld();
        return heldEntry(token, name, type, size);
    }

    private static JSObject heldEntry(String token, String name, String type, long size) {
        return heldEntry(token, name, type, size, "");
    }

    private static JSObject heldEntry(String token, String name, String type, long size, String channel) {
        JSObject o = new JSObject();
        o.put("deferred", token);
        o.put("name", name);
        o.put("type", type);
        o.put("size", size);
        if (!channel.isEmpty()) o.put("channel", channel);
        return o;
    }

    /**
     * The page put a held share's chip into a conversation's tray: keep
     * which, so a restart puts it back there. An unknown token or a
     * malformed id changes nothing.
     */
    static void placeDeferred(String token, String channel, String account) {
        if (token == null || !channelId(channel)) return;
        String acct = accountId(account) ? account : "";
        synchronized (held) {
            Held h = held.get(token);
            // A page that names no account leaves a share whose account is
            // not known as it was: placing it does not make it anyone's.
            boolean unknown = h != null && h.unknown && acct.isEmpty();
            if (h == null || (channel.equals(h.channel) && acct.equals(h.account) && unknown == h.unknown)) return;
            // Same key: the map keeps its order, so the oldest still goes first.
            held.put(token, new Held(h.uri, h.intentType, h.name, h.type, h.size, channel, acct, unknown));
            saveHeld();
        }
    }

    /**
     * Reads what an earlier process held for a tap (HELD_FILE) back into the
     * map. Run at plugin load, once per process: a plugin loaded again after
     * the renderer died finds the map already authoritative, and reading the
     * file then could bring back a share taken or removed since.
     */
    static void loadHeld(Context ctx) {
        readHeld(ctx);
        // A share that arrived while no core ran, read back after a core
        // started in this process: named on the worker, not on the main
        // thread, and before any heldShares queued behind it offers it.
        exec.execute(ShareIntake::attributeHeld);
    }

    /**
     * A core has just started (NodeHolder): read back what earlier processes
     * held, if the plugin has not, and name the account of every share that
     * arrived while no core ran, before this core can be asked to unlink or
     * erase. A core started by the service with no page has not loaded the
     * held file otherwise.
     */
    static void coreStarted(Context ctx) {
        readHeld(ctx);
        attributeHeld();
    }

    private static void readHeld(Context ctx) {
        File f = new File(ctx.getApplicationContext().getNoBackupFilesDir(), HELD_FILE);
        synchronized (held) {
            heldFile = f;
            if (heldLoaded) return;
            heldLoaded = true;
            String raw;
            try (FileInputStream in = new FileInputStream(f)) {
                raw = new String(readAll(in), StandardCharsets.UTF_8);
            } catch (IOException e) {
                return;
            }
            for (java.util.Map.Entry<String, Held> e : decodeHeld(raw).entrySet()) {
                if (!held.containsKey(e.getKey())) held.put(e.getKey(), e.getValue());
            }
            while (held.size() > MAX_DEFERRED) held.remove(held.keySet().iterator().next());
        }
    }

    /**
     * Forgets every share held for a tap, in memory and on disk: the account
     * on this phone was signed out of or erased, and the next one must not
     * be shown the last one's file names.
     */
    static void clearHeld() {
        synchronized (held) {
            held.clear();
            saveHeld();
            File f = heldFile;
            if (f != null) new File(f.getPath() + ".tmp").delete();
        }
    }

    /** For tests: the map as a fresh process would find it before loadHeld. */
    static void forgetForTest() {
        synchronized (held) {
            held.clear();
            heldLoaded = false;
        }
    }

    private static byte[] readAll(InputStream in) throws IOException {
        java.io.ByteArrayOutputStream out = new java.io.ByteArrayOutputStream();
        byte[] buf = new byte[8192];
        int r;
        while ((r = in.read(buf)) > 0) {
            out.write(buf, 0, r);
            // Sixteen records are a few kilobytes; anything far past that is
            // not ours.
            if (out.size() > 256 * 1024) throw new IOException("held file too large");
        }
        return out.toByteArray();
    }

    /** Writes the map to HELD_FILE, or removes it when nothing is held. For a caller holding {@code held}. */
    private static void saveHeld() {
        File f = heldFile;
        if (f == null) return;
        if (held.isEmpty()) {
            f.delete();
            return;
        }
        File tmp = new File(f.getPath() + ".tmp");
        try (FileOutputStream out = new FileOutputStream(tmp)) {
            out.write(encodeHeld(held).getBytes(StandardCharsets.UTF_8));
            out.getFD().sync();
        } catch (IOException e) {
            tmp.delete();
            return;
        }
        if (!tmp.renameTo(f)) tmp.delete();
    }

    static String encodeHeld(java.util.Map<String, Held> m) {
        JSONArray a = new JSONArray();
        for (java.util.Map.Entry<String, Held> e : m.entrySet()) {
            Held h = e.getValue();
            try {
                JSONObject o = new JSONObject();
                o.put("token", e.getKey());
                o.put("uri", h.uri.toString());
                o.put("intentType", h.intentType == null ? "" : h.intentType);
                o.put("name", h.name == null ? "" : h.name);
                o.put("type", h.type == null ? "" : h.type);
                o.put("size", h.size);
                if (!h.channel.isEmpty()) o.put("channel", h.channel);
                if (!h.account.isEmpty()) o.put("account", h.account);
                if (h.unknown) o.put("unknown", true);
                a.put(o);
            } catch (Exception ignored) {
                // a record that will not encode is not kept
            }
        }
        return a.toString();
    }

    /** The records in {@code raw}; a malformed file or record is dropped, never thrown. */
    static java.util.LinkedHashMap<String, Held> decodeHeld(String raw) {
        java.util.LinkedHashMap<String, Held> m = new java.util.LinkedHashMap<>();
        JSONArray a;
        try {
            a = new JSONArray(raw);
        } catch (Exception e) {
            return m;
        }
        for (int i = 0; i < a.length() && m.size() < MAX_DEFERRED; i++) {
            JSONObject o = a.optJSONObject(i);
            if (o == null) continue;
            String token = o.optString("token", "");
            String uri = o.optString("uri", "");
            // The same shape deferred() makes, and content:// only, as copy() takes.
            if (!token.matches("[0-9a-f]{32}") || !uri.startsWith("content://")) continue;
            String type = o.optString("type", "");
            if (!isMedia(type)) continue;
            String intentType = o.optString("intentType", "");
            String channel = o.optString("channel", "");
            String account = o.optString("account", "");
            m.put(token, new Held(Uri.parse(uri), intentType.isEmpty() ? null : intentType,
                o.optString("name", "shared"), type, o.optLong("size", -1),
                channelId(channel) ? channel : "", accountId(account) ? account : "",
                o.optBoolean("unknown", false)));
        }
        return m;
    }

    /**
     * What is held for a tap, for a page that has just loaded: {files} the
     * page shows as chips again, each {deferred, name, type, size, channel?}
     * (channel: the conversation the chip was in, placeDeferred), and
     * {expired}, each {name}, for a share whose read grant did not outlive
     * the process. An expired share is forgotten here once it is reported,
     * so the page says so once.
     *
     * {@code account} is the asking page's account. A share placed by any
     * other account is forgotten unread and unreported: the device was
     * unlinked or erased, or another account set up, while no page was
     * there to clear it.
     */
    static void heldShares(Context ctx, String account, java.util.function.Consumer<JSObject> done) {
        final String asker = accountId(account) ? account : "";
        final Context app = ctx.getApplicationContext();
        final ContentResolver cr = app.getContentResolver();
        exec.execute(() -> {
            attributeHeld();
            java.util.LinkedHashMap<String, Held> now;
            synchronized (held) {
                now = new java.util.LinkedHashMap<>(held);
            }
            JSArray files = new JSArray();
            JSArray expired = new JSArray();
            List<String> gone = new ArrayList<>();
            for (java.util.Map.Entry<String, Held> e : now.entrySet()) {
                Held h = e.getValue();
                // Whose it is still cannot be said: offered to nobody, and
                // kept for attributeHeld.
                if (h.unknown) continue;
                // Another account's: forgotten, and not named to this one.
                if (!h.account.isEmpty() && !asker.isEmpty() && !h.account.equals(asker)) {
                    gone.add(e.getKey());
                    continue;
                }
                // Never this app's own provider, as copy() refuses it too.
                if (!ownAuthority(app, h.uri.getAuthority()) && stillReads(cr, h.uri)) {
                    files.put(heldEntry(e.getKey(), h.name, h.type, h.size, h.channel));
                } else {
                    gone.add(e.getKey());
                    JSObject o = new JSObject();
                    o.put("name", h.name);
                    expired.put(o);
                }
            }
            if (!gone.isEmpty()) {
                synchronized (held) {
                    for (String t : gone) held.remove(t);
                    saveHeld();
                }
            }
            JSObject data = new JSObject();
            data.put("files", files);
            data.put("expired", expired);
            done.accept(data);
        });
    }

    /**
     * Whether this process may still read the URI. A query first: it is
     * refused the same way without a grant, and it does not ask a cloud
     * provider to fetch the file. A provider that answers the query with
     * nothing (some do; copy() treats the query as optional) is asked to
     * open the file instead, and closed at once; only a refusal or a missing
     * file counts as gone.
     */
    static boolean stillReads(ContentResolver cr, Uri uri) {
        try (Cursor c = cr.query(uri, new String[] {OpenableColumns.DISPLAY_NAME}, null, null, null)) {
            if (c != null && c.moveToFirst()) return true;
        } catch (SecurityException e) {
            return false;
        } catch (Exception ignored) {
            // asked again below
        }
        try (android.content.res.AssetFileDescriptor fd = cr.openAssetFileDescriptor(uri, "r")) {
            return fd != null;
        } catch (Exception e) {
            return false;
        }
    }

    /**
     * The person removed a held share's chip: forget its URI, now rather
     * than behind a long ingest on the worker, so a process ended meanwhile
     * does not bring the chip back.
     */
    static void dropDeferred(String token) {
        if (token == null) return;
        synchronized (held) {
            if (held.remove(token) != null) saveHeld();
        }
    }

    /**
     * The person tapped a held share's chip: it is read in now, as their own
     * file (BeginFileIngest), on the worker, and handed to {@code done} as
     * {files, skipped?}. A token not held (taken, or pushed out) answers
     * "unreadable".
     */
    static void takeDeferred(Context ctx, String token, java.util.function.Consumer<JSObject> done) {
        final Context app = ctx.getApplicationContext();
        exec.execute(() -> {
            // Out of the map at once (a second tap finds nothing), but still
            // on disk until the read is over: a process ended in the middle
            // of a large ingest gets the chip back, not silence.
            Held h;
            synchronized (held) {
                h = token == null ? null : held.remove(token);
            }
            JSArray files = new JSArray();
            JSArray skipped = new JSArray();
            if (h == null) {
                skipped.put(skip(null, "unreadable"));
            } else {
                openBy = System.currentTimeMillis() + OPEN_WAIT_MS;
                JSObject item = copy(app, h.uri, h.intentType, skipped, 0, false);
                if (item != null) files.put(item);
                synchronized (held) {
                    saveHeld();
                }
            }
            JSObject data = new JSObject();
            data.put("files", files);
            if (skipped.length() > 0) data.put("skipped", skipped);
            done.accept(data);
        });
    }

    /**
     * How large a file another app may still share in with no tap (the core's
     * SharedIngestRoom), or 0 when the core cannot say.
     */
    private static long sharedRoom() {
        Node n = awaitOpen();
        if (n == null) return 0;
        try {
            JSONObject r = new JSONObject(n.dispatchJSON("SharedIngestRoom", "[]"));
            return r.optLong("result", 0);
        } catch (Exception e) {
            return 0;
        }
    }

    private static JSObject ingest(long size, String type, String name, JSArray skipped, Source src, Deferral later) {
        Node n = awaitOpen();
        if (n == null) {
            skipped.put(skip(name, "unreadable"));
            return null;
        }
        String coreName = coreName(name);
        String mime = coreMime(type);
        String ticket;
        try {
            String method = later != null ? "BeginSharedFileIngest" : "BeginFileIngest";
            JSONObject r = new JSONObject(n.dispatchJSON(method, new JSONArray().put(size).put(mime).put(coreName).toString()));
            if (r.has("error")) {
                String why = refusal(r.optString("error"));
                if (later != null && "tap".equals(why)) return later.make();
                skipped.put(skip(name, why));
                return null;
            }
            ticket = r.getString("result");
        } catch (Exception e) {
            skipped.put(skip(name, "unreadable"));
            return null;
        }
        HttpURLConnection c = null;
        try {
            c = (HttpURLConnection) new URL("http://127.0.0.1:" + n.port() + "/files/ingest?t="
                + URLEncoder.encode(ticket, "UTF-8")).openConnection(Proxy.NO_PROXY);
            c.setRequestMethod("POST");
            c.setDoOutput(true);
            c.setUseCaches(false);
            c.setConnectTimeout(10_000);
            c.setReadTimeout(10 * 60_000);
            // Fixed length: the body is streamed, never buffered whole.
            c.setFixedLengthStreamingMode(size);
            c.setRequestProperty("Authorization", "Bearer " + n.token());
            c.setRequestProperty("Content-Type", "application/octet-stream");
            long sent = 0;
            try (InputStream in = src.open(); OutputStream os = c.getOutputStream()) {
                if (in == null) throw new IOException("no stream");
                byte[] buf = new byte[64 * 1024];
                int r;
                while ((r = in.read(buf)) != -1) {
                    // The provider said `size`; a stream that runs long is
                    // cut, and the core drops what it had.
                    if (sent + r > size) throw new IOException("longer than it said");
                    os.write(buf, 0, r);
                    sent += r;
                }
            }
            if (sent != size) throw new IOException("shorter than it said");
            int code = c.getResponseCode();
            if (code != 200) {
                skipped.put(skip(name, code == 507 ? "room" : "unreadable"));
                return null;
            }
            String body;
            try (InputStream in = c.getInputStream()) {
                body = new String(readSmall(in), StandardCharsets.UTF_8);
            }
            JSONObject st = new JSONObject(body);
            JSObject o = new JSObject();
            o.put("staged", st.getString("id"));
            o.put("route", st.optString("route", "held"));
            o.put("name", name);
            o.put("type", type);
            o.put("size", st.optLong("size", size));
            return o;
        } catch (Exception e) {
            // The core may have answered and closed while the body was still
            // going (no room, an expired ticket): its answer says which.
            int code = -1;
            try {
                if (c != null) code = c.getResponseCode();
            } catch (Exception ignored) {
                // no answer
            }
            skipped.put(skip(name, code == 507 ? "room" : "unreadable"));
            return null;
        } finally {
            if (c != null) c.disconnect();
        }
    }

    /**
     * The core, once it can take a file: running, unlocked, and not behind the
     * App Lock gate. A share made while Concord was closed or locked arrives
     * before that; it waits here (on the worker, never the main thread) for
     * the person to unlock, up to OPEN_WAIT_MS, and is refused after that.
     */
    static final long OPEN_WAIT_MS = 10 * 60_000;

    /** When the share being read stops waiting; only the worker touches it. */
    private static long openBy;

    private static Node awaitOpen() {
        long until = openBy;
        while (true) {
            Node n = NodeHolder.get();
            if (n != null && open(n)) return n;
            if (System.currentTimeMillis() > until) return null;
            try {
                Thread.sleep(500);
            } catch (InterruptedException e) {
                Thread.currentThread().interrupt();
                return null;
            }
        }
    }

    private static boolean open(Node n) {
        try {
            JSONObject st = new JSONObject(n.dispatchJSON("SessionState", "[]")).optJSONObject("result");
            return st != null && st.optBoolean("unlocked", false) && !st.optBoolean("gated", false);
        } catch (Exception e) {
            return false;
        }
    }

    /** The core's answer is a line of JSON; anything past 64 KiB is not it. */
    private static byte[] readSmall(InputStream in) throws IOException {
        java.io.ByteArrayOutputStream b = new java.io.ByteArrayOutputStream();
        byte[] buf = new byte[4096];
        int r;
        while ((r = in.read(buf)) != -1) {
            b.write(buf, 0, r);
            if (b.size() > 64 * 1024) throw new IOException("answer too long");
        }
        return b.toByteArray();
    }

    /** The skip reason for a BeginFileIngest refusal. Pure. */
    static String refusal(String err) {
        if (err != null && err.contains("needs a tap")) return "tap";
        return err != null && err.contains("not enough room") ? "room" : "unreadable";
    }

    /**
     * The name the core seals with the file: the provider's display name is
     * another app's word, so its last path element only, without control or
     * direction characters, at most the core's 200 bytes. It is never a path
     * here: nothing on disk is named after it. Pure.
     */
    static String coreName(String name) {
        String s = name == null ? "" : name;
        int slash = Math.max(s.lastIndexOf('/'), s.lastIndexOf('\\'));
        if (slash >= 0) s = s.substring(slash + 1);
        StringBuilder b = new StringBuilder();
        for (int i = 0; i < s.length(); ) {
            int cp = s.codePointAt(i);
            i += Character.charCount(cp);
            if (cp < 0x20 || (cp >= 0x7f && cp <= 0x9f) || cp == 0x200e || cp == 0x200f
                || (cp >= 0x202a && cp <= 0x202e) || (cp >= 0x2066 && cp <= 0x2069)) continue;
            b.appendCodePoint(cp);
        }
        s = b.toString().trim();
        while (s.startsWith(".")) s = s.substring(1);
        if (s.isEmpty()) s = "shared";
        while (s.getBytes(StandardCharsets.UTF_8).length > 200) {
            s = s.substring(0, s.offsetByCodePoints(s.length(), -1));
        }
        return s;
    }

    /** A media type the core accepts as written, else a generic one. Pure. */
    static String coreMime(String type) {
        if (type != null && type.length() <= 127 && type.matches("[a-zA-Z0-9!#$&^_.+-]+/[a-zA-Z0-9!#$&^_.+-]+")) return type;
        return "application/octet-stream";
    }

    /** "photo-3.jpg", "video-1.mp4": a name that says nothing of the original. */
    static String neutralName(String type, int n, String ext) {
        String base = type != null && type.startsWith("video/") ? "video-" : "photo-";
        boolean okExt = ext != null && ext.matches("[A-Za-z0-9]{1,5}");
        return base + n + (okExt ? "." + ext : "");
    }

    static boolean isMedia(String type) {
        return type != null && (type.startsWith("image/") || type.startsWith("video/"));
    }

    private static boolean ownAuthority(Context ctx, String authority) {
        if (authority == null) return true;
        try {
            ProviderInfo pi = ctx.getPackageManager().resolveContentProvider(authority, 0);
            return pi != null && ctx.getPackageName().equals(pi.packageName);
        } catch (Exception e) {
            return true;
        }
    }

    private static final class TooLarge extends IOException {}

    private static final class NeedsTap extends IOException {}

    private static final class NoRoom extends IOException {}
}
