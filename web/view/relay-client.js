// A page's connection to a machine through cogmer's relay (D-341, a page uses the same relay and
// dial, with a Noise handshake to the machine key's X25519 form). It dials the machine's key with
// the noise1 protocol, runs Noise_NK_25519_AESGCM_SHA256 to the X25519 form of the key the link
// names, and returns a connection with read() and write() that carries the page's lines, as the
// view's ViewConn reads any connection. WebCrypto and no library. The machine's side is
// cmd/cogmer/noise.go, and relay-client.test.mjs runs this module against it.

const NAME = 'Noise_NK_25519_AESGCM_SHA256';
// The prologue binds the handshake to a page's use of the machine key and to this protocol's version,
// as noisePrologue in noise.go does.
const PROLOGUE = 'cogmer/page/noise1';
// A Noise message is at most 65535 bytes, and the tag takes 16.
const MAX_MESSAGE = 65535;
const MAX_PLAIN = MAX_MESSAGE - 16;
// Noise reserves the last nonce, so a direction that reaches it has sent all it can.
const LAST_NONCE = (1n << 64n) - 1n;
const subtle = globalThis.crypto.subtle;

const cat = (...parts) => {
  const out = new Uint8Array(parts.reduce((n, p) => n + p.length, 0));
  let i = 0;
  for (const p of parts) { out.set(p, i); i += p.length; }
  return out;
};
const sha256 = async d => new Uint8Array(await subtle.digest('SHA-256', d));
const hmac = async (k, d) => new Uint8Array(await subtle.sign('HMAC',
  await subtle.importKey('raw', k, { name: 'HMAC', hash: 'SHA-256' }, false, ['sign']), d));
async function hkdf2(ck, ikm) {
  const t = await hmac(ck, ikm);
  const a = await hmac(t, Uint8Array.of(1));
  const b = await hmac(t, cat(a, Uint8Array.of(2)));
  return [a, b];
}
const nonce = n => { const b = new Uint8Array(12); new DataView(b.buffer).setBigUint64(4, n); return b; };
const aesKey = k => subtle.importKey('raw', k, 'AES-GCM', false, ['encrypt', 'decrypt']);
async function seal(k, n, ad, p) {
  return new Uint8Array(await subtle.encrypt({ name: 'AES-GCM', iv: nonce(n), additionalData: ad }, k, p));
}
async function open(k, n, ad, c) {
  return new Uint8Array(await subtle.decrypt({ name: 'AES-GCM', iv: nonce(n), additionalData: ad }, k, c));
}

// The link names a machine by its Ed25519 public key, and the handshake is to that key's X25519
// form, u = (1 + y) / (1 - y) mod 2^255 - 19, where y is the Edwards point's y coordinate. A key no
// machine can have is refused: a y of p or more, a y with no point on the curve, and a point of
// small order, whose Diffie-Hellman anybody can compute. Everything here is public, so arithmetic
// that takes variable time is fine.
const P = (1n << 255n) - 19n;
const modpow = (b, e) => { let r = 1n; b %= P; while (e > 0n) { if (e & 1n) r = r * b % P; b = b * b % P; e >>= 1n; } return r; };
const inv = b => modpow(b, P - 2n);
const littleEndian = bytes => { let v = 0n; for (let i = bytes.length - 1; i >= 0; i--) v = (v << 8n) | BigInt(bytes[i]); return v; };
const fromHex = s => Uint8Array.from(s.match(/../g), b => parseInt(b, 16));
// d of the Edwards curve, -121665 / 121666.
const D = (P - 121665n) * inv(121666n) % P;
// The X25519 forms of the points of small order: 0, 1 and p - 1, and the two of order 8.
const SMALL_ORDER = new Set([0n, 1n, P - 1n,
  littleEndian(fromHex('e0eb7a7c3b41b8ae1656e3faf19fc46ada098deb9c32b1fd866205165f49b800')),
  littleEndian(fromHex('5f9c95bca3508c24b1d0b1559c83ef5b04445cc4581c8e86d8224eddd09f1157'))]);
