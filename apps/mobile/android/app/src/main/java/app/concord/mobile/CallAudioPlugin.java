package app.concord.mobile;

import android.content.Context;
import android.media.AudioDeviceCallback;
import android.media.AudioDeviceInfo;
import android.media.AudioManager;
import android.os.Build;
import android.os.Handler;
import android.os.Looper;
import android.os.PowerManager;

import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;

import com.getcapacitor.JSArray;
import com.getcapacitor.JSObject;
import com.getcapacitor.Plugin;
import com.getcapacitor.PluginCall;
import com.getcapacitor.PluginMethod;
import com.getcapacitor.annotation.CapacitorPlugin;

/**
 * The native half of lib/devices.js's call-audio contract: earpiece /
 * loudspeaker / Bluetooth for an in-progress call. The WebView cannot do any
 * of this (no setSinkId, no audiooutput devices — the route belongs to
 * AudioManager), so the JS side self-hides its route button until this plugin
 * exists and calls:
 *
 *   setRoute({route: "earpiece"|"speaker"|"headset"|"bluetooth"}) -> {route}   (what stuck)
 *   getRoute() -> {route, available: string[], names: {route: product name}}
 *   start()    — call began: start on a connected headset, follow headsets
 *   reset()    — call ended: MODE_NORMAL, default route, locks released
 *   "routeChange" event {route, previous, available, names, name, reason}
 *              — a headset connecting ("connected") or the one carrying the
 *                call leaving ("disconnected") moved the call by itself
 *
 * The WebView's own audio code does not follow a headset plugged in mid-call
 * once a route has been set here, so the following is done here too: an
 * AudioDeviceCallback, live from start() to reset(), applies AudioRoutePolicy.
 *
 * The policy is unit tested (AudioRoutePolicyTest); the wiring needs a phone.
 * Manual check: in a call on the earpiece, plug in a wired headset (audio and
 * mic move to it, "Switched to ..." toast, the audio button shows Headset),
 * unplug it (back on the earpiece); switch to Speaker, connect a Bluetooth
 * headset (moves to it), turn it off (back on Speaker); Undo on the toast
 * returns to the previous route.
 *
 * On the earpiece a proximity wake lock blanks the screen against the cheek —
 * without it the ear mashes the mute button, which is the classic phone-call
 * bug the platform lock exists for.
 */
@CapacitorPlugin(name = "CallAudio")
public class CallAudioPlugin extends Plugin {
    private PowerManager.WakeLock proximity;
    // The route this plugin last put the call on, and where it was before a
    // headset took it over. Tracked rather than read back: once a device is
    // unplugged the platform has already forgotten it was the route.
    private String active = AudioRoutePolicy.EARPIECE;
    private String beforeHeadset = null;
    private AudioDeviceCallback watcher;
    private final Handler main = new Handler(Looper.getMainLooper());

    private AudioManager am() {
        return (AudioManager) getContext().getSystemService(Context.AUDIO_SERVICE);
    }

    @PluginMethod
    public void setRoute(PluginCall call) {
        String route = call.getString("route", "earpiece");
        AudioManager am = am();
        apply(am, route);
        // Picking a non-headset route by hand is where "back" goes when a
        // headset later comes and goes.
        if (!AudioRoutePolicy.worn(active)) beforeHeadset = active;
        JSObject r = new JSObject();
        r.put("route", currentRoute(am));
        call.resolve(r);
    }

