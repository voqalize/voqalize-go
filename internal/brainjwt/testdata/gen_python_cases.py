"""Regenerate python_cases.json: tokens, keys and verdicts from the Python SDK.

    parity/.venv/bin/python internal/brainjwt/testdata/gen_python_cases.py

(make parity-python builds the venv.) Every key here is generated fresh, for
tests only; none is a Voqalize key. The verdicts are the Python SDK's own
(voqalize.sdk.session.verify_token and key_id, PyJWT underneath) at a frozen
instant; TestPythonCases checks Go's Verify and KeyID against them, without
needing Python.

A case Go deliberately decides differently carries "go_differs": the reason,
and Go's verdict is then the opposite one. Every such case is Go refusing what
Python accepts, never the other way.
"""

from __future__ import annotations

import base64
import hashlib
import hmac
import json
import pathlib
import sys

sys.path.insert(0, str(pathlib.Path(__file__).parent))

from cryptography.hazmat.primitives import hashes  # noqa: E402
from cryptography.hazmat.primitives import serialization as s  # noqa: E402
from cryptography.hazmat.primitives.asymmetric import ec, rsa  # noqa: E402
from jwt.algorithms import RSAAlgorithm  # noqa: E402
from pyjwt_common import b64, craft, key_id, mint_at, verify_at  # noqa: E402

OUT = pathlib.Path(__file__).parent / "python_cases.json"

NOW = 1765700000.25  # a frozen instant with a fraction
NOW0 = 1765700000.0  # one exactly on a second
SID = "3f2c9a4e-6b1d-4c8e-9a7f-2d5e8b1c0a93"
AGENT = "agent_01TestAgent"


