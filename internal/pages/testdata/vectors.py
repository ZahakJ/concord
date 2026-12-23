#!/usr/bin/env python3
"""Fixed vectors for every derivation in internal/pages (SOCIAL §3.4, §3.6,
§3.7), computed apart from the Go code: HKDF-SHA256 from hmac and hashlib,
Ed25519 from the `cryptography` package. Run from the repo root:

    python3 internal/pages/testdata/vectors.py > internal/pages/testdata/vectors.json

TestDerivationVectors checks the Go code against the JSON.
"""
import hashlib, hmac, json, struct
from cryptography.hazmat.primitives.asymmetric.ed25519 import Ed25519PrivateKey
from cryptography.hazmat.primitives.ciphers.aead import ChaCha20Poly1305
from cryptography.hazmat.primitives.serialization import Encoding, PublicFormat


def hkdf(ikm, salt, info, n):
    prk = hmac.new(salt or b"\0" * 32, ikm, hashlib.sha256).digest()
    out, t, i = b"", b"", 1
    while len(out) < n:
        t = hmac.new(prk, t + info + bytes([i]), hashlib.sha256).digest()
        out += t
        i += 1
    return out[:n]


def info(label, *fields):
    b = label.encode()
    for f in fields:
        b += struct.pack(">I", len(f)) + f
    return b


def kdf(key, n, label, *fields):
    return hkdf(key, b"", info(label, *fields), n)


def pub(seed):
    return Ed25519PrivateKey.from_private_bytes(seed).public_key().public_bytes(Encoding.Raw, PublicFormat.Raw)


def slot(p):
    return hashlib.sha256(p).digest()[:16]


def u32(v):
    return struct.pack(">I", v)


def u64(v):
    return struct.pack(">Q", v)


def hchacha20(key, nonce16):
    def rotl(v, c):
        return ((v << c) & 0xffffffff) | (v >> (32 - c))

    def qr(x, a, b, c, d):
        x[a] = (x[a] + x[b]) & 0xffffffff; x[d] = rotl(x[d] ^ x[a], 16)
        x[c] = (x[c] + x[d]) & 0xffffffff; x[b] = rotl(x[b] ^ x[c], 12)
        x[a] = (x[a] + x[b]) & 0xffffffff; x[d] = rotl(x[d] ^ x[a], 8)
        x[c] = (x[c] + x[d]) & 0xffffffff; x[b] = rotl(x[b] ^ x[c], 7)

    x = list(struct.unpack("<4I", b"expand 32-byte k") + struct.unpack("<8I", key) + struct.unpack("<4I", nonce16))
    for _ in range(10):
        qr(x, 0, 4, 8, 12); qr(x, 1, 5, 9, 13); qr(x, 2, 6, 10, 14); qr(x, 3, 7, 11, 15)
        qr(x, 0, 5, 10, 15); qr(x, 1, 6, 11, 12); qr(x, 2, 7, 8, 13); qr(x, 3, 4, 9, 14)
    return struct.pack("<8I", *(x[0:4] + x[12:16]))


def xseal(key, nonce24, pt, ad):
    """XChaCha20-Poly1305 (draft-irtf-cfrg-xchacha), from HChaCha20 and the
    IETF ChaCha20-Poly1305 of the cryptography package."""
    return ChaCha20Poly1305(hchacha20(key, nonce24[:16])).encrypt(b"\0" * 4 + nonce24[16:], pt, ad)


def removed_hash(entries):
    b = u32(len(entries))
    for cid, ctr in sorted(entries):
        b += cid + u32(ctr)
    return hashlib.sha256(b"concord page removed v1" + b).digest()


def transcript(*parts):
    h = hashlib.sha256()
    for p in parts:
        h.update(u32(len(p)) + p)
    return h.digest()


O = bytes(range(32))
P = bytes(range(32, 64))
ring, e = 2, 7
T = [(b"\x01" * 32, 1), (b"\x02" * 32, 2)]
store = b"store-node-id"
th = removed_hash(T)
th_empty = removed_hash([])
thead = kdf(O, 16, "concord page removed head v1", bytes([ring]), u32(e), th)
S = kdf(O, 32, "concord page ring secret v1", bytes([ring]), u32(e), th)
room_seed = kdf(O, 32, "concord page room sign v1", bytes([ring]), u32(e), th)
door_seed = kdf(O, 32, "concord page door sign v1", bytes([ring]))
door_slot = slot(pub(door_seed))
code_secret = bytes(range(64, 80))
kem, x = b"\x0a" * 32, b"\x0b" * 32
frames = [b"concord page pair v1", b"kid-8byt", bytes([2]), b"s" * 16, b"i" * 16, b"issuer-peer", b"scanner-peer",
          b"E" * 1184, b"X" * 32, b"C" * 1088, b"Y" * 32]
