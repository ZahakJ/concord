package app.concord.mobile;

import android.content.Context;
import android.os.Looper;
import android.os.Handler;
import android.content.SharedPreferences;
import android.content.pm.PackageManager;
import android.os.Build;
import android.security.keystore.KeyGenParameterSpec;
import android.security.keystore.KeyInfo;
import android.security.keystore.KeyPermanentlyInvalidatedException;
import android.security.keystore.KeyProperties;
import android.security.keystore.StrongBoxUnavailableException;
import android.security.keystore.UserNotAuthenticatedException;

import androidx.annotation.NonNull;
import androidx.biometric.BiometricManager;
import androidx.biometric.BiometricPrompt;
import androidx.core.content.ContextCompat;
import androidx.fragment.app.FragmentActivity;

import java.io.ByteArrayOutputStream;
import java.io.File;
import java.io.FileOutputStream;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.security.KeyStore;
import java.security.SecureRandom;
import java.security.UnrecoverableKeyException;
import java.util.Arrays;
import java.util.Collections;

import javax.crypto.AEADBadTagException;
import javax.crypto.Cipher;
import javax.crypto.KeyGenerator;
import javax.crypto.SecretKey;
import javax.crypto.SecretKeyFactory;
import javax.crypto.spec.GCMParameterSpec;

import concord.Concord;
import concord.Node;

/**
 * Fingerprint unlock (DESIGN-BIOUNLOCK, revision 2).
 *
 * U, 32 random bytes, opens the keystore's device slot in the Go core. Its
 * only copy at rest is noBackupFilesDir/bio-unlock.bin, encrypted by an
 * AES-GCM key in the Android Keystore that a Class 3 (strong) biometric must
 * release for every use. U goes from here to the core in process
 * (Node.useDeviceSecret / enrolDeviceSecret) and never to the WebView: the
 * page only learns whether it worked.
 *
 * The enrolment is deleted only on proof that it is dead: the key was
 * invalidated (fingerprints changed, screen lock removed), the alias is gone,
 * the GCM tag fails, or the core says U does not open the slot. Lockout,
 * cancel and other Keystore errors fall back to the passphrase and keep it.
 */
final class BioUnlock {
    static final String ALIAS_PREFIX = "concord.bio.v1.";
    static final int SECRET_SIZE = 32;
    static final int ID_SIZE = 16;
    private static final String FILE = "bio-unlock.bin";
    private static final byte FILE_VERSION = 1;
    /** Version 2 carries the key's auth window (LockWindow), in minutes. */
    private static final byte FILE_VERSION_WINDOWED = 2;
    private static final String AAD = "concord-bio-unlock-v1";
    private static final String AAD_WINDOWED = "concord-bio-unlock-v2";
    private static final String KEYSTORE = "AndroidKeyStore";
    private static final int AUTHENTICATORS = BiometricManager.Authenticators.BIOMETRIC_STRONG;
    /** A windowed key: the phone's own unlock (PIN, pattern, password) counts too. */
    private static final int AUTHENTICATORS_WINDOWED =
            BiometricManager.Authenticators.BIOMETRIC_STRONG | BiometricManager.Authenticators.DEVICE_CREDENTIAL;

    /** Outcome codes the page sees (never U, never key material). */
    static final String OK = "ok";
    static final String CANCELLED = "cancelled";
    static final String LOCKOUT = "lockout";
    static final String INVALIDATED = "invalidated";
    static final String NO_SLOT = "no_slot";
    static final String UNAVAILABLE = "unavailable";
    static final String FAILED = "failed";

    interface Done {
        void done(String code, String detail);
    }

    private BioUnlock() {}

    /**
     * One lock over everything that changes the two halves: an enrolment's
     * success callback, reconcile, disable and the dead-enrolment path. Without
     * it a reconcile running between the core taking the new slot and the new
     * wrapper reaching disk deleted the enrolment being made.
     */
    private static final Object LOCK = new Object();

    /** The key being made (an enrolment or a rewrap), which sweepAliases leaves alone. */
    private static String pendingAlias;

    // ---- the wrapped U on disk -------------------------------------------

    static final class Wrapper {
        final byte[] id;
        /** The key's auth window in seconds (LockWindow); 0 is every open. */
        final int window;
        final byte[] iv;
        final byte[] ct;

        Wrapper(byte[] id, byte[] iv, byte[] ct) {
            this(id, 0, iv, ct);
        }

        Wrapper(byte[] id, int window, byte[] iv, byte[] ct) {
            this.id = id;
            this.window = window;
            this.iv = iv;
            this.ct = ct;
        }
    }

    /**
     * version 1: version(1) id(16) ivLen(1) iv ct, every open (0.64).
     * version 2: version(1) id(16) minutes(1) ivLen(1) iv ct, a windowed key.
     * Parsed strictly; anything else is null.
     */
    static Wrapper parse(byte[] b) {
        if (b == null || b.length < 2 + ID_SIZE) return null;
        int window = 0;
        int off = 1 + ID_SIZE;
        if (b[0] == FILE_VERSION_WINDOWED) {
            window = (b[off] & 0xff) * 60;
            if (window == 0 || !LockWindow.valid(window)) return null;
            off++;
        } else if (b[0] != FILE_VERSION) {
            return null;
        }
        if (b.length <= off) return null;
        int ivLen = b[off] & 0xff;
        off++;
        if (ivLen < 12 || ivLen > 16 || b.length <= off + ivLen + 16) return null;
        return new Wrapper(
                Arrays.copyOfRange(b, 1, 1 + ID_SIZE),
                window,
                Arrays.copyOfRange(b, off, off + ivLen),
                Arrays.copyOfRange(b, off + ivLen, b.length));
    }