def gen(bits=2048):
    if bits >= 1024:
        return rsa.generate_private_key(public_exponent=65537, key_size=bits)
    # cryptography refuses to generate a key this small; PyJWT still verifies
    # with one. Build it from two random primes.
    import secrets

    def prime(nbits):
        while True:
            n = secrets.randbits(nbits) | (1 << (nbits - 1)) | 1
            if n % 65537 != 1 and all(pow(a, n - 1, n) == 1 for a in (2, 3, 5, 7, 11, 13, 17, 19, 23, 29, 31, 37)):
                return n

    e = 65537
    p, q = prime(bits // 2), prime(bits // 2)
    d = pow(e, -1, (p - 1) * (q - 1))
    return rsa.RSAPrivateNumbers(
        p, q, d, rsa.rsa_crt_dmp1(d, p), rsa.rsa_crt_dmq1(d, q), rsa.rsa_crt_iqmp(p, q),
        rsa.RSAPublicNumbers(e, p * q),
    ).private_key()


def spki(k):
    return k.public_key().public_bytes(s.Encoding.PEM, s.PublicFormat.SubjectPublicKeyInfo).decode()


def p8(k):
    return k.private_bytes(s.Encoding.PEM, s.PrivateFormat.PKCS8, s.NoEncryption()).decode()


A, B, C, D = gen(), gen(), gen(), gen(512)
keys = {
    "A": {"private_pem": p8(A), "public_pem": spki(A)},
    "B": {"private_pem": p8(B), "public_pem": spki(B)},
    "C": {"private_pem": p8(C), "public_pem": spki(C)},
    "D512": {"private_pem": p8(D), "public_pem": spki(D)},
}
PUB = {n: v["public_pem"] for n, v in keys.items()}


def claims(**over):
    c = {
        "iss": "pygato",
        "aud": "brain",
        "sub": SID,
        "kind": "pygato",
        "agent_id": AGENT,
        "organization_id": "organization_conformance",
        "iat": int(NOW) - 10,
        "exp": int(NOW) + 60,
    }
    for k, v in over.items():
        if v is DROP:
            c.pop(k, None)
        else:
            c[k] = v
    return c


DROP = object()


def hdr(key=A, **over):
    h = {"alg": "RS256", "kid": key_id(spki(key)), "typ": "JWT"}
    for k, v in over.items():
        if v is DROP:
            h.pop(k, None)
        else:
            h[k] = v
    return h


def tok(payload=None, header=None, key=A, **kw):
    return craft(header if header is not None else hdr(key), payload if payload is not None else claims(), key, **kw)


cases = []


def cj(c) -> bytes:
    return json.dumps(c, separators=(",", ":")).encode()


def case(name, token, keys_=("A",), sid=SID, now=NOW, go_differs=None):
    ks = [PUB[k] if k in PUB else k for k in keys_]
    got = verify_at(now, token, sid, ks)
    entry = {
        "name": name,
        "token": token,
        "session_id": sid,
        "keys": ks,
        "now": now,
        "python_accepts": got is not None,
        "claims": got,
    }
    if go_differs:
        entry["go_differs"] = go_differs
        entry["claims"] = None  # may hold NaN, which is not JSON
    cases.append(entry)


good = tok()
head, body, sig = good.split(".")

# Accepted shapes.
case("valid", good)
case("valid via conformance _mint", mint_at(NOW, p8(A).encode(), SID, AGENT, "organization_conformance", 60))
case("Bearer prefix", "Bearer " + good)
case("bearer lower case", "bearer " + good)
case("BEARER with padding spaces", "BEARER    " + good + "  \t")
case("Bearer then unicode space", "Bearer  " + good + " ")
case("no kid", tok(header=hdr(kid=DROP)))
case("empty kid", tok(header=hdr(kid="")))
case("kid names no key we hold", tok(header=hdr(kid="0123456789abcdef")))
case("kid of B, signed by A", tok(header=hdr(B)), ("A", "B"))
case("signed by B, keys A then B", tok(key=B), ("A", "B"))
case("signed by A, kid A, keys B then A", good, ("B", "A"))
case("signed by A, garbage keys first", good, ("", "  ", "not a key", "A"))
case("no typ header", tok(header=hdr(typ=DROP)))
case("aud list holding brain", tok(claims(aud=["other", "brain"])))
case("exp a float", tok(claims(exp=NOW + 60.7)))
case("exp a decimal string", tok(claims(exp=str(int(NOW) + 60))))
case("exp a string with underscores and spaces", tok(claims(exp=" 1_765_700_100 ")))
case("exp a huge int", tok(claims(exp=10**30)))
case("exp 1e10 float", tok(claims(exp=1e10)))
case("jti a string", tok(claims(jti="j1")))
case("no agent_id", tok(claims(agent_id=DROP)))
case("non-string agent_id", tok(claims(agent_id=42)))
case("unicode agent and extra nested claims", tok(claims(agent_id="agent_é😀", extra={"a": [1, 2.5, None, True], "b": "x"})))
case("crit b64 with b64 true", tok(header=hdr(crit=["b64"], b64=True)))
case("duplicate exp, last one valid", craft(json.dumps(hdr()).encode(),
     json.dumps(claims()).encode()[:-1] + b',"exp":1765699000,"exp":1765700100}', A))
case("payload with UTF-8 BOM", craft(hdr(), b"\xef\xbb\xbf" + json.dumps(claims()).encode(), A))
case("padded signature segment", f"{head}.{body}.{sig}{'=' * (-len(sig) % 4)}")
case("padded header segment (the signature covers it unpadded)", f"{head}{'=' * (-len(head) % 4)}.{body}.{sig}"
     if len(head) % 4 else f"{head}.{body}=.{sig}")
case("iat absent", tok(claims(iat=DROP)))
case("iat null-free nbf in past", tok(claims(nbf=int(NOW) - 5)))
case("ssh-rsa key", good, (A.public_key().public_bytes(s.Encoding.OpenSSH, s.PublicFormat.OpenSSH).decode(),))
case("private key PEM as the key", good, (p8(A),))

# Time, at an instant exactly on a second (no leeway anywhere).
case("exp == now (on a second)", tok(claims(exp=int(NOW0))), now=NOW0)
case("exp == now + 1", tok(claims(exp=int(NOW0) + 1)), now=NOW0)
case("nbf == now", tok(claims(nbf=int(NOW0))), now=NOW0)
case("nbf == now + 1", tok(claims(nbf=int(NOW0) + 1)), now=NOW0)
case("iat == now", tok(claims(iat=int(NOW0))), now=NOW0)
case("iat == now + 1", tok(claims(iat=int(NOW0) + 1)), now=NOW0)
case("exp floor(now) with a fraction", tok(claims(exp=int(NOW))))
case("exp float just past now", tok(claims(exp=NOW + 0.5)))
case("exp float truncating to now", tok(claims(exp=int(NOW) + 0.9)))

# Rejected: claims.
case("expired", tok(claims(exp=int(NOW) - 1)))
case("exp missing", tok(claims(exp=DROP)))
case("exp null", tok(claims(exp=None)))
case("exp true", tok(claims(exp=True)))
case("exp a list", tok(claims(exp=[1765700100])))
case("exp a decimal-point string", tok(claims(exp="1765700100.0")))
case("exp 1e400", craft(hdr(), cj(claims()).replace(b'"exp":1765700060', b'"exp":1e400'), A))
case("exp with 5000 digits", craft(hdr(), cj(claims()).replace(b'"exp":1765700060', b'"exp":' + b"9" * 5000), A))
case("iat null", tok(claims(iat=None)))
case("iat not a number", tok(claims(iat="soon")))
case("iat in the future", tok(claims(iat=int(NOW) + 30)))
case("nbf null", tok(claims(nbf=None)))
case("nbf in the future", tok(claims(nbf=int(NOW) + 30)))
case("wrong aud", tok(claims(aud="other")))
case("aud missing", tok(claims(aud=DROP)))
case("aud empty string", tok(claims(aud="")))
case("aud empty list", tok(claims(aud=[])))
case("aud zero", tok(claims(aud=0)))
case("aud an object", tok(claims(aud={"brain": 1})))
case("aud list with a non-string", tok(claims(aud=["brain", 1])))
case("wrong iss", tok(claims(iss="voqalize")))
case("iss missing", tok(claims(iss=DROP)))
case("iss a number", tok(claims(iss=1)))
case("sub mismatch", tok(claims(sub="another-session")))
case("sub missing", tok(claims(sub=DROP)))
case("sub a number", tok(claims(sub=5)))
case("sub null", tok(claims(sub=None)))
case("jti a number", tok(claims(jti=5)))
case("empty session id, sub missing", tok(claims(sub=DROP)), sid="")
case("payload an array", craft(hdr(), b"[1,2]", A))
case("payload trailing garbage", craft(hdr(), json.dumps(claims()).encode() + b"x", A))
case("payload invalid UTF-8", craft(hdr(), json.dumps(claims(extra="Z")).encode().replace(b'"Z"', b'"\xff"'), A))
case("payload NaN in an extra claim", craft(hdr(), json.dumps(claims(extra=float("nan"))).encode(), A),
     go_differs="Go's JSON reader refuses NaN/Infinity; Voqalize never signs them")
case("payload lone surrogate in an extra claim", craft(hdr(), json.dumps(claims(extra="\ud800")).encode(), A),
     go_differs="Go refuses a lone surrogate escape rather than rewrite it")

# Rejected: algorithm and header.
unsigned = f"{b64(json.dumps({'alg': 'none', 'typ': 'JWT'}).encode())}.{body}."
case("alg none, no signature", unsigned)
case("alg none, A's signature", f"{b64(json.dumps({'alg': 'none'}).encode())}.{body}.{sig}")
hs_head = b64(json.dumps({"alg": "HS256", "typ": "JWT", "kid": key_id(PUB["A"])}).encode())
hs_sig = b64(hmac.new(PUB["A"].encode(), f"{hs_head}.{body}".encode(), hashlib.sha256).digest())
case("HS256 with the public PEM as secret", f"{hs_head}.{body}.{hs_sig}")
case("RS512 properly signed", tok(header=hdr(alg="RS512"), hash_alg=hashes.SHA512))
case("alg rs256 lower case", tok(header=hdr(alg="rs256")))
case("alg missing", tok(header=hdr(alg=DROP)))
case("alg a list", tok(header=hdr(alg=["RS256"])))
case("alg null", tok(header=hdr(alg=None)))
case("kid a number", tok(header=hdr(kid=123)))
case("crit unknown extension", tok(header=hdr(crit=["exp"])))
case("crit b64 without b64", tok(header=hdr(crit=["b64"])))
case("crit empty", tok(header=hdr(crit=[])))
case("crit not a list", tok(header=hdr(crit="b64")))
case("b64 false", tok(header=hdr(b64=False, crit=["b64"])))
case("header an array", craft(b'["RS256"]', claims(), A))

# Rejected: signature and framing.
raw_sig = base64.urlsafe_b64decode(sig + "==")
flipped = bytes([raw_sig[0] ^ 1]) + raw_sig[1:]
case("tampered signature", f"{head}.{body}.{b64(flipped)}")
tampered_body = b64(json.dumps(claims(agent_id="agent_evil")).encode())
case("tampered payload", f"{head}.{tampered_body}.{sig}")
case("signed by an untrusted key", tok(key=C))
case("signed by C, keys C absent", tok(key=C), ("A", "B"))
case("empty signature", f"{head}.{body}.")
case("signature with one extra zero byte", f"{head}.{body}.{b64(b'\x00' + raw_sig)}")
for i in range(5000):
    t = tok(claims(n=i))
    h2, p2, s2 = t.split(".")
    r2 = base64.urlsafe_b64decode(s2 + "==")
    if r2[0] == 0:
        case("signature with its leading zero byte dropped", f"{h2}.{p2}.{b64(r2[1:])}")
        break
URL64 = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"
case("non-canonical last character", f"{head}.{body}.{sig[:-1]}{URL64[URL64.index(sig[-1]) | 1]}")
case("three padding characters", f"{head}===.{body}.{sig}")
case("signature padding one short", f"{head}.{body}.{sig}" + "=" * (3 - len(sig) % 4))
case("standard base64 characters", f"{head}.{body}.{sig.replace('-', '+').replace('_', '/')}" if ("-" in sig or "_" in sig) else f"{head}.{body}.{sig}+")
case("newline inside a segment", f"{head}.{body[:10]}\n{body[10:]}.{sig}")
case("two segments", f"{head}.{body}")
case("four segments", f"{head}.{body}.{sig}.{sig}")
case("empty token", "")
case("whitespace token", "   ")
case("bare token with surrounding space", f" {good} ")
case("Bearer with a tab", "Bearer\t" + good)
case("space before Bearer", " Bearer " + good)
case("Bearer and nothing", "Bearer ")
case("no keys", good, ())
case("512-bit signer", tok(key=D), ("D512",),
     go_differs="Go's crypto/rsa refuses keys under 1024 bits; PyJWT only warns")

# Key forms: does each load for verification (a valid A token verifies), and
# what kid does key_id give it?
pa = PUB["A"]
lines = pa.split("\n")
body64 = "".join(lines[1:-2])
ssh = A.public_key().public_bytes(s.Encoding.OpenSSH, s.PublicFormat.OpenSSH).decode()
ssh_b = ssh.split(" ")[1]
ssh_raw = base64.b64decode(ssh_b)
pk1 = A.public_key().public_bytes(s.Encoding.PEM, s.PublicFormat.PKCS1).decode()
p1 = A.private_bytes(s.Encoding.PEM, s.PrivateFormat.TraditionalOpenSSL, s.NoEncryption()).decode()
enc_p1 = A.private_bytes(s.Encoding.PEM, s.PrivateFormat.TraditionalOpenSSL, s.BestAvailableEncryption(b"pw")).decode()
enc_p8 = A.private_bytes(s.Encoding.PEM, s.PrivateFormat.PKCS8, s.BestAvailableEncryption(b"pw")).decode()
ecp = ec.generate_private_key(ec.SECP256R1())
ec_pub = ecp.public_key().public_bytes(s.Encoding.PEM, s.PublicFormat.SubjectPublicKeyInfo).decode()
ec_body = "".join(ec_pub.split("\n")[1:-2])
ec_priv = ecp.private_bytes(s.Encoding.PEM, s.PrivateFormat.PKCS8, s.NoEncryption()).decode()
ec_trad = ecp.private_bytes(s.Encoding.PEM, s.PrivateFormat.TraditionalOpenSSL, s.NoEncryption()).decode()
forms = {
    "spki": pa,
    "pkcs1 public": pk1,
    "pkcs8 private": p8(A),
    "pkcs1 private": p1,
    "encrypted pkcs1 private": enc_p1,
    "encrypted pkcs8 private": enc_p8,
    "ssh-rsa": ssh,
    "ssh-rsa with comment": ssh + " me@host\n",
    "ssh-rsa tab separated": ssh.replace(" ", "\t"),
    "ssh-rsa two spaces": ssh.replace(" ", "  "),
    "ssh-rsa newline separated": ssh.replace(" ", "\n"),
    "ssh-rsa junk in base64": "ssh-rsa " + ssh_b[:10] + "*." + ssh_b[10:],
    "ssh-rsa extra padding": "ssh-rsa " + ssh_b + "==",
    "ssh-rsa pad in the middle": "ssh-rsa " + ssh_b[:8] + "=" + ssh_b[8:],
    "ssh-rsa truncated by one": "ssh-rsa " + ssh_b[:-1],
    "ssh-rsa truncated by two": "ssh-rsa " + ssh_b[:-2],
    "ssh-rsa trailing data": "ssh-rsa " + base64.b64encode(ssh_raw + b"\x00\x00\x00\x01Z").decode(),
    "ssh-rsa wrong inner type": "ssh-rsa " + base64.b64encode(b"\x00\x00\x00\x07ssh-dss" + ssh_raw[11:]).decode(),
    "ssh-rsa bad line then PEM": "ssh-rsa\n" + pa,
    "ssh-rsax": "ssh-rsax " + ssh_b,
    "ssh-dss prefix": "ssh-dss " + ssh_b,
    "leading space before ssh-rsa": " " + ssh,
    "leading blank lines": "\n  \n" + pa,
    "leading spaces on BEGIN": "  " + pa,
    "leading text line": "hello\n" + pa,
    "leading text same line": "hello" + pa,
    "trailing text": pa + "\nhello\n",
    "CRLF": pa.replace("\n", "\r\n"),
    "no final newline": pa.rstrip("\n"),
    "base64 on one line": f"{lines[0]}\n{body64}\n{lines[-2]}\n",
    "everything on one line": f"{lines[0]}{body64}{lines[-2]}",
    "indented": "\n".join("  " + ln for ln in lines),
    "tab in base64": pa.replace("\nMII", "\n\tMII"),
    "space in base64": pa[:40] + " " + pa[40:],
    "nbsp in base64": pa.replace("\nMII", "\n MII"),
    "em space in base64": pa.replace("\nMII", "\n MII"),
    "vertical tab in base64": pa.replace("\nMII", "\n\x0bMII"),
    "x1c in base64": pa.replace("\nMII", "\n\x1cMII"),
    "star in base64": pa.replace("\nMII", "\nM*II"),
    "extra padding": pa.replace("\n-----END", "==\n-----END"),
    "header line": lines[0] + "\nFoo: bar\n\n" + "\n".join(lines[1:]),
    "header line without colon": lines[0] + "\nFoo bar\n\n" + "\n".join(lines[1:]),
    "blank line inside": "\n".join(lines[:3]) + "\n\n" + "\n".join(lines[3:]),
    "blank line before END": pa.replace("\n-----END", "\n\n-----END"),
    "six dashes": "-" + pa,
    "space before closing dashes": pa.replace("BEGIN PUBLIC KEY-----", "BEGIN PUBLIC KEY -----"),
    "END label differs": pa.replace("END PUBLIC KEY", "END RSA PUBLIC KEY"),
    "lower-case label": pa.replace("PUBLIC KEY", "public key"),
    "CERTIFICATE label": pa.replace("PUBLIC KEY", "CERTIFICATE"),
    "unknown block first": "-----BEGIN FOO-----\nAAAA\n-----END FOO-----\n" + pa,
    "A then B": pa + PUB["B"],
    "B then A": PUB["B"] + pa,
    "public A then private B": pa + p8(B),
    "private B then public A": p8(B) + pa,
    "B": PUB["B"],
    "B private": p8(B),
    "EC public": ec_pub,
    "EC public missing padding": f"-----BEGIN PUBLIC KEY-----\n{ec_body.rstrip('=')}\n-----END PUBLIC KEY-----\n",
    "EC public short padding": f"-----BEGIN PUBLIC KEY-----\n{ec_body[:-1]}\n-----END PUBLIC KEY-----\n",
    "EC private": ec_priv,
    "EC private traditional": ec_trad,
    "public A then encrypted private B": pa + enc_p8,
    "public A then malformed block then private B": pa + "-----BEGIN X-----\nAA\n-----END Y-----\n" + p8(B),
    "public A then undecodable private block": pa + "-----BEGIN PRIVATE KEY-----\nAAAA\n-----END PRIVATE KEY-----\n",
    "public A then EC private": pa + ec_priv,
    "empty": "",
    "whitespace": "   \n",
}
alg = RSAAlgorithm(RSAAlgorithm.SHA256)
PRIVATE_FALLBACK = ("Go refuses any text holding a private-key block; Python falls back to the "
                    "first (public) block when the private one does not decode or another block is malformed")
form_differs = {
    "public A then undecodable private block": PRIVATE_FALLBACK,
    "public A then malformed block then private B": PRIVATE_FALLBACK,
}
key_forms = []
for name, pem in forms.items():
    entry = {
        "name": name,
        "pem": pem,
        "kid": key_id(pem),
        "verifies_A": verify_at(NOW, good, SID, [pem]) is not None,
    }
    if name in form_differs:
        entry["go_differs"] = form_differs[name]
    key_forms.append(entry)

mint_cases = []


def cj(c) -> bytes:
    return json.dumps(c, separators=(",", ":")).encode()
for i, (sid, agent, org, ttl, now) in enumerate([
    (SID, AGENT, "organization_conformance", 60, NOW),
    ("not-a-uuid", "", "", 1, NOW0),
    ("sid \"quoted\" \\ back\nline\t\x01\x7f", "agent_é😀 ", "org/ü", 3600, 1700000000.999999),
]):
    mint_cases.append({
        "private_pem": p8(A) if i != 1 else p1,
        "session_id": sid,
        "agent_id": agent,
        "organization_id": org,
        "ttl_seconds": ttl,
        "now": now,
        "token": mint_at(now, (p8(A) if i != 1 else p1).encode(), sid, agent, org, ttl),
    })

OUT.write_text(json.dumps({
    "comment": "Generated by gen_python_cases.py from the Python SDK; test keys only.",
    "keys": keys,
    "cases": cases,
    "key_forms": key_forms,
    "mint": mint_cases,
}, indent=1, ensure_ascii=True) + "\n")
print(f"wrote {OUT}: {len(cases)} cases, {len(key_forms)} key forms, {len(mint_cases)} mints")