code_key = kdf(code_secret, 32, "concord page code v1")
pair = hkdf(kem + x + code_key, transcript(*frames), b"concord page pair v1", 32)
ver = 5


def members_hash(members):
    """members: (contact id, P), sorted by id; each P enters as HKDF(P, "concord page member key v1")."""
    body = b"".join(c + kdf(p, 32, "concord page member key v1") for c, p in sorted(members, key=lambda m: m[0]))
    return hashlib.sha256(b"concord page members v1" + u32(len(members)) + body).digest()


def members_head(mh):
    return kdf(O, 16, "concord page members head v1", bytes([ring]), u32(e), th, u64(ver), mh)


def build_door(members, expiry, notice, notes):
    """A whole door head (SOCIAL §3.4, §10 "Slice 1 as built"), byte for byte.
    members: (contact id, P) for each contact not shut out."""
    room = slot(pub(room_seed))
    mh = members_hash(members)
    mhead = members_head(mh)
    rows = []
    for _, p in members:
        tag = kdf(p, 8, "concord page row v1", door_slot, u32(e), thead, mhead, u64(ver))
        k = kdf(p, 32, "concord page wrap v1", door_slot, u32(e), thead, mhead, u64(ver))
        rows.append(tag + xseal(k, b"\0" * 24, S + room, b""))
    n = next(c for c in (64, 128, 256, 512) if len(rows) <= c)
    rows += [kdf(O, 72, "concord page filler v1", bytes([ring]), u32(e), th, mh, u64(ver), u32(i)) for i in range(len(rows), n)]
    rows.sort()
    header = pub(door_seed) + u32(e) + thead + mhead + u64(ver) + u32(expiry) + notes
    pt = u32(len(notice)) + notice + b"\0" * (1020 - len(notice))
    nk = kdf(S, 32, "concord page notice v1")
    nonce = kdf(S, 24, "concord page notice nonce v1", hashlib.sha256(header + pt).digest())
    out = header + b"".join(rows) + nonce + xseal(nk, nonce, pt, header)
    sig = Ed25519PrivateKey.from_private_bytes(door_seed).sign(b"concord page door head v1\0" + out)
    return out + sig, nonce


# Contact 01..01 is shut out (counter 1 in T), so it has no row.
# The lower id has the higher pair key, so a sort by key and a sort by id
# give different orders and the vectors pin M's sort key (round 2 finding 4).
door_members = [(b"\x02" * 32, bytes(range(96, 128))), (b"\x03" * 32, P)]
door_notice = b"stores: alpha, beta"
door_bytes, notice_nonce = build_door(door_members, 1234567, door_notice, b"\x33" * 32)
# Slice 4b: the notice's version-1 body (SOCIAL §10, "Slice 4b as built",
# item 1), a list of the owner's stores: version 1 ‖ count 1 ‖ (node length 1
# ‖ node ‖ token key id 32) for each, sorted by node then key id. The first
# node is named twice, with two key ids that share their first 16 bytes; the
# second has no token key (zeros). The door is the one above with this notice.
notice_node_a = bytes([0x00, 0x24, 0x08, 0x01, 0x12, 0x20]) + b"\x71" * 32
notice_node_b = bytes([0x00, 0x24, 0x08, 0x01, 0x12, 0x20]) + b"\x72" * 32
notice_claims = [(notice_node_b, b"\0" * 32), (notice_node_a, b"\x81" * 16 + b"\x82" * 16), (notice_node_a, b"\x81" * 32)]
notice_v1 = bytes([1, len(notice_claims)]) + b"".join(bytes([len(n)]) + n + k for n, k in sorted(notice_claims))
door_v1_bytes, notice_v1_nonce = build_door(door_members, 1234567, notice_v1, b"\x33" * 32)
mhash = members_hash(door_members)
mhead = members_head(mhash)
mhash_empty = members_hash([])


def pad(body, size):
    return struct.pack(">I", len(body)) + body + b"\0" * (size - 4 - len(body))