export function x25519FromEd25519(pub) {
  if (pub.length !== 32) throw new Error('a machine key is 32 bytes');
  const y = littleEndian(Uint8Array.from(pub, (b, i) => i === 31 ? b & 0x7f : b));
  if (y >= P) throw new Error('the machine key is not a canonical encoding');
  // x^2 = (y^2 - 1) / (d y^2 + 1), which has a root only when it is zero or a square, that is,
  // when its Legendre symbol is not -1.
  const y2 = y * y % P;
  const x2 = (y2 - 1n + P) * inv((D * y2 + 1n) % P) % P;
  if (modpow(x2, (P - 1n) / 2n) === P - 1n) throw new Error('the machine key is not a point on the curve');
  const u = (1n + y) * inv((1n - y + P) % P) % P;
  if (SMALL_ORDER.has(u)) throw new Error('the machine key is a point of small order');
  const out = new Uint8Array(32);
  let v = u;
  for (let i = 0; i < 32; i++) { out[i] = Number(v & 0xffn); v >>= 8n; }
  return out;
}

// fromBase64url reads a key as a relay address writes it.
export function fromBase64url(s) {
  s = s.replace(/-/g, '+').replace(/_/g, '/');
  while (s.length % 4) s += '=';
  return Uint8Array.from(atob(s), c => c.charCodeAt(0));
}

// supported says whether this browser's WebCrypto has X25519, which the handshake needs.
export async function supported() {
  try { await subtle.generateKey({ name: 'X25519' }, true, ['deriveBits']); return true; } catch { return false; }
}

// dialURL is where a page dials the machine whose key is given, at the relay whose base URL is given.
export function dialURL(relay, key) {
  return relay.replace(/\/+$/, '') + '/dial?' + new URLSearchParams({ key, proto: 'noise1' });
}

// dial opens a session with the machine whose key, in base64url, the link names, through the relay
// at relay, such as wss://relay.cogmer.ai. It resolves once the handshake is complete, and rejects
// when the relay refuses the dial, which it does at once for a machine that is not connected, or when
// the machine does not hold the key. The connection's read() resolves to the next bytes, or to null
// once the connection is closed, and write() sends bytes.
export function dial(relay, key, opts = {}) {
  return connect(dialURL(relay, key), key, opts);
}

// RefusedError is a connection refused before the handshake began: the WebSocket did not open, as
// when the relay has no machine at the key or whatever stands in front of a stopped machine refuses
// it. A hosted page takes it to mean that its machine is asleep.
export class RefusedError extends Error {}

// HandshakeError is a handshake that failed once the WebSocket was open, whatever failed in it: the
// machine does not hold the key the link names, or the relay sent something that is not a handshake.
// The WebSocket is closed by then.
export class HandshakeError extends Error { get name() { return 'HandshakeError'; } }

// SessionError ends a session after its handshake: a message that does not open, one too long to be
// a Noise message, or a direction that has used its last nonce. The WebSocket is closed by then, and
// every read and write after it, or waiting when it happened, rejects with it.
export class SessionError extends Error { get name() { return 'SessionError'; } }

