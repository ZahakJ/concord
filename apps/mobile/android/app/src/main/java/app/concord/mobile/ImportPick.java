package app.concord.mobile;

import android.content.ContentResolver;
import android.content.Context;
import android.database.Cursor;
import android.net.Uri;
import android.provider.DocumentsContract;
import android.provider.OpenableColumns;

import java.io.File;
import java.io.FileOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.util.ArrayDeque;

/**
 * A chat export chosen in the system document picker, copied where the core
 * can read it.
 *
 * The importer reads a folder by path. Android hands the app a content:// tree
 * (or one document) instead, readable only through the ContentResolver, so the
 * pick is copied into the app's own storage first, under files/import, and the
 * copy's path is what the import wizard is given. One copy is kept at a time:
 * a new pick deletes the last, and the copy is deleted (release) once the
 * import has read it, when the wizard closes without one, at sign-out and
 * erase, and at every process start. Nothing outside the picked tree is read,
 * and no storage permission is involved.
 */
final class ImportPick {
    private ImportPick() {}

    /** Past this the copy stops: an export bigger than this is not a phone's job. */
    static final int MAX_FILES = 200_000;
    static final int MAX_DEPTH = 8;

    /** Room left on the disk after a copy, and the slack over a reported size. */
    static final long RESERVE = 64L << 20;

    /** Copy and release take turns: a release never deletes a copy half made. */
    private static final Object LOCK = new Object();

    static File root(Context ctx) {
        return new File(ctx.getFilesDir(), "import");
    }

    private static final java.util.concurrent.atomic.AtomicBoolean STARTED = new java.util.concurrent.atomic.AtomicBoolean();

    /**
     * True once per process, for the start-up clear. The plugin loads again
     * when the page's renderer dies and the bridge is rebuilt, and by then an
     * import of this process may be reading the copy: only the first load
     * clears leftovers, and those can only be a dead process's.
     */
    static boolean firstStart() {
        return STARTED.compareAndSet(false, true);
    }

    /** Deletes the copy, if there is one. */
    static void release(Context ctx) {
        synchronized (LOCK) {
            deleteTree(root(ctx));
        }
    }

    /** Copies the picked tree or document and returns the copy's path. */
    static String copy(Context ctx, Uri uri, boolean folder) throws IOException {
        synchronized (LOCK) {
            try {
                return copyLocked(ctx, uri, folder);
            } catch (IOException | RuntimeException e) {
                deleteTree(root(ctx)); // no half copy left behind
                throw e;
            }
        }
    }

    private static String copyLocked(Context ctx, Uri uri, boolean folder) throws IOException {
        File base = root(ctx);
        deleteTree(base);
        if (!base.mkdirs() && !base.isDirectory()) throw new IOException("could not make room for the export");
        ContentResolver cr = ctx.getContentResolver();
        if (!folder) {
            String name = safeName(displayName(cr, uri), "export.json");
            File out = new File(base, name);
            copyOne(cr, uri, out, size(cr, uri), base);
            return out.getAbsolutePath();
        }
        String rootId = DocumentsContract.getTreeDocumentId(uri);
        Uri rootDoc = DocumentsContract.buildDocumentUriUsingTree(uri, rootId);
        File top = new File(base, safeName(displayName(cr, rootDoc), "export"));

        // Measure first, so a copy that cannot fit is refused before it starts
        // rather than failing half way through the disk.
        long[] need = {0, 0};
        walk(cr, uri, rootId, top, 0, need, false);
        if (need[0] > base.getUsableSpace() - RESERVE) {
            throw new IOException("this export needs " + (need[0] >> 20) + " MB and the phone has "
                + (base.getUsableSpace() >> 20) + " MB free");
        }
        if (!top.mkdirs() && !top.isDirectory()) throw new IOException("could not make the export folder");
        walk(cr, uri, rootId, top, 0, new long[] {0, 0}, true);
        return top.getAbsolutePath();
    }

