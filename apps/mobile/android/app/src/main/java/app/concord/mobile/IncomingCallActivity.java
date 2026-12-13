package app.concord.mobile;

import android.app.Activity;
import android.app.KeyguardManager;
import android.content.Intent;
import android.graphics.Color;
import android.graphics.Typeface;
import android.graphics.drawable.GradientDrawable;
import android.os.Build;
import android.os.Bundle;
import android.view.Gravity;
import android.view.View;
import android.view.WindowManager;
import android.widget.Button;
import android.widget.LinearLayout;
import android.widget.TextView;

/**
 * The ring on the lock screen, and the way through it to the call.
 *
 * Its own small native screen, not MainActivity: shown over a locked phone it
 * says who is calling and nothing else, and the app itself appears only once
 * the phone is unlocked. Answer asks the system to dismiss the keyguard and
 * then opens Concord, which joins the call (the page's "answercall" event,
 * handed over in process and never through an intent a stranger could send:
 * this activity is not exported). Decline is the notification's Decline.
 */
public final class IncomingCallActivity extends Activity {
    static final String ACTION_SHOW = "app.concord.mobile.RING_SHOW";
    static final String ACTION_ANSWER = "app.concord.mobile.RING_ANSWER";

    private static IncomingCallActivity showing; // UI thread only
    private String channelId = "";

    /** The ring for channelId stopped (answered elsewhere, hung up, missed). */
    static void dismiss(String channelId) {
        IncomingCallActivity a = showing;
        if (a != null && a.channelId.equals(channelId) && !a.answering) a.finish();
    }

    private boolean answering;

    @Override
    protected void onCreate(Bundle saved) {
        super.onCreate(saved);
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O_MR1) {
            setShowWhenLocked(true);
            setTurnScreenOn(true);
        } else {
            getWindow().addFlags(WindowManager.LayoutParams.FLAG_SHOW_WHEN_LOCKED | WindowManager.LayoutParams.FLAG_TURN_SCREEN_ON);
        }
        handle(getIntent());
    }

    @Override
    protected void onNewIntent(Intent intent) {
        super.onNewIntent(intent);
        setIntent(intent);
        handle(intent);
    }

    private void handle(Intent intent) {
        NativeRing r = NativeRing.get();
        String ch = intent == null ? null : intent.getStringExtra(NativeRing.EXTRA_CHANNEL);
        if (r == null || ch == null || ch.isEmpty()) {
            finish();
            return;
        }
        channelId = ch;
        if (ACTION_ANSWER.equals(intent.getAction())) {
            answer(r);
            return;
        }
        if (!r.isRinging(ch)) {
            finish();
            return;
        }
        showing = this;
        setContentView(screen(r.nameOf(ch), r));
    }

    @Override
    protected void onDestroy() {
        if (showing == this) showing = null;
        super.onDestroy();
    }

    private void answer(NativeRing r) {
        if (!r.isRinging(channelId)) {
            // Too late: it stopped ringing. Open Concord to say what happened.
            openConcord();
            return;
        }
        answering = true;
        KeyguardManager km = (KeyguardManager) getSystemService(KEYGUARD_SERVICE);
        if (km != null && km.isKeyguardLocked() && Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
            km.requestDismissKeyguard(this, new KeyguardManager.KeyguardDismissCallback() {
                @Override
                public void onDismissSucceeded() {
                    take(r);
                }

                @Override
                public void onDismissCancelled() {
                    // Not unlocked: still ringing, still answerable.
                    answering = false;
                    if (!r.isRinging(channelId)) finish();
                    else setContentView(screen(r.nameOf(channelId), r));
                }

                @Override
                public void onDismissError() {
                    onDismissCancelled();
                }
            });
            return;
        }
        take(r);
    }

    private void take(NativeRing r) {
        r.answered(channelId);
        // With the moment of the tap: the page drops an answer it gets late
        // (a cold start that took too long, a retained event), rather than
        // join a room that has since emptied with the microphone on (R1).
        ConcordCorePlugin.emitRingEvent("answercall", channelId, System.currentTimeMillis());
        openConcord();
    }

    private void openConcord() {
        startActivity(new Intent(this, MainActivity.class)
            .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK | Intent.FLAG_ACTIVITY_REORDER_TO_FRONT));
        finish();
    }

    // ---- the screen: who, and two buttons ----

    private View screen(String name, NativeRing r) {
        float dp = getResources().getDisplayMetrics().density;
        LinearLayout root = new LinearLayout(this);
        root.setOrientation(LinearLayout.VERTICAL);
        root.setGravity(Gravity.CENTER_HORIZONTAL);
        root.setBackgroundColor(0xFF171A1C);
        root.setPadding((int) (24 * dp), (int) (96 * dp), (int) (24 * dp), (int) (64 * dp));

        // The caller's initial in a disc, as the in-app ring shows them.
        TextView face = new TextView(this);
        face.setText(name.isEmpty() ? "?" : name.substring(0, name.offsetByCodePoints(0, 1)).toUpperCase());
        face.setTextColor(Color.WHITE);
        face.setTextSize(44);
        face.setTypeface(Typeface.DEFAULT_BOLD);
        face.setGravity(Gravity.CENTER);
        GradientDrawable disc = new GradientDrawable();
        disc.setShape(GradientDrawable.OVAL);
        disc.setColor(ConcordCorePlugin.BRAND_TEAL);
        face.setBackground(disc);
        LinearLayout.LayoutParams fp = new LinearLayout.LayoutParams((int) (112 * dp), (int) (112 * dp));
        fp.bottomMargin = (int) (24 * dp);
        root.addView(face, fp);

        TextView who = new TextView(this);
        who.setText(name);
        who.setTextColor(0xFFECEEEF);
        who.setTextSize(30);
        who.setTypeface(Typeface.DEFAULT_BOLD);
        who.setGravity(Gravity.CENTER);
        root.addView(who);

        TextView what = new TextView(this);
        what.setText("Concord call");
        what.setTextColor(0xFF9BA3A8);
        what.setTextSize(15);
        what.setGravity(Gravity.CENTER);
        what.setPadding(0, (int) (8 * dp), 0, 0);
        root.addView(what);

        View gap = new View(this);
        root.addView(gap, new LinearLayout.LayoutParams(1, 0, 1f));

        LinearLayout row = new LinearLayout(this);
        row.setOrientation(LinearLayout.HORIZONTAL);
        row.setGravity(Gravity.CENTER);
        row.addView(button("Decline", 0xFFD42A1E, dp, v -> {
            r.decline(channelId);
            finish();
        }));
        View mid = new View(this);
        row.addView(mid, new LinearLayout.LayoutParams((int) (72 * dp), 1));
        row.addView(button("Answer", 0xFF1FA35B, dp, v -> answer(r)));
        root.addView(row);
        return root;
    }

    private Button button(String label, int color, float dp, View.OnClickListener click) {
        Button b = new Button(this);
        b.setText(label);
        b.setAllCaps(false);
        b.setTextColor(Color.WHITE);
        b.setTextSize(16);
        GradientDrawable bg = new GradientDrawable();
        bg.setShape(GradientDrawable.OVAL);
        bg.setColor(color);
        b.setBackground(bg);
        b.setContentDescription(label);
        b.setOnClickListener(click);
        int size = (int) (76 * dp);
        b.setLayoutParams(new LinearLayout.LayoutParams(size, size));
        return b;
    }
}