// connect opens a session with the machine whose key is given over a WebSocket at url, which is the
// relay's dial or a hosted machine's own address, https://<id>.cogmer.ai/session, that the proxy in
// front of hosted machines relays to the machine (D-345). The connection it resolves to also carries
// the session's handshake hash, which a hosted page's key signs to prove it holds this session.
export async function connect(url, key, { WebSocketImpl = globalThis.WebSocket } = {}) {
  const rs = x25519FromEd25519(fromBase64url(key));
  const ws = new WebSocketImpl(url);
  ws.binaryType = 'arraybuffer';
  const inbox = [];
  const waiters = [];
  let closed = null;
  let failed = null;
  const wake = () => { while (waiters.length) waiters.shift()(null); };
  ws.onmessage = ev => {
    if (typeof ev.data === 'string') return; // a relay's own word, never part of the session
    const m = new Uint8Array(ev.data);
    if (waiters.length) waiters.shift()(m); else inbox.push(m);
  };
  ws.onclose = ev => {
    closed = new Error('the relay closed the connection' + (ev.reason ? ': ' + ev.reason : ''));
    wake();
  };
  const next = () => inbox.length ? Promise.resolve(inbox.shift())
    : closed || failed ? Promise.resolve(null) : new Promise(r => waiters.push(r));
  // fail ends the session for good with err: the WebSocket closes, and every read and write after
  // it, or waiting on it, rejects with err.
  const fail = err => {
    if (!failed) { failed = err; ws.close(); wake(); }
    throw failed;
  };
  await new Promise((resolve, reject) => {
    ws.onopen = resolve;
    ws.onerror = () => reject(new RefusedError('the machine was refused or could not be reached'));
  });

  let session;
  try {
    session = await handshake(rs, ws, next, () => closed);
  } catch (err) {
    ws.close();
    throw err instanceof HandshakeError ? err : new HandshakeError('the handshake with the machine failed: ' + err.message);
  }
  const { handshakeHash, sendKey, recvKey } = session;
  const none = new Uint8Array(0);
  let sn = 0n;
  let rn = 0n;
  // Reads and writes each run one at a time, in order, since each message's nonce is the next
  // number, and a read moves its counter only once its message has opened.
  let reading = Promise.resolve();
  let sending = Promise.resolve();
  return {
    handshakeHash,
    read() {
      const r = reading.then(async () => {
        if (failed) throw failed;
        const m = await next();
        if (failed) throw failed;
        if (m === null) return null;
        if (m.length > MAX_MESSAGE) fail(new SessionError('the machine sent a message longer than a Noise message'));
        if (rn === LAST_NONCE) fail(new SessionError('the session has received all the messages it can'));
        let plain;
        try {
          plain = await open(recvKey, rn, none, m);
        } catch {
          fail(new SessionError('a message from the machine did not open'));
        }
        rn++;
        return plain;
      });
      reading = r.catch(() => {});
      return r;
    },
    write(bytes) {
      const w = sending.then(async () => {
        for (let i = 0; i < bytes.length || i === 0; i += MAX_PLAIN) {
          if (failed) throw failed;
          if (sn === LAST_NONCE) fail(new SessionError('the session has sent all the messages it can'));
          const c = await seal(sendKey, sn, none, bytes.subarray(i, i + MAX_PLAIN));
          sn++;
          if (failed) throw failed;
          ws.send(c);
          if (bytes.length === 0) break;
        }
      });
      sending = w.catch(() => {});
      return w;
    },
    close() { ws.close(); },
  };
}

// handshake runs the page's side of Noise_NK on ws to the machine's X25519 key rs, reading the
// machine's answer with next, and gives the handshake hash and the two transport keys. whyClosed
// gives the reason the WebSocket closed, if it did.
async function handshake(rs, ws, next, whyClosed) {
  let h = new Uint8Array(32);
  h.set(new TextEncoder().encode(NAME));
  let ck = h;
  let k = null;
  let n = 0n;
  const mixHash = async d => { h = await sha256(cat(h, d)); };
  const mixKey = async ikm => { let raw; [ck, raw] = await hkdf2(ck, ikm); k = await aesKey(raw); n = 0n; };
  await mixHash(new TextEncoder().encode(PROLOGUE));
  await mixHash(rs);
  const e = await subtle.generateKey({ name: 'X25519' }, true, ['deriveBits']);
  const epub = new Uint8Array(await subtle.exportKey('raw', e.publicKey));
  await mixHash(epub);
  const rsKey = await subtle.importKey('raw', rs, { name: 'X25519' }, false, []);
  await mixKey(new Uint8Array(await subtle.deriveBits({ name: 'X25519', public: rsKey }, e.privateKey, 256)));
  const c1 = await seal(k, n++, h, new Uint8Array(0));
  await mixHash(c1);
  ws.send(cat(epub, c1));

  const m2 = await next();
  if (!m2 || m2.length !== 48) throw new HandshakeError(whyClosed()?.message || 'the machine sent no handshake');
  const re = m2.slice(0, 32);
  await mixHash(re);
  const reKey = await subtle.importKey('raw', re, { name: 'X25519' }, false, []);
  await mixKey(new Uint8Array(await subtle.deriveBits({ name: 'X25519', public: reKey }, e.privateKey, 256)));
  try {
    await open(k, n++, h, m2.slice(32));
  } catch {
    throw new HandshakeError('the machine does not hold the key the link names');
  }
  await mixHash(m2.slice(32));
  const [sendRaw, recvRaw] = await hkdf2(ck, new Uint8Array(0));
  return { handshakeHash: h, sendKey: await aesKey(sendRaw), recvKey: await aesKey(recvRaw) };
}
