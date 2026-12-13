package app.concord.mobile;

import android.app.Activity;
import android.net.Uri;
import android.os.SystemClock;
import android.util.Log;
import android.view.ViewGroup;
import android.webkit.RenderProcessGoneDetail;
import android.webkit.WebResourceRequest;
import android.webkit.WebResourceResponse;
import android.webkit.WebView;
import java.io.ByteArrayInputStream;
import java.io.File;
import java.io.FileInputStream;
import java.io.IOException;
import java.util.HashMap;
import java.util.Map;
import java.util.regex.Pattern;
import com.getcapacitor.Bridge;
import com.getcapacitor.BridgeWebViewClient;
import java.util.Locale;

/**
 * A subframe (the YouTube player, a link card) may navigate only over http(s). Anything else it asks for, tel:,
 * market:, intent:, concord: and the rest, is refused here, before Capacitor's launchIntent could hand it to
 * another app. A plugin's shouldOverrideLoad can't do this: it is given the URL alone, not which frame asked.
 *
 * It also keeps page script away from the app's own files. Capacitor's local server has two routes for that:
 * /_capacitor_content_/ opens any content:// URI with the app's ContentResolver, and /_capacitor_file_/ opens
 * any path the app can read, its keys and databases included. Concord never uses the first, so it is refused.
 * The second it uses only to fetch the copies ShareIntake made of shared or picked files, so FrameGuard answers
 * it itself, for a regular file directly inside that folder with the UUID name ShareIntake gives it, and never
 * hands it to Capacitor: Capacitor opens a different string than the one a check would see (it strips the route
 * from the whole path, not just its start). Any other path naming a Capacitor route is refused, and nothing is
 * served at all if the server has been moved off the bundled assets (Capacitor's WebView plugin can do that; it
 * is replaced by NoWebViewPlugin, and this is the second lock).
 */
final class FrameGuard extends BridgeWebViewClient {
    private final Bridge bridge;

    FrameGuard(Bridge bridge) {
        super(bridge);
        this.bridge = bridge;
    }

    static boolean refuse(boolean mainFrame, String scheme) {
        if (mainFrame) return false;
        if (scheme == null) return true;
        String s = scheme.toLowerCase(Locale.ROOT);
        return !(s.equals("https") || s.equals("http"));
    }

    static final String CONTENT_ROUTE = "/_capacitor_content_";
    static final String FILE_ROUTE = "/_capacitor_file_";
    static final String ROUTE_MARK = "_capacitor_";
    // Capacitor's bundled web assets (Bridge.DEFAULT_WEB_ASSET_DIR).
    static final String ASSET_DIR = "public";
    private static final Pattern STAGED_NAME =
        Pattern.compile("[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}");

    /** Whether a local-server path names a Capacitor route anywhere, so must not reach Capacitor. Pure. */
    static boolean namesRoute(String path) {
        return path != null && path.toLowerCase(Locale.ROOT).contains(ROUTE_MARK);
    }

    /**
     * The staged copy a /_capacitor_file_ path names, or null to refuse. shareDir is ShareIntake's folder,
     * canonical. The file must sit directly in it under a UUID name, and the path must name no other route.
     * Pure apart from the canonicalisation, for tests.
     */
    static File stagedFile(String path, String shareDir) {
        if (path == null || shareDir == null || shareDir.isEmpty()) return null;
        if (!path.startsWith(FILE_ROUTE)) return null;
        String rest = path.substring(FILE_ROUTE.length());
        if (namesRoute(rest)) return null;
        File f;
        try {
            f = new File(rest).getCanonicalFile();
        } catch (IOException e) {
            return null;
        }
        String parent = f.getParent();
        if (parent == null || !parent.equals(shareDir)) return null;
        if (!STAGED_NAME.matcher(f.getName()).matches()) return null;
        return f;
    }

    private static WebResourceResponse forbidden() {
        return new WebResourceResponse("text/plain", "utf-8", 403, "Forbidden", null, new ByteArrayInputStream(new byte[0]));
    }

    private boolean isLocal(Uri u) {
        String host = u.getHost();
        return host != null && host.equalsIgnoreCase(bridge.getHost());
    }

    @Override
    public WebResourceResponse shouldInterceptRequest(WebView view, WebResourceRequest request) {
        Uri u = request.getUrl();
        // Every host, not just the app's: Capacitor decides for itself which authorities it serves.
        if (!ASSET_DIR.equals(bridge.getServerBasePath())) return forbidden();
        String path = u.getPath();
        if (!namesRoute(path)) return super.shouldInterceptRequest(view, request);
        if (!isLocal(u) || !path.startsWith(FILE_ROUTE)) return forbidden();
        String share;
        try {
            share = ShareIntake.dir(view.getContext()).getCanonicalPath();
        } catch (IOException e) {
            return forbidden();
        }
        File f = stagedFile(path, share);
        if (f == null || !f.isFile()) return forbidden();
        try {
            Map<String, String> headers = new HashMap<>();
            headers.put("Cache-Control", "no-store");
            headers.put("X-Content-Type-Options", "nosniff");
            return new WebResourceResponse("application/octet-stream", null, 200, "OK", headers, new FileInputStream(f));
        } catch (IOException e) {
            return new WebResourceResponse("text/plain", "utf-8", 404, "Not Found", null, new ByteArrayInputStream(new byte[0]));
        }
    }

    // Process-wide: the count must outlive the activity a reload recreates.
    static final RendererRecovery RECOVERY = new RendererRecovery();

    /**
     * The renderer died (crashed, or the system killed it for memory). Unhandled, Android kills the whole app with
     * it, core and call included; and the dead WebView can never draw again. So: say it is handled, take the dead
     * WebView off the screen, and rebuild the activity, which builds a new WebView and loads the page afresh. The
     * page's boot asks the plugin for the core (ConcordCorePlugin.start), which returns the running one, and
     * nothing on the page asks the core anything before that. A renderer that keeps dying restarts the process
     * instead (RendererRecovery).
     */
    @Override
    public boolean onRenderProcessGone(WebView view, RenderProcessGoneDetail detail) {
        super.onRenderProcessGone(view, detail);
        boolean crashed = detail != null && detail.didCrash();
        RendererRecovery.Action next = RECOVERY.died(SystemClock.elapsedRealtime(), MainActivity.isVisible());
        Log.w("ConcordRenderer", "renderer gone (" + (crashed ? "crashed" : "killed") + "); " + next);
        Activity a = bridge.getActivity();
        if (view.getParent() instanceof ViewGroup) ((ViewGroup) view.getParent()).removeView(view);
        if (a == null || a.isFinishing() || a.isDestroyed()) return true;
        if (next == RendererRecovery.Action.DEFER) {
            // The core and the connection service carry on; the page is rebuilt when Concord is next on screen.
            MainActivity.rebuildOnStart();
            return true;
        }
        if (next == RendererRecovery.Action.RESTART && AppRestart.restart(a)) return true;
        a.recreate();
        return true;
    }

    @Override
    public boolean shouldOverrideUrlLoading(WebView view, WebResourceRequest request) {
        if (refuse(request.isForMainFrame(), request.getUrl().getScheme())) return true;
        return super.shouldOverrideUrlLoading(view, request);
    }
}
