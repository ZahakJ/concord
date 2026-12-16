#!/usr/bin/env python3
"""Second implementation of Concord's post-quantum welcome seal.

Written from the format comment in pqwelcome.go, using Python's cryptography
package (OpenSSL's ML-KEM and X25519) and no Concord code.

  python3 -I vector.py check   opens seal_go.hex and recomputes every step
  python3 -I vector.py seal    writes seal_python.hex, sealed to the same
                               fixed offer, for the Go test to open
"""
import hashlib, os, struct, sys
from cryptography.hazmat.primitives import hashes
from cryptography.hazmat.primitives.kdf.hkdf import HKDF
from cryptography.hazmat.primitives.asymmetric.x25519 import X25519PrivateKey, X25519PublicKey
from cryptography.hazmat.primitives.asymmetric.mlkem import MLKEM768PrivateKey, MLKEM768PublicKey
from cryptography.hazmat.primitives.ciphers.aead import AESGCM
from cryptography.hazmat.primitives import serialization

HERE = os.path.dirname(os.path.abspath(__file__))
LABEL = b"concord pq welcome v1"
AD = b"concord pqw v1\x00"
RAW = serialization.Encoding.Raw, serialization.PublicFormat.Raw
GROUP = b"group id of the vector"
KEYPACKAGE = b"the joiner's key package, whole"

def det(label, n):
    return hashlib.sha512(b"concord pqw test vector " + label.encode()).digest()[:n]

def hkdf(ikm, salt, info, n):
    return HKDF(algorithm=hashes.SHA256(), length=n, salt=salt, info=info).derive(ikm)

def transcript(*parts):
    h = hashlib.sha256()
    for p in parts:
        h.update(struct.pack(">I", len(p)) + p)
    return h.digest()

def joiner():
    x = X25519PrivateKey.from_private_bytes(det("joiner x25519", 32))
    k = MLKEM768PrivateKey.from_seed_bytes(det("joiner mlkem", 64))
    return x, k

def offer(x, k):
    return b"\x01" + x.public_key().public_bytes(*RAW) + k.public_key().public_bytes(*RAW)

def key(o, eph, ct, ss_kem, ss_x):
    salt = transcript(LABEL, GROUP, hashlib.sha256(KEYPACKAGE).digest(), o[1:33], o[33:], eph, ct)
    return hkdf(ss_kem + ss_x, salt, LABEL, 32)

def check():
    x, k = joiner()
    o = offer(x, k)
    with open(os.path.join(HERE, "offer_go.hex")) as f:
        assert bytes.fromhex(f.read().strip()) == o, "offer differs"
    with open(os.path.join(HERE, "seal_go.hex")) as f:
        s = bytes.fromhex(f.read().strip())
    assert len(s) == 1190 and s[0] == 1
    eph, ct, nonce, body = s[1:33], s[33:1121], s[1121:1133], s[1133:]
    ss_x = x.exchange(X25519PublicKey.from_public_bytes(eph))
    ss_kem = k.decapsulate(ct)
    plain = AESGCM(key(o, eph, ct, ss_kem, ss_x)).decrypt(nonce, body, AD + s[:1133])
    epoch, flags, secret = struct.unpack(">QB", plain[:9]) + (plain[9:],)
    assert (epoch, flags, secret) == (7, 1, det("resumption secret", 32)), "content differs"
    print("seal_go.hex opens: epoch", epoch, "flags", flags)

def seal():
    x, k = joiner()
    o = offer(x, k)
    e = X25519PrivateKey.generate()
    eph = e.public_key().public_bytes(*RAW)
    ss_kem, ct = MLKEM768PublicKey.from_public_bytes(o[33:]).encapsulate()
    ss_x = e.exchange(X25519PublicKey.from_public_bytes(o[1:33]))
    nonce = os.urandom(12)
    header = b"\x01" + eph + ct + nonce
    plain = struct.pack(">QB", 9, 0) + det("python secret", 32)
    s = header + AESGCM(key(o, eph, ct, ss_kem, ss_x)).encrypt(nonce, plain, AD + header)
    with open(os.path.join(HERE, "seal_python.hex"), "w") as f:
        f.write(s.hex() + "\n")
    print("wrote seal_python.hex,", len(s), "bytes")

if __name__ == "__main__":
    {"check": check, "seal": seal}[sys.argv[1]]()
