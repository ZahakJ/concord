#!/usr/bin/env python3
"""Second implementation of Concord's mailbox envelope version 2.

Written from the format comment in mbxseal.go, using Python's cryptography
package (OpenSSL's ML-KEM and X25519) and no Concord code.

  python3 -I vector.py check   opens v2_go.hex and recomputes every step
  python3 -I vector.py seal    writes v2_python.hex, sealed to the same
                               fixed recipient, for the Go test to open
"""
import hashlib, os, struct, sys
from cryptography.hazmat.primitives import hashes
from cryptography.hazmat.primitives.kdf.hkdf import HKDF
from cryptography.hazmat.primitives.asymmetric.x25519 import X25519PrivateKey, X25519PublicKey
from cryptography.hazmat.primitives.asymmetric.mlkem import MLKEM768PrivateKey, MLKEM768PublicKey
from cryptography.hazmat.primitives.ciphers.aead import AESGCM
from cryptography.hazmat.primitives import serialization

HERE = os.path.dirname(os.path.abspath(__file__))
LABEL = b"concord mailbox v2"
AD = b"concord mbox v2\x00"
RAW = serialization.Encoding.Raw, serialization.PublicFormat.Raw

def det(label, n):
    return hashlib.sha512(b"concord mbx test vector " + label.encode()).digest()[:n]

def hkdf(ikm, salt, info, n):
    return HKDF(algorithm=hashes.SHA256(), length=n, salt=salt, info=info).derive(ikm)

def transcript(*parts):
    h = hashlib.sha256()
    for p in parts:
        h.update(struct.pack(">I", len(p)) + p)
    return h.digest()

def recipient():
    seed = det("bob account seed", 32)
    x = X25519PrivateKey.from_private_bytes(hkdf(seed, None, b"concord-mbx-enc-v1", 32))
    k = MLKEM768PrivateKey.from_seed_bytes(hkdf(seed, None, b"concord-mbx-mlkem-v1", 64))
    return x, k

def key(ss_kem, ss_x, rx_pub, rk_pub, eph, ct):
    salt = transcript(LABEL, rx_pub, rk_pub, eph, ct)
    return hkdf(ss_kem + ss_x, salt, LABEL, 32)

def check():
    env = bytes.fromhex(open(os.path.join(HERE, "v2_go.hex")).read().strip())
    assert env[0] == 2
    eph, ct, nonce, body = env[1:33], env[33:1121], env[1121:1133], env[1133:]
    assert eph == X25519PrivateKey.from_private_bytes(det("ephemeral", 32)).public_key().public_bytes(*RAW)
    assert nonce == det("nonce", 12)
    x, k = recipient()
    rx_pub = x.public_key().public_bytes(*RAW)
    rk_pub = k.public_key().public_bytes(*RAW)
    assert len(rk_pub) == 1184
    ss_kem = k.decapsulate(ct)
    ss_x = x.exchange(X25519PublicKey.from_public_bytes(eph))
    plain = AESGCM(key(ss_kem, ss_x, rx_pub, rk_pub, eph, ct)).decrypt(nonce, body, AD + env[:1133])
    assert plain == b'{"g":"Z3JvdXA=","c":"Zml4ZWQ="}', plain
    print("v2_go.hex: opened by the python implementation, sha256", hashlib.sha256(env).hexdigest())

def seal():
    x, k = recipient()
    rx_pub = x.public_key().public_bytes(*RAW)
    rk_pub = k.public_key().public_bytes(*RAW)
    e = X25519PrivateKey.generate()
    eph = e.public_key().public_bytes(*RAW)
    ss_kem, ct = MLKEM768PublicKey.from_public_bytes(rk_pub).encapsulate()
    ss_x = e.exchange(X25519PublicKey.from_public_bytes(rx_pub))
    nonce = os.urandom(12)
    header = b"\x02" + eph + ct + nonce
    body = AESGCM(key(ss_kem, ss_x, rx_pub, rk_pub, eph, ct)).encrypt(nonce, b"sealed by the python implementation", AD + header)
    open(os.path.join(HERE, "v2_python.hex"), "w").write((header + body).hex() + "\n")
    print("wrote v2_python.hex")

{"check": check, "seal": seal}[sys.argv[1]]()
