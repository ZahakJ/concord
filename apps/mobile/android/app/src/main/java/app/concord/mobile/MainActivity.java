package app.concord.mobile;

import android.graphics.Color;
import android.os.Build;
import android.os.Bundle;
import android.view.View;
import android.view.WindowManager;
import android.webkit.WebView;

import androidx.core.graphics.Insets;
import androidx.core.splashscreen.SplashScreen;
import androidx.core.view.ViewCompat;
import androidx.core.view.WindowCompat;
import androidx.core.view.WindowInsetsAnimationCompat;
import androidx.core.view.WindowInsetsCompat;
import androidx.core.view.WindowInsetsControllerCompat;

import com.getcapacitor.BridgeActivity;
import com.getcapacitor.WebViewListener;

public class MainActivity extends BridgeActivity {
    // The web layer signals its first paint (App.svelte's onMount) so the system
    // splash can stay up across the WebView load AND the Go core boot instead of
    // handing over to a blank window for an indeterminate few seconds. The
    // deadline is the safety net: if the bridge never comes up, holding the
    // splash forever would be worse than showing whatever did load.
    private static volatile boolean webReady = false;
    // The live activity, so markWebReady() (a static callback from the plugin)
    // can re-push the insets onto the freshly-loaded document.
    private static volatile MainActivity current = null;
    private long splashDeadline = 0;
    // An older WebView would get the bridge through addJavascriptInterface, in every frame: refused (WebViewGate).
    private boolean webViewTooOld = false;