    private static void walk(ContentResolver cr, Uri tree, String docId, File dir, int depth, long[] tally, boolean write)
        throws IOException {
        if (depth > MAX_DEPTH) return;
        Uri children = DocumentsContract.buildChildDocumentsUriUsingTree(tree, docId);
        String[] cols = {
            DocumentsContract.Document.COLUMN_DOCUMENT_ID,
            DocumentsContract.Document.COLUMN_DISPLAY_NAME,
            DocumentsContract.Document.COLUMN_MIME_TYPE,
            DocumentsContract.Document.COLUMN_SIZE,
        };
        ArrayDeque<String[]> subdirs = new ArrayDeque<>();
        try (Cursor c = cr.query(children, cols, null, null, null)) {
            if (c == null) return;
            while (c.moveToNext()) {
                String id = c.getString(0);
                String name = safeName(c.getString(1), null);
                String mime = c.getString(2);
                long size = c.isNull(3) ? 0 : c.getLong(3);
                if (id == null || name == null) continue;
                if (DocumentsContract.Document.MIME_TYPE_DIR.equals(mime)) {
                    subdirs.add(new String[] {id, name});
                    continue;
                }
                if (++tally[1] > MAX_FILES) throw new IOException("that export has more than " + MAX_FILES + " files");
                tally[0] += size;
                if (write) copyOne(cr, DocumentsContract.buildDocumentUriUsingTree(tree, id), new File(dir, name), c.isNull(3) ? -1 : size, dir);
            }
        }
        for (String[] sd : subdirs) {
            File sub = new File(dir, sd[1]);
            if (write && !sub.mkdirs() && !sub.isDirectory()) throw new IOException("could not make " + sd[1]);
            walk(cr, tree, sd[0], sub, depth + 1, tally, write);
        }
    }

    /**
     * Copies one document, and stops at the size the provider reported plus a
     * margin: the space check above trusted that size, and a provider whose
     * stream runs on past it must not fill the disk. A document of unknown size
     * is held to the space left.
     */
    private static void copyOne(ContentResolver cr, Uri from, File to, long reported, File disk) throws IOException {
        long cap = copyCap(reported, disk.getUsableSpace());
        try (InputStream in = cr.openInputStream(from); OutputStream out = new FileOutputStream(to)) {
            if (in == null) throw new IOException("could not read " + to.getName());
            byte[] buf = new byte[64 * 1024];
            long total = 0;
            int n;
            while ((n = in.read(buf)) > 0) {
                total += n;
                if (total > cap) throw new IOException(to.getName() + " is larger than its provider said");
                out.write(buf, 0, n);
            }
        }
    }

    /** The most bytes copyOne takes: reported size plus a margin, or the free space less the reserve. */
    static long copyCap(long reported, long usable) {
        long room = Math.max(0, usable - RESERVE);
        if (reported < 0) return room;
        return Math.min(room, reported + Math.max(1L << 20, reported / 64));
    }

    private static long size(ContentResolver cr, Uri uri) {
        try (Cursor c = cr.query(uri, new String[] {OpenableColumns.SIZE}, null, null, null)) {
            if (c != null && c.moveToFirst() && !c.isNull(0)) return c.getLong(0);
        } catch (RuntimeException ignored) {
            // Unknown: held to the free space.
        }
        return -1;
    }

    private static String displayName(ContentResolver cr, Uri uri) {
        try (Cursor c = cr.query(uri, new String[] {OpenableColumns.DISPLAY_NAME}, null, null, null)) {
            if (c != null && c.moveToFirst() && !c.isNull(0)) return c.getString(0);
        } catch (RuntimeException ignored) {
            // A provider that will not say: the fallback name serves.
        }
        return null;
    }

    /** A name from a provider is a name, never a path: no separators, no dots-only. */
    static String safeName(String name, String fallback) {
        if (name == null) return fallback;
        String n = name.replace('/', '_').replace('\\', '_').replace('\0', '_').trim();
        if (n.isEmpty() || n.equals(".") || n.equals("..")) return fallback;
        return n.length() > 200 ? n.substring(0, 200) : n;
    }

    static void deleteTree(File f) {
        if (f == null || !f.exists()) return;
        File[] kids = f.isDirectory() ? f.listFiles() : null;
        if (kids != null) for (File k : kids) deleteTree(k);
        //noinspection ResultOfMethodCallIgnored
        f.delete();
    }
}