    static byte[] format(Wrapper w) {
        ByteArrayOutputStream out = new ByteArrayOutputStream();
        out.write(w.window == 0 ? FILE_VERSION : FILE_VERSION_WINDOWED);
        out.write(w.id, 0, w.id.length);
        if (w.window != 0) out.write(w.window / 60);
        out.write(w.iv.length);
        out.write(w.iv, 0, w.iv.length);
        out.write(w.ct, 0, w.ct.length);
        return out.toByteArray();
    }

    static byte[] aad(byte[] id) {
        return aad(id, 0);
    }

    /** The AAD binds the enrolment and, for a windowed key, its window. */
    static byte[] aad(byte[] id, int window) {
        byte[] a = (window == 0 ? AAD : AAD_WINDOWED).getBytes(StandardCharsets.US_ASCII);
        int extra = window == 0 ? 0 : 1;
        byte[] r = Arrays.copyOf(a, a.length + id.length + extra);
        System.arraycopy(id, 0, r, a.length, id.length);
        if (extra == 1) r[r.length - 1] = (byte) (window / 60);
        return r;
    }

    static String alias(byte[] id) {
        StringBuilder sb = new StringBuilder(ALIAS_PREFIX);
        for (byte x : id) sb.append(String.format("%02x", x & 0xff));
        return sb.toString();
    }

    /** Each window has its own key: the Keystore fixes a key's window when it is made. */
    static String alias(byte[] id, int window) {
        return window == 0 ? alias(id) : alias(id) + ".w" + (window / 60);
    }

    static String alias(Wrapper w) {
        return alias(w.id, w.window);
    }

    private static File file(Context ctx) {
        return new File(ctx.getNoBackupFilesDir(), FILE);
    }

    /**
     * The wrapper on disk: null when there is none or it does not parse. A
     * read that fails is not an absence, and throws: nothing may be deleted on
     * the strength of a disk that did not answer.
     */
    static Wrapper read(Context ctx) throws IOException {
        File f = file(ctx);
        if (!f.exists()) return null;
        return parse(Files.readAllBytes(f.toPath()));
    }

    private static void write(Context ctx, Wrapper w) throws Exception {
        File f = file(ctx);
        File tmp = new File(f.getParentFile(), FILE + ".tmp");
        try (FileOutputStream out = new FileOutputStream(tmp)) {
            out.write(format(w));
            out.getFD().sync();
        }
        if (!tmp.renameTo(f)) throw new java.io.IOException("rename");
    }

    // ---- availability and state ------------------------------------------

    /** A strong biometric is enrolled and usable on this phone. */
    static boolean available(Context ctx) {
        return BiometricManager.from(ctx).canAuthenticate(AUTHENTICATORS) == BiometricManager.BIOMETRIC_SUCCESS;
    }

    /**
     * Reconciles the two halves at the lock screen. Returns true when the
     * phone's wrapper and the keystore's slot are the same enrolment. A
     * wrapper the slot does not match is deleted here (the native half); the
     * core is told which wrapper there is, and drops a slot without one at
     * the next passphrase unlock (it never writes the keystore while locked).
     * Stale aliases are swept.
     */
    static boolean reconcile(Context ctx, Node node) {
        synchronized (LOCK) {
            Wrapper w;
            try {
                w = read(ctx);
            } catch (IOException e) {
                return false; // the disk did not answer: change nothing
            }
            byte[] slot = node == null ? null : node.deviceSlotID();
            boolean paired = w != null && slot != null && slot.length > 0 && Arrays.equals(w.id, slot);
            if (w != null && !paired && node != null) {
                deleteLocal(ctx, w.id);
                w = null;
            }
            sweepAliases(w == null ? null : alias(w));
            if (node != null) node.setDeviceWrapper(w == null ? new byte[0] : w.id);
            return paired && available(ctx);
        }
    }

    /**
     * Deletes enrolment id: its key, and the wrapper file only if the file is
     * that enrolment's. A failed or cancelled new enrolment must not take the
     * working one with it.
     */
    static void deleteLocal(Context ctx, byte[] id) {
        if (id == null) return;
        try {
            Wrapper w = read(ctx);
            if (w != null && Arrays.equals(w.id, id)) {
                //noinspection ResultOfMethodCallIgnored
                file(ctx).delete();
            }
        } catch (IOException ignored) {
            // unreadable: leave it, reconcile will look again
        }
        for (int win : LockWindow.CHOICES) deleteAlias(alias(id, win));
    }

    /** Deletes only one key. */
    static void deleteAlias(String alias) {
        if (alias == null) return;
        try {
            KeyStore ks = KeyStore.getInstance(KEYSTORE);
            ks.load(null);
            ks.deleteEntry(alias);
        } catch (Exception ignored) {
        }
    }

    /** Whether sweepAliases deletes alias a, keeping keep and the key being made. */
    static boolean sweeps(String a, String keep, String pending) {
        if (!a.startsWith(ALIAS_PREFIX) || a.equals(keep)) return false;
        return pending == null || !a.equals(pending);
    }

    private static void sweepAliases(String keep) {
        String pending;
        synchronized (LOCK) {
            pending = pendingAlias;
        }
        try {
            KeyStore ks = KeyStore.getInstance(KEYSTORE);
            ks.load(null);
            for (String a : Collections.list(ks.aliases())) {
                if (sweeps(a, keep, pending)) ks.deleteEntry(a);
            }
        } catch (Exception ignored) {
        }
    }

    // ---- the key -----------------------------------------------------------

