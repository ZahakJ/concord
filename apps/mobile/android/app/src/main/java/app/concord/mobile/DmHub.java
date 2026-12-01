package app.concord.mobile;

import android.content.BroadcastReceiver;
import android.content.Context;
import android.content.Intent;
import android.content.IntentFilter;
import android.os.Handler;
import android.os.IBinder;
import android.os.Looper;
import android.os.RemoteException;

import androidx.core.content.ContextCompat;

import java.io.IOException;
import java.util.HashMap;
import java.util.Map;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.concurrent.atomic.AtomicLong;

import app.concord.mobile.dm.IDmEvents;
import concord.Node;

/**
 * The DM slice's state in this process (DM-SLICE §2, §4.4, §6): the one
 * client and its events binder, its presence, the lease's timer, the silent
 * open, and the core's DM events. DmService serves calls; this is what
 * outlives a call and what LockReceiver, the screen-off receiver,
 * NativeNotifier and DmTapActivity reach.
 *
 * Every IDmEvents call is in try/catch: a RemoteException is a client gone.
 */
final class DmHub {
    private static final Handler MAIN = new Handler(Looper.getMainLooper());
    /** Core work off the binder and main threads, one at a time. */
    static final ExecutorService WORK = Executors.newSingleThreadExecutor(r -> new Thread(r, "concord-dm"));

    private static volatile Context app;
    private static boolean registered;

    static final DmRules.Clients CLIENTS = new DmRules.Clients();
    private static IDmEvents events;
    private static IBinder.DeathRecipient death;
    /** null, "" or a conversation id: Jayb's claim, bounded here (§4.4, M4). */
    private static volatile String presence;

    private static final Runnable LEASE_TIMEOUT = () -> endLease("presence");
    private static final Map<String, long[]> MARKS = new HashMap<>();

    /** Bumped by every start of a silent open and by everything that must end one. */
    private static final AtomicLong OPENING = new AtomicLong();

    private DmHub() {}

    /** Once per process: screen-off clears presence and ends the lease. */
    static synchronized void init(Context ctx) {
        app = ctx.getApplicationContext();
        if (registered) return;
        registered = true;
        BroadcastReceiver off = new BroadcastReceiver() {
            @Override
            public void onReceive(Context c, Intent i) {
                if (Intent.ACTION_SCREEN_OFF.equals(i.getAction())) endLease("screen-off");
            }
        };
        ContextCompat.registerReceiver(app, off, new IntentFilter(Intent.ACTION_SCREEN_OFF),
                ContextCompat.RECEIVER_NOT_EXPORTED);
    }

    /** At the core's boot (NodeHolder), whichever door it came in through. */
    static void attachCore(Context ctx, Node node) {
        init(ctx);
        node.setDmSink(new Sink());
        node.dmSetOptIn(DmOptIn.on(ctx));
    }

    // ---- the client ------------------------------------------------------------

    /** Attach from [pid]; false when another process's client lives (counted). */
    static boolean attach(IDmEvents ev, int pid) {
        IBinder b = ev.asBinder();
        IDmEvents old;
        IBinder.DeathRecipient oldDeath;
        synchronized (DmHub.class) {
            if (!CLIENTS.attach(b, pid)) {
                DmOptIn.count(app, DmOptIn.REFUSED);
                return false;
            }
            old = events;
            oldDeath = death;
            events = ev;
            death = () -> clientGone(b);
        }
        if (old != null && oldDeath != null && old.asBinder() != b) {
            try {
                old.asBinder().unlinkToDeath(oldDeath, 0);
            } catch (RuntimeException ignored) {
            }
        }
        try {
            b.linkToDeath(death, 0);
        } catch (RemoteException e) {
            clientGone(b); // already dead
            return false;
        }
        return true;
    }

    /** Binder death or the last unbind: presence and the lease end with the client. */
    static void clientGone(IBinder b) {
        synchronized (DmHub.class) {
            if (b != null && !CLIENTS.detach(b)) return;
            if (b == null) CLIENTS.clear();
            events = null;
            death = null;
        }
        endLease("client");
    }

