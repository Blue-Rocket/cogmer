// Whether the signing page may return a passkey's signature to a hosted machine's page that the
// passkey's user handle does not name, as for a passkey the user made on their own computer
// (D-287, a user with a computer of their own can also have a machine hosted). It may when the
// user's chain, fetched from the copy this page's domain keeps (D-309, a user's master key is a passkey for their
// domain's site), carries an operator's certificate (D-357, a hosted machine is marked by a
// certificate from its operator's key) that names that page's exact host name for a machine of
// this user, under an operator the root certified (D-356, the root certifies an operator's
// domain and key for a period). The page checks every signature itself, so it trusts
// nothing the page that sent the user here says, and nothing the copy says that no key signed.

import { Bytes, b64u, unb64u, parseClientData, recordHash } from "./record.js";

// ROOT_KEYS are cogmer's root keys (D-361, cogmer's root is an AWS KMS key and a security key
// kept offline, either of which signs), as rootKeys in cmd/cogmer/operators.go holds them.
export const ROOT_KEYS = ["p256:AnnOKlPCSGGNEV_N-d1Krp7gWMfoYrHrQTC8SJfk7TQG", "p256:Atb_kLbJEXrjMc9bnNS2-C9rr9U8OMVC09QsrJ1wzHSU"];

// CHAINS is where the copy at this page's domain answers with every chain filed under a credential.
const CHAINS = "/chains/";

const NS = "peer-room";
const subtle = crypto.subtle;
const enc = new TextEncoder();
const sha256 = async (b) => new Uint8Array(await subtle.digest("SHA-256", b));

// P-256's prime and the curve's b, to recover a point from its compressed form, which WebCrypto
// does not import.
const P = 2n ** 256n - 2n ** 224n + 2n ** 192n + 2n ** 96n - 1n;
const B = 0x5ac635d8aa3a93e7b3ebbd55769886bc651d06b0cc53b0f63bce3c3e27d2604bn;

function modpow(b, e) {
  let r = 1n;
  for (b %= P; e > 0n; e >>= 1n, b = (b * b) % P) if (e & 1n) r = (r * b) % P;
  return r;
}

// userDomain is the domain a passkey user's identifier names after @ (D-368, a user's identifier
// names the domain their passkey belongs to).
function userDomain(id) {
  const at = id.indexOf("@");
  if (at < 0) throw new Error("a user's identifier names no domain");
  return id.slice(at + 1);
}

function p256Key(id) {
  if (!id.startsWith("p256:")) throw new Error("not a P-256 key");
  const at = id.indexOf("@");
  const c = unb64u(id.slice(5, at < 0 ? undefined : at));
  if (c.length !== 33 || (c[0] !== 2 && c[0] !== 3)) throw new Error("not a compressed P-256 point");
  const x = BigInt("0x" + Array.from(c.subarray(1), (v) => v.toString(16).padStart(2, "0")).join(""));
  let y = modpow((((x * x * x - 3n * x + B) % P) + P) % P, (P + 1n) / 4n);
  if ((y & 1n) !== BigInt(c[0] & 1)) y = P - y;
  const raw = new Uint8Array(65);
  raw[0] = 4;
  raw.set(c.subarray(1), 1);
  for (let i = 64; i >= 33; i--, y >>= 8n) raw[i] = Number(y & 0xffn);
  // WebCrypto refuses a point off the curve, which is what an x with no y gives.
  return subtle.importKey("raw", raw, { name: "ECDSA", namedCurve: "P-256" }, false, ["verify"]);
}

// rawSignature turns the DER signature a passkey gives into the r and s WebCrypto verifies.
function rawSignature(der) {
  if (der[0] !== 0x30 || der[1] !== der.length - 2) throw new Error("not a DER signature");
  const out = new Uint8Array(64);
  let i = 2;
  for (const at of [0, 32]) {
    if (der[i] !== 2) throw new Error("not a DER signature");
    let v = der.subarray(i + 2, i + 2 + der[i + 1]);
    i += 2 + der[i + 1];
    while (v.length > 32 && v[0] === 0) v = v.subarray(1);
    if (v.length > 32) throw new Error("not a P-256 signature");
    out.set(v, at + 32 - v.length);
  }
  return out;
}

