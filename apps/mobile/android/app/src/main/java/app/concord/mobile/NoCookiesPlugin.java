package app.concord.mobile;

import com.getcapacitor.Plugin;
import com.getcapacitor.annotation.CapacitorPlugin;

/** Replaces Capacitor's built-in CapacitorCookies plugin, which Concord does not enable or use. */
@CapacitorPlugin(name = "CapacitorCookies")
public class NoCookiesPlugin extends Plugin {}