    private static synchronized IDmEvents events() {
        return events;
    }

    static boolean clientAlive() {
        IDmEvents ev = events();
        return ev != null && ev.asBinder().isBinderAlive();
    }

    // ---- presence and the lease -------------------------------------------------------

    static void presence(String front) {
        presence = front;
        if (front != null) {
            MAIN.removeCallbacks(LEASE_TIMEOUT);
        } else {
            startLeaseTimer();
        }
    }

    static String presence() {
        return presence;
    }

    /** The window after presence goes null (§6): the same delay Concord's own gate keeps in the background. */
    private static void startLeaseTimer() {
        Context c = app;
        MAIN.removeCallbacks(LEASE_TIMEOUT);
        if (c == null) return;
        MAIN.postDelayed(LEASE_TIMEOUT, LockWindow.backgroundDelayMs(LockWindow.get(c)));
    }

    /** The lease was granted (silently or by DmGateActivity). */
    static void leaseGranted() {
        if (presence == null) startLeaseTimer();
        sendState(DmRules.READY);
    }

    /**
     * Ends presence and the lease: screen-off, LOCK, opt-out, binder death,
     * the presence timeout. A silent open under way ends in LOCKED.
     */
    static void endLease(String why) {
        presence = null;
        OPENING.incrementAndGet();
        MAIN.removeCallbacks(LEASE_TIMEOUT);
        Node n = NodeHolder.get();
        boolean had = false;
        if (n != null) {
            try {
                had = n.dmLease();
                n.dmEndLease();
            } catch (RuntimeException ignored) {
            }
        }
        Context c = app;
        if (c == null || "client".equals(why)) return;
        if (had || "lock".equals(why) || "screen-off".equals(why)) sendState(currentState(c));
    }

    /** Jayb's LOCK (LockReceiver), after LockWindow.panic: no silent grant follows. */
    static void onLock(Context ctx) {
        init(ctx);
        endLease("lock");
    }

    // ---- the owner's switch --------------------------------------------------------

    static void setOptIn(Context ctx, boolean on) {
        init(ctx);
        DmOptIn.set(ctx, on);
        Node n = NodeHolder.get();
        if (n != null) {
            try {
                n.dmSetOptIn(on);
            } catch (RuntimeException ignored) {
            }
        }
        if (!on) endLease("optout");
        sendState(currentState(ctx));
    }

    // ---- hello's answer and the silent open ---------------------------------------------

    /** hello's state now, with no Keystore and no core start (§2). */
    static int currentState(Context ctx) {
        boolean optIn = DmOptIn.on(ctx);
        if (!optIn) return DmRules.OFF;
        Node n = NodeHolder.get();
        boolean session = false, lease = false;
        if (n != null) {
            try {
                session = n.dmSession();
                lease = n.dmLease();
            } catch (RuntimeException ignored) {
            }
        }
        BioUnlock.Wrapper w = null;
        try {
            w = BioUnlock.read(ctx);
        } catch (IOException ignored) {
        }
        return DmRules.helloState(true, DmOptIn.signedOut(ctx), session, lease, LockWindow.forced(ctx),
                w != null, w == null ? 0 : w.window);
    }