// verifyAssertion checks what the daemon's verifyFor checks: that the passkey or root key whose
// key is id signed hash on origin, for site, with the user verified.
async function verifyAssertion(site, origin, id, a, hash) {
  const authData = unb64u(a.authenticatorData);
  const cdj = unb64u(a.clientDataJSON);
  if (authData.length < 37) return false;
  const siteHash = await sha256(enc.encode(site));
  if (siteHash.some((v, i) => authData[i] !== v) || (authData[32] & 0x05) !== 0x05) return false;
  const cd = parseClientData(new TextDecoder().decode(cdj));
  if (cd.type !== "webauthn.get" || cd.challenge !== b64u(hash) || cd.origin !== origin) return false;
  if (cd.crossOrigin === true || cd.topOrigin !== undefined) return false;
  const signed = new Uint8Array(authData.length + 32);
  signed.set(authData);
  signed.set(await sha256(cdj), authData.length);
  return subtle.verify({ name: "ECDSA", hash: "SHA-256" }, await p256Key(id), rawSignature(unb64u(a.signature)), signed);
}

// signedByUser reports whether the passkey of user, a passkey user, signed hash at the signing page of
// the user's own domain, with the user verified, as the daemon's VerifyBy checks, so that a page can
// tell that the user's own passkey made an assertion whatever machine handed it over (D-499, making an
// invitation link takes the user's passkey, which signs the room the link invites to). It is false for
// anything that does not read.
export async function signedByUser(user, a, hash) {
  try {
    const site = userDomain(user);
    return !!a && await verifyAssertion(site, "https://sign." + site, user, a, hash);
  } catch {
    return false;
  }
}

// verifyHosting checks one pair of certificates as Hosting.Verify and LiveAt in
// cmd/cogmer/operators.go do, for user and the public name host, at now. The machine's
// certificate names its operator by domain, and an operator hosts machines only for users of
// its own domain (D-357, a hosted machine is marked by a certificate from its operator's key).
async function verifyHosting(h, user, host, roots, now) {
  const op = h.operator, mc = h.machine;
  if (op.scheme !== 1 || mc.scheme !== 1 || !roots.includes(op.root) || !op.assertion) return false;
  if (mc.operator !== op.domain || mc.user !== user || mc.publicName !== host) return false;
  if (userDomain(user) !== op.domain) return false;
  if (!host.endsWith("." + op.domain)) return false;
  if (!(Date.parse(op.notBefore) <= now && now < Date.parse(op.notAfter))) return false;
  const b = new Bytes();
  b.str(NS + "/operator-cert/v1");
  b.num(op.scheme);
  for (const f of [op.root, op.key, op.domain, op.notBefore, op.notAfter, op.statement || ""]) b.str(f);
  if (!(await verifyAssertion("root.cogmer.ai", "https://root.cogmer.ai", op.root, op.assertion, await sha256(b.done())))) return false;
  if (!op.key.startsWith("ed25519:")) return false;
  const m = new Bytes();
  m.str(NS + "/hosted-machine/v1");
  for (const f of [mc.operator, mc.user, mc.machine, mc.publicName]) m.str(f);
  const key = await subtle.importKey("raw", unb64u(op.key.slice(8)), { name: "Ed25519" }, false, ["verify"]);
  return subtle.verify({ name: "Ed25519" }, key, unb64u(mc.signature), m.done());
}

// certifiedFor reports whether one of the chains filed under the passkey's credential is the
// user's whose key verifies the assertion the passkey just gave over hash, and carries a pair of
// certificates that names host for a machine of that user. A chain another user filed under the
// credential fails the assertion, and a pair that names another user or another name is passed
// over.
export async function certifiedFor(filed, assertion, hash, host, roots = ROOT_KEYS, now = Date.now()) {
  for (const f of Array.isArray(filed) ? filed : []) {
    try {
      const site = userDomain(f.user);
      if (!(await verifyAssertion(site, "https://sign." + site, f.user, assertion, hash))) continue;
      for (const h of f.hosting || []) {
        if (await verifyHosting(h, f.user, host, roots, now)) return true;
      }
    } catch {
      // A chain or pair that cannot be read certifies nothing.
    }
  }
  return false;
}

