#!/usr/bin/env python3
"""POST-QUANTUM WELCOME INTEROP

A Concord from before the sealed welcome (docs/POST-QUANTUM.md) and the new
build join each other's guilds through a local rendezvous node and talk, in
every order that matters:

  A  the old build owns the guild and admits two new builds: a new member
     follows an old committer's commit that seats a joiner asking for a seal
  B  a new build owns the guild and admits the old build, then a new one: an
     old member is in the tree, so the second join cannot be sealed either
  C  only new builds: the joins are sealed and the guild reads "protected"

Each lane checks that every member reads every other, and what `pq <guild>`
says on the new builds: open in A and B, protected in C.

Usage:
  scripts/interop-pqmls.py OLD_CONCORD NEW_CONCORD RENDEZVOUS [RUN_ROOT]

The binaries are the headless `concord` CLI (old and new) and the rendezvous
node. Every home is a fresh directory under RUN_ROOT (default: a new temp
dir); nothing touches a real Concord home. The passphrase is made at run time.
"""
import os, queue, re, secrets, socket, subprocess, sys, tempfile, threading, time

if len(sys.argv) < 4:
    raise SystemExit(__doc__)
BINS = {"old": os.path.abspath(sys.argv[1]), "new": os.path.abspath(sys.argv[2]),
        "rendezvous": os.path.abspath(sys.argv[3])}
ROOT = sys.argv[4] if len(sys.argv) > 4 else tempfile.mkdtemp(prefix="concord-pqmls-")
RUN = os.path.join(ROOT, "run-" + time.strftime("%H%M%S"))
os.makedirs(RUN)
print("run dir:", RUN, flush=True)
PASS = secrets.token_hex(16)  # built at run time
procs = []

def free_port():
    s = socket.socket(); s.bind(("127.0.0.1", 0)); p = s.getsockname()[1]; s.close(); return p

class Proc:
    def __init__(self, name, argv, env):
        self.name, self.q = name, queue.Queue()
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
           "CONCORD_PASSPHRASE": PASS, "CONCORD_BOOTSTRAP": boot, "CONCORD_DISABLE_MDNS": "1", "CONCORD_LOG": "1"}
    p = Proc(name, [BINS[binary], "--serve"], env)
    time.sleep(4)
    p.send("whoami")
    p.expect(r"Fingerprint: (.+)", 60)
    p.binary = binary
    return p

def history_has(p, ch, text, timeout=90):
    end = time.time() + timeout
    while time.time() < end:
        p.send(f"history {ch}")
        time.sleep(3)
        if text in p.drain():
            return True
    return False

def create(owner, name):
    owner.send(f"create {name}")
    gid = owner.expect(r"guildID:\s+(\S+)").group(1)
    ch = owner.expect(r"channelID:\s+(\S+)").group(1)
    return gid, ch

def join(inviter, gid, joiner):
    inviter.send(f"invite {gid}"); inviter.expect(r"invite code")
    code = inviter.expect(r"^(\S{20,})\s*$").group(1)
    joiner.send(f"join {code}"); joiner.expect(r"joined guild", 90)

def pq(p, gid):
    p.drain()
    p.send(f"pq {gid}")
    return p.expect(r"post-quantum: (protected|open)", 30).group(1)

def everyone_reads_everyone(results, lane, ch, members):
    for s in members:
        text = f"{lane} from {s.name} " + secrets.token_hex(4)
        s.send(f"send {ch} {text}")
        for r in members:
            if r is not s:
                results[f"{lane}: {r.name} reads {s.name}"] = history_has(r, ch, text)

def lane(results, name, boot, order, want):
    """order: binaries of the owner, the first joiner, the second joiner. The
    owner admits both (a member cannot invite by default)."""
    peers = [peer(f"{name}-{i}-{b}", b, boot) for i, b in enumerate(order)]
    gid, ch = create(peers[0], "lane-" + name)
    join(peers[0], gid, peers[1])
    time.sleep(8)
    join(peers[0], gid, peers[2])
    time.sleep(10)
    everyone_reads_everyone(results, name, ch, peers)
    for p in peers:
        if p.binary == "new":
            got = pq(p, gid)
            results[f"{name}: {p.name} says {want} (said {got})"] = got == want
    for p in peers:
        try:
            p.send("quit"); p.p.wait(timeout=20)
        except Exception:
            p.p.kill()  # this child only, by its own handle
        procs.remove(p)

try:
    n, boot = node()
    results = {}
    lane(results, "A", boot, ["old", "new", "new"], "open")
    lane(results, "B", boot, ["new", "old", "new"], "open")
    lane(results, "C", boot, ["new", "new", "new"], "protected")
    for k, v in results.items():
        print(f"  {'PASS' if v else 'FAIL'}  {k}")
    print(f"{sum(results.values())} of {len(results)} passed")
    sys.exit(0 if all(results.values()) else 1)
finally:
    for p in list(procs):
        try:
            p.p.kill()
        except Exception:
            pass
