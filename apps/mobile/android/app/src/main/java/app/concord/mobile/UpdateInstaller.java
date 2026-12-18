package app.concord.mobile;

import android.app.PendingIntent;
import android.content.Context;
import android.content.Intent;
import android.content.pm.PackageInfo;
import android.content.pm.PackageInstaller;
import android.content.pm.PackageManager;
import android.content.pm.Signature;
import android.os.Build;

import java.io.FileInputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.security.MessageDigest;
import java.security.NoSuchAlgorithmException;
import java.util.HashSet;
import java.util.Locale;
import java.util.Set;

import org.json.JSONObject;

import concord.Node;

/**
 * Installs a verified update APK through a PackageInstaller session.
 *
 * The Go core has already done the release checks (internal/bridge/apkupdate.go): the APK is the channel's, newer
 * than this build, stamped with its release's version, and its hash is the one the release's signed SHA256SUMS
 * records. It stages the file in the app's private storage and keeps the path and hash to itself; this class reads
 * them from the core (Node.stagedUpdateJSON), never from the page.
 *
 * Here, before anything reaches the system:
 *
 * 1. The APK's package name is this app's, its signing certificate is the pinned release certificate and equal to the
 *    installed app's, and its versionCode is higher than the installed one. Android enforces the last two again at
 *    install; checking first turns a refusal deep in the system into a sentence the user can read.
 * 2. The bytes are hashed while they are streamed into the session, and the session is committed only if that hash
 *    and size are the staged ones. Whatever happened to the file after the core verified it, what the system installs
 *    is exactly what the signed manifest covers: the check is on the bytes written, not on a file read beforehand.
 *
 * The system then asks the user to confirm, every time. Android 12+ can let an app update itself without asking, but
 * only one that is the installer of record and also declares UPDATE_PACKAGES_WITHOUT_USER_ACTION, which no Concord
 * manifest does: an install the page can start should not also be one nobody is asked about.
 */
final class UpdateInstaller {
    /** SHA-256 of the certificate every release APK is signed with (apksigner verify --print-certs). */
    static final String RELEASE_CERT_SHA256 = "d2594627912b2f33da0e009066910e32a81451773d123590ba9938b5f2244dc8";

    static final String ACTION_RESULT = "app.concord.mobile.UPDATE_INSTALL_RESULT";

    private UpdateInstaller() {}

    /** What the core staged: the verified file, its hash and its size. */
    static final class Staged {
        final String path;
        final String sha256;
        final String version;
        final long size;

        Staged(String path, String sha256, String version, long size) {
            this.path = path;
            this.sha256 = sha256;
            this.version = version;
            this.size = size;
        }

        static Staged parse(String json) {
            if (json == null || json.isEmpty()) return null;
            try {
                JSONObject o = new JSONObject(json);
                String path = o.getString("path");
                String sha = o.getString("sha256").toLowerCase(Locale.ROOT);
                long size = o.getLong("size");
                if (path.isEmpty() || !sha.matches("[0-9a-f]{64}") || size <= 0) return null;
                return new Staged(path, sha, o.optString("version", ""), size);
            } catch (Exception e) {
                return null;
            }
        }
    }

    /**
     * The identity checks on the APK against the running install. Returns null when it may be installed, or the
     * reason it may not, in words for the user.
     */
    static String vet(String selfPackage, long installedVersion, Set<String> installedCerts,
                      String apkPackage, long apkVersion, Set<String> apkCerts) {
        if (apkPackage == null || !apkPackage.equals(selfPackage)) {
            return "The download is not a Concord build.";
        }
        if (apkCerts == null || apkCerts.size() != 1 || !apkCerts.contains(RELEASE_CERT_SHA256)) {
            return "The download is not signed with Concord's release key.";
        }
        if (installedCerts == null || !installedCerts.equals(apkCerts)) {
            return "This copy of Concord is signed with a different key, so Android cannot update it in place.";
        }
        if (apkVersion <= installedVersion) {
            return "The download is not newer than the installed build.";
        }
        return null;
    }

    /**
     * Streams in to out, hashing what is written. Returns null when exactly wantSize bytes with hash wantSha went
     * through, or the reason they did not. Stops reading past wantSize: a longer file is refused, never truncated
     * into a match.
     */
    static String copyVerified(InputStream in, OutputStream out, String wantSha, long wantSize) throws IOException {
        MessageDigest md;
        try {
            md = MessageDigest.getInstance("SHA-256");
        } catch (NoSuchAlgorithmException e) {
            throw new IOException(e);
        }
        byte[] buf = new byte[256 * 1024];
        long done = 0;
        int n;
        while ((n = in.read(buf)) > 0) {
            if (done + n > wantSize) return "The download is larger than the verified build.";
            md.update(buf, 0, n);
            out.write(buf, 0, n);
            done += n;
        }
        if (done != wantSize) return "The download is shorter than the verified build.";
        if (!hex(md.digest()).equals(wantSha)) return "The download changed after it was verified.";
        return null;
    }