// hostedPageOfUser fetches the chains filed under credential from the copy this page's domain keeps and
// reports whether they certify the page at address for the user whose passkey gave assertion.
export async function hostedPageOfUser(address, credential, assertion, hash) {
  const res = await fetch(CHAINS + encodeURIComponent(credential), { credentials: "omit" });
  if (!res.ok) return false;
  return certifiedFor(await res.json(), assertion, hash, new URL(address).hostname);
}

// userOfCredential is the user, among the chains the copy this page's domain keeps files under
// credential, whose key verifies the assertion the passkey just gave over hash, or "" when none
// does, so that the page learns which user a passkey is before it signs a record that names the
// user (D-398, a machine is added with the user's passkey alone).
export async function userOfCredential(credential, assertion, hash) {
  let filed;
  try {
    const res = await fetch(CHAINS + encodeURIComponent(credential), { credentials: "omit" });
    if (!res.ok) return "";
    filed = await res.json();
  } catch {
    return "";
  }
  for (const f of Array.isArray(filed) ? filed : []) {
    try {
      const site = userDomain(f.user);
      if (await verifyAssertion(site, "https://sign." + site, f.user, assertion, hash)) return f.user;
    } catch {
      // A chain that cannot be read names nobody.
    }
  }
  return "";
}

// The line an invitation's page shows of where the inviting user's machine runs, before anything
// accepts the invitation, from the records the invitation carries, which this page verifies itself,
// since a colleague new to cogmer has no machine to ask (D-506, a colleague is shown where a newcomer's
// machine runs before admitting them). It is worked out as the daemon's hostLine works it out, except
// that this page holds no list of revoked operators.
export const HOST_SELF = "Self-hosted";
export const HOST_UNKNOWN = "Host unknown";

// custodySignedBy reports whether the custody record c of user's machine carries the assertion of
// user's passkey over its hash, alone or through the first-run or restore record that names the hash,
// and the signature of the machine it names over that hash.
async function custodySignedBy(c, user) {
  if (!c || c.scheme !== 14 || (c.user && c.user !== user) || typeof c.machine !== "string" || !c.machine.startsWith("ed25519:")) return false;
  if (typeof c.signature !== "string" || !c.assertion) return false;
  const h = await recordHash({ scheme: 14, user: c.user || "", machine: c.machine, name: c.name, serial: c.serial, where: c.where });
  const a = c.assertion;
  let over = h;
  if (a.approval) return false;
  if (a.firstRun && a.restore) return false;
  if (a.firstRun) {
    if (a.firstRun.scheme !== 15 || a.firstRun.custody !== b64u(h)) return false;
    over = await recordHash(a.firstRun);
  } else if (a.restore) {
    if (a.restore.scheme !== 16 || a.restore.custody !== b64u(h)) return false;
    over = await recordHash(a.restore);
  }
  const site = userDomain(user);
  if (!(await verifyAssertion(site, "https://sign." + site, user, a, over))) return false;
  const key = await subtle.importKey("raw", unb64u(c.machine.slice(8)), { name: "Ed25519" }, false, ["verify"]);
  return subtle.verify({ name: "Ed25519" }, key, unb64u(c.signature), h);
}

// runsLine is the line shown of user's machine that runs describes: "Hosted by" the operator's domain
// for a pair of certificates that verifies and counts now, "Hosted by" user's own domain for a custody
// record that says hosted with no certificate, HOST_SELF for one that says controlled, and HOST_UNKNOWN
// for anything else, a carried pair that fails among it.
export async function runsLine(user, runs, roots = ROOT_KEYS, now = Date.now()) {
  try {
    const c = runs && runs.c;
    if (!(await custodySignedBy(c, user))) return HOST_UNKNOWN;
    if (runs.o) {
      const name = runs.o.machine && runs.o.machine.publicName;
      if (typeof name !== "string" || runs.o.machine.machine !== c.machine) return HOST_UNKNOWN;
      if (!(await verifyHosting(runs.o, user, name, roots, now))) return HOST_UNKNOWN;
      return "Hosted by " + runs.o.operator.domain;
    }
    if (c.where === "hosted") return "Hosted by " + userDomain(user);
    return c.where === "controlled" ? HOST_SELF : HOST_UNKNOWN;
  } catch {
    return HOST_UNKNOWN;
  }
}
