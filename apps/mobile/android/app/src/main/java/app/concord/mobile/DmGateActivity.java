package app.concord.mobile;

import android.content.ComponentName;
import android.content.Intent;
import android.content.pm.PackageManager;
import android.os.Build;
import android.os.Bundle;
import android.os.SystemClock;

import androidx.fragment.app.FragmentActivity;

import concord.Node;

/**
 * Jayb's "Messages are locked" row (DM-SLICE §6): Concord's own prompt,
 * "Unlock messages for Jayb". One action, UNLOCK, started for result. Android
 * lets only a DM_CLIENT holder start it, and the caller's package is checked
 * again here against @array/dm_clients. At most one prompt per 10 s. Success
 * grants the DM lease (never the App Lock gate) and clears a forced lock.
 */
public class DmGateActivity extends FragmentActivity {
    static final String ACTION_UNLOCK = "app.concord.mobile.dm.action.UNLOCK";
    private static long lastPromptAt;

    @Override
    protected void onCreate(Bundle savedInstanceState) {
        super.onCreate(savedInstanceState);
        if (savedInstanceState != null) {
            // Recreated (rotation): the prompt's fragment survives on its own.
            return;
        }
        Intent in = getIntent();
        if (in == null || !ACTION_UNLOCK.equals(in.getAction()) || !callerTrusted() || !DmOptIn.on(this)
                || DmOptIn.signedOut(this)) {
            done(false);
            return;
        }
        long now = SystemClock.elapsedRealtime();
        synchronized (DmGateActivity.class) {
            if (!DmRules.gateMayPrompt(lastPromptAt, now)) {
                done(false);
                return;
            }
            lastPromptAt = now;
        }
        DmHub.init(this);
        DmHub.WORK.execute(() -> {
            Node n;
            try {
                n = NodeHolder.ensureStarted(getApplicationContext());
            } catch (Exception e) {
                runOnUiThread(() -> done(false));
                return;
            }
            runOnUiThread(() -> {
                if (isFinishing() || isDestroyed()) return;
                BioUnlock.dmUnlock(this, n, (code, detail) -> {
                    boolean ok = BioUnlock.OK.equals(code);
                    if (ok) DmHub.leaseGranted();
                    done(ok);
                });
            });
        });
    }

    private boolean callerTrusted() {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.P) return false;
        ComponentName caller = getCallingActivity(); // null unless started for result
        if (caller == null) return false;
        PackageManager pm = getPackageManager();
        try {
            int uid = pm.getPackageUid(caller.getPackageName(), 0);
            String[] pkgs = pm.getPackagesForUid(uid);
            return CardTrust.allowedUid(caller.getPackageName(), pkgs, getResources().getStringArray(R.array.dm_clients),
                    BuildConfig.DEBUG, (pkg, d) -> {
                        try {
                            return pm.hasSigningCertificate(pkg, d, PackageManager.CERT_INPUT_SHA256);
                        } catch (RuntimeException e) {
                            return false;
                        }
                    });
        } catch (PackageManager.NameNotFoundException e) {
            return false;
        }
    }

    private void done(boolean ok) {
        setResult(ok ? RESULT_OK : RESULT_CANCELED);
        finish();
    }
}
