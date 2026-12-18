package app.concord.mobile;

import com.getcapacitor.Plugin;
import com.getcapacitor.annotation.CapacitorPlugin;

/**
 * Replaces Capacitor's built-in CapacitorHttp plugin, a native HTTP client to any host that page script could call
 * around the page's connect-src. Concord does not enable or use it.
 */
@CapacitorPlugin(name = "CapacitorHttp")
public class NoHttpPlugin extends Plugin {}
