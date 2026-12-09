#!/usr/bin/env python3
"""Second implementation of Concord's large-file format (file token v2).

Written from the format comment in filecrypt.go, using Python's cryptography
package (ChaCha20-Poly1305, HKDF) and no Concord code.

  python3 -I vector.py check DIR   recomputes vector.json from its seed
  python3 -I vector.py open DIR    opens DIR/go.ct, go.mf, go.token (sealed by Go)
  python3 -I vector.py seal DIR    writes DIR/py.ct, py.mf, py.token for Go to open
"""
import base64, hashlib, json, os, re, struct, sys
from cryptography.hazmat.primitives import hashes
from cryptography.hazmat.primitives.kdf.hkdf import HKDF
from cryptography.hazmat.primitives.ciphers.aead import ChaCha20Poly1305

HERE = os.path.dirname(os.path.abspath(__file__))
CHUNK = 1 << 20
LABEL = b"concord file v2"

def det(label, n):
    return hashlib.sha512(b"concord file test vector " + label.encode()).digest()[:n]

def hkdf(k, info):
    return HKDF(algorithm=hashes.SHA256(), length=32, salt=None, info=info).derive(k)

def header(size):
    return LABEL + b"\x00" + struct.pack(">QI", size, CHUNK)

def nchunks(size):
    return (size + CHUNK - 1) // CHUNK

def nonce(i, final):
    return struct.pack(">Q", i) + (b"\x01" if final else b"\x00") + b"\x00\x00\x00"

def b64(b):
    return base64.urlsafe_b64encode(b).rstrip(b"=").decode()

def unb64(s):
    return base64.urlsafe_b64decode(s + "=" * (-len(s) % 4))

def seal(k, plain):
    size = len(plain)
    aead = ChaCha20Poly1305(hkdf(k, b"concord file v2 chunks"))
    n = nchunks(size)
    chunks = []
    for i in range(n):
        p = plain[i * CHUNK:(i + 1) * CHUNK]
        p = p + b"\x00" * (CHUNK - len(p))
        chunks.append(aead.encrypt(nonce(i, i == n - 1), p, header(size)))
    manifest = header(size) + b"".join(hashlib.sha256(c).digest() for c in chunks)
    return chunks, manifest

def token(fid, k, size, ph, mime, name, extras):
    ex = b64(json.dumps(extras, separators=(",", ":")).encode()) if extras else ""
    return "[file](concord://file/v2/%s/%s/%d/%s/%s/%s/%s)" % (
        fid.hex(), b64(k), size, ph.hex(), b64(mime.encode()), b64(name.encode()), ex)

TOKEN_RE = re.compile(r"^\[file\]\(concord://file/v2/([0-9a-f]{64})/([A-Za-z0-9_-]{43})/([1-9][0-9]*)/([0-9a-f]{64})/([A-Za-z0-9_-]+)/([A-Za-z0-9_-]*)/([A-Za-z0-9_-]*)\)$")

def open_file(ct, mf, tok):
    m = TOKEN_RE.match(tok)
    assert m, tok
    fid, k, size, ph = bytes.fromhex(m[1]), unb64(m[2]), int(m[3]), bytes.fromhex(m[4])
    assert hashlib.sha256(mf).digest() == fid, "manifest is not the token's file id"
    assert mf[:len(header(size))] == header(size)
    n = nchunks(size)
    assert len(mf) == 28 + 32 * n and len(ct) == n * (CHUNK + 16)
    aead = ChaCha20Poly1305(hkdf(k, b"concord file v2 chunks"))
    out = bytearray()
    for i in range(n):
        c = ct[i * (CHUNK + 16):(i + 1) * (CHUNK + 16)]
        assert hashlib.sha256(c).digest() == mf[28 + 32 * i:28 + 32 * (i + 1)], "chunk %d hash" % i
        p = aead.decrypt(nonce(i, i == n - 1), c, header(size))
        want = size - i * CHUNK if i == n - 1 else CHUNK
        assert p[want:] == b"\x00" * (CHUNK - want), "padding"
        out += p[:want]
    assert hashlib.sha256(out).digest() == ph, "plaintext hash"
    return bytes(out)

def check(_dir):
    size = 2 * CHUNK + 12345
    k = det("file key", 32)
    plain = bytes((31 * i + 7) % 251 for i in range(size))
    chunks, manifest = seal(k, plain)
    fid = hashlib.sha256(manifest).digest()
    ph = hashlib.sha256(plain).digest()
    got = {
        "fileId": fid.hex(),
        "plainHash": ph.hex(),
        "chunkKey": hkdf(k, b"concord file v2 chunks").hex(),
        "parkId": hkdf(k, b"concord file v2 park id").hex(),
        "readCap": hkdf(k, b"concord file v2 read cap").hex(),
        "manifest": manifest.hex(),
        "chunk0Sha256": hashlib.sha256(chunks[0]).hexdigest(),
        "token": token(fid, k, size, ph, "video/mp4", "holiday.mp4", {"d": 61000, "w": 1920, "h": 1080}),
    }
    want = json.load(open(os.path.join(HERE, "vector.json")))
    for key in want:
        assert got[key] == want[key], "%s differs:\n python %s\n go     %s" % (key, got[key], want[key])
    assert open_file(b"".join(chunks), manifest, got["token"]) == plain
    print("vector.json: recomputed by the python implementation, file id", fid.hex()[:16])

def open_go(d):
    rd = lambda n: open(os.path.join(d, n), "rb").read()
    plain = open_file(rd("go.ct"), rd("go.mf"), rd("go.token").decode())
    print("go.ct: opened by the python implementation,", len(plain), "bytes")

def seal_py(d):
    k = os.urandom(32)
    plain = os.urandom(3 * CHUNK - 5)
    chunks, manifest = seal(k, plain)
    fid = hashlib.sha256(manifest).digest()
    tok = token(fid, k, len(plain), hashlib.sha256(plain).digest(), "image/png", "from python.png", {"w": 4, "h": 3})
    open(os.path.join(d, "py.ct"), "wb").write(b"".join(chunks))
    open(os.path.join(d, "py.mf"), "wb").write(manifest)
    open(os.path.join(d, "py.token"), "w").write(tok)
    print("wrote py.ct, py.mf, py.token")

{"check": check, "open": open_go, "seal": seal_py}[sys.argv[1]](sys.argv[2] if len(sys.argv) > 2 else HERE)
