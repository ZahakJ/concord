package app.concord.mobile;

import androidx.fragment.app.FragmentActivity;

import com.getcapacitor.JSObject;
import com.getcapacitor.Plugin;
import com.getcapacitor.PluginCall;
import com.getcapacitor.PluginMethod;
import com.getcapacitor.annotation.CapacitorPlugin;

/**
 * "Direct messages in Jayb" in Concord's settings (DM-SLICE §6, H3). The page
 * only asks; this side decides. On needs a strong biometric the prompt itself
 * sees (BioUnlock.strongPrompt: no key, no device credential, so the phone's
 * unlock window cannot stand in for it); script cannot turn it on without the
 * owner's finger. Off is immediate and needs nothing.
 */
@CapacitorPlugin(name = "ConcordDm")
public class ConcordDmPlugin extends Plugin {
    /** {on, available, reads, sends, images, refused}. */
    @PluginMethod
    public void state(PluginCall call) {
        call.resolve(snapshot());
    }

    private JSObject snapshot() {
        JSObject r = new JSObject();
        r.put("on", DmOptIn.on(getContext()));
        r.put("available", BioUnlock.available(getContext()));
        r.put("reads", DmOptIn.counted(getContext(), DmOptIn.READS));
        r.put("sends", DmOptIn.counted(getContext(), DmOptIn.SENDS));
        r.put("images", DmOptIn.counted(getContext(), DmOptIn.IMAGES));
        r.put("refused", DmOptIn.counted(getContext(), DmOptIn.REFUSED));
        return r;
    }

    /** Turns it on behind the strong-biometric prompt. Resolves {code, on}. */
    @PluginMethod
    public void enable(PluginCall call) {
        if (!(getActivity() instanceof FragmentActivity)) {
            result(call, BioUnlock.UNAVAILABLE);
            return;
        }
        FragmentActivity act = (FragmentActivity) getActivity();
        act.runOnUiThread(() -> BioUnlock.strongPrompt(act, act.getString(R.string.dm_optin_title),
                act.getString(R.string.dm_optin_subtitle), (code, detail) -> {
                    if (BioUnlock.OK.equals(code)) DmHub.setOptIn(getContext(), true);
                    result(call, code);
                }));
    }

    /** Off at once: the lease drops, Jayb hears OFF, every call is refused. */
    @PluginMethod
    public void disable(PluginCall call) {
        DmHub.setOptIn(getContext(), false);
        result(call, BioUnlock.OK);
    }

    private void result(PluginCall call, String code) {
        JSObject r = snapshot();
        r.put("code", code);
        call.resolve(r);
    }
}