    /** Moves the call to `route`, or to the loudspeaker if that isn't there. */
    private void apply(AudioManager am, String route) {
        // Communication mode is what points the chosen device at the CALL
        // stream (and enables echo cancellation tuning); without it the
        // earpiece/speaker split doesn't apply to WebRTC audio at all.
        am.setMode(AudioManager.MODE_IN_COMMUNICATION);
        boolean ok = Build.VERSION.SDK_INT >= Build.VERSION_CODES.S
            ? setRouteModern(am, route)
            : setRouteLegacy(am, route);
        if (!ok) {
            // The asked-for device isn't there (unpaired headset, a tablet with
            // no earpiece): loudspeaker is the one route every device has.
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) setRouteModern(am, "speaker");
            else setRouteLegacy(am, "speaker");
            route = AudioRoutePolicy.SPEAKER;
        }
        active = route;
        // The lock follows the route that actually took effect, not the ask.
        holdProximity("earpiece".equals(currentRoute(am)));
    }

    @PluginMethod
    public void start(PluginCall call) {
        AudioManager am = am();
        active = currentRoute(am);
        beforeHeadset = AudioRoutePolicy.worn(active) ? AudioRoutePolicy.EARPIECE : active;
        // A headset already connected when the call starts carries it.
        List<String> avail = available(am);
        String first = AudioRoutePolicy.initial(avail);
        if (AudioRoutePolicy.worn(first) && !first.equals(active)) apply(am, first);
        if (watcher == null) {
            watcher = new AudioDeviceCallback() {
                @Override
                public void onAudioDevicesAdded(AudioDeviceInfo[] added) {
                    for (AudioDeviceInfo d : added) {
                        String k = kind(d.getType());
                        if (k == null || !d.isSink()) continue;
                        String to = AudioRoutePolicy.onAdded(active, k);
                        if (to != null) move(to, "connected", d.getProductName());
                    }
                }

                @Override
                public void onAudioDevicesRemoved(AudioDeviceInfo[] removed) {
                    for (AudioDeviceInfo d : removed) {
                        String k = kind(d.getType());
                        if (k == null || !d.isSink()) continue;
                        String to = AudioRoutePolicy.onRemoved(active, k, available(am()), beforeHeadset);
                        if (to != null) move(to, "disconnected", null);
                    }
                }
            };
            // The callback fires once for every device already connected as it
            // registers; those are handled above, and onAdded ignores a route
            // the call is already on.
            am.registerAudioDeviceCallback(watcher, main);
        }
        JSObject r = new JSObject();
        r.put("route", currentRoute(am));
        call.resolve(r);
    }

    // Applies a route the policy chose and tells the page. A Bluetooth
    // headset is announced before its call channel is ready; if it isn't
    // selectable yet, try again shortly rather than landing on the speaker.
    private void move(String to, String reason, CharSequence name) {
        AudioManager am = am();
        String previous = active;
        if (AudioRoutePolicy.worn(to) && !available(am).contains(to)) {
            main.postDelayed(() -> {
                if (watcher != null && available(am()).contains(to) && !to.equals(active)) move(to, reason, name);
            }, 700);
            return;
        }
        if (AudioRoutePolicy.worn(to) && !AudioRoutePolicy.worn(previous)) beforeHeadset = previous;
        apply(am, to);
        JSObject e = routeInfo(am);
        e.put("previous", previous);
        e.put("reason", reason);
        if (name != null) e.put("name", name.toString());
        notifyListeners("routeChange", e);
    }

    @PluginMethod
    public void getRoute(PluginCall call) {
        call.resolve(routeInfo(am()));
    }

    // {route, available, names}: what is connected, in picker order.
    private JSObject routeInfo(AudioManager am) {
        JSObject r = new JSObject();
        r.put("route", currentRoute(am));
        JSArray avail = new JSArray();
        for (String k : available(am)) avail.put(k);
        r.put("available", avail);
        JSObject names = new JSObject();
        for (Map.Entry<String, String> e : names(am).entrySet()) names.put(e.getKey(), e.getValue());
        r.put("names", names);
        return r;
    }

    // The routes a call can take right now. getDevices rather than
    // getAvailableCommunicationDevices so this also works pre-31.
    private List<String> available(AudioManager am) {
        boolean earpiece = false;
        boolean headset = false;
        boolean bt = false;
        for (AudioDeviceInfo d : am.getDevices(AudioManager.GET_DEVICES_OUTPUTS)) {
            if (d.getType() == AudioDeviceInfo.TYPE_BUILTIN_EARPIECE) earpiece = true;
            String k = kind(d.getType());
            if (AudioRoutePolicy.HEADSET.equals(k)) headset = true;
            if (AudioRoutePolicy.BLUETOOTH.equals(k)) bt = true;
        }
        List<String> out = new ArrayList<>();
        if (earpiece) out.add(AudioRoutePolicy.EARPIECE);
        out.add(AudioRoutePolicy.SPEAKER);
        if (headset) out.add(AudioRoutePolicy.HEADSET);
        if (bt) out.add(AudioRoutePolicy.BLUETOOTH);
        return out;
    }

    // The product name behind each worn route ("Pixel Buds Pro"), for the picker.
    private Map<String, String> names(AudioManager am) {
        Map<String, String> out = new LinkedHashMap<>();
        for (AudioDeviceInfo d : am.getDevices(AudioManager.GET_DEVICES_OUTPUTS)) {
            String k = kind(d.getType());
            CharSequence n = d.getProductName();
            if (AudioRoutePolicy.worn(k) && n != null && n.length() > 0 && !out.containsKey(k)) out.put(k, n.toString());
        }
        return out;
    }

    /** Call over: default route, normal mode, screen allowed to behave. */
    @PluginMethod
    public void reset(PluginCall call) {
        AudioManager am = am();
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
            am.clearCommunicationDevice();
        } else {
            am.setSpeakerphoneOn(false);
            am.stopBluetoothSco();
            am.setBluetoothScoOn(false);
        }
        am.setMode(AudioManager.MODE_NORMAL);
        holdProximity(false);
        proximityWanted = false;
        stopWatching(am);
        active = AudioRoutePolicy.EARPIECE;
        beforeHeadset = null;
        call.resolve();
    }

    private void stopWatching(AudioManager am) {
        if (watcher != null) am.unregisterAudioDeviceCallback(watcher);
        watcher = null;
        main.removeCallbacksAndMessages(null);
    }

    // API 31+: pick from the devices the platform says can carry a call.
    private boolean setRouteModern(AudioManager am, String route) {
        for (AudioDeviceInfo d : am.getAvailableCommunicationDevices()) {
            int t = d.getType();
            boolean match = "speaker".equals(route) ? t == AudioDeviceInfo.TYPE_BUILTIN_SPEAKER
                : "bluetooth".equals(route) || "headset".equals(route) ? route.equals(kind(t))
                : t == AudioDeviceInfo.TYPE_BUILTIN_EARPIECE;
            if (match) return am.setCommunicationDevice(d);
        }
        return false;
    }

    // Pre-31 fallback: the speakerphone flag plus SCO for Bluetooth. A wired
    // headset needs nothing but the other two off: the platform prefers it.
    @SuppressWarnings("deprecation")
    private boolean setRouteLegacy(AudioManager am, String route) {
        if ("headset".equals(route) && !am.isWiredHeadsetOn()) return false;
        if ("bluetooth".equals(route)) {
            am.setSpeakerphoneOn(false);
            am.startBluetoothSco();
            am.setBluetoothScoOn(true);
            return true;
        }
        am.stopBluetoothSco();
        am.setBluetoothScoOn(false);
        am.setSpeakerphoneOn("speaker".equals(route));
        return true;
    }

    @SuppressWarnings("deprecation")
    private String currentRoute(AudioManager am) {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
            AudioDeviceInfo d = am.getCommunicationDevice();
            if (d == null) return "earpiece";
            if (d.getType() == AudioDeviceInfo.TYPE_BUILTIN_SPEAKER) return "speaker";
            String k = kind(d.getType());
            return k != null ? k : "earpiece";
        }
        if (am.isBluetoothScoOn()) return "bluetooth";
        if (am.isSpeakerphoneOn()) return "speaker";
        return am.isWiredHeadsetOn() ? "headset" : "earpiece";
    }

    // The worn route a device type belongs to, or null for anything else.
    // A2DP is left out: it is playback only and cannot carry a call's
    // microphone; the same headset's SCO (or LE audio) side is what a call uses.
    static String kind(int type) {
        switch (type) {
            case AudioDeviceInfo.TYPE_WIRED_HEADSET:
            case AudioDeviceInfo.TYPE_WIRED_HEADPHONES:
            case AudioDeviceInfo.TYPE_USB_HEADSET:
                return AudioRoutePolicy.HEADSET;
            case AudioDeviceInfo.TYPE_BLUETOOTH_SCO:
                return AudioRoutePolicy.BLUETOOTH;
            default:
                // LE audio types exist from API 31 on; compare by constant, guarded.
                if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S
                    && (type == AudioDeviceInfo.TYPE_BLE_HEADSET || type == AudioDeviceInfo.TYPE_BLE_SPEAKER)) {
                    return AudioRoutePolicy.BLUETOOTH;
                }
                return null;
        }
    }

    // Held while (and only while) the live route is the earpiece. RELEASE_FLAG
    // waits for the face to leave the sensor, so the screen doesn't flash on
    // under the cheek during a route change.
    @SuppressWarnings("WakelockTimeout") // scoped to the call, not a duration
    private void holdProximity(boolean hold) {
        PowerManager pm = (PowerManager) getContext().getSystemService(Context.POWER_SERVICE);
        if (hold) {
            if (proximity == null && pm.isWakeLockLevelSupported(PowerManager.PROXIMITY_SCREEN_OFF_WAKE_LOCK)) {
                proximity = pm.newWakeLock(PowerManager.PROXIMITY_SCREEN_OFF_WAKE_LOCK, "concord:call");
            }
            if (proximity != null && !proximity.isHeld()) proximity.acquire();
        } else if (proximity != null && proximity.isHeld()) {
            proximity.release(PowerManager.RELEASE_FLAG_WAIT_FOR_NO_PROXIMITY);
        }
    }

    // Off screen (a call kept in the background), the earpiece's proximity
    // lock would blank the screen of whatever app the user went to whenever a
    // hand passed over the sensor. A phone app holds it only while its call
    // screen is up; so does this. The proximity blanking itself does not stop
    // the activity, so this cannot flap.
    private boolean proximityWanted;

    @Override
    protected void handleOnStop() {
        proximityWanted = proximity != null && proximity.isHeld();
        if (proximityWanted) holdProximity(false);
    }

    @Override
    protected void handleOnStart() {
        if (proximityWanted && "earpiece".equals(currentRoute(am()))) holdProximity(true);
        proximityWanted = false;
    }

    @Override
    protected void handleOnDestroy() {
        // The WebView going down mid-call must not leave a proximity lock (or
        // communication mode) orphaned on the whole phone.
        try {
            AudioManager am = am();
            stopWatching(am);
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) am.clearCommunicationDevice();
            am.setMode(AudioManager.MODE_NORMAL);
        } catch (Exception ignored) {
            /* audio service gone with the process — nothing left to restore */
        }
        holdProximity(false);
    }
}