    static String hex(byte[] b) {
        StringBuilder s = new StringBuilder(b.length * 2);
        for (byte x : b) s.append(String.format(Locale.ROOT, "%02x", x));
        return s.toString();
    }

    static String sha256(byte[] b) {
        try {
            return hex(MessageDigest.getInstance("SHA-256").digest(b));
        } catch (NoSuchAlgorithmException e) {
            throw new IllegalStateException(e);
        }
    }

    /** Whether Android will let this app hand APKs to the installer ("Install unknown apps" for Concord). */
    static boolean canInstall(Context ctx) {
        return ctx.getPackageManager().canRequestPackageInstalls();
    }

    @SuppressWarnings("deprecation")
    private static int certFlags() {
        return Build.VERSION.SDK_INT >= Build.VERSION_CODES.P
            ? PackageManager.GET_SIGNING_CERTIFICATES
            : PackageManager.GET_SIGNATURES;
    }

    @SuppressWarnings("deprecation")
    private static Set<String> certsOf(PackageInfo pi) {
        Set<String> out = new HashSet<>();
        Signature[] sigs = null;
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.P) {
            if (pi.signingInfo != null) sigs = pi.signingInfo.getApkContentsSigners();
        } else {
            sigs = pi.signatures;
        }
        if (sigs != null) for (Signature s : sigs) out.add(sha256(s.toByteArray()));
        return out;
    }

    @SuppressWarnings("deprecation")
    private static long versionOf(PackageInfo pi) {
        return Build.VERSION.SDK_INT >= Build.VERSION_CODES.P ? pi.getLongVersionCode() : pi.versionCode;
    }

    /** The result of an attempt to start an install: started, or the reason it did not. */
    static final class Outcome {
        final String status; // "started" | "needs-permission" | "failed"
        final String message;

        Outcome(String status, String message) {
            this.status = status;
            this.message = message;
        }
    }

    /**
     * Checks the staged APK and commits a session for it. Blocking (it copies the whole file): never on the main
     * thread. The system's answer arrives at UpdateResultReceiver.
     */
    static Outcome install(Context ctx) {
        if (!canInstall(ctx)) return new Outcome("needs-permission", "");
        Node node = NodeHolder.get();
        Staged st = node == null ? null : Staged.parse(node.stagedUpdateJSON());
        if (st == null) return new Outcome("failed", "There is no verified update to install. Download it again.");

        PackageManager pm = ctx.getPackageManager();
        String self = ctx.getPackageName();
        String why;
        try {
            PackageInfo installed = pm.getPackageInfo(self, certFlags());
            PackageInfo apk = pm.getPackageArchiveInfo(st.path, certFlags());
            if (apk == null) return new Outcome("failed", "The download is not a readable Android package.");
            why = vet(self, versionOf(installed), certsOf(installed), apk.packageName, versionOf(apk), certsOf(apk));
        } catch (Exception e) {
            return new Outcome("failed", "Could not read the download: " + e.getMessage());
        }
        if (why != null) return new Outcome("failed", why);

        PackageInstaller pi = pm.getPackageInstaller();
        PackageInstaller.SessionParams params = new PackageInstaller.SessionParams(
            PackageInstaller.SessionParams.MODE_FULL_INSTALL);
        params.setAppPackageName(self);
        params.setSize(st.size);
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
            // A request, not a grant: without UPDATE_PACKAGES_WITHOUT_USER_ACTION in the manifest (see the class
            // comment) the system still asks. Declaring that permission would make updates silent.
            params.setRequireUserAction(PackageInstaller.SessionParams.USER_ACTION_NOT_REQUIRED);
        }
        int id = -1;
        PackageInstaller.Session session = null;
        try {
            id = pi.createSession(params);
            session = pi.openSession(id);
            try (InputStream in = new FileInputStream(st.path);
                 OutputStream out = session.openWrite("concord.apk", 0, st.size)) {
                why = copyVerified(in, out, st.sha256, st.size);
                if (why == null) session.fsync(out);
            }
            if (why != null) {
                session.abandon();
                return new Outcome("failed", why);
            }
            Intent result = new Intent(ACTION_RESULT).setPackage(self).setClass(ctx, UpdateResultReceiver.class);
            int flags = PendingIntent.FLAG_UPDATE_CURRENT
                | (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S ? PendingIntent.FLAG_MUTABLE : 0);
            PendingIntent pending = PendingIntent.getBroadcast(ctx, id, result, flags);
            session.commit(pending.getIntentSender());
            session.close();
            return new Outcome("started", st.version);
        } catch (Exception e) {
            if (session != null) {
                try {
                    session.abandon();
                } catch (Exception ignored) {
                    // already gone
                }
            } else if (id >= 0) {
                try {
                    pi.abandonSession(id);
                } catch (Exception ignored) {
                    // already gone
                }
            }
            return new Outcome("failed", "Android could not start the install: " + e.getMessage());
        }
    }
}
