#!/usr/bin/env python3
"""POST-QUANTUM MAILBOX INTEROP

An old Concord (one that predates envelope version 2) and the new build
exchange offline messages both ways through a local rendezvous node, the new
one holds a classical message under require-pq and lets it in, and two new
builds exchange one in version 2. Each leg is offline: the receiver is down
when the message is sent and the sender is down when the receiver returns,
so the mailbox is the only path. Every peer logs the version of each envelope
it seals and drains (CONCORD_DEBUG_MAILBOX=1); the run checks what crossed.

Usage:
  scripts/interop-pqmail.py OLD_CONCORD NEW_CONCORD RENDEZVOUS [RUN_ROOT]

The binaries are the headless `concord` CLI (old and new) and the rendezvous
node. Every home is a fresh directory under RUN_ROOT (default: a new temp
dir); nothing touches a real Concord home. The passphrase is made at run time.
"""
import os, queue, re, secrets, socket, sqlite3, subprocess, sys, tempfile, threading, time

if len(sys.argv) < 4:
    raise SystemExit(__doc__)
BINS = {"concord-old": os.path.abspath(sys.argv[1]), "concord-new": os.path.abspath(sys.argv[2]),
        "rendezvous": os.path.abspath(sys.argv[3])}
ROOT = sys.argv[4] if len(sys.argv) > 4 else tempfile.mkdtemp(prefix="concord-pqmail-")
RUN = os.path.join(ROOT, "run-" + time.strftime("%H%M%S"))
os.makedirs(RUN)
print("run dir:", RUN, flush=True)
PASS = secrets.token_hex(16)  # built at run time
procs = []

def free_port():
    s = socket.socket(); s.bind(("127.0.0.1", 0)); p = s.getsockname()[1]; s.close(); return p

class Proc:
    def __init__(self, name, argv, env):
        self.name, self.q, self.lines = name, queue.Queue(), []
        self.p = subprocess.Popen(argv, env=env, stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                                  stderr=subprocess.STDOUT, text=True, bufsize=1)
        procs.append(self)
        threading.Thread(target=self._read, daemon=True).start()
        self.log = open(os.path.join(RUN, name + ".log"), "a")
    def _read(self):
        for line in self.p.stdout:
            self.q.put(line)
    def expect(self, pat, timeout=60):
        rx, end = re.compile(pat), time.time() + timeout
        while time.time() < end:
            try:
                line = self.q.get(timeout=0.5)
            except queue.Empty:
                continue
            self.log.write(line); self.log.flush()
            m = rx.search(line)
            if m:
                return m
        raise SystemExit(f"[{self.name}] timed out waiting for {pat!r}")
    def drain(self):
        out = []
        while True:
            try:
                l = self.q.get_nowait(); out.append(l); self.log.write(l)
            except queue.Empty:
                self.log.flush()
                return "".join(out)
    def send(self, line):
        self.p.stdin.write(line + "\n"); self.p.stdin.flush()
    def stop(self):
        time.sleep(1)
        self.drain()
        try:
            self.send("quit")
            self.p.wait(timeout=20)
        except Exception:
            self.p.kill()  # this child only, by its own handle
        procs.remove(self)

def node():
    port = free_port()
    env = {"PATH": "/usr/bin:/bin", "HOME": os.path.join(RUN, "node-home"), "PORT": str(port),
           "CONCORD_RELAY_SEED": secrets.token_hex(32), "CONCORD_GUEST_PORT": str(free_port())}
    os.makedirs(env["HOME"])
    n = Proc("node", [BINS["rendezvous"]], env)
    m = n.expect(r"(/ip4/127\.0\.0\.1/tcp/\d+/p2p/\S+)", 30)
    return n, m.group(1)

def peer(name, binary, boot):
    home = os.path.join(RUN, name)
    os.makedirs(home, exist_ok=True)
    env = {"PATH": "/usr/bin:/bin", "HOME": home, "XDG_CONFIG_HOME": os.path.join(home, ".config"),
           "XDG_DATA_HOME": os.path.join(home, ".local/share"), "CONCORD_HOME": os.path.join(home, "concord"),
           "CONCORD_PASSPHRASE": PASS, "CONCORD_BOOTSTRAP": boot, "CONCORD_DISABLE_MDNS": "1",
           "CONCORD_DEBUG_MAILBOX": "1", "CONCORD_LOG": "1"}
    p = Proc(name, [BINS[binary], "--serve"], env)
    time.sleep(4)
    p.send("whoami")
    fp = p.expect(r"Fingerprint: (.+)", 60).group(1).strip()
    return p, fp

def history_has(p, ch, text, timeout=90):
    end = time.time() + timeout
    while time.time() < end:
        p.send(f"history {ch}")
        time.sleep(3)
        if text in p.drain():
            return True
    return False

def wait_members(p, gid, n, timeout=90):
    end = time.time() + timeout
    while time.time() < end:
        p.send(f"members {gid}")
        time.sleep(3)
        out = p.drain()
        if len(re.findall(r"^\s*\d+[.)]", out, re.M)) >= n or out.count("\n  ") >= n:
            return
    raise SystemExit(f"members of {gid} never reached {n}")