# A room head (SOCIAL §3.4, §10 item 6), a chunk object and a picture blob,
# with fixed nonces, so the Go code can be checked against them: the layouts,
# labels and associated data of the three sealed objects that have random
# nonces in real use.
room_ver, room_exp = 11, 2000000000
older_name = hashlib.sha256(b"older chunk").digest()
first_json = b'{"items":[{"id":"a","at":1,"text":"hi"}]}'
older_json = b'{"items":[{"id":"b","at":2,"text":"older"}]}'
room_key = kdf(S, 32, "concord page room v1")
room_nonce = b"\x61" * 24
room_header = pub(room_seed) + u32(e) + u64(room_ver) + u32(room_exp)
room_body = bytes([1]) + older_name + first_json
room_ct = xseal(room_key, room_nonce, pad(room_body, 4096 - 152), room_header)
room_signed = room_header + room_nonce + room_ct
room_bytes = room_signed + Ed25519PrivateKey.from_private_bytes(room_seed).sign(b"concord page room head v1\0" + room_signed)
chunk_nonce = b"\x62" * 24
chunk_obj = chunk_nonce + xseal(room_key, chunk_nonce, pad(older_json, 4096 - 40), b"concord page chunk v1\0" + pub(room_seed))
picture_key, picture_nonce, picture_data = b"\x44" * 32, b"\x55" * 24, b"picture"
picture_blob = picture_nonce + xseal(picture_key, picture_nonce, pad(picture_data, 65536 - 40), b"concord page picture v1")


def proof(secret, role, *parts):
    m = hmac.new(secret, role.encode() + b"\0", hashlib.sha256)
    for p in parts:
        m.update(u32(len(p)) + p)
    return m.digest()


proof_parts = (bytes([2]), b"s" * 16, b"i" * 16, b"issuer-peer", b"scanner-peer")

v = {
    "O": O.hex(), "P": P.hex(), "ring": ring, "epoch": e, "store": store.hex(),
    "removed_empty_hash": th_empty.hex(),
    "removed_hash": th.hex(),
    "removed_head": thead.hex(),
    "ring_secret": S.hex(),
    "room_pub": pub(room_seed).hex(),
    "room_slot": slot(pub(room_seed)).hex(),
    "door_pub": pub(door_seed).hex(),
    "door_slot": door_slot.hex(),
    "allocation_pub": pub(kdf(O, 32, "concord page allocation v1", store)).hex(),
    "blob_pub": pub(kdf(O, 32, "concord page blob sign v1")).hex(),
    "owner_pub": pub(kdf(O, 32, "concord page owner sign v1")).hex(),
    "owner_seal": kdf(O, 32, "concord page owner seal v1").hex(),
    "room_key": kdf(S, 32, "concord page room v1").hex(),
    "notice_key": kdf(S, 32, "concord page notice v1").hex(),
    "version": ver,
    "member_key_id": kdf(P, 32, "concord page member key v1").hex(),
    "members_empty_hash": mhash_empty.hex(),
    "members_hash": mhash.hex(),
    "members_head": mhead.hex(),
    "row_tag": kdf(P, 8, "concord page row v1", door_slot, u32(e), thead, mhead, u64(ver)).hex(),
    "row_key": kdf(P, 32, "concord page wrap v1", door_slot, u32(e), thead, mhead, u64(ver)).hex(),
    "filler_0": kdf(O, 72, "concord page filler v1", bytes([ring]), u32(e), th, mhash, u64(ver), u32(0)).hex(),
    "code_secret": code_secret.hex(), "kem": kem.hex(), "x25519": x.hex(),
    "pair_key": pair.hex(),
    "door_expiry": 1234567, "door_notice": door_notice.hex(),
    "door_members": [[c.hex(), p.hex()] for c, p in door_members],
    "notice_nonce": notice_nonce.hex(),
    "door_size": len(door_bytes),
    "door_sha256": hashlib.sha256(door_bytes).hexdigest(),
    "room_version": room_ver, "room_expiry": room_exp,
    "room_older_name": older_name.hex(), "room_first_json": first_json.decode(),
    "room_bytes": room_bytes.hex(),
    "chunk_json": older_json.decode(), "chunk_obj": chunk_obj.hex(), "chunk_name": hashlib.sha256(chunk_obj).hexdigest(),
    "picture_key": picture_key.hex(), "picture_nonce": picture_nonce.hex(), "picture_data": picture_data.hex(),
    "picture_sha256": hashlib.sha256(picture_blob).hexdigest(), "picture_size": len(picture_blob),
    "notice_v1_claims": [[n.hex(), k.hex()] for n, k in notice_claims],
    "notice_v1": notice_v1.hex(),
    "door_v1_sha256": hashlib.sha256(door_v1_bytes).hexdigest(),
    "notice_v1_nonce": notice_v1_nonce.hex(),
    "kid": hashlib.sha256(b"concord-page-code-id\0" + code_secret).digest()[:8].hex(),
    "issuer_proof": proof(code_secret, "concord-page-issuer", *proof_parts).hex(),
    "scanner_proof": proof(code_secret, "concord-page-scanner", *proof_parts).hex(),
}
print(json.dumps(v, indent=1))
