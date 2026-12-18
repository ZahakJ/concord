package app.concord.mobile;

import android.content.BroadcastReceiver;
import android.content.Context;
import android.content.Intent;
import android.content.pm.PackageInstaller;
import android.os.Build;
import android.util.Log;

/**
 * The system's answer to an update session (UpdateInstaller). Unexported: only the PackageInstaller, holding
 * Concord's own PendingIntent, reaches it.
 *
 * PENDING_USER_ACTION carries the system's confirmation screen, which is shown at once; the page hears "confirm".
 * The rest end the attempt and reach the page as "installed", "cancelled" or "failed". A successful update replaces
 * this process, so "installed" is mostly heard by nobody: the new build is what opens next.
 */
public class UpdateResultReceiver extends BroadcastReceiver {
    @Override
    public void onReceive(Context ctx, Intent intent) {
        if (!UpdateInstaller.ACTION_RESULT.equals(intent.getAction())) return;
        int status = intent.getIntExtra(PackageInstaller.EXTRA_STATUS, PackageInstaller.STATUS_FAILURE);
        String msg = intent.getStringExtra(PackageInstaller.EXTRA_STATUS_MESSAGE);
        String outcome = outcome(status);
        if (status == PackageInstaller.STATUS_PENDING_USER_ACTION) {
            Intent confirm = confirmIntent(intent);
            if (confirm == null) {
                outcome = "failed";
                msg = "Android did not show its install confirmation.";
            } else {
                try {
                    confirm.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK);
                    ctx.startActivity(confirm);
                } catch (Exception e) {
                    Log.w("ConcordUpdate", "confirmation", e);
                    outcome = "failed";
                    msg = "Android did not show its install confirmation.";
                }
            }
        }
        String text = "";
        if (outcome.equals("failed")) {
            text = status == PackageInstaller.STATUS_PENDING_USER_ACTION ? msg : describe(status, msg);
        }
        ConcordCorePlugin.emitUpdateInstall(outcome, text);
    }

    @SuppressWarnings("deprecation")
    private static Intent confirmIntent(Intent intent) {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
            return intent.getParcelableExtra(Intent.EXTRA_INTENT, Intent.class);
        }
        return intent.getParcelableExtra(Intent.EXTRA_INTENT);
    }

    /** The page's word for a PackageInstaller status. */
    static String outcome(int status) {
        switch (status) {
            case PackageInstaller.STATUS_PENDING_USER_ACTION:
                return "confirm";
            case PackageInstaller.STATUS_SUCCESS:
                return "installed";
            case PackageInstaller.STATUS_FAILURE_ABORTED:
                return "cancelled";
            default:
                return "failed";
        }
    }

    /** A sentence for a failure, with the system's own message when it gave one. */
    static String describe(int status, String sysMsg) {
        String why;
        switch (status) {
            case PackageInstaller.STATUS_FAILURE_STORAGE:
                why = "There is not enough free space to install the update.";
                break;
            case PackageInstaller.STATUS_FAILURE_CONFLICT:
                why = "Android found a conflicting copy of Concord.";
                break;
            case PackageInstaller.STATUS_FAILURE_INCOMPATIBLE:
                why = "This build does not run on this phone.";
                break;
            case PackageInstaller.STATUS_FAILURE_BLOCKED:
                why = "Android blocked the install.";
                break;
            case PackageInstaller.STATUS_FAILURE_INVALID:
                why = "Android found the package invalid.";
                break;
            default:
                why = "The install did not finish.";
        }
        if (sysMsg != null && !sysMsg.trim().isEmpty()) why += " (" + sysMsg.trim() + ")";
        return why;
    }
}