    /**
     * OPENING: start the core if needed and try the silent grant on a worker;
     * a state event follows within the deadline (READY or LOCKED). A LOCK,
     * screen-off or opt-out meanwhile ends it in LOCKED.
     */
    static void openSilently(Context ctx) {
        Context c = ctx.getApplicationContext();
        long gen = OPENING.incrementAndGet();
        MAIN.postDelayed(() -> {
            if (OPENING.get() == gen) sendState(DmRules.LOCKED);
        }, DmRules.OPENING_DEADLINE_MS);
        WORK.execute(() -> {
            boolean ok = false;
            try {
                Node n = NodeHolder.ensureStarted(c);
                if (OPENING.get() == gen && DmOptIn.on(c) && !DmOptIn.signedOut(c)) ok = BioUnlock.dmSilently(c, n);
                // Something ended the open while the Keystore ran: the lease goes again.
                if (ok && OPENING.get() != gen) {
                    n.dmEndLease();
                    ok = false;
                }
            } catch (Exception ignored) {
                ok = false;
            }
            if (OPENING.get() != gen && !ok) return; // whatever ended it has said so
            OPENING.incrementAndGet(); // the deadline's fallback stands down
            if (ok) leaseGranted();
            else sendState(currentState(c) == DmRules.READY ? DmRules.READY : lockedOrState(c));
        });
    }

    private static int lockedOrState(Context c) {
        int s = currentState(c);
        return s == DmRules.OPENING ? DmRules.LOCKED : s;
    }

    // ---- read marks and the 10 s hold (§4.4) -------------------------------------------------

    static void noteMarkRead(String conv, long atMs) {
        synchronized (MARKS) {
            MARKS.put(conv, new long[] {System.currentTimeMillis(), atMs});
        }
    }

    static boolean covered(String conv, long heldAt, long msgAt) {
        long[] m;
        synchronized (MARKS) {
            m = MARKS.get(conv);
        }
        return m != null && DmRules.covered(m[0], m[1], heldAt, msgAt);
    }

    static void hold(Runnable after) {
        MAIN.postDelayed(after, DmRules.HOLD_MS);
    }

    // ---- events to Jayb ---------------------------------------------------------------

    static void sendState(int s) {
        IDmEvents ev = events();
        if (ev == null) return;
        try {
            ev.state(s);
        } catch (RemoteException | RuntimeException ignored) {
            // the client is gone; its death recipient tidies up
        }
    }

    /** A notification's tap (DmTapActivity): Jayb opens it when it shows Messages. */
    static boolean open(String conv) {
        IDmEvents ev = events();
        if (ev == null || presence == null || !ev.asBinder().isBinderAlive()) return false;
        try {
            ev.open(conv);
            return true;
        } catch (RemoteException | RuntimeException e) {
            return false;
        }
    }

    /** The core's DM events, ids only. Work hops off the core's goroutine. */
    static final class Sink implements concord.DmSink {
        @Override
        public void changed(String conv, long rev, boolean fresh) {
            Context c = app;
            IDmEvents ev = events();
            if (ev == null || c == null) return;
            boolean alert = fresh && NotifyPolicy.allows(c, conv);
            try {
                ev.changed(conv, rev, alert);
            } catch (RemoteException | RuntimeException ignored) {
            }
        }

        @Override
        public void typing(String conv, boolean on) {
            IDmEvents ev = events();
            if (ev == null) return;
            try {
                ev.typing(conv, on);
            } catch (RemoteException | RuntimeException ignored) {
            }
        }

        @Override
        public void sessionStarted(String via) {
            Context c = app;
            if (c == null) return;
            // His own sign-in or fingerprint unlock clears the signed-out mark; a DM grant never does.
            if ("login".equals(via) || "device".equals(via)) WORK.execute(() -> {
                DmOptIn.setSignedOut(c, false);
                sendState(currentState(c));
            });
        }

        @Override
        public void sessionEnded(String why) {
            Context c = app;
            if (c == null) return;
            boolean panic = "logout".equals(why) && AppLockTimer.takePanicLogout();
            WORK.execute(() -> {
                presence = null;
                MAIN.removeCallbacks(LEASE_TIMEOUT);
                if ("logout".equals(why) && !panic) {
                    // The owner's own sign-out: the switch resets and nothing opens silently again.
                    DmOptIn.setSignedOut(c, true);
                    setOptIn(c, false);
                    return;
                }
                if ("wipe".equals(why) || "unlinked".equals(why)) {
                    setOptIn(c, false);
                    return;
                }
                sendState(currentState(c));
            });
        }
    }
}