    @Override
    public void onCreate(Bundle savedInstanceState) {
        // A new activity builds a new WebView: a rebuild owed to a renderer that died off screen is paid.
        rebuildPending = false;
        // Before anything builds the bridge: no WEB_MESSAGE_LISTENER, no bridge (security review).
        webViewTooOld = WebViewGate.refuse();
        // A conversation link from outside Concord loses its data before the
        // bridge reads the launch URL: opening marks read (OpenGate).
        OpenGate.sanitize(this, getIntent());
        // Must run before super.onCreate: it swaps the launch theme for the
        // post-splash theme and installs the splash view.
        SplashScreen splash = SplashScreen.installSplashScreen(this);
        splashDeadline = System.currentTimeMillis() + 8000;
        splash.setKeepOnScreenCondition(() -> !webViewTooOld && !webReady && System.currentTimeMillis() < splashDeadline);

        // 0.63's fingerprint unlock kept the passphrase where any script in
        // the page could read it. Its data goes before the WebView loads.
        BioUnlock.sweepLegacy(getApplicationContext());
        AppLockTimer.init(getApplicationContext());
        // Local plugins must be registered before super.onCreate wires the bridge.
        registerPlugin(ConcordCorePlugin.class);
        registerPlugin(CallAudioPlugin.class);
        registerPlugin(PickerPlugin.class);
        // Capacitor's WebView, CapacitorHttp and CapacitorCookies plugins, replaced by empty ones of the same
        // name (FrameGuard). A server path an older build let page script persist is dropped before the bridge reads it.
        registerPlugin(NoWebViewPlugin.class);
        registerPlugin(NoHttpPlugin.class);
        registerPlugin(NoCookiesPlugin.class);
        getSharedPreferences("CapWebViewSettings", MODE_PRIVATE).edit().clear().commit();
        super.onCreate(savedInstanceState);
        if (webViewTooOld) {
            WebViewGate.showTooOld(this);
            return;
        }
        // A cold start straight from another app's share sheet: the intent is
        // already here, long before JS can listen — emitShareIn stashes it.
        handleShareIntent(getIntent());

        // Android 15+ (targetSdk 35+) forces edge-to-edge with no way to opt out;
        // declare it explicitly so older releases behave identically, then hand
        // the real inset sizes to CSS below. POST_NOTIFICATIONS is deliberately
        // NOT requested here any more — see ConcordCorePlugin.requestNotifications():
        // a permission dialog on top of the splash, before the user has seen what
        // Concord even is, is the reflex-deny that costs them every future alert.
        WindowCompat.setDecorFitsSystemWindows(getWindow(), false);
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.VANILLA_ICE_CREAM) {
            // Deprecated (and ignored) from API 35 on, where the bars are always
            // transparent. Below it, this is what stops the system painting an
            // opaque strip over the app's own top bar.
            getWindow().setStatusBarColor(Color.TRANSPARENT);
            getWindow().setNavigationBarColor(Color.TRANSPARENT);
        }
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
            // Three-button navigation: without this the system lays its own
            // grey scrim over the bar, whatever the page paints beneath it, so
            // the light theme ended in a dark strip. The page already paints
            // its ground under the bar and the bar icons follow the theme
            // (applySystemBarStyle), so the scrim has nothing to fix.
            getWindow().setNavigationBarContrastEnforced(false);
        }
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.P) {
            // Without this the default cutout mode letterboxes the app in
            // landscape — a black bar down the notch side — instead of letting
            // it draw across and pad with the left/right insets below.
            WindowManager.LayoutParams lp = getWindow().getAttributes();
            lp.layoutInDisplayCutoutMode =
                WindowManager.LayoutParams.LAYOUT_IN_DISPLAY_CUTOUT_MODE_SHORT_EDGES;
            getWindow().setAttributes(lp);
        }
        current = this;
        installInsetBridge();
    }

    // Visible-lifecycle → core cadence. onStop covers both backgrounding and
    // the screen turning off, which are exactly the states where the node's
    // 15–30s discovery/sync timers were keeping the radio permanently awake
    // (measured: identical packet rate screen-on and screen-off before this).
    // The plugin forwards to the Go core, which slows to a multi-minute beat
    // without dropping any connection.
    // Whether any activity is on screen — the native notifier stands down
    // while true, because the JS notification gate (which can read the user's
    // per-channel settings) is alive and owns the decision.
    private static volatile boolean visible = false;

    static boolean isVisible() {
        return visible;
    }

    // The renderer died while Concord was off screen (FrameGuard): the page is rebuilt here, at the next start.
    private static volatile boolean rebuildPending = false;

    static void rebuildOnStart() {
        rebuildPending = true;
    }

    // BridgeActivity.onCreate ends in load(), which builds the bridge and loads the page: not on an older WebView.
    @Override
    protected void load() {
        if (webViewTooOld) return;
        super.load();
        // Before the page can make a frame: subframes navigate over http(s) only (FrameGuard).
        if (bridge != null) {
            // The replacements hold only while Capacitor registers its built-ins before ours; refuse to run if not.
            if (!replaced("WebView", NoWebViewPlugin.class) || !replaced("CapacitorHttp", NoHttpPlugin.class)
                || !replaced("CapacitorCookies", NoCookiesPlugin.class)) {
                throw new IllegalStateException("Capacitor built-in plugin not replaced");
            }
            bridge.setWebViewClient(new FrameGuard(bridge));
            // The page is served by the local server; it never needs file:// or content:// itself.
            bridge.getWebView().getSettings().setAllowFileAccess(false);
            bridge.getWebView().getSettings().setAllowContentAccess(false);
        }
    }

    private boolean replaced(String name, Class<?> ours) {
        com.getcapacitor.PluginHandle h = bridge.getPlugin(name);
        return h != null && h.getPluginClass() == ours;
    }

    @Override
    public void onStart() {
        super.onStart();
        visible = true;
        if (rebuildPending) {
            rebuildPending = false;
            // After onStart returns: recreate() from inside a lifecycle callback is not safe.
            new android.os.Handler(android.os.Looper.getMainLooper()).post(() -> {
                if (!isFinishing() && !isDestroyed()) recreate();
            });
        }
        NativeRing.onVisible();
        ConcordCorePlugin.setForeground(true);
        AppLockTimer.started(this);
    }

    @Override
    public void onStop() {
        visible = false;
        NativeRing.onHidden();
        ConcordCorePlugin.setForeground(false);
        // A live call, Concord leaving the screen: "Keep calls going in the
        // background" on, it carries on under its notification; off, it ends
        // here, mic service first, so it never runs where nobody can see it.
        if (CallPolicy.onAppStopped(ConcordCallService.isActive(), ConcordCallService.keepsInBackground()) == CallPolicy.END) {
            ConcordCallService.endNow(this, "left");
        }
        // App Lock: the gate is the core's, so the page behind it sees nothing
        // until it opens. It closes now with "every open", otherwise after the
        // window in the background or at screen-off (AppLockTimer). The core
        // decides whether it applies.
        AppLockTimer.stopped(this);
        super.onStop();
    }

    @Override
    public void onDestroy() {
        if (current == this) current = null;
        // The WebView, and any call in it, goes with this activity (Back out
        // of the app, or the system finishing it): so do the mic service and
        // its notification. Rotation does not come here (configChanges).
        if (isFinishing()) ConcordCallService.endNow(this);
        super.onDestroy();
    }

    // Rotation is a configChange this activity handles itself (no recreate),
    // so nothing above re-runs for it. The insets listener does fire — but
    // the dedup compares the whole script, and a landscape whose bar heights
    // happen to match the last push would be swallowed. Say it again.
    @Override
    public void onConfigurationChanged(android.content.res.Configuration newConfig) {
        super.onConfigurationChanged(newConfig);
        forcePushInsets();
        WebView wv = getBridge() != null ? getBridge().getWebView() : null;
        if (wv != null) wv.post(this::forcePushInsets);
    }

    // ---- a call's renderer ----
    // The WebView's renderer process runs WebRTC. Its priority binding is
    // waived while the WebView is not visible unless told otherwise, so with
    // Concord in the background or the screen off Android could freeze or
    // reclaim it, mic service or not, and the call would go silent both ways.
    // For a call the user keeps in the background it stays important until
    // the call ends (CallPolicy.holdRendererImportant).
    private static Boolean rendererWaivedDefault = null;

    static void callRenderer(boolean important) {
        MainActivity a = current;
        if (a == null) return;
        a.runOnUiThread(() -> {
            WebView wv = a.getBridge() != null ? a.getBridge().getWebView() : null;
            if (wv == null) return;
            if (rendererWaivedDefault == null) rendererWaivedDefault = wv.getRendererPriorityWaivedWhenNotVisible();
            int priority = wv.getRendererRequestedPriority();
            if (important) {
                wv.setRendererPriorityPolicy(WebView.RENDERER_PRIORITY_IMPORTANT, false);
            } else {
                wv.setRendererPriorityPolicy(priority, rendererWaivedDefault);
            }
            android.util.Log.i("ConcordCall", "renderer priority=" + wv.getRendererRequestedPriority()
                + " waivedWhenNotVisible=" + wv.getRendererPriorityWaivedWhenNotVisible());
        });
    }

    // ---- share-sheet target ----
    // ACTION_SEND text/*, and ACTION_SEND / ACTION_SEND_MULTIPLE image/* and
    // video/* (the manifest filters) land here — warm via onNewIntent
    // (launchMode singleTask), cold via onCreate above. Text goes straight to
    // the page; pictures and videos arrive as content:// streams the page
    // cannot open, so ShareIntake copies them somewhere it can and the page
    // stages them through the composer's own attachment flow.
    @Override
    public void onNewIntent(android.content.Intent intent) {
        OpenGate.sanitize(this, intent);
        super.onNewIntent(intent);
        if (webViewTooOld) return;
        // The call notification's tap: the page opens the call, behind
        // whatever App Lock gate is closed (the page draws the gate on top).
        if (intent != null && ConcordCallService.ACTION_OPEN_CALL.equals(intent.getAction())) {
            ConcordCorePlugin.emitCallEvent("opencall");
            return;
        }
        handleShareIntent(intent);
    }

    private void handleShareIntent(android.content.Intent intent) {
        if (ShareIntake.wants(intent)) {
            ShareIntake.take(this, intent);
            return;
        }
        if (intent == null || !android.content.Intent.ACTION_SEND.equals(intent.getAction())) return;
        String type = intent.getType();
        if (type == null || !type.startsWith("text/")) return;
        String text = intent.getStringExtra(android.content.Intent.EXTRA_TEXT);
        if (text == null || text.trim().isEmpty()) return;
        // A browser share is (title in SUBJECT, URL in TEXT) — keep both.
        String subject = intent.getStringExtra(android.content.Intent.EXTRA_SUBJECT);
        if (subject != null && !subject.trim().isEmpty() && !text.contains(subject)) {
            text = subject + "\n" + text;
        }
        // Consumed: a config-change relaunch re-delivers getIntent(), and the
        // same share must not land in the composer twice.
        intent.removeExtra(android.content.Intent.EXTRA_TEXT);
        ConcordCorePlugin.emitShareIn(text);
    }

    /** Called from ConcordCorePlugin once the web layer has mounted. */
    static void markWebReady() {
        webReady = true;
        // The insets are published by writing INLINE STYLES onto
        // document.documentElement, and a page load wipes those. The first push
        // happens from onCreate, before the WebView has loaded anything, so its
        // values were written onto a document that was then thrown away — and
        // because pushInsets() de-duplicates on the value it sent, it saw no
        // change afterwards and never wrote them again. Result: every safe-area
        // rule in the app resolved to 0 on a real phone, which is exactly the
        // "it still draws under the status bar" this bridge was added to fix.
        //
        // Every page load ends here (this runs on mount, including the reload
        // after sign-out), so this is the right place to forget what we sent and
        // say it again.
        MainActivity self = current;
        if (self != null) {
            self.runOnUiThread(() -> {
                self.lastPushed = "";
                self.pushInsets();
            });
        }
    }

    // ---- window insets → CSS custom properties ----
    // env(safe-area-inset-*) is dead weight in the Android WebView: it reports
    // display cutouts and nothing else — never the status bar, the gesture nav
    // bar, or the IME. So every safe-area rule in the stylesheet resolved to 0,
    // the 52px top bar rendered underneath the clock, and the composer sat below
    // the gesture pill. Read the insets natively and publish them as
    // --sa-top/-bottom/-left/-right and --kb, which the shell CSS consumes.
    //
    // WHO OWNS THE WEBVIEW'S GEOMETRY (this is where every prior fix died):
    // Capacitor 8's built-in SystemBars plugin installs its own insets listener
    // on the WebView's parent and picks ONE of two layouts per device:
    //   - WebView (Chromium) < 140, API 35+: it PADS the parent, so the WebView
    //     is laid out below the status bar (the emulator, WebView 124, is here);
    //   - WebView >= 140 AND the page has viewport-fit=cover: it removes the
    //     padding and leaves the WebView FULL-BLEED (any phone with a current
    //     Play-updated WebView is here).
    // The choice also flips at runtime, because the viewport check lands async
    // after DOM-ready. Every "verified on the emulator" was verified in the
    // padded configuration, which a real phone is not in — and cannot be put in,
    // because its WebView auto-updates. That is why fixes kept not reproducing.
    //
    // So the configuration fork is now REMOVED at the source:
    // capacitor.config.json sets plugins.SystemBars.insetsHandling = "disable",
    // which stops Capacitor from installing its listener at all. Nothing pads
    // the parent on any device: the WebView is deterministically full-bleed and
    // this bridge is the only thing translating insets for the page.
    //
    // Belt and braces on top of that, in case some OEM or future Capacitor
    // version insets the WebView anyway:
    //   - the remaining-inset subtraction below publishes only what the platform
    //     did NOT already do;
    //   - the pushed script also publishes the RAW bar height (--sa-bars-top)
    //     and installs a tiny page-side floor: whenever the page can see that
    //     its viewport spans the whole screen (via innerHeight AND
    //     visualViewport, remembered across keyboard resizes — see the floor
    //     comment in pushInsets) it floors the top inset at the raw bar height,
    //     so a native measurement gone wrong can never silently produce an
    //     unpadded status bar again.

    private String lastPushed = "";
    // One keyboard height per IME slide (ImeGate); lastImeRaw is the raw
    // ime.bottom last published, what the gate holds before the end state.
    private final ImeGate imeGate = new ImeGate();
    private int lastImeRaw = 0;

    private void installInsetBridge() {
        WebView wv = getBridge() != null ? getBridge().getWebView() : null;
        if (wv == null) return;
        // NOTE: this listener REPLACES the WebView's own onApplyWindowInsets
        // (that is how View listeners work), so Chromium >= 140 never gets to
        // resolve env(safe-area-inset-*) itself. Deliberate: the page must see
        // ONE consistent source of truth (--sa-*), not two racing ones.
        ViewCompat.setOnApplyWindowInsetsListener(wv, (v, insets) -> {
            // During an IME slide this dispatch carries the END state, once;
            // the root insets read in pushInsets() are the animating ones.
            imeGate.endState(insets.getInsets(WindowInsetsCompat.Type.ime()).bottom);
            pushInsets();
            // The view geometry read by pushInsets() can be one layout pass
            // stale during an insets dispatch (padding changes apply on the
            // NEXT layout). Re-push after this traversal settles; the value
            // dedup makes it free when nothing actually moved.
            v.post(this::pushInsets);
            return insets;
        });
        // The insets listener alone misses the IME on some OEM WebViews (the
        // animation is dispatched to the content frame, not to us). A layout
        // callback catches those, plus rotation and the gesture/3-button switch.
        wv.getViewTreeObserver().addOnGlobalLayoutListener(this::pushInsets);
        wv.post(this::pushInsets);
        installImeAnimationGate();
        // Plugins load in super.onCreate, but be sure ours is the callback
        // that stays (a view holds one): set it again once the tree is up.
        wv.post(this::installImeAnimationGate);
        // Every NAVIGATION wipes the inline --sa-* styles with the old document,
        // but lastPushed still says "already sent" — so every later push was
        // being deduplicated away and the new document rendered with 0 insets.
        // markWebReady() covers the pages that reach App.svelte's onMount; this
        // covers the ones that don't (a crashed bundle, a stuck boot screen, any
        // future page): forget what was sent the moment a new document paints.
        // (Capacitor itself fires requestApplyInsets at page commit — it was the
        // dedup that swallowed it.)
        if (getBridge() != null) {
            getBridge().addWebViewListener(
                new WebViewListener() {
                    @Override
                    public void onPageCommitVisible(WebView view, String url) {
                        runOnUiThread(() -> {
                            lastPushed = "";
                            pushInsets();
                        });
                    }
                }
            );
        }
    }

    // The IME slide, bracketed (ImeGate): from onPrepare to onEnd the bridge
    // publishes the end state only, so the page re-pads once per slide instead
    // of once per stray sample of it. On the root view, because that is where
    // the platform starts dispatching; CONTINUE_ON_SUBTREE so nothing below is
    // cut off. A view holds one animation callback, so this replaces the one
    // @capacitor/keyboard installs there; its keyboardWill/Did events are
    // used nowhere in the page, and its resize path is off (capacitor.config).
    private void installImeAnimationGate() {
        View root = getWindow() != null ? getWindow().getDecorView() : null;
        if (root == null) return;
        ViewCompat.setWindowInsetsAnimationCallback(
            root,
            new WindowInsetsAnimationCompat.Callback(WindowInsetsAnimationCompat.Callback.DISPATCH_MODE_CONTINUE_ON_SUBTREE) {
                private boolean ime(WindowInsetsAnimationCompat a) {
                    return (a.getTypeMask() & WindowInsetsCompat.Type.ime()) != 0;
                }

                @Override
                public void onPrepare(@androidx.annotation.NonNull WindowInsetsAnimationCompat a) {
                    if (ime(a)) imeGate.prepare();
                }

                @androidx.annotation.NonNull
                @Override
                public WindowInsetsCompat onProgress(
                    @androidx.annotation.NonNull WindowInsetsCompat insets,
                    @androidx.annotation.NonNull java.util.List<WindowInsetsAnimationCompat> running
                ) {
                    return insets;
                }

                @Override
                public void onEnd(@androidx.annotation.NonNull WindowInsetsAnimationCompat a) {
                    if (!ime(a)) return;
                    imeGate.end();
                    pushInsets();
                    // The settled reading can lag the end by a layout pass on
                    // some OEM builds: say it again once that pass is done.
                    View v = getWindow() != null ? getWindow().getDecorView() : null;
                    if (v != null) v.postDelayed(MainActivity.this::forcePushInsets, 120);
                }
            }
        );
    }

    // The status bar's height from every source this process can ask without
    // the WebView's help: the window's own insets (the decor view has them
    // before any child does), the platform's status_bar_height resource, and
    // 24dp, the smallest bar Android has ever shipped. This is what a device
    // the inset bridge has somehow not reached still gets, and it is pushed
    // BEFORE the WebView has root insets of its own (see pushInsets), so the
    // very first paint is already under the bar rather than behind it.
    private int statusBarFloorDp() {
        float d = getResources().getDisplayMetrics().density;
        if (d <= 0) d = 1f;
        int floor = 24;
        int resId = getResources().getIdentifier("status_bar_height", "dimen", "android");
        if (resId > 0) floor = Math.max(floor, Math.round(getResources().getDimensionPixelSize(resId) / d));
        View decor = getWindow() != null ? getWindow().getDecorView() : null;
        WindowInsetsCompat wi = decor != null ? ViewCompat.getRootWindowInsets(decor) : null;
        if (wi != null) {
            Insets bars = wi.getInsets(
                WindowInsetsCompat.Type.systemBars() | WindowInsetsCompat.Type.displayCutout());
            floor = Math.max(floor, Math.round(bars.top / d));
        }
        return floor;
    }

    /** The current insets as the page sees them, for the plugin's pull path. */
    String insetsJSON() {
        return lastValues;
    }

    /**
     * What the in-app display diagnostics need to read numbers from a phone we
     * cannot hold: the device and its Android and One UI versions, the
     * WebView that draws the page, and the display's scaling. No account,
     * name or address: the model and versions only.
     */
    String displayInfoJSON() {
        org.json.JSONObject o = new org.json.JSONObject();
        try {
            android.util.DisplayMetrics dm = getResources().getDisplayMetrics();
            android.content.res.Configuration c = getResources().getConfiguration();
            o.put("maker", android.os.Build.MANUFACTURER);
            o.put("model", android.os.Build.MODEL);
            o.put("android", android.os.Build.VERSION.RELEASE);
            o.put("sdk", android.os.Build.VERSION.SDK_INT);
            o.put("oneUi", oneUiVersion());
            o.put("density", dm.density);
            o.put("densityDpi", dm.densityDpi);
            o.put("fontScale", c.fontScale);
            o.put("screenWdp", c.screenWidthDp);
            o.put("screenHdp", c.screenHeightDp);
            o.put("orientation", c.orientation);
            o.put("multiWindow", isInMultiWindowMode());
            android.content.pm.PackageInfo wvp = android.webkit.WebView.getCurrentWebViewPackage();
            if (wvp != null) {
                o.put("webview", wvp.packageName);
                o.put("webviewVersion", wvp.versionName);
            }
        } catch (Exception ignored) {
            // diagnostics only
        }
        return o.toString();
    }

    // One UI's version from Samsung's own build field, SEM_PLATFORM_INT, which
    // is 90000 + major*10000 + minor*100 (150100 is One UI 6.1); "" elsewhere.
    private static String oneUiVersion() {
        try {
            java.lang.reflect.Field f = android.os.Build.VERSION.class.getDeclaredField("SEM_PLATFORM_INT");
            int v = f.getInt(null) - 90000;
            if (v <= 0) return "";
            return (v / 10000) + "." + ((v % 10000) / 100);
        } catch (Throwable t) {
            return "";
        }
    }

    /** Forget what was sent and say it again — the plugin's pull path and rotation both call this. */
    void forcePushInsets() {
        runOnUiThread(() -> {
            lastPushed = "";
            pushInsets();
        });
    }

    private volatile String lastValues = "{}";

    private void pushInsets() {
        WebView wv = getBridge() != null ? getBridge().getWebView() : null;
        if (wv == null) return;
        WindowInsetsCompat wi = ViewCompat.getRootWindowInsets(wv);
        if (wi == null) {
            // Not attached yet: no measurement, but the floor is already
            // known, and a document that paints now paints under the bar.
            int floorDp = statusBarFloorDp();
            String js =
                "(function(s){if(!s)return false;s.setProperty('--sa-bars-top','" + floorDp + "px');" +
                "s.setProperty('--sa-floor-top','" + floorDp + "px');return true;})(document.documentElement&&document.documentElement.style)";
            if (!js.equals(lastPushed)) {
                lastPushed = js;
                lastValues = "{\"top\":0,\"floor\":" + floorDp + ",\"attached\":false}";
                wv.evaluateJavascript(js, landed(js));
            }
            return;
        }
        Insets bars = wi.getInsets(
            WindowInsetsCompat.Type.systemBars() | WindowInsetsCompat.Type.displayCutout());
        Insets ime = wi.getInsets(WindowInsetsCompat.Type.ime());
        // Mid-slide the live reading is a sample of the animation; the gate
        // swaps in the slide's end state (or holds what is on the page).
        int imeRaw = imeGate.publish(ime.bottom, lastImeRaw);
        float d = getResources().getDisplayMetrics().density;
        if (d <= 0) d = 1f;

        // Publish only the inset the CSS still has to make up for: measure where
        // the WebView actually sits and subtract what the platform already did.
        // With SystemBars insets handling disabled nothing should be padding the
        // parent, so the subtraction is normally zero — it exists so that a
        // platform that DOES inset the WebView (see the header comment) yields a
        // correct value instead of a double band.
        //
        // Window coordinates, not screen: insets are window-relative, and the
        // two differ whenever the window itself is offset (multi-window, DeX,
        // Samsung's "hide camera cutout" letterboxing).
        // Diagnostics only (the push log below): whether the system says the
        // keyboard and the navigation bar are showing, the cutout, the
        // window's width, and the keyboard as the DECOR view sees it, which
        // differs from the WebView's when insets are delivered to another
        // view than the one this listener is on.
        boolean imeVisible = wi.isVisible(WindowInsetsCompat.Type.ime());
        boolean navVisible = wi.isVisible(WindowInsetsCompat.Type.navigationBars());
        Insets cut = wi.getInsets(WindowInsetsCompat.Type.displayCutout());
        View decorView = getWindow() != null ? getWindow().getDecorView() : null;
        WindowInsetsCompat decorWi = decorView != null ? ViewCompat.getRootWindowInsets(decorView) : null;
        int decorIme = decorWi != null ? decorWi.getInsets(WindowInsetsCompat.Type.ime()).bottom : -1;

        int[] loc = new int[2];
        wv.getLocationInWindow(loc);
        int wvTop = loc[1];
        int wvBottom = loc[1] + wv.getHeight();
        View root = wv.getRootView();
        int winH = root != null ? root.getHeight() : 0;
        if (winH <= 0) winH = getResources().getDisplayMetrics().heightPixels;
        int winW = root != null ? root.getWidth() : 0;

        int topPx = Math.max(0, bars.top - wvTop);
        int bottomBarsPx = Math.max(0, bars.bottom - Math.max(0, winH - wvBottom));
        int imePx = Math.max(0, imeRaw - Math.max(0, winH - wvBottom));

        int top = Math.round(topPx / d);
        // The published bar height is the MAX of every source we have: the live
        // insets API, the platform's own status_bar_height resource, and 24dp —
        // the smallest status bar Android has ever shipped. The insets API
        // reporting 0 is exactly the failure mode that has kept the user's top
        // bar under the clock across three rounds of cleverer detection, so no
        // single source is trusted to be the only one. The page floors --sa-top
        // at this value unconditionally; a hidden-status-bar mode would over-pad
        // by one bar height, which Concord never enters and which is in any case
        // the survivable direction.
        // max() of every source, including the decor view's own reading
        // (statusBarFloorDp): a WebView whose root insets came back 0 — the
        // failure that keeps this bar under the clock — still gets the window's.
        int barsTopDp = Math.max(Math.round(bars.top / d), statusBarFloorDp());
        if (top <= 0 && wvTop <= 0 && bars.top <= 0) {
            top = barsTopDp;
        }
        int left = Math.round(bars.left / d);
        int right = Math.round(bars.right / d);
        int kb = Math.round(imePx / d);
        // The IME inset already spans the nav-bar strip, so the two must never be
        // added: a composer floating 48px above the keyboard is that bug.
        int bottom = Math.max(0, Math.round(bottomBarsPx / d) - kb);

        String js =
            // The values go to the page's one inset writer (lib/kbinset.js),
            // which writes them at most once a frame; before the page has
            // loaded it, straight onto the style as before.
            "(function(s){if(!s)return false;" +
            "var v={'--sa-top':'" + top + "px','--sa-bottom':'" + bottom + "px','--sa-left':'" + left +
            "px','--sa-right':'" + right + "px','--kb':'" + kb + "px'};" +
            // The page's writer divides every one of these by the Interface
            // scale's zoom (lib/kbinset.js), the floor included.
            "if(window.__concordInsets){window.__concordInsets(v);" +
            "window.__concordInsets({'--sa-bars-top':'" + barsTopDp + "px','--sa-floor-top':'" + barsTopDp + "px'});}" +
            "else{for(var k in v)s.setProperty(k,v[k]);" +
            "s.setProperty('--sa-bars-top','" + barsTopDp + "px');" +
            "s.setProperty('--sa-floor-top','" + barsTopDp + "px');}" +
            // A per-document history of what this bridge pushed, readable from
            // the in-app diagnostics (Settings → Connection → Stats). This is
            // the logcat we cannot get from a user's phone: a correct top later
            // replaced by 0 shows up as two entries. Values are dp except the
            // *Px fields, which are the raw native measurements.
            "var L=window.__saLog=window.__saLog||[];" +
            "L.push({t:Date.now(),top:" + top + ",bottom:" + bottom + ",kb:" + kb +
            ",barsTopPx:" + bars.top + ",wvTopPx:" + wvTop + ",winHPx:" + winH +
            ",d:" + d + ",imePx:" + ime.bottom + ",imePub:" + imeRaw + ",imeVis:" + imeVisible +
            ",barsBottomPx:" + bars.bottom + ",barsLeftPx:" + bars.left + ",barsRightPx:" + bars.right +
            ",cutTopPx:" + cut.top + ",cutBottomPx:" + cut.bottom + ",navVis:" + navVisible +
            ",wvHPx:" + wv.getHeight() + ",wvWPx:" + wv.getWidth() + ",winWPx:" + winW +
            ",decorImePx:" + decorIme + ",sliding:" + imeGate.animating() + "});" +
            "if(L.length>40)L.shift();" +
            // THE FLOOR IS UNCONDITIONAL NOW. Three generations of detection —
            // integer viewport comparison, then sub-pixel visualViewport with a
            // remembered verdict — each measured correct on every emulator and
            // each still failed on the user's actual phone, top bar under the
            // clock. The user's own words ended the argument: "can't you just
            // establish some safe padding that's dynamic on top even if you
            // cannot reproduce". Yes.
            //
            // So on Android the top inset is floored at the status bar's raw
            // height, always. No full-bleed detection, no verdict to get wrong.
            // The double-pad this used to guard against required Capacitor to
            // inset the WebView — and since insetsHandling:"disable" (v0.47)
            // Capacitor never does; we own the insets outright, verified
            // full-bleed on WebView 124 and 145. If some future platform pads
            // anyway, the cost is a visible dead band — annoying, fixable, and
            // strictly better than an unusable bar under the clock, which is
            // the direction that has actually been failing for two weeks.
            "return true;})(document.documentElement&&document.documentElement.style)";
        // onGlobalLayout fires on every frame of a scroll; only cross the bridge
        // when something actually moved.
        if (js.equals(lastPushed)) return;
        lastPushed = js;
        lastImeRaw = imeRaw;
        lastValues = "{\"top\":" + top + ",\"bottom\":" + bottom + ",\"left\":" + left + ",\"right\":" + right +
            ",\"kb\":" + kb + ",\"floor\":" + barsTopDp + ",\"attached\":true}";
        // One line per actual change; readable on a real phone via
        //   adb logcat -s ConcordInsets
        // — the missing eyes every previous round of this bug was fixed without.
        android.util.Log.d("ConcordInsets",
            "bars=" + bars + " ime.bottom=" + ime.bottom + " published=" + imeRaw +
            (imeGate.animating() ? " (sliding)" : "") +
            " wv=[" + wvTop + "," + wvBottom + "] winH=" + winH +
            " -> top=" + top + " bottom=" + bottom + " kb=" + kb);
        wv.evaluateJavascript(js, landed(js));
    }

    // A push can run before the page has a document (between navigations), and
    // then it does nothing. It must not count as pushed: lastPushed exists to
    // skip identical values, so a lost first push of the real insets would
    // otherwise never be repeated until something moved.
    private android.webkit.ValueCallback<String> landed(String js) {
        return result -> {
            if (!"true".equals(result) && js.equals(lastPushed)) lastPushed = "";
        };
    }

    @Override
    public void onWindowFocusChanged(boolean hasFocus) {
        super.onWindowFocusChanged(hasFocus);
        if (hasFocus) reassertInsets();
    }

    // Forget any slide in progress and the last value sent, push now, and
    // again once the next layouts have settled: the keyboard's height on the
    // page must never be one a missed event left behind.
    private void reassertInsets() {
        // A slide that is running gets to finish: its own end says it.
        if (!imeGate.sliding(System.nanoTime() / 1_000_000L)) imeGate.end();
        forcePushInsets();
        WebView wv = getBridge() != null ? getBridge().getWebView() : null;
        if (wv != null) {
            wv.postDelayed(this::forcePushInsets, 250);
            wv.postDelayed(this::forcePushInsets, 800);
        }
    }

    // ---- status/navigation bar appearance ----
    // Concord's light/dark choice is made IN the app, not by the system setting,
    // so the platform default (bar icons follow the phone's theme) is wrong half
    // the time: dark icons on Concord's near-black top bar are invisible.
    void applySystemBarStyle(final boolean lightBackground) {
        runOnUiThread(() -> {
            View decor = getWindow().getDecorView();
            WindowInsetsControllerCompat c = WindowCompat.getInsetsController(getWindow(), decor);
            c.setAppearanceLightStatusBars(lightBackground);
            c.setAppearanceLightNavigationBars(lightBackground);
        });
    }

    // ---- app lock / app-switcher privacy ----
    // The app-lock gate is a WebView repaint, which happens AFTER the OS has
    // snapshotted the app for the recents carousel — so an app sold on
    // end-to-end encryption left the last open conversation sitting in the task
    // switcher for anyone holding the phone. With App Lock on, that snapshot is
    // withheld. Screenshots and screen recording stay allowed: they are the
    // person's own, and FLAG_SECURE held for the whole session blocked them.
    //
    // API 33+: setRecentsScreenshotEnabled(false) — recents shows the app's
    // icon on its ground instead of a snapshot, and nothing else changes.
    // Below 33 there is no such switch, and the only thing the snapshot honours
    // is FLAG_SECURE. So it is held only while Concord is not in front: set in
    // onPause, before the snapshot is taken on the way out, and cleared in
    // onResume. A screenshot of Concord on screen works; the switcher shows a
    // blank card. (A native cover view drawn in onPause would leak instead: the
    // snapshot can be taken before that frame is drawn.)
    private volatile boolean lockPrivacy = false;
    private boolean inFront = false; // UI thread only

    void applySecureFlag(final boolean secure) {
        runOnUiThread(() -> {
            lockPrivacy = secure;
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
                getWindow().clearFlags(WindowManager.LayoutParams.FLAG_SECURE);
                setRecentsScreenshotEnabled(!secure);
            } else {
                holdSecure(secure && !inFront);
            }
        });
    }

    private void holdSecure(boolean on) {
        if (on) {
            getWindow().setFlags(
                WindowManager.LayoutParams.FLAG_SECURE, WindowManager.LayoutParams.FLAG_SECURE);
        } else {
            getWindow().clearFlags(WindowManager.LayoutParams.FLAG_SECURE);
        }
    }

    @Override
    public void onPause() {
        inFront = false;
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.TIRAMISU) holdSecure(lockPrivacy);
        super.onPause();
    }

    @Override
    public void onResume() {
        super.onResume();
        inFront = true;
        // Back in front: whatever slide was running when Concord left is
        // over, and the insets are said again from scratch (the keyboard may
        // have come or gone, or changed, while another app was in front).
        reassertInsets();
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.TIRAMISU) holdSecure(false);
        NativeRing.maybeAskFullScreen(this);
    }
}
