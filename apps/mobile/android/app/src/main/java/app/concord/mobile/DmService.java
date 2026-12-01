package app.concord.mobile;

import android.app.NotificationManager;
import android.app.Service;
import android.content.Context;
import android.content.Intent;
import android.content.pm.PackageManager;
import android.os.Binder;
import android.os.Build;
import android.os.Bundle;
import android.os.IBinder;
import android.os.ParcelFileDescriptor;
import android.os.SystemClock;
import android.system.ErrnoException;
import android.system.Os;
import android.system.OsConstants;
import android.system.StructPollfd;

import java.io.FileDescriptor;
import java.io.IOException;
import java.util.ArrayList;
import java.util.Collections;
import java.util.List;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;

import app.concord.mobile.dm.IDmEvents;
import app.concord.mobile.dm.IDmService;
import concord.DmPicture;
import concord.Node;

/**
 * Direct messages for the owner's Jayb (DM-SLICE-2026-12-01 §2, CONTRACTS §10).
 *
 * Android lets only a DM_CLIENT holder bind (@array/dm_clients); every call
 * checks every package of the calling UID against the same list again. One
 * client at a time (DmRules.Clients). With the owner's switch off, hello says
 * OFF without starting the core, and every call is refused. The core decides
 * the rest: opt-in, session, lease, limits, reach (dmclient.go); this class
 * carries rows and refusals, caps calls and pipes in flight, and counts.
 */
public class DmService extends Service {
    private final DmRules.Cap inFlight = new DmRules.Cap(DmRules.MAX_IN_FLIGHT);
    private static final DmRules.Cap PIPES = new DmRules.Cap(DmRules.MAX_PIPES);
    private static final ExecutorService PIPE_WRITERS = Executors.newCachedThreadPool(r -> new Thread(r, "concord-dm-pipe"));

    @Override
    public void onCreate() {
        super.onCreate();
        DmHub.init(this);
    }

    @Override
    public IBinder onBind(Intent intent) {
        return binder;
    }

    @Override
    public boolean onUnbind(Intent intent) {
        // The last client unbound (Jayb locked or left): presence and the lease go.
        DmHub.clientGone(null);
        return false;
    }

    // ---- who is calling ----------------------------------------------------------

