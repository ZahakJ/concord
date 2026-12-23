#!/usr/bin/env python3
"""Fixed vectors for the owner slot's head (SOCIAL §3.9; §10, "Slice 4a as
built"), computed apart from the Go code, with vectors.py's primitives. Run
from the repo root:

    python3 internal/pages/testdata/owner_vectors.py > internal/pages/testdata/owner_vectors.json

TestOwnerVectors checks the Go code against the JSON.
"""
import hashlib, json, os, struct, sys

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import contextlib, io

with contextlib.redirect_stdout(io.StringIO()):
    import vectors as v  # its own print goes nowhere
from cryptography.hazmat.primitives.asymmetric.ed25519 import Ed25519PrivateKey

O = v.O
owner_seed = v.kdf(O, 32, "concord page owner sign v1")
owner_key = v.kdf(O, 32, "concord page owner seal v1")
owner_pub = v.pub(owner_seed)
version, expiry = 9, 2000000100
body = (b'{"card":5,"c":[{"id":"' + b"AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE" +
        b'","p":"' + b"ICEiIyQlJicoKSorLC0uLzAxMjM0NTY3ODk6Ozw9Pj8" + b'","r":3,"m":true}],'
        b'"i":[{"id":"a","r":7},{"id":"b","r":8,"g":true}]}')
nonce = b"\x63" * 24
header = owner_pub + v.u64(version) + v.u32(expiry)
overhead = 44 + 24 + 16 + 64
ct = v.xseal(owner_key, nonce, v.pad(body, 4096 - overhead), header)
signed = header + nonce + ct
head = signed + Ed25519PrivateKey.from_private_bytes(owner_seed).sign(b"concord page owner head v1\0" + signed)
assert len(head) == 4096

print(json.dumps({
    "O": O.hex(),
    "owner_pub": owner_pub.hex(),
    "owner_slot": v.slot(owner_pub).hex(),
    "owner_seal": owner_key.hex(),
    "version": version, "expiry": expiry,
    "nonce": nonce.hex(),
    "body_json": body.decode(),
    "head_size": len(head),
    "head": head.hex(),
    "head_sha256": hashlib.sha256(head).hexdigest(),
}, indent=1))
