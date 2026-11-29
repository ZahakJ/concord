package app.concord.mobile;

import android.net.Uri;
import android.webkit.WebResourceRequest;
import android.webkit.WebResourceResponse;
import android.webkit.WebView;
import java.io.ByteArrayInputStream;
import java.io.File;
import java.io.IOException;
import com.getcapacitor.Bridge;
import com.getcapacitor.BridgeWebViewClient;
import java.util.Locale;

/**
 * A subframe (the YouTube player, a link card) may navigate only over http(s). Anything else it asks for, tel:,
 * market:, intent:, concord: and the rest, is refused here, before Capacitor's launchIntent could hand it to
 * another app. A plugin's shouldOverrideLoad can't do this: it is given the URL alone, not which frame asked.
 *
 * It also closes two of Capacitor's local-server routes to page script. /_capacitor_content_/ opens any
 * content:// URI with the app's own ContentResolver, so once the photo grid's permission is granted a script
 * could read every photo by its guessable MediaStore id, around ConcordMedia's handles and caps; Concord never
 * uses it, so it is refused outright. /_capacitor_file_/ opens any path the app can read, its keys and
 * databases included; Concord uses it only for files ShareIntake staged, so it answers inside that folder alone.
 */
final class FrameGuard extends BridgeWebViewClient {
    FrameGuard(Bridge bridge) {
        super(bridge);
    }

    static boolean refuse(boolean mainFrame, String scheme) {
        if (mainFrame) return false;
        if (scheme == null) return true;
        String s = scheme.toLowerCase(Locale.ROOT);
        return !(s.equals("https") || s.equals("http"));
    }

    static final String CONTENT_ROUTE = "/_capacitor_content_";
    static final String FILE_ROUTE = "/_capacitor_file_";

    /**
     * Whether a local-server path may be served. shareDir is ShareIntake's folder, canonical. Paths outside both
     * routes are Capacitor's bundled assets and pass. Pure, for tests.
     */
    static boolean allowLocal(String path, String shareDir) {
        if (path == null) return true;
        if (path.startsWith(CONTENT_ROUTE)) return false;
        if (!path.startsWith(FILE_ROUTE)) return true;
        if (shareDir == null || shareDir.isEmpty()) return false;
        String rest = path.substring(FILE_ROUTE.length());
        String canon;
        try {
            canon = new File(rest).getCanonicalPath();
        } catch (IOException e) {
            return false;
        }
        return canon.startsWith(shareDir + File.separator);
    }

    @Override
    public WebResourceResponse shouldInterceptRequest(WebView view, WebResourceRequest request) {
        Uri u = request.getUrl();
        String path = u.getPath();
        if (path != null && (path.startsWith(CONTENT_ROUTE) || path.startsWith(FILE_ROUTE))) {
            String share;
            try {
                share = ShareIntake.dir(view.getContext()).getCanonicalPath();
            } catch (IOException e) {
                share = null;
            }
            if (!allowLocal(path, share)) {
                return new WebResourceResponse("text/plain", "utf-8", 403, "Forbidden", null, new ByteArrayInputStream(new byte[0]));
            }
        }
        return super.shouldInterceptRequest(view, request);
    }

    @Override
    public boolean shouldOverrideUrlLoading(WebView view, WebResourceRequest request) {
        if (refuse(request.isForMainFrame(), request.getUrl().getScheme())) return true;
        return super.shouldOverrideUrlLoading(view, request);
    }
}