    private void guard() {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.P) throw new SecurityException("DM_CLIENT");
        final PackageManager pm = getPackageManager();
        String[] pkgs = pm.getPackagesForUid(Binder.getCallingUid());
        boolean ok = DmRules.callerAllowed(pkgs, getResources().getStringArray(R.array.dm_clients), BuildConfig.DEBUG,
                (pkg, d) -> {
                    try {
                        return pm.hasSigningCertificate(pkg, d, PackageManager.CERT_INPUT_SHA256);
                    } catch (RuntimeException e) {
                        return false;
                    }
                });
        if (!ok) throw new SecurityException("Concord's messages are for the owner's Jayb only");
    }

    /** null when the call may go on; else the refusal. A call from another process than the client's is counted. */
    private String admit(boolean needsClient) {
        guard();
        int pid = Binder.getCallingPid();
        if (!DmHub.CLIENTS.mayCall(pid, needsClient)) {
            if (DmHub.CLIENTS.token() != null) {
                DmHub.CLIENTS.countRefused();
                DmOptIn.count(this, DmOptIn.REFUSED);
            }
            return DmRules.R_CLIENT;
        }
        if (!DmOptIn.on(this)) return DmRules.R_OFF;
        return null;
    }

    private static Bundle refused(String why) {
        Bundle b = new Bundle();
        b.putString("refused", why == null || why.isEmpty() ? DmRules.R_ERROR : why);
        return b;
    }

    private static String reason(Exception e) {
        String m = e.getMessage();
        return m == null || m.isEmpty() ? DmRules.R_ERROR : m;
    }

    /** The core, only when it runs: a data call never starts it (hello's OPENING does). */
    private static Node core() {
        return NodeHolder.get();
    }

    private final IDmService.Stub binder = new IDmService.Stub() {
        @Override
        public Bundle hello(int clientVersion) {
            Bundle b = new Bundle();
            b.putInt("v", 1);
            String no = admit(false);
            Context ctx = DmService.this;
            if (DmRules.R_CLIENT.equals(no)) return refused(no);
            int st = DmHub.currentState(ctx);
            b.putInt("state", st);
            Node n = core();
            if (n != null) {
                try {
                    b.putInt("max", (int) Math.min(Integer.MAX_VALUE, n.dmMaxText()));
                } catch (RuntimeException ignored) {
                }
            }
            if (st == DmRules.OPENING) DmHub.openSilently(ctx);
            return b;
        }

        @Override
        public void attach(IDmEvents events) {
            guard();
            if (events == null) return;
            DmHub.attach(events, Binder.getCallingPid());
        }

        @Override
        public void presence(String front) {
            guard();
            if (!DmHub.CLIENTS.mayCall(Binder.getCallingPid(), true)) return;
            if (!DmOptIn.on(DmService.this)) return; // F1: no presence while the switch is off
            if (front != null && !front.isEmpty() && !DmRules.validId(front)) front = "";
            DmHub.presence(front);
        }

        @Override
        public List<Bundle> conversations() {
            String no = admit(true);
            Node n = core();
            if (no != null || n == null) {
                DmHub.sendState(DmHub.currentState(DmService.this));
                return Collections.emptyList();
            }
            if (!inFlight.acquire()) return Collections.emptyList();
            try {
                List<Bundle> rows = DmBundles.conversations(n.dmConversations(), id -> NotifyPolicy.quiet(DmService.this, id));
                DmOptIn.count(DmService.this, DmOptIn.READS);
                return rows;
            } catch (Exception e) {
                if (stateReason(reason(e))) DmHub.sendState(DmHub.currentState(DmService.this));
                return Collections.emptyList();
            } finally {
                inFlight.release();
            }
        }

        @Override
        public Bundle page(String conversation, String before, int limit) {
            String no = admit(true);
            if (no != null) return refused(no);
            Node n = core();
            if (n == null) return refused(DmRules.R_LOCKED);
            if (!inFlight.acquire()) return refused(DmRules.R_LIMIT);
            try {
                Bundle b = DmBundles.page(n.dmPage(nz(conversation), nz(before), Math.max(0, Math.min(50, limit))));
                DmOptIn.count(DmService.this, DmOptIn.READS);
                return b;
            } catch (Exception e) {
                return refused(reason(e));
            } finally {
                inFlight.release();
            }
        }

        @Override
        public Bundle send(String conversation, String text, String replyTo, String dir, String sendId) {
            String no = admit(true);
            if (no != null) return refused(no);
            Node n = core();
            if (n == null) return refused(DmRules.R_LOCKED);
            if (!inFlight.acquire()) return refused(DmRules.R_LIMIT);
            try {
                Bundle b = DmBundles.sent(n.dmSend(nz(conversation), nz(text), nz(replyTo), nz(dir), nz(sendId)));
                DmOptIn.count(DmService.this, DmOptIn.SENDS);
                return b;
            } catch (Exception e) {
                return refused(reason(e));
            } finally {
                inFlight.release();
            }
        }

        @Override
        public void markRead(String conversation, long atMs) {
            if (admit(true) != null) return;
            Node n = core();
            if (n == null || conversation == null || !DmRules.validId(conversation)) return;
            if (!inFlight.acquire()) return;
            try {
                n.dmMarkRead(conversation, atMs);
            } catch (Exception e) {
                return; // refused (no lease, limit): nothing is cleared
            } finally {
                inFlight.release();
            }
            DmHub.noteMarkRead(conversation, atMs);
            // L1: only a mark that reaches the newest line Concord posted clears it.
            if (DmHub.markClears(conversation, atMs)) clearTray(DmService.this, conversation);
        }

        @Override
        public void typing(String conversation, boolean on) {
            if (admit(true) != null) return;
            Node n = core();
            if (n == null || !inFlight.acquire()) return;
            try {
                n.dmTyping(nz(conversation), on);
            } catch (Exception ignored) {
            } finally {
                inFlight.release();
            }
        }

        @Override
        public Bundle thumb(String conversation, String message, int index) {
            String no = admit(true);
            if (no != null) return refused(no);
            Node n = core();
            if (n == null) return refused(DmRules.R_LOCKED);
            if (!inFlight.acquire()) return refused(DmRules.R_LIMIT);
            try {
                DmPicture p = n.dmThumb(nz(conversation), nz(message), index);
                byte[] jpeg = p == null ? null : p.getJpeg();
                if (jpeg == null || jpeg.length == 0 || jpeg.length > 32 * 1024) return refused(DmRules.R_ERROR);
                Bundle b = new Bundle();
                b.putByteArray("jpeg", jpeg);
                b.putInt("w", (int) p.getW());
                b.putInt("h", (int) p.getH());
                return b;
            } catch (Exception e) {
                return refused(reason(e));
            } finally {
                inFlight.release();
            }
        }

        @Override
        public ParcelFileDescriptor image(String conversation, String message, int index) {
            if (admit(true) != null) return null;
            Node n = core();
            if (n == null || !inFlight.acquire()) return null;
            byte[] jpeg;
            try {
                if (!PIPES.acquire()) return null;
                try {
                    jpeg = n.dmImage(nz(conversation), nz(message), index);
                } catch (Exception e) {
                    PIPES.release();
                    return null;
                }
            } finally {
                inFlight.release();
            }
            if (jpeg == null || jpeg.length == 0 || jpeg.length > 2 * 1024 * 1024) {
                PIPES.release();
                return null;
            }
            ParcelFileDescriptor[] pipe;
            try {
                pipe = ParcelFileDescriptor.createPipe();
            } catch (IOException e) {
                PIPES.release();
                return null;
            }
            DmOptIn.count(DmService.this, DmOptIn.IMAGES);
            final ParcelFileDescriptor writeEnd = pipe[1];
            // Written on a worker, never a file: the reader's end goes back now.
            PIPE_WRITERS.execute(() -> {
                try {
                    boolean done = DmRules.drain(jpeg, new FdOut(writeEnd.getFileDescriptor()),
                            SystemClock.elapsedRealtime() + DmRules.PIPE_DEADLINE_MS, SystemClock::elapsedRealtime);
                    if (!done) android.util.Log.w("ConcordDm", "image pipe not drained in time: closed");
                } catch (IOException ignored) {
                    // the reader closed early
                } finally {
                    try {
                        writeEnd.close();
                    } catch (IOException ignored) {
                    }
                    PIPES.release();
                }
            });
            return pipe[0];
        }
    };

    /** A pipe's write end through poll(2) and write(2): never blocks past the deadline. */
    private static final class FdOut implements DmRules.PipeOut {
        private final FileDescriptor fd;

        FdOut(FileDescriptor fd) {
            this.fd = fd;
        }

        @Override
        public boolean waitWritable(long ms) throws IOException {
            StructPollfd p = new StructPollfd();
            p.fd = fd;
            p.events = (short) OsConstants.POLLOUT;
            try {
                int n = Os.poll(new StructPollfd[] {p}, (int) Math.min(Integer.MAX_VALUE, Math.max(1, ms)));
                if (n <= 0) return false;
                if ((p.revents & (OsConstants.POLLERR | OsConstants.POLLHUP)) != 0) throw new IOException("reader gone");
                return (p.revents & OsConstants.POLLOUT) != 0;
            } catch (ErrnoException e) {
                if (e.errno == OsConstants.EINTR) return waitWritable(ms);
                throw new IOException(e);
            }
        }

        @Override
        public int write(byte[] b, int off, int len) throws IOException {
            try {
                return Os.write(fd, b, off, len);
            } catch (ErrnoException | java.io.InterruptedIOException e) {
                throw new IOException(e);
            }
        }
    }

    private static String nz(String s) {
        return s == null ? "" : s;
    }

    /** Refusals that mean Jayb's idea of the state is stale: it hears the state again. */
    private static boolean stateReason(String r) {
        return DmRules.R_OFF.equals(r) || DmRules.R_LOCKED.equals(r) || DmRules.R_SIGNED_OUT.equals(r);
    }

    /** After a read mark: the tray entry and Jayb's tile, as MarkReadReceiver does. */
    static void clearTray(Context ctx, String conversation) {
        ConcordCorePlugin.clearNotificationHistory(conversation);
        NotificationManager nm = (NotificationManager) ctx.getSystemService(Context.NOTIFICATION_SERVICE);
        if (nm != null) nm.cancel(conversation, ConcordCorePlugin.MSG_NOTIF_ID);
        UnreadCard.clear(ctx, conversation);
    }
}