    private static SecretKey generate(Context ctx, String alias, int window, boolean strongBox) throws Exception {
        KeyGenParameterSpec.Builder b = new KeyGenParameterSpec.Builder(alias,
                KeyProperties.PURPOSE_ENCRYPT | KeyProperties.PURPOSE_DECRYPT)
                .setBlockModes(KeyProperties.BLOCK_MODE_GCM)
                .setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE)
                .setKeySize(256)
                .setUserAuthenticationRequired(true)
                .setInvalidatedByBiometricEnrollment(true);
        if (window == 0) {
            if (Build.VERSION.SDK_INT >= 30) {
                b.setUserAuthenticationParameters(0, KeyProperties.AUTH_BIOMETRIC_STRONG);
            } else {
                //noinspection deprecation
                b.setUserAuthenticationValidityDurationSeconds(-1);
            }
        } else {
            // Usable for window seconds after the phone's unlock or a prompt,
            // and never while the phone is locked: secure hardware enforces
            // both. (A windowed key is not invalidated by a new fingerprint;
            // adding one needs the phone's own credential.)
            if (Build.VERSION.SDK_INT >= 30) {
                b.setUserAuthenticationParameters(window,
                        KeyProperties.AUTH_BIOMETRIC_STRONG | KeyProperties.AUTH_DEVICE_CREDENTIAL);
            } else {
                //noinspection deprecation
                b.setUserAuthenticationValidityDurationSeconds(window);
            }
            if (Build.VERSION.SDK_INT >= 28) b.setUnlockedDeviceRequired(true);
        }
        if (strongBox && Build.VERSION.SDK_INT >= 28) b.setIsStrongBoxBacked(true);
        KeyGenerator g = KeyGenerator.getInstance(KeyProperties.KEY_ALGORITHM_AES, KEYSTORE);
        g.init(b.build());
        return g.generateKey();
    }

    /** Makes the key in StrongBox if the phone has one, else the TEE. */
    private static SecretKey newKey(Context ctx, String alias, int window) throws Exception {
        boolean sb = Build.VERSION.SDK_INT >= 28
                && ctx.getPackageManager().hasSystemFeature(PackageManager.FEATURE_STRONGBOX_KEYSTORE);
        if (sb) {
            try {
                return generate(ctx, alias, window, true);
            } catch (StrongBoxUnavailableException e) {
                // fall through to the TEE
            }
        }
        return generate(ctx, alias, window, false);
    }

    /**
     * The key must live in secure hardware and its authentication be enforced
     * there. Debug builds accept the emulator's software keystore; a release
     * build has no such path (BuildConfig.DEBUG is a compile-time false).
     */
    static boolean hardwareBacked(SecretKey key) {
        if (BuildConfig.DEBUG) return true;
        try {
            SecretKeyFactory f = SecretKeyFactory.getInstance(key.getAlgorithm(), KEYSTORE);
            KeyInfo info = (KeyInfo) f.getKeySpec(key, KeyInfo.class);
            if (!info.isUserAuthenticationRequirementEnforcedBySecureHardware()) return false;
            if (Build.VERSION.SDK_INT >= 31) {
                return info.getSecurityLevel() != KeyProperties.SECURITY_LEVEL_SOFTWARE
                        && info.getSecurityLevel() != KeyProperties.SECURITY_LEVEL_UNKNOWN;
            }
            //noinspection deprecation
            return info.isInsideSecureHardware();
        } catch (Exception e) {
            return false;
        }
    }

    private static Cipher cipher() throws Exception {
        return Cipher.getInstance("AES/GCM/NoPadding");
    }

    private static BiometricPrompt.PromptInfo prompt(Context ctx, boolean enrol) {
        return prompt(ctx, enrol, 0);
    }

    /** What a prompt is for: its title says so (a lock change must not read as an unlock). */
    static final int FOR_UNLOCK = 0, FOR_ENROL = 1, FOR_CHANGE = 2, FOR_DM = 3;

    private static BiometricPrompt.PromptInfo prompt(Context ctx, boolean enrol, int window) {
        return prompt(ctx, enrol ? FOR_ENROL : FOR_UNLOCK, window, 0);
    }

    private static BiometricPrompt.PromptInfo prompt(Context ctx, int purpose, int window, int target) {
        // Fixed strings: never taken from the page.
        if (purpose == FOR_CHANGE) {
            String title = ctx.getString(R.string.bio_change_title, windowLabel(ctx, target));
            BiometricPrompt.PromptInfo.Builder b = new BiometricPrompt.PromptInfo.Builder()
                    .setTitle(title)
                    .setSubtitle(ctx.getString(R.string.bio_change_subtitle))
                    .setConfirmationRequired(true);
            if (window != 0) {
                b.setAllowedAuthenticators(AUTHENTICATORS_WINDOWED);
            } else {
                b.setAllowedAuthenticators(AUTHENTICATORS).setNegativeButtonText(ctx.getString(android.R.string.cancel));
            }
            return b.build();
        }
        if (purpose == FOR_DM) {
            // DmGateActivity: Jayb's "Messages are locked" row. The title says
            // whom the unlock is for; it opens the DM lease, not Concord.
            BiometricPrompt.PromptInfo.Builder b = new BiometricPrompt.PromptInfo.Builder()
                    .setTitle(ctx.getString(R.string.dm_unlock_title))
                    .setSubtitle(ctx.getString(R.string.dm_unlock_subtitle))
                    .setConfirmationRequired(false);
            if (window != 0) b.setAllowedAuthenticators(AUTHENTICATORS_WINDOWED);
            else b.setAllowedAuthenticators(AUTHENTICATORS).setNegativeButtonText(ctx.getString(android.R.string.cancel));
            return b.build();
        }
        boolean enrol = purpose == FOR_ENROL;
        if (window != 0) {
            // The phone's credential is allowed, so there is no negative
            // button (BiometricPrompt forbids one with DEVICE_CREDENTIAL):
            // cancel goes back to the lock screen and its passphrase.
            return new BiometricPrompt.PromptInfo.Builder()
                    .setTitle(ctx.getString(enrol ? R.string.bio_enrol_title : R.string.bio_unlock_title))
                    .setSubtitle(enrol
                            ? ctx.getString(R.string.bio_enrol_window_subtitle, windowLabel(ctx, window))
                            : ctx.getString(R.string.bio_window_subtitle))
                    .setAllowedAuthenticators(AUTHENTICATORS_WINDOWED)
                    .setConfirmationRequired(false)
                    .build();
        }
        return new BiometricPrompt.PromptInfo.Builder()
                .setTitle(ctx.getString(enrol ? R.string.bio_enrol_title : R.string.bio_unlock_title))
                .setSubtitle(ctx.getString(enrol ? R.string.bio_enrol_subtitle : R.string.bio_unlock_subtitle))
                .setNegativeButtonText(ctx.getString(R.string.bio_use_passphrase))
                .setAllowedAuthenticators(AUTHENTICATORS)
                .setConfirmationRequired(true)
                .build();
    }

    static String windowLabel(Context ctx, int window) {
        switch (window) {
            case 0:
                return ctx.getString(R.string.bio_window_every);
            case 60:
                return ctx.getString(R.string.bio_window_1);
            case 900:
                return ctx.getString(R.string.bio_window_15);
            default:
                return ctx.getString(R.string.bio_window_5);
        }
    }

    private static String errorCode(int err) {
        switch (err) {
            case BiometricPrompt.ERROR_LOCKOUT:
            case BiometricPrompt.ERROR_LOCKOUT_PERMANENT:
                return LOCKOUT;
            case BiometricPrompt.ERROR_USER_CANCELED:
            case BiometricPrompt.ERROR_NEGATIVE_BUTTON:
            case BiometricPrompt.ERROR_CANCELED:
                return CANCELLED;
            case BiometricPrompt.ERROR_NO_BIOMETRICS:
            case BiometricPrompt.ERROR_HW_NOT_PRESENT:
            case BiometricPrompt.ERROR_HW_UNAVAILABLE:
                return UNAVAILABLE;
            default:
                return FAILED;
        }
    }

    // ---- running a cipher under its key's rule ---------------------------------

    /**
     * One use of a key. make() returns the initialised cipher; use() runs it
     * (doFinal first, side effects after, so a refusal leaves nothing done).
     */
    abstract static class Run {
        abstract Cipher make() throws Exception;

        abstract void use(Cipher c) throws Exception;

        /** A Keystore or cipher failure that is not "outside the window". */
        abstract void failed(Exception e);

        /** The prompt ended without a success (BiometricPrompt error code). */
        abstract void cancelled(int err);
    }

    /**
     * Runs r under the rule of a key with this window. Every open (0): a
     * strong biometric releases the key for this one operation (CryptoObject).
     * Windowed: the key is tried with no prompt; when the Keystore answers that
     * the user has not authenticated inside the window (or the phone is locked),
     * the prompt (biometric or the phone's credential) comes up and the key is
     * tried once more. promptFirst shows the prompt before the first try (a
     * panic lock, a setting change, an enrolment). Main thread.
     */
    static void withKey(FragmentActivity act, int window, boolean enrol, boolean promptFirst, Run r) {
        withKey(act, window, enrol ? FOR_ENROL : FOR_UNLOCK, 0, promptFirst, r);
    }

    static void withKey(FragmentActivity act, int window, int purpose, int target, boolean promptFirst, Run r) {
        Context ctx = act.getApplicationContext();
        if (window == 0) {
            Cipher c;
            try {
                c = r.make();
            } catch (Exception e) {
                r.failed(e);
                return;
            }
            new BiometricPrompt(act, ContextCompat.getMainExecutor(ctx), new BiometricPrompt.AuthenticationCallback() {
                @Override
                public void onAuthenticationSucceeded(@NonNull BiometricPrompt.AuthenticationResult res) {
                    BiometricPrompt.CryptoObject co = res.getCryptoObject();
                    Cipher ac = co == null ? null : co.getCipher();
                    if (ac == null) {
                        r.failed(new IllegalStateException("no cipher"));
                        return;
                    }
                    try {
                        r.use(ac);
                    } catch (Exception e) {
                        r.failed(e);
                    }
                }

                @Override
                public void onAuthenticationError(int err, @NonNull CharSequence msg) {
                    r.cancelled(err);
                }
            }).authenticate(prompt(ctx, purpose, 0, target), new BiometricPrompt.CryptoObject(c));
            return;
        }
        if (!promptFirst) {
            try {
                r.use(r.make());
                return;
            } catch (UserNotAuthenticatedException e) {
                // outside the window: ask, then try again below
            } catch (Exception e) {
                r.failed(e);
                return;
            }
        }
        new BiometricPrompt(act, ContextCompat.getMainExecutor(ctx), new BiometricPrompt.AuthenticationCallback() {
            @Override
            public void onAuthenticationSucceeded(@NonNull BiometricPrompt.AuthenticationResult res) {
                try {
                    r.use(r.make());
                } catch (Exception e) {
                    r.failed(e);
                }
            }

            @Override
            public void onAuthenticationError(int err, @NonNull CharSequence msg) {
                r.cancelled(err);
            }
        }).authenticate(prompt(ctx, purpose, window, target));
    }

    private static boolean deadKey(Exception e) {
        return e instanceof KeyPermanentlyInvalidatedException || e instanceof UnrecoverableKeyException;
    }

    // ---- enrol ---------------------------------------------------------------

    /**
     * Turns fingerprint unlock on, with a key for the current window setting.
     * passphrase is the one typed in Settings, or "" right after a passphrase
     * unlock (the core holds that proof for a minute, once). Main thread.
     */
    static void enrol(FragmentActivity act, Node node, String passphrase, Done done) {
        Context ctx = act.getApplicationContext();
        if (!available(ctx)) {
            done.done(UNAVAILABLE, "");
            return;
        }
        // Only with a session open and the gate open: the core would refuse
        // it after the prompt anyway, and a key made for nothing is a key to
        // clean up.
        if (!sessionOpen(node)) {
            done.done(FAILED, "locked");
            return;
        }
        int win = LockWindow.get(ctx);
        SecureRandom rnd = new SecureRandom();
        byte[] id = new byte[ID_SIZE];
        rnd.nextBytes(id);
        String alias = alias(id, win);
        synchronized (LOCK) {
            pendingAlias = alias;
        }
        SecretKey key;
        try {
            key = newKey(ctx, alias, win);
            if (!hardwareBacked(key)) {
                abandon(alias);
                done.done(UNAVAILABLE, "software");
                return;
            }
        } catch (Exception e) {
            abandon(alias);
            done.done(FAILED, "");
            return;
        }
        withKey(act, win, true, true, new Run() {
            @Override
            Cipher make() throws Exception {
                Cipher c = cipher();
                c.init(Cipher.ENCRYPT_MODE, key); // the Keystore picks the IV
                return c;
            }

            @Override
            void use(Cipher ac) throws Exception {
                byte[] u = new byte[SECRET_SIZE];
                try {
                    rnd.nextBytes(u);
                    ac.updateAAD(aad(id, win));
                    byte[] ct = ac.doFinal(u);
                    byte[] iv = ac.getIV();
                    synchronized (LOCK) {
                        try {
                            // Slot first, then the wrapper: a crash between
                            // leaves a slot nothing can open, which the next
                            // passphrase unlock drops.
                            node.enrolDeviceSecret(id, u, passphrase);
                        } catch (Exception e) {
                            // The core kept the slot it had: so does the phone.
                            abandon(alias);
                            done.done(FAILED, e.getMessage() == null ? "" : e.getMessage());
                            return;
                        }
                        try {
                            write(ctx, new Wrapper(id, win, iv, ct));
                        } catch (Exception e) {
                            abandon(alias);
                            node.setDeviceWrapper(new byte[0]); // the core drops the slot
                            done.done(FAILED, "");
                            return;
                        }
                        pendingAlias = null;
                        node.setDeviceWrapper(id);
                        sweepAliases(alias);
                    }
                    done.done(OK, "");
                } finally {
                    Arrays.fill(u, (byte) 0);
                }
            }

            @Override
            void failed(Exception e) {
                abandon(alias);
                done.done(FAILED, "");
            }

            @Override
            void cancelled(int err) {
                // Cancelled or failed: only the new key goes; the enrolment
                // that was working stays.
                abandon(alias);
                done.done(errorCode(err), "");
            }
        });
    }

    /** Drops a key that did not complete (an enrolment or a rewrap): its key only, never the wrapper file. */
    private static void abandon(String alias) {
        synchronized (LOCK) {
            if (alias.equals(pendingAlias)) pendingAlias = null;
        }
        deleteAlias(alias);
    }

    /** A session is open and the App Lock gate is not closed. */
    static boolean sessionOpen(Node node) {
        if (node == null) return false;
        try {
            org.json.JSONObject r = new org.json.JSONObject(node.dispatchJSON("SessionState", "[]"));
            org.json.JSONObject st = r.optJSONObject("result");
            return st != null && st.optBoolean("unlocked", false) && !st.optBoolean("gated", false);
        } catch (Exception e) {
            return false;
        }
    }

    // ---- unlock (and the App Lock gate) ----------------------------------------

    /** The wrapper that pairs with the core's slot, or null (reconciled). */
    private static Wrapper paired(Context ctx, Node node) throws IOException {
        Wrapper w = read(ctx);
        byte[] slot = node.deviceSlotID();
        if (w == null || slot == null || !Arrays.equals(w.id, slot)) {
            reconcile(ctx, node);
            return null;
        }
        return w;
    }

    private static SecretKey keyOf(Wrapper w) throws Exception {
        KeyStore ks = KeyStore.getInstance(KEYSTORE);
        ks.load(null);
        return (SecretKey) ks.getKey(alias(w), null);
    }

    /**
     * The cipher only: the AAD goes in through unwrap(), after any prompt. An
     * "every open" key refuses an AAD update made before the prompt's auth
     * token reaches the operation.
     */
    private static Cipher decryptor(SecretKey key, Wrapper w) throws Exception {
        Cipher c = cipher();
        c.init(Cipher.DECRYPT_MODE, key, new GCMParameterSpec(128, w.iv));
        return c;
    }

    private static byte[] unwrap(Cipher c, Wrapper w) throws Exception {
        c.updateAAD(aad(w.id, w.window));
        return c.doFinal(w.ct);
    }

    /**
     * Unlocks, or opens the App Lock gate when a session is already open.
     * Inside a windowed key's window there is no prompt; outside it, or with
     * "every open", or after a panic lock, the prompt comes up. Main thread.
     */
    static void unlock(FragmentActivity act, Node node, Done done) {
        Context ctx = act.getApplicationContext();
        Wrapper w;
        SecretKey key;
        try {
            w = paired(ctx, node);
            if (w == null) {
                done.done(NO_SLOT, "");
                return;
            }
            key = keyOf(w);
        } catch (IOException e) {
            done.done(FAILED, "");
            return;
        } catch (Exception e) {
            if (deadKey(e)) {
                // A key the Keystore can no longer recover: the enrolment is gone.
                try {
                    Wrapper dw = read(ctx);
                    if (dw != null) dead(ctx, node, dw);
                } catch (IOException ignored) {
                    // unreadable: reconcile looks again next time
                }
                done.done(INVALIDATED, "");
            } else {
                done.done(FAILED, "");
            }
            return;
        }
        if (key == null) {
            dead(ctx, node, w);
            done.done(INVALIDATED, "");
            return;
        }
        boolean forced = LockWindow.forced(ctx);
        long panics = LockWindow.panics();
        withKey(act, w.window, false, LockWindow.promptFirst(w.window, forced), new Run() {
            @Override
            Cipher make() throws Exception {
                return decryptor(key, w);
            }

            @Override
            void use(Cipher ac) throws Exception {
                byte[] u;
                try {
                    u = unwrap(ac, w);
                } catch (AEADBadTagException e) {
                    dead(ctx, node, w);
                    done.done(INVALIDATED, "");
                    return;
                }
                try {
                    done.done(open(ctx, node, w, u, panics), "");
                } finally {
                    Arrays.fill(u, (byte) 0);
                }
            }

            @Override
            void failed(Exception e) {
                if (deadKey(e)) {
                    // The key is gone for good (an enrolment change, or a key
                    // the Keystore can no longer recover): so is this enrolment.
                    dead(ctx, node, w);
                    done.done(INVALIDATED, "");
                } else {
                    // A Keystore or provider error is not proof the enrolment is dead.
                    done.done(FAILED, "");
                }
            }

            @Override
            void cancelled(int err) {
                done.done(errorCode(err), "");
            }
        });
    }

    /** Hands U to the core; on success clears a panic lock and moves the key to the window setting. */
    private static String open(Context ctx, Node node, Wrapper w, byte[] u, long panics) {
        // A panic lock that landed during the Keystore operation wins.
        if (LockWindow.panics() != panics) return FAILED;
        // The core zeroes what it is given (gomobile writes the array back),
        // so it gets a copy and u stays whole for the rewrap below.
        byte[] give = u.clone();
        long res;
        try {
            res = node.unlockWithDeviceSecret(w.id, give);
        } finally {
            Arrays.fill(give, (byte) 0);
        }
        if (res == Concord.DeviceSecretOK) {
            if (LockWindow.panics() != panics) {
                // A panic lock landed while the core was opening: it wins.
                AppLockTimer.panic();
                return FAILED;
            }
            LockWindow.force(ctx, false);
            migrateIfDue(ctx, w, u);
            return OK;
        }
        if (res == Concord.DeviceSecretDead) {
            // U unwrapped fine and still does not open the slot: this
            // enrolment is dead.
            dead(ctx, node, w);
            return INVALIDATED;
        }
        return FAILED;
    }

    /**
     * Opens Concord with no prompt when that is allowed: a windowed key, no
     * panic lock pending, and the Keystore's window still open (the phone was
     * unlocked lately). Returns false, changing nothing, in every other case;
     * the page then asks through unlock(). Any thread.
     */
    static boolean openSilently(Context ctx, Node node) {
        if (node == null || LockWindow.forced(ctx)) return false;
        long panics = LockWindow.panics();
        Wrapper w;
        SecretKey key;
        try {
            w = paired(ctx, node);
            if (w == null || w.window == 0) return false;
            key = keyOf(w);
            if (key == null) return false;
        } catch (Exception e) {
            return false;
        }
        byte[] u;
        try {
            u = unwrap(decryptor(key, w), w);
        } catch (Exception e) {
            return false; // outside the window, or a fault: the page's unlock sorts it out
        }
        try {
            return OK.equals(open(ctx, node, w, u, panics));
        } finally {
            Arrays.fill(u, (byte) 0);
        }
    }

    /**
     * The one move made without asking: a 0.64 every-open enrolment, with no
     * window ever chosen on this phone, goes to the default window at its first
     * unlock after the update (the owner's rule). Every other change of window
     * goes through setWindow and its prompt, so nothing the page can set moves
     * the key behind the owner's back. Best effort: any failure keeps the
     * working wrapper and key; the old key is left for the alias sweep, so a
     * crash between the rename and the disk catching up cannot lose both.
     */
    static void migrateIfDue(Context ctx, Wrapper w, byte[] u) {
        if (w.window != 0 || LockWindow.isSet(ctx)) return;
        int want = LockWindow.DEFAULT;
        String fresh = alias(w.id, want);
        synchronized (LOCK) {
            try {
                // Another open may have moved it already.
                Wrapper now = read(ctx);
                if (now == null || now.window != w.window || !Arrays.equals(now.id, w.id) || !Arrays.equals(now.ct, w.ct)) return;
            } catch (IOException e) {
                return;
            }
            pendingAlias = fresh;
            try {
                SecretKey key = newKey(ctx, fresh, want);
                if (!hardwareBacked(key)) throw new IllegalStateException("software");
                Cipher c = cipher();
                c.init(Cipher.ENCRYPT_MODE, key);
                c.updateAAD(aad(w.id, want));
                byte[] ct = c.doFinal(u);
                write(ctx, new Wrapper(w.id, want, c.getIV(), ct));
                LockWindow.set(ctx, want);
            } catch (Exception e) {
                deleteAlias(fresh);
            } finally {
                pendingAlias = null;
            }
        }
    }

    /**
     * The Settings choice. Not enrolled: only the setting changes. Enrolled:
     * the old key is used behind a prompt (changing the lock is a thing with
     * consequences), U is checked against the core's slot, and a key for the
     * new window wraps it (behind a second, crypto-bound prompt for "every
     * open"). The setting is stored only once the new wrapper is on disk, so
     * it never claims a lock the key does not enforce. Main thread.
     */
    static void setWindow(FragmentActivity act, Node node, int want, Done done) {
        Context ctx = act.getApplicationContext();
        if (!LockWindow.valid(want)) {
            done.done(FAILED, "window");
            return;
        }
        if (node == null) {
            // Concord's core is stopped: no way to tell whether an enrolment
            // stands behind the setting, so it is not changed.
            done.done(FAILED, "stopped");
            return;
        }
        Wrapper w;
        SecretKey key;
        try {
            w = paired(ctx, node);
            if (w == null) {
                // Not enrolled: the choice decides the next enrolment's window,
                // so it too needs an open session (and the enrol prompt names it).
                if (!sessionOpen(node)) {
                    done.done(FAILED, "locked");
                    return;
                }
                LockWindow.set(ctx, want);
                done.done(OK, "");
                return;
            }
            if (w.window == want) {
                LockWindow.set(ctx, want);
                done.done(OK, "");
                return;
            }
            key = keyOf(w);
            if (key == null) {
                done.done(FAILED, "");
                return;
            }
        } catch (Exception e) {
            done.done(FAILED, "");
            return;
        }
        if (!sessionOpen(node)) {
            done.done(FAILED, "locked");
            return;
        }
        withKey(act, w.window, FOR_CHANGE, want, true, new Run() {
            @Override
            Cipher make() throws Exception {
                return decryptor(key, w);
            }

            @Override
            void use(Cipher ac) throws Exception {
                byte[] u = unwrap(ac, w);
                byte[] give = u.clone(); // the core zeroes what it is given
                long res;
                try {
                    res = node.unlockWithDeviceSecret(w.id, give);
                } finally {
                    Arrays.fill(give, (byte) 0);
                }
                if (res != Concord.DeviceSecretOK) {
                    Arrays.fill(u, (byte) 0);
                    done.done(FAILED, "");
                    return;
                }
                rewrapTo(act, w, u, want, done);
            }

            @Override
            void failed(Exception e) {
                done.done(FAILED, "");
            }

            @Override
            void cancelled(int err) {
                done.done(errorCode(err), "");
            }
        });
    }

    /** Wraps u under a new key for window want, then stores the setting. Zeroes u. */
    private static void rewrapTo(FragmentActivity act, Wrapper w, byte[] u, int want, Done done) {
        Context ctx = act.getApplicationContext();
        String fresh = alias(w.id, want);
        SecretKey key;
        synchronized (LOCK) {
            pendingAlias = fresh;
        }
        try {
            key = newKey(ctx, fresh, want);
            if (!hardwareBacked(key)) throw new IllegalStateException("software");
        } catch (Exception e) {
            Arrays.fill(u, (byte) 0);
            abandon(fresh);
            done.done(FAILED, "");
            return;
        }
        // This runs from the first prompt's success callback, while that prompt
        // is still going away; a second prompt started now loses its result.
        // It waits for the first to be gone.
        new Handler(Looper.getMainLooper()).postDelayed(() -> rewrapPrompt(act, ctx, w, u, want, fresh, key, done), CHAINED_PROMPT_DELAY_MS);
    }

    /** The gap between two prompts in a row: androidx.biometric tears the first down in steps. */
    static final long CHAINED_PROMPT_DELAY_MS = 600;

    private static void rewrapPrompt(FragmentActivity act, Context ctx, Wrapper w, byte[] u, int want, String fresh, SecretKey key, Done done) {
        withKey(act, want, FOR_CHANGE, want, false, new Run() {
            @Override
            Cipher make() throws Exception {
                Cipher c = cipher();
                c.init(Cipher.ENCRYPT_MODE, key);
                return c;
            }

            @Override
            void use(Cipher c) throws Exception {
                c.updateAAD(aad(w.id, want));
                byte[] ct = c.doFinal(u);
                Arrays.fill(u, (byte) 0);
                synchronized (LOCK) {
                    write(ctx, new Wrapper(w.id, want, c.getIV(), ct));
                    pendingAlias = null;
                    // The old key goes at the next alias sweep (reconcile), not
                    // here: a crash before the rename reaches the disk must
                    // still find the key the old wrapper needs.
                }
                LockWindow.set(ctx, want);
                done.done(OK, "");
            }

            @Override
            void failed(Exception e) {
                Arrays.fill(u, (byte) 0);
                abandon(fresh);
                done.done(FAILED, "");
            }

            @Override
            void cancelled(int err) {
                Arrays.fill(u, (byte) 0);
                abandon(fresh);
                done.done(errorCode(err), "");
            }
        });
    }

    // ---- the DM lease (DM-SLICE §6, H1) ---------------------------------------------

    /**
     * The silent DM grant: openSilently's conditions and unwrap, but U goes to
     * node.dmGrant, which grants the DM lease and never opens the App Lock gate.
     * It does not clear the forced flag (a LOCK is undone only by a prompt) and
     * gives up when a panic lock lands during it. Any thread.
     */
    static boolean dmSilently(Context ctx, Node node) {
        if (node == null || LockWindow.forced(ctx)) return false;
        long panics = LockWindow.panics();
        Wrapper w;
        SecretKey key;
        try {
            w = paired(ctx, node);
            if (w == null || w.window == 0) return false;
            key = keyOf(w);
            if (key == null) return false;
        } catch (Exception e) {
            return false;
        }
        byte[] u;
        try {
            u = unwrap(decryptor(key, w), w);
        } catch (Exception e) {
            return false; // outside the window, or a fault: Jayb shows the locked row
        }
        try {
            return OK.equals(dmOpen(ctx, node, w, u, panics, false));
        } finally {
            Arrays.fill(u, (byte) 0);
        }
    }

    /**
     * DmGateActivity's UNLOCK: always behind Concord's prompt, titled "Unlock
     * messages for Jayb", the key used as unlock() uses it (a CryptoObject for
     * "every open"). Success grants the DM lease and clears a forced lock.
     * Main thread.
     */
    static void dmUnlock(FragmentActivity act, Node node, Done done) {
        Context ctx = act.getApplicationContext();
        Wrapper w;
        SecretKey key;
        try {
            w = paired(ctx, node);
            if (w == null) {
                done.done(NO_SLOT, "");
                return;
            }
            key = keyOf(w);
        } catch (Exception e) {
            done.done(FAILED, "");
            return;
        }
        if (key == null) {
            done.done(FAILED, "");
            return;
        }
        long panics = LockWindow.panics();
        withKey(act, w.window, FOR_DM, 0, true, new Run() {
            @Override
            Cipher make() throws Exception {
                return decryptor(key, w);
            }

            @Override
            void use(Cipher ac) throws Exception {
                byte[] u;
                try {
                    u = unwrap(ac, w);
                } catch (AEADBadTagException e) {
                    done.done(FAILED, "");
                    return;
                }
                try {
                    done.done(dmOpen(ctx, node, w, u, panics, true), "");
                } finally {
                    Arrays.fill(u, (byte) 0);
                }
            }

            @Override
            void failed(Exception e) {
                done.done(FAILED, "");
            }

            @Override
            void cancelled(int err) {
                done.done(errorCode(err), "");
            }
        });
    }

    /** U to node.dmGrant. Never the gate, never SetForeground, never AppLockTimer's timer. */
    private static String dmOpen(Context ctx, Node node, Wrapper w, byte[] u, long panics, boolean prompted) {
        if (LockWindow.panics() != panics) return FAILED;
        byte[] give = u.clone(); // the core zeroes what it is given
        long res;
        try {
            res = node.dmGrant(w.id, give);
        } finally {
            Arrays.fill(give, (byte) 0);
        }
        if (res == Concord.DeviceSecretOK) {
            if (LockWindow.panics() != panics) {
                // A panic lock landed while the core granted: it wins.
                node.dmEndLease();
                return FAILED;
            }
            // Only Concord's own prompt undoes a LOCK, never a window.
            if (prompted) LockWindow.force(ctx, false);
            return OK;
        }
        if (res == Concord.DeviceSecretDead) {
            dead(ctx, node, w);
            return INVALIDATED;
        }
        return FAILED;
    }

    /**
     * The settings switch "Direct messages in Jayb": a plain strong-biometric
     * authentication (no CryptoObject, BIOMETRIC_STRONG only, no device
     * credential). The phone's unlock window cannot satisfy it: no key is used,
     * so no time-bound authentication counts; the prompt itself must see a
     * finger, and a result that is not a biometric is refused. Main thread.
     */
    static void strongPrompt(FragmentActivity act, String title, String subtitle, Done done) {
        Context ctx = act.getApplicationContext();
        if (!available(ctx)) {
            done.done(UNAVAILABLE, "");
            return;
        }
        BiometricPrompt.PromptInfo info = new BiometricPrompt.PromptInfo.Builder()
                .setTitle(title)
                .setSubtitle(subtitle)
                .setAllowedAuthenticators(AUTHENTICATORS)
                .setNegativeButtonText(ctx.getString(android.R.string.cancel))
                .setConfirmationRequired(true)
                .build();
        new BiometricPrompt(act, ContextCompat.getMainExecutor(ctx), new BiometricPrompt.AuthenticationCallback() {
            @Override
            public void onAuthenticationSucceeded(@NonNull BiometricPrompt.AuthenticationResult res) {
                done.done(strongResult(res.getAuthenticationType()), "");
            }

            @Override
            public void onAuthenticationError(int err, @NonNull CharSequence msg) {
                done.done(errorCode(err), "");
            }
        }).authenticate(info);
    }

    /** Only a biometric the prompt saw counts for the switch. */
    static String strongResult(int authenticationType) {
        return authenticationType == BiometricPrompt.AUTHENTICATION_RESULT_TYPE_BIOMETRIC ? OK : FAILED;
    }

    private static void dead(Context ctx, Node node, Wrapper w) {
        synchronized (LOCK) {
            deleteLocal(ctx, w.id);
            node.setDeviceWrapper(new byte[0]);
        }
    }

    /** Turns fingerprint unlock off: the slot (needs an open, ungated session), then the phone's half. */
    static void disable(Context ctx, Node node) throws Exception {
        synchronized (LOCK) {
            node.dropDeviceSlot();
            Wrapper w = null;
            try {
                w = read(ctx);
            } catch (IOException ignored) {
                // unreadable: the file goes below regardless
            }
            //noinspection ResultOfMethodCallIgnored
            file(ctx).delete(); // turning it off: whatever wrapper there is
            if (w != null) deleteAlias(alias(w));
            sweepAliases(null);
            node.setDeviceWrapper(new byte[0]);
        }
    }

    // ---- the 0.63 plugin's leftovers ---------------------------------------------

    private static final String SWEPT = "legacyBioSwept";
    static final String LEGACY_PREFS = "NativeBiometricSharedPreferences";
    static final String LEGACY_ALIAS = "app.concord.mobile";

    /**
     * capacitor-native-biometric (0.63 and earlier) kept the passphrase itself
     * in SharedPreferences under a key no biometric guarded, readable by any
     * script in the page. Its data is deleted on the first 0.64 start, before
     * the WebView loads; users turn fingerprint unlock on again.
     */
    static void sweepLegacy(Context ctx) {
        SharedPreferences own = ctx.getSharedPreferences("concord.bio", Context.MODE_PRIVATE);
        if (own.getBoolean(SWEPT, false)) return;
        boolean prefsGone = false;
        try {
            boolean cleared = ctx.getSharedPreferences(LEGACY_PREFS, Context.MODE_PRIVATE).edit().clear().commit();
            ctx.deleteSharedPreferences(LEGACY_PREFS);
            prefsGone = cleared;
        } catch (Exception ignored) {
        }
        boolean keyGone = false;
        try {
            KeyStore ks = KeyStore.getInstance(KEYSTORE);
            ks.load(null);
            if (ks.containsAlias(LEGACY_ALIAS)) ks.deleteEntry(LEGACY_ALIAS);
            keyGone = !ks.containsAlias(LEGACY_ALIAS);
        } catch (Exception ignored) {
        }
        // Done for good only when both went; otherwise the next start tries again.
        if (legacySwept(prefsGone, keyGone)) own.edit().putBoolean(SWEPT, true).commit();
    }

    /** The legacy wipe counts as done only when both of its steps succeeded. */
    static boolean legacySwept(boolean prefsGone, boolean keyGone) {
        return prefsGone && keyGone;
    }
}