def pins(name):
    db = None
    for dp, _, fs in os.walk(os.path.join(RUN, name)):
        for f in fs:
            if f.endswith(".db"):
                try:
                    c = sqlite3.connect(f"file:{os.path.join(dp, f)}?mode=ro", uri=True)
                    rows = c.execute("SELECT account FROM mbx_pq_pins").fetchall()
                    return [r[0] for r in rows]
                except sqlite3.Error:
                    continue
    return None

def logged(name, pat):
    for p in procs:
        if p.name == name:
            p.drain()
    with open(os.path.join(RUN, name + ".log")) as f:
        return re.findall(pat, f.read())

def offline_exchange(sender, sname, sbin, recv, rname, rbin, boot, ch, text):
    """recv goes offline; sender sends; sender goes offline; recv returns alone."""
    recv.stop(); time.sleep(5)
    sender.send(f"send {ch} {text}")
    time.sleep(8)  # the deposit is async
    sender.stop(); time.sleep(2)
    recv, _ = peer(rname, rbin, boot)
    ok = history_has(recv, ch, text)
    print(f"{sname} -> {rname} (offline, sender gone): {'DELIVERED' if ok else 'MISSING'}", flush=True)
    sender, _ = peer(sname, sbin, boot)
    return sender, recv, ok

try:
    n, boot = node()
    old, ofp = peer("old", "concord-old", boot)
    new, nfp = peer("new", "concord-new", boot)
    old.send("create interop"); m = old.expect(r"guildID:\s+(\S+)"); gid = m.group(1)
    ch = old.expect(r"channelID:\s+(\S+)").group(1)
    old.send(f"invite {gid}"); old.expect(r"invite code"); code = old.expect(r"^(\S{20,})\s*$").group(1)
    new.send(f"join {code}"); new.expect(r"joined guild", 90)
    time.sleep(15)  # profiles and mailbox registration settle
    results = {}
    new, old, results["new->old"] = offline_exchange(new, "new", "concord-new", old, "old", "concord-old", boot, ch, "pq-interop new to old " + secrets.token_hex(4))
    new_v1_seals = len(logged("new", r"sealed version 1 envelope"))
    old, new, results["old->new"] = offline_exchange(old, "old", "concord-old", new, "new", "concord-new", boot, ch, "pq-interop old to new " + secrets.token_hex(4))
    results["new sealed version 1 to old"] = new_v1_seals > 0
    results["new drained version 1 from old"] = len(logged("new", r"drained version 1 envelope")) > 0

    # require-pq on the new peer: a classical offline message is held, not
    # delivered, and shows in `mailbox`; `mailbox release` lets it in.
    new.send("mailbox require-pq on"); new.expect(r"require-pq: on")
    held_text = "pq-interop held " + secrets.token_hex(4)
    new.stop(); time.sleep(5)
    old.send(f"send {ch} {held_text}"); time.sleep(8)
    old.stop(); time.sleep(2)
    new, _ = peer("new", "concord-new", boot)
    time.sleep(10)
    results["require-pq kept it out"] = not history_has(new, ch, held_text, timeout=15)
    new.send("mailbox")
    m = new.expect(r"#(\d+) \S+ \S+ HELD from .*" + re.escape(held_text), 30)
    results["require-pq held it"] = True
    new.send(f"mailbox release {m.group(1)}"); new.expect(r"released #")
    results["release delivered it"] = history_has(new, ch, held_text, timeout=30)
    new.send("mailbox require-pq off"); new.expect(r"require-pq: off")
    old, _ = peer("old", "concord-old", boot)

    # a second new build joins: new <-> new2 must pin each other and use v2
    old.send(f"invite {gid}"); old.expect(r"invite code"); code = old.expect(r"^(\S{20,})\s*$").group(1)
    new2, n2fp = peer("new2", "concord-new", boot)
    new2.send(f"join {code}"); new2.expect(r"joined guild", 90)
    time.sleep(20)
    old.stop()  # nobody else may hold the message: the mailbox is the only path
    v2_before = len(logged("new", r"drained version 2 envelope, \d+ bytes, first byte 0x02"))
    new2, new, results["new2->new"] = offline_exchange(new2, "new2", "concord-new", new, "new", "concord-new", boot, ch, "pq-interop new2 to new " + secrets.token_hex(4))
    new.drain()
    results["new2 sealed version 2"] = len(logged("new2", r"sealed version 2 envelope, \d+ bytes, first byte 0x02")) > 0
    results["new drained version 2 (0x02 from the node)"] = len(logged("new", r"drained version 2 envelope, \d+ bytes, first byte 0x02")) > v2_before
    for x in (new, new2):
        x.stop()
    time.sleep(2)
    pn, pn2 = pins("new"), pins("new2")
    print("pins held by new :", pn)
    print("pins held by new2:", pn2)
    print("old fingerprint  :", ofp)
    results["new pinned new2, not old"] = bool(pn) and n2fp in pn and ofp not in pn
    results["new2 pinned new, not old"] = bool(pn2) and nfp in pn2 and ofp not in pn2
    for k, v in results.items():
        print(f"  {'PASS' if v else 'FAIL'}  {k}")
    sys.exit(0 if all(results.values()) else 1)
finally:
    for p in list(procs):
        try:
            p.p.kill()
        except Exception:
            pass
