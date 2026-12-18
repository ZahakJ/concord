package app.concord.mobile;

import com.getcapacitor.Plugin;
import com.getcapacitor.annotation.CapacitorPlugin;

/**
 * Takes the name of Capacitor's built-in WebView plugin, which the bridge registers first and a local plugin of
 * the same name replaces. Its setServerBasePath would let page script serve the app's data folder in place of
 * the bundled page (and persistServerBasePath would keep it so). Concord has no live updates, so it has no methods.
 */
@CapacitorPlugin(name = "WebView")
public class NoWebViewPlugin extends Plugin {}
